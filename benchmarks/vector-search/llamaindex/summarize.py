"""Reduce raw.csv to best-of-N cells and write summary.csv and tables.md.

Best-of-N: the minimum for wall-clock, memory, and replication, and the
maximum for ops/s and recall. tables.md shows Redis and Dragonfly side by side
with the margin for each cell.

Recall@10 is computed from the knn_*.json files bench.py saves. Ground truth
is the first Redis FLAT build (exact KNN). As a check on the harness, Redis
FLAT is also scored against an exact numpy top-10 when the corpus is present
in data/<N>/.

Usage: python summarize.py [--dir results] [--n 500000]
"""
import argparse
import csv
import glob
import json
import os
from collections import defaultdict

import numpy as np

HERE = os.path.dirname(os.path.abspath(__file__))
GiB = 2**30

LOWER_IS_BETTER = {"ingest_wall_s", "ingest_hset_s", "used_memory_bytes",
                   "used_memory_rss_bytes", "repl_data_sync_s", "repl_index_ready_s"}


def load(dirpath):
    rows = list(csv.DictReader(open(os.path.join(dirpath, "raw.csv"))))
    cells = defaultdict(list)
    versions = {}
    for r in rows:
        key = (r["engine"], r["algo"], r["metric"], r["filter"], r["clients"])
        cells[key].append(float(r["value"]))
        versions[r["engine"]] = (r["version"], r["image"])
    best, spread = {}, {}
    for k, v in cells.items():
        b = min(v) if k[2] in LOWER_IS_BETTER else max(v)
        best[k] = b
        spread[k] = (min(v), float(np.median(v)), max(v), len(v))
    return best, spread, versions


def recall_table(dirpath, n):
    def ids(path):
        return json.load(open(path))

    gt_files = sorted(glob.glob(os.path.join(dirpath, "knn_redis_flat_run*.json")))
    if not gt_files:
        return {}, None
    gt = [set(x) for x in ids(gt_files[0])]
    out = {}
    for eng in ("redis", "dragonfly"):
        for algo in ("flat", "hnsw"):
            vals = []
            for f in sorted(glob.glob(os.path.join(dirpath, "knn_%s_%s_run*.json" % (eng, algo)))):
                got = ids(f)
                vals.append(100.0 * np.mean([len(gt[i] & set(got[i])) / 10.0
                                             for i in range(len(gt))]))
            if vals:
                out[(eng, algo)] = (max(vals), min(vals), len(vals))

    exact = None
    data_dir = os.path.join(HERE, "data", str(n))
    if os.path.exists(os.path.join(data_dir, "corpus.f32")):
        c = np.fromfile(os.path.join(data_dir, "corpus.f32"), dtype="<f4").reshape(-1, 384)
        q = np.fromfile(os.path.join(data_dir, "queries.f32"), dtype="<f4").reshape(-1, 384)
        c = c / np.linalg.norm(c, axis=1, keepdims=True)
        q = q / np.linalg.norm(q, axis=1, keepdims=True)
        hits = []
        for i in range(len(q)):
            sims = c @ q[i]
            top = np.argpartition(-sims, 10)[:10]
            hits.append(len({"d%d" % j for j in top} & gt[i]) / 10.0)
        exact = 100.0 * float(np.mean(hits))
    return out, exact


# ------------------------------------------------------------ formatting --
def fmt(x, nd=1):
    if x is None:
        return "n/a"
    return "{:,.{}f}".format(x, nd)


def factor(redis, dfly, lower_better):
    """Dragonfly's advantage: >1 means Dragonfly wins."""
    if not redis or not dfly:
        return None
    return redis / dfly if lower_better else dfly / redis


def describe(f):
    if f is None:
        return "n/a"
    if 0.93 <= f <= 1.07:
        return "tie (%.0f%% apart)" % (abs(f - 1) * 100)
    if f > 1:
        return "Dragonfly %.1fx" % f if f >= 1.5 else "Dragonfly +%.0f%%" % ((f - 1) * 100)
    g = 1 / f
    return "Redis %.1fx" % g if g >= 1.5 else "Redis +%.0f%%" % ((g - 1) * 100)


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--dir", default=os.path.join(HERE, "results"))
    ap.add_argument("--n", type=int, default=500_000)
    args = ap.parse_args()

    best, spread, versions = load(args.dir)
    recall, exact = recall_table(args.dir, args.n)

    def pair(metric, algo, filt="", clients="", scale=1.0):
        r = best.get(("redis", algo, metric, filt, str(clients)))
        d = best.get(("dragonfly", algo, metric, filt, str(clients)))
        return (r / scale if r is not None else None, d / scale if d is not None else None)

    # summary.csv: one row per best-of-N cell, with spread
    with open(os.path.join(args.dir, "summary.csv"), "w", newline="") as f:
        wr = csv.writer(f)
        wr.writerow(["engine", "algo", "metric", "filter", "clients", "best",
                     "min", "median", "max", "runs"])
        for k in sorted(best):
            lo, med, hi, cnt = spread[k]
            wr.writerow(list(k) + [best[k], lo, med, hi, cnt])
        for (eng, algo), (hi, lo, cnt) in sorted(recall.items()):
            wr.writerow([eng, algo, "recall_at_10_pct", "", "", round(hi, 2),
                         round(lo, 2), "", round(hi, 2), cnt])

    rv, rimg = versions.get("redis", ("?", "?"))
    dv, dimg = versions.get("dragonfly", ("?", "?"))
    L = ["## Redis %s vs. Dragonfly %s\n" % (rv, dv),
         "Redis from `%s`, Dragonfly from `%s`. Each cell is the best of the runs in "
         "`raw.csv`; `summary.csv` has the min, median, and max for every cell. "
         "The margin column says which engine won and by how much.\n" % (rimg, dimg)]

    def row(label, r, d, lower, nd=1, unit=""):
        return "| %s | %s%s | %s%s | %s |" % (label, fmt(r, nd), unit, fmt(d, nd), unit,
                                             describe(factor(r, d, lower)))

    L += ["### Ingest (wall-clock, lower is better)\n",
          "| Algo | Redis | Dragonfly | Margin |", "|---|---|---|---|"]
    for algo in ("flat", "hnsw"):
        L.append(row(algo.upper(), *pair("ingest_wall_s", algo), True, 2, " s"))

    L += ["\n### Memory after load (GiB, lower is better)\n",
          "| Configuration | Redis | Dragonfly | Margin |", "|---|---|---|---|"]
    for algo in ("flat", "hnsw"):
        L.append(row("%s used_memory" % algo.upper(), *pair("used_memory_bytes", algo, scale=GiB), True, 2))
        L.append(row("%s used_memory_rss" % algo.upper(), *pair("used_memory_rss_bytes", algo, scale=GiB), True, 2))

    for algo in ("flat", "hnsw"):
        L += ["\n### %s search (ops/s, higher is better)\n" % algo.upper(),
              "| Filter | Clients | Redis | Dragonfly | Margin |", "|---|---|---|---|---|"]
        for filt, label in (("none", "none (plain KNN)"), ("narrow", "narrow (~2%, 1 tenant)")):
            for c in (1, 32, 256):
                r, d = pair("search_ops_s", algo, filt, c)
                if r is None and d is None:
                    continue
                L.append("| %s | %d | %s | %s | %s |" % (label, c, fmt(r), fmt(d),
                                                        describe(factor(r, d, False))))

    L += ["\n### Recall@10 vs. Redis FLAT (best of the builds)\n",
          "| Engine | Best build | Worst build |", "|---|---|---|"]
    for eng, algo, lab in (("redis", "hnsw", "Redis HNSW"), ("dragonfly", "hnsw", "Dragonfly HNSW"),
                           ("dragonfly", "flat", "Dragonfly FLAT (sanity check)")):
        hi, lo, _ = recall.get((eng, algo), (None, None, 0))
        L.append("| %s | %s%% | %s%% |" % (lab, fmt(hi), fmt(lo)))
    if exact is not None:
        L.append("\nHarness check: Redis FLAT matches an exact numpy cosine top-10 on "
                 "%s%% of results.\n" % fmt(exact, 2))

    L += ["\n### Replication (seconds, lower is better)\n",
          "| Algo | Metric | Redis | Dragonfly | Margin |", "|---|---|---|---|---|"]
    for algo in ("flat", "hnsw"):
        for metric, lab in (("repl_data_sync_s", "T_data_sync"), ("repl_index_ready_s", "T_index_ready")):
            r, d = pair(metric, algo)
            L.append("| %s | %s | %s | %s | %s |" % (algo.upper(), lab, fmt(r, 2), fmt(d, 2),
                                                    describe(factor(r, d, True))))

    with open(os.path.join(args.dir, "tables.md"), "w") as f:
        f.write("\n".join(L) + "\n")
    print("\n".join(L))


if __name__ == "__main__":
    main()
