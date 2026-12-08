### What this measures

This benchmark runs the vector-search commands that LlamaIndex's Redis vector store sends (`FT.CREATE`, `HSET`, `FT.SEARCH` with KNN and a tenant filter) against Redis 8.8.4 and Dragonfly v2.1.0. It measures ingest time, memory, search throughput, HNSW recall, and replica sync time on a 500K-vector MS MARCO corpus. `README.md` in this folder covers setup, the method, and every option.

### Setup:

Run every command from `benchmarks/vector-search/llamaindex/`. You need the AWS CLI signed in to your account, plus ssh, rsync, and curl. The instance installs Docker and Python and downloads the dataset itself. To run on your own 32-vCPU Linux host instead, see step 2 in `README.md`.

### Test run:

```
./ec2.sh up       # one c7g.8xlarge in us-east-1, SSH open to your IP only
./ec2.sh push     # copy the harness to the instance
./ec2.sh run      # run_all.sh: both engines, FLAT and HNSW, 10 runs per cell
./ec2.sh status   # repeat until RUN COMPLETE appears
./ec2.sh fetch    # copy results/ and results-v21/ back
./ec2.sh down     # terminate the instance, delete the key pair and security group
```

The engine runs on cores 0-23 with 24 threads, and the client and replica run on cores 24-31. Redis gets `--io-threads 24 --search-workers 16`, the most search workers it accepts. Dragonfly gets `--proactor_threads=24 --serialize_hnsw_index --deserialize_hnsw_index`. The run takes about 2.5 hours and costs about $3 on demand.

For a smaller check on a c7g.4xlarge with 12 engine cores, use `PROFILE=c7g4x` (Redis at 8 search workers) or `PROFILE=c7g4x-w16` (Redis only, at 16 search workers).

### Expected results:

Server: c7g.8xlarge (arm64, Graviton3) | engine on 24 cores, client on 8 | 500,000 vectors, 384 dimensions, FLOAT32, COSINE | best of 10 runs, November 2026. The narrow filter limits each search to one of 50 tenants, about 2% of the corpus.

| Metric | Redis 8.8.4 | Dragonfly v2.1.0 |
|---|---|---|
| FLAT ingest | 28.20 s | 1.41 s |
| HNSW ingest | 47.88 s | 36.65 s |
| FLAT used_memory | 2.55 GiB | 2.85 GiB |
| HNSW used_memory | 2.73 GiB | 1.84 GiB |
| FLAT plain KNN, 1 client | 32.1 ops/s | 255.3 ops/s |
| FLAT plain KNN, 32 clients | 375.9 ops/s | 287.6 ops/s |
| FLAT narrow filter, 1 client | 172.3 ops/s | 2,275.3 ops/s |
| FLAT narrow filter, 32 clients | 2,802.7 ops/s | 5,367.1 ops/s |
| HNSW plain KNN, 1 client | 2,770.3 ops/s | 2,609.3 ops/s |
| HNSW plain KNN, 32 clients | 8,506.3 ops/s | 29,930.2 ops/s |
| HNSW narrow filter, 1 client | 155.0 ops/s | 286.7 ops/s |
| HNSW narrow filter, 32 clients | 2,562.7 ops/s | 1,823.8 ops/s |
| FLAT replica ready | 49.75 s | 5.48 s |
| HNSW replica ready | 102.99 s | 14.02 s |

The full tables, including 256 clients, recall, and min, median, and max per cell, are in `published/2026-11-24-c7g.8xlarge/dragonfly-v2.1.0/tables.md`.
