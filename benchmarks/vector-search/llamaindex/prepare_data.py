"""Build the corpus, query set, and synthesised metadata.

Source: yosefw/msmarco-500k-embeddings (542,280 rows of MS MARCO passages with
384-dim FLOAT32 embeddings), read from HuggingFace's parquet conversion.

Rows [0, N) are the corpus. Rows [N, N+500) are the held-out query vectors,
so queries never appear in the corpus. N defaults to 500,000.

Metadata is synthesised with a fixed seed (42):
  tenant_id  uniform over 50 tenants (0..49)
  space      engineering 50%, product 25%, sales 15%, support 7%, hr 3%
  score      uniform integer 0..100

Output goes to data/<N>/ (gitignored).

Usage: python prepare_data.py [--n 500000] [--queries 500]
"""
import argparse
import json
import os
import urllib.request

import numpy as np
import pyarrow.parquet as pq

BASE = ("https://huggingface.co/datasets/yosefw/msmarco-500k-embeddings/"
        "resolve/refs%2Fconvert%2Fparquet/default/train/{:04d}.parquet")
NFILES = 3
SPACES = ["engineering", "product", "sales", "support", "hr"]
SPACE_P = [0.50, 0.25, 0.15, 0.07, 0.03]
TENANTS = 50
DIM = 384
SEED = 42

HERE = os.path.dirname(os.path.abspath(__file__))


def download(i, raw_dir):
    path = os.path.join(raw_dir, "%04d.parquet" % i)
    if not os.path.exists(path):
        url = BASE.format(i)
        print("downloading", url, flush=True)
        tmp = path + ".part"
        urllib.request.urlretrieve(url, tmp)
        os.rename(tmp, path)
    return path


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--n", type=int, default=500_000)
    ap.add_argument("--queries", type=int, default=500)
    args = ap.parse_args()
    need = args.n + args.queries

    raw_dir = os.path.join(HERE, "data", "raw")
    out_dir = os.path.join(HERE, "data", str(args.n))
    os.makedirs(raw_dir, exist_ok=True)
    os.makedirs(out_dir, exist_ok=True)

    texts, vecs = [], []
    have = 0
    for i in range(NFILES):
        if have >= need:
            break
        pf = pq.ParquetFile(download(i, raw_dir))
        for batch in pf.iter_batches(batch_size=50_000, columns=["text", "embedding"]):
            t = batch.column("text").to_pylist()
            emb = batch.column("embedding")
            flat = np.asarray(emb.values.to_numpy(zero_copy_only=False), dtype=np.float32)
            v = flat.reshape(-1, DIM)
            take = min(len(t), need - have)
            texts.extend(t[:take])
            vecs.append(v[:take])
            have += take
            if have >= need:
                break
    if have < need:
        raise SystemExit("dataset has only %d rows, need %d" % (have, need))

    vecs = np.ascontiguousarray(np.concatenate(vecs), dtype="<f4")
    corpus, queries = vecs[: args.n], vecs[args.n : need]

    rng = np.random.default_rng(SEED)
    tenant = rng.integers(0, TENANTS, size=args.n, dtype=np.int16)
    space = rng.choice(len(SPACES), size=args.n, p=SPACE_P).astype(np.int8)
    score = rng.integers(0, 101, size=args.n, dtype=np.int16)

    corpus.tofile(os.path.join(out_dir, "corpus.f32"))
    queries.tofile(os.path.join(out_dir, "queries.f32"))
    np.savez(os.path.join(out_dir, "meta.npz"), tenant=tenant, space=space, score=score)
    with open(os.path.join(out_dir, "texts.jsonl"), "w") as f:
        for t in texts[: args.n]:
            f.write(json.dumps(t) + "\n")
    print("wrote %s: %d corpus vectors, %d queries" % (out_dir, len(corpus), len(queries)))


if __name__ == "__main__":
    main()
