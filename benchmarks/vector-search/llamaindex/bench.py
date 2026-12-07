"""LlamaIndex-on-Dragonfly benchmark harness.

Runs one engine with one vector algorithm through four phases and appends raw
measurements to a CSV:

  ingest       10 fresh-container builds: FT.CREATE, stream N HSETs, wait for
               FT.INFO to report the index ready. Records wall-clock and
               INFO memory (used_memory, used_memory_rss) for each build,
               plus the top-10 plain-KNN doc_ids for the 500 queries (recall).
  search       Client sweep (default 1, 32, 256 processes) x filter
               (none, narrow) x 10 runs of 10 s each, on the last build.
  replication  10 fresh replicas: REPLICAOF, time to data sync and to a
               queryable index.

Engines run in Docker. See README.md for the method and every known
difference from the original run.

Example (the published configuration, on a c7g.8xlarge):
  python bench.py --engine redis --algo flat --n 500000 \
      --engine-cpus 0-23 --replica-cpus 24-31 --client-cpus 24-31 --network host
"""
import argparse
import csv
import json
import multiprocessing as mp
import os
import subprocess
import sys
import time

import numpy as np

import resp

HERE = os.path.dirname(os.path.abspath(__file__))
DIM = 384
SPACES = ["engineering", "product", "sales", "support", "hr"]
INDEX = "li:idx"
PREFIX = "li:"

IMAGES = {
    "redis": "redis:8.8.4",
    "dragonfly": "docker.dragonflydb.io/dragonflydb/dragonfly:v2.1.0",
}

CSV_FIELDS = ["label", "engine", "version", "image", "algo", "n", "metric",
              "filter", "clients", "run", "value"]


# ---------------------------------------------------------------- docker --
def sh(args, check=True):
    return subprocess.run(args, check=check, capture_output=True, text=True)


def engine_cmd(engine, port, threads, search_workers):
    if engine == "redis":
        return ["redis-server", "--port", str(port), "--protected-mode", "no",
                "--save", "", "--appendonly", "no",
                "--io-threads", str(threads),
                "--search-workers", str(search_workers),
                "--search-min-operation-workers", str(search_workers)]
    return ["dragonfly", "--port", str(port), "--dbfilename=",
            "--proactor_threads=%d" % threads,
            "--serialize_hnsw_index", "--deserialize_hnsw_index"]


def start_container(name, args, port, cpus):
    sh(["docker", "rm", "-f", name], check=False)
    cmd = ["docker", "run", "-d", "--name", name, "--ulimit", "memlock=-1"]
    if args.network == "host":
        cmd += ["--network", "host"]
    else:
        sh(["docker", "network", "create", args.network], check=False)
        cmd += ["--network", args.network, "-p", "%d:%d" % (port, port)]
    if cpus:
        cmd += ["--cpuset-cpus", cpus]
    cmd += [IMAGES[args.engine]] + engine_cmd(args.engine, port, args.threads,
                                               args.search_workers)
    sh(cmd)
    deadline = time.time() + 60
    while time.time() < deadline:
        try:
            c = resp.Conn(args.host, port, timeout=5)
            if c.cmd("PING") == "PONG":
                # The 5 s timeout is only for the startup probe. A replica can
                # block for longer than that while it loads the primary's data.
                c.sock.settimeout(600)
                return c
        except (OSError, resp.RespError):
            pass
        time.sleep(0.2)
    logs = sh(["docker", "logs", "--tail", "40", name], check=False)
    raise RuntimeError("%s did not come up:\n%s%s" % (name, logs.stdout, logs.stderr))


def stop_container(name):
    sh(["docker", "rm", "-f", name], check=False)


def server_version(conn):
    info = resp.to_str(conn.cmd("INFO", "server"))
    v = {}
    for line in info.splitlines():
        if ":" in line:
            k, _, val = line.partition(":")
            v[k] = val
    return v.get("dragonfly_version") or v.get("redis_version") or "unknown"


def info_section(conn, section):
    out = {}
    for line in resp.to_str(conn.cmd("INFO", section)).splitlines():
        if ":" in line and not line.startswith("#"):
            k, _, val = line.partition(":")
            out[k.strip()] = val.strip()
    return out


# ------------------------------------------------------------------ data --
class Data:
    def __init__(self, n):
        d = os.path.join(HERE, "data", str(n))
        self.n = n
        self.corpus = np.fromfile(os.path.join(d, "corpus.f32"), dtype="<f4").reshape(-1, DIM)
        self.queries = np.fromfile(os.path.join(d, "queries.f32"), dtype="<f4").reshape(-1, DIM)
        m = np.load(os.path.join(d, "meta.npz"))
        self.tenant, self.space, self.score = m["tenant"], m["space"], m["score"]
        with open(os.path.join(d, "texts.jsonl")) as f:
            self.texts = [json.loads(line) for line in f]
        assert len(self.corpus) == n == len(self.texts)


def ft_create(conn, algo):
    if algo == "flat":
        vec = ["vector", "VECTOR", "FLAT", "6", "TYPE", "FLOAT32", "DIM", str(DIM),
               "DISTANCE_METRIC", "COSINE"]
    else:
        vec = ["vector", "VECTOR", "HNSW", "12", "TYPE", "FLOAT32", "DIM", str(DIM),
               "DISTANCE_METRIC", "COSINE", "M", "16", "EF_CONSTRUCTION", "200",
               "EF_RUNTIME", "10"]
    conn.cmd("FT.CREATE", INDEX, "ON", "HASH", "PREFIX", "1", PREFIX, "SCHEMA",
             "id", "TAG", "doc_id", "TAG", "text", "TEXT",
             "tenant_id", "TAG", "space", "TAG", "score", "NUMERIC", "SORTABLE",
             *vec)


def hset_payload(data, i):
    return resp.encode("HSET", "%s%d" % (PREFIX, i), "id", i, "doc_id", "d%d" % i,
                       "text", data.texts[i], "tenant_id", int(data.tenant[i]),
                       "space", SPACES[data.space[i]], "score", int(data.score[i]),
                       "vector", data.corpus[i].tobytes())


def _load_worker(host, port, payloads, batch, barrier, done_q):
    c = resp.Conn(host, port)
    barrier.wait()
    for s in range(0, len(payloads), batch):
        c.send_many(payloads[s : s + batch])
    c.close()
    done_q.put(len(payloads))


def ft_ready(conn, n):
    info = resp.pairs_to_dict(conn.cmd("FT.INFO", INDEX))
    num = int(float(resp.to_str(info.get("num_docs", 0)) or 0))
    if num < n:
        return False
    if "indexing" in info and int(float(resp.to_str(info["indexing"]))) != 0:
        return False
    if "percent_indexed" in info and float(resp.to_str(info["percent_indexed"])) < 1.0:
        return False
    return True


def knn_payload(q, query_str):
    return resp.encode("FT.SEARCH", INDEX, query_str, "PARAMS", "2", "vec", q,
                       "RETURN", "2", "doc_id", "d", "SORTBY", "d", "DIALECT", "2",
                       "LIMIT", "0", "10")


def query_string(filt, qi):
    if filt == "none":
        return "*=>[KNN 10 @vector $vec AS d]"
    return "(@tenant_id:{%d})=>[KNN 10 @vector $vec AS d]" % (qi % 50)


def parse_doc_ids(reply):
    # [total, key, [field, value, ...], key, [...], ...]
    ids = []
    for j in range(1, len(reply), 2):
        fields = resp.pairs_to_dict(reply[j + 1]) if j + 1 < len(reply) else {}
        ids.append(resp.to_str(fields.get("doc_id")))
    return ids


# ---------------------------------------------------------------- phases --
def phase_ingest_and_recall(args, data, w):
    ctx = mp.get_context("fork")
    loaders = args.loaders
    chunks = np.array_split(np.arange(data.n), loaders)
    print("  encoding %d HSETs" % data.n, flush=True)
    all_payloads = [[hset_payload(data, int(i)) for i in ch] for ch in chunks]
    knn = [knn_payload(data.queries[qi].tobytes(), query_string("none", qi))
           for qi in range(len(data.queries))]

    for run in range(1, args.runs + 1):
        conn = start_container("bench-engine", args, args.port, args.engine_cpus)
        w.version = server_version(conn)
        ft_create(conn, args.algo)
        barrier = ctx.Barrier(loaders + 1)
        done_q = ctx.Queue()
        procs = [ctx.Process(target=_load_worker,
                             args=(args.host, args.port, p, args.batch, barrier, done_q))
                 for p in all_payloads]
        for p in procs:
            p.start()
        barrier.wait()
        t0 = time.perf_counter()
        for p in procs:
            p.join()
            if p.exitcode != 0:
                raise RuntimeError("loader exited with %s" % p.exitcode)
        t_hset = time.perf_counter() - t0
        while not ft_ready(conn, data.n):
            time.sleep(args.poll)
        wall = time.perf_counter() - t0
        mem = info_section(conn, "memory")
        w.row("ingest_wall_s", run=run, value=round(wall, 4))
        w.row("ingest_hset_s", run=run, value=round(t_hset, 4))
        w.row("used_memory_bytes", run=run, value=int(mem["used_memory"]))
        w.row("used_memory_rss_bytes", run=run, value=int(mem["used_memory_rss"]))

        # recall: top-10 doc_ids per held-out query on this build
        ids = [parse_doc_ids(r) for r in conn.send_many(knn)]
        path = os.path.join(w.dir, "knn_%s_%s_run%02d.json" % (args.engine, args.algo, run))
        with open(path, "w") as f:
            json.dump(ids, f)
        print("  run %d: ingest %.2fs (HSET %.2fs), used %.2f GiB, rss %.2f GiB"
              % (run, wall, t_hset, int(mem["used_memory"]) / 2**30,
                 int(mem["used_memory_rss"]) / 2**30), flush=True)
        conn.close()
        if run < args.runs:
            stop_container("bench-engine")


def _search_worker(host, port, payloads, start, barrier, duration, out_q, cpus):
    if cpus and hasattr(os, "sched_setaffinity"):
        os.sched_setaffinity(0, cpus)
    c = resp.Conn(host, port)
    k = len(payloads)
    i = start
    # warm the connection and fail fast on a bad query
    first = c.raw(payloads[i % k])
    if not isinstance(first, list):
        raise RuntimeError("unexpected FT.SEARCH reply: %r" % (first,))
    barrier.wait()
    deadline = time.perf_counter() + duration
    count = 0
    while True:
        c.raw(payloads[i % k])
        count += 1
        i += 1
        if time.perf_counter() >= deadline:
            break
    c.close()
    out_q.put(count)


def phase_search(args, data, w):
    ctx = mp.get_context("fork")
    nq = len(data.queries)
    for filt in ("none", "narrow"):
        payloads = [knn_payload(data.queries[qi].tobytes(), query_string(filt, qi))
                    for qi in range(nq)]
        for clients in args.clients:
            for run in range(1, args.runs + 1):
                barrier = ctx.Barrier(clients + 1)
                out_q = ctx.Queue()
                procs = [ctx.Process(target=_search_worker,
                                     args=(args.host, args.port, payloads,
                                           (j * nq) // clients, barrier, args.duration,
                                           out_q, args.client_cpu_set))
                         for j in range(clients)]
                for p in procs:
                    p.start()
                barrier.wait()
                t0 = time.perf_counter()
                total = sum(out_q.get() for _ in procs)
                elapsed = time.perf_counter() - t0
                for p in procs:
                    p.join()
                ops = total / elapsed
                w.row("search_ops_s", filt=filt, clients=clients, run=run,
                      value=round(ops, 2))
                print("  %s %s c=%d run %d: %.1f ops/s"
                      % (args.algo, filt, clients, run, ops), flush=True)


def phase_replication(args, data, w):
    primary = resp.Conn(args.host, args.port)
    want = int(primary.cmd("DBSIZE"))
    rport = args.port + 1
    for run in range(1, args.runs + 1):
        rep = start_container("bench-replica", args, rport, args.replica_cpus)
        t0 = time.perf_counter()
        rep.cmd("REPLICAOF", args.primary_host_for_replica, str(args.port))
        t_sync = None
        while t_sync is None:
            r = info_section(rep, "replication")
            if (r.get("master_link_status") == "up"
                    and r.get("master_sync_in_progress", "0") == "0"
                    and int(rep.cmd("DBSIZE")) == want):
                t_sync = time.perf_counter() - t0
            else:
                time.sleep(args.poll)
        while True:
            try:
                if ft_ready(rep, data.n):
                    break
            except resp.RespError:
                pass  # index definition not on the replica yet
            time.sleep(args.poll)
        t_ready = time.perf_counter() - t0
        w.row("repl_data_sync_s", run=run, value=round(t_sync, 4))
        w.row("repl_index_ready_s", run=run, value=round(t_ready, 4))
        print("  replica run %d: data sync %.2fs, index ready %.2fs"
              % (run, t_sync, t_ready), flush=True)
        rep.close()
        stop_container("bench-replica")
    primary.close()


# ------------------------------------------------------------------ main --
class Writer:
    def __init__(self, args):
        self.dir = args.out
        os.makedirs(self.dir, exist_ok=True)
        self.path = os.path.join(self.dir, "raw.csv")
        new = not os.path.exists(self.path)
        self.f = open(self.path, "a", newline="")
        self.csv = csv.DictWriter(self.f, fieldnames=CSV_FIELDS)
        if new:
            self.csv.writeheader()
        self.args = args
        self.version = ""

    def row(self, metric, filt="", clients="", run="", value=""):
        a = self.args
        self.csv.writerow(dict(label=a.label, engine=a.engine, version=self.version,
                               image=IMAGES[a.engine], algo=a.algo, n=a.n,
                               metric=metric, filter=filt, clients=clients,
                               run=run, value=value))
        self.f.flush()


def parse_cpus(s):
    out = set()
    for part in s.split(","):
        if "-" in part:
            a, b = part.split("-")
            out.update(range(int(a), int(b) + 1))
        elif part:
            out.add(int(part))
    return out


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--engine", choices=["redis", "dragonfly"], required=True)
    ap.add_argument("--algo", choices=["flat", "hnsw"], required=True)
    ap.add_argument("--n", type=int, default=500_000)
    ap.add_argument("--runs", type=int, default=10)
    ap.add_argument("--duration", type=float, default=10.0)
    ap.add_argument("--clients", default="1,32,256")
    ap.add_argument("--phases", default="ingest,search,replication")
    ap.add_argument("--threads", type=int, default=24)
    ap.add_argument("--search-workers", type=int, default=16)
    ap.add_argument("--engine-cpus", default="")
    ap.add_argument("--replica-cpus", default="")
    ap.add_argument("--client-cpus", default="")
    ap.add_argument("--network", default="host",
                    help="'host' (Linux) or the name of a Docker bridge network")
    ap.add_argument("--host", default="127.0.0.1")
    ap.add_argument("--port", type=int, default=6379)
    ap.add_argument("--primary-host-for-replica", default="",
                    help="address the replica uses for REPLICAOF")
    ap.add_argument("--loaders", type=int, default=8)
    ap.add_argument("--batch", type=int, default=200)
    ap.add_argument("--poll", type=float, default=0.01)
    ap.add_argument("--out", default=os.path.join(HERE, "results"))
    ap.add_argument("--label", default="full")
    ap.add_argument("--image", default="", help="override the engine image")
    args = ap.parse_args()
    args.clients = [int(x) for x in args.clients.split(",")]
    args.client_cpu_set = parse_cpus(args.client_cpus) if args.client_cpus else None
    if args.image:
        IMAGES[args.engine] = args.image
    if not args.primary_host_for_replica:
        args.primary_host_for_replica = (args.host if args.network == "host"
                                         else "bench-engine")
    if args.client_cpu_set and hasattr(os, "sched_setaffinity"):
        os.sched_setaffinity(0, args.client_cpu_set)

    phases = args.phases.split(",")
    data = Data(args.n)
    w = Writer(args)
    print("== %s %s n=%d image=%s" % (args.engine, args.algo, args.n, IMAGES[args.engine]),
          flush=True)
    try:
        if "ingest" in phases:
            phase_ingest_and_recall(args, data, w)
        if "search" in phases:
            phase_search(args, data, w)
        if "replication" in phases:
            phase_replication(args, data, w)
    finally:
        stop_container("bench-replica")
        stop_container("bench-engine")


if __name__ == "__main__":
    sys.exit(main())
