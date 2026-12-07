# LlamaIndex vector benchmark: Redis vs. Dragonfly

This harness benchmarks the Redis-protocol vector store that [LlamaIndex](https://github.com/run-llama/llama_index) uses (`llama-index-vector-stores-redis`) on two engines: Redis with its bundled search module, and [Dragonfly](https://www.dragonflydb.io/). It sends the exact `FT.CREATE`, `HSET`, and `FT.SEARCH` commands that LlamaIndex and redisvl emit, and it measures ingest time, memory, search throughput, recall, and replica sync time.

The results in `published/` are the data behind our blog post. We publish the harness so you can check them, and so you can rerun them on your own hardware with your own versions and workload.

The harness is standalone Python and shell and does not use `dfbench`. Run every command below from this folder, `benchmarks/vector-search/llamaindex/`.

## Published results

`published/2026-11-24-c7g.8xlarge/` holds the November 2026 run on an AWS c7g.8xlarge (Graviton3, 32 vCPUs). Both folders use the same Redis 8.8.4 rows:

| Folder | Engines |
|---|---|
| `dragonfly-v2.1.0/` | Redis 8.8.4 vs. Dragonfly v2.1.0 (the numbers in the blog post) |
| `dragonfly-v2.0.2/` | Redis 8.8.4 vs. Dragonfly v2.0.2 |

Each folder contains these files:

- `tables.md` is the readable summary, with the margin for every cell.
- `summary.csv` has the best, min, median, and max of every cell.
- `raw.csv` has every individual measurement.
- `knn_*.json` holds the top-10 results of every build, which `summarize.py` uses to score recall.
- `run.log` is the harness log. The Redis log lines are in the v2.0.2 folder.

`published/2026-11-23-c7g.4xlarge/` holds a second, smaller run on an AWS c7g.4xlarge (16 vCPUs), with each engine on 12 cores and Redis at 8 search workers, in the same layout. It checks whether the results depend on machine size or on Redis's search-worker count. Rerun it with `PROFILE=c7g4x` (see step 3 below).

`published/2026-12-07-c7g.4xlarge-redis-16-workers/` reruns Redis on the same c7g.4xlarge layout with 16 search workers, its maximum. Dragonfly does not use search workers, so its tables reuse the Dragonfly v2.1.0 rows from the 2026-11-23 run. Rerun it with `PROFILE=c7g4x-w16`, which runs Redis only.

### Test environment

| Item | Value |
|---|---|
| Instance | AWS c7g.8xlarge, on demand, in us-east-1: 32 vCPUs (Graviton3, Arm Neoverse-V1) and 64 GB of RAM |
| Disk | 40 GB gp3 root volume |
| OS | Ubuntu Server 24.04 LTS, arm64 (Canonical's current AMI from SSM) |
| Docker | `docker.io` 29.1.3 from the Ubuntu archive |
| Python | Ubuntu 24.04's `python3` (3.12), with `numpy` and `pyarrow` in a venv |
| Redis | `redis:8.8.4` (Redis 8.8.4 with its bundled search module) |
| Dragonfly | `docker.dragonflydb.io/dragonflydb/dragonfly:v2.1.0` and `:v2.0.2` |
| CPU layout | Engine on cores 0-23 (`--cpuset-cpus`). Client processes and the replica on cores 24-31. |

## Reproduce the benchmark

You need Docker, Python 3.12 or later, [`uv`](https://docs.astral.sh/uv/getting-started/installation/) or `pip`, and about 3 GB of free disk for the dataset (a 1.2 GB download plus 0.9 GB of prepared files). The full run expects a Linux host with at least 32 vCPUs, because it pins the engine to 24 cores and the client to the other 8.

### 1. Set up and download the data

```bash
uv venv --python 3.12 .venv && uv pip install -p .venv/bin/python -r requirements.txt
# or, without uv: python3 -m venv .venv && .venv/bin/pip install -r requirements.txt
.venv/bin/python prepare_data.py --n 500000
```

`prepare_data.py` downloads [`yosefw/msmarco-500k-embeddings`](https://huggingface.co/datasets/yosefw/msmarco-500k-embeddings) from Hugging Face and writes the corpus, 500 held-out queries, and the synthetic metadata to `data/500000/`.

The passages come from Microsoft's [MS MARCO](https://microsoft.github.io/msmarco/), so check its terms of use before you download. The Hugging Face dataset card does not state a license or name the embedding model; the vectors are 384-dim, the size that all-MiniLM-L6-v2-class models produce. This folder does not redistribute the dataset.

The published run used dataset revision `9d2840e` (last modified 2025-08-25), read through Hugging Face's Parquet export. To confirm you have the same vectors, check the prepared files:

```bash
shasum -a 256 data/500000/corpus.f32 data/500000/queries.f32
# 0b0df0547045b69fdd7d7cb6b48aa56bee699db0f9e5480644b962c7d7bbc789  corpus.f32
# a856d073199cff7018a1a132e13eba55965e62b9a1c2a9bd916bbf347a9693e7  queries.f32
```

### 2. Run the full matrix on a 32-vCPU Linux host

```bash
./run_all.sh
```

This reproduces the published setup. Each engine runs on cores 0-23 with 24 threads; Redis gets 24 io-threads and 16 search workers, which is the most Redis 8.8 accepts. The client and replica run on cores 24-31. The script runs ingest, memory, recall, search, and replication for both engines and both index types, 10 times per cell, then runs Dragonfly v2.1.0 as a second pass. It installs Docker on Ubuntu if it is missing and uses `sudo` for CPU pinning. Results land in `results/` (Dragonfly v2.0.2) and `results-v21/` (Dragonfly v2.1.0), in the same layout as `published/`.

### 3. Or run it on AWS with one command

`ec2.sh` launches the published machine in your own AWS account, copies the harness over, runs `run_all.sh`, fetches the results, and cleans up.

**What you need on your laptop:** the [AWS CLI v2](https://docs.aws.amazon.com/cli/latest/userguide/getting-started-install.html), `ssh`, `rsync`, and `curl`.

**1. Sign in to AWS with the CLI.** Use whichever method your account uses, for example `aws configure` (access keys), `aws sso login --profile <name>` (IAM Identity Center), or `aws login`. Check that it works with `aws sts get-caller-identity`. Your identity needs permission to call `ec2:RunInstances`, `ec2:TerminateInstances`, `ec2:DescribeInstances`, `ec2:CreateKeyPair`, `ec2:DeleteKeyPair`, `ec2:CreateSecurityGroup`, `ec2:DeleteSecurityGroup`, `ec2:AuthorizeSecurityGroupIngress`, `ec2:CreateTags`, and `ssm:GetParameters`.

**2. Create your `.env`.** Copy the example and fill it in:

```bash
cp .env.example .env
```

| Setting | What it does |
|---|---|
| `AWS_PROFILE` | The AWS CLI profile to use. Leave it empty to use your default profile. |
| `REGION` | The region to launch in. The published run used `us-east-1`. |
| `PROFILE` | `full` launches a c7g.8xlarge, the published setup. `c7g4x` launches a c7g.4xlarge for a cheaper, directional run. `c7g4x-w16` does the same with Redis only, at 16 search workers. |

Don't put access keys in `.env`; the CLI sign-in in step 1 handles credentials. `.env` is gitignored. Values you set on the command line, such as `PROFILE=c7g4x ./ec2.sh up`, take precedence over `.env`.

**3. Check your vCPU quota.** A c7g.8xlarge needs 32 vCPUs of the "Running On-Demand Standard instances" quota, and new accounts often start lower. Check it, and request an increase if needed, with:

```bash
aws service-quotas get-service-quota --service-code ec2 --quota-code L-1216C47A --region us-east-1
aws service-quotas request-service-quota-increase --service-code ec2 --quota-code L-1216C47A --desired-value 32 --region us-east-1
```

**4. Run it.**

```bash
./ec2.sh up       # creates a key pair, a security group that allows SSH only from your IP, and the instance
./ec2.sh push     # copies the harness (the instance downloads the dataset itself)
./ec2.sh run      # starts run_all.sh in the background
./ec2.sh status   # shows the end of the run log; repeat until summarize.py output appears
./ec2.sh fetch    # copies results/ and results-v21/ back to your laptop
./ec2.sh down     # terminates the instance and deletes the key pair and security group
```

The published run took about 2.5 hours, including instance setup and the second Dragonfly pass. A c7g.8xlarge costs about $1.16 an hour on demand in us-east-1 (check current [EC2 pricing](https://aws.amazon.com/ec2/pricing/on-demand/)), so a run costs about $3. As a safety net, the instance shuts itself down and terminates 12 hours after `./ec2.sh run`, even if you forget `./ec2.sh down`. Run `down` anyway, because it also deletes the key pair and security group.

### 4. Run on a smaller machine or a Mac

Call `bench.py` directly and scale the thread counts to your cores. Keep Redis's search workers at about two-thirds of its io-threads, as the full run does. Give Docker at least 10 GB of memory, because the primary and the replica each hold about 3 GB during the replication phase. The example below pins the engine to cores 0-5 and the replica to cores 6-9, so it needs 10 CPUs. On a Mac, set both in Docker Desktop under Settings, Resources. Docker on macOS cannot use host networking, so create a bridge network and pass it in:

```bash
docker network create benchnet   # skip if it already exists
for e in redis dragonfly; do for a in flat hnsw; do
  .venv/bin/python bench.py --engine $e --algo $a --n 500000 \
    --threads 6 --search-workers 4 --engine-cpus 0-5 --replica-cpus 6-9 \
    --network benchnet --out results-mine --label mine
done; done
.venv/bin/python summarize.py --dir results-mine --n 500000
```

`run_local.sh` runs exactly this. Without `--image`, `bench.py` tests Redis 8.8.4 and Dragonfly v2.1.0, the versions in the blog post. Keep the order: Redis FLAT runs first, because its results are the recall ground truth. If port 6379 is already in use, add `--port <free port>`. For a quick check that everything works, run `prepare_data.py --n 10000`, then pass `--n 10000 --runs 2 --duration 2`. Throughput, ingest, and replication numbers from a laptop are directional; recall and memory carry over.

### 5. Test your own workload

- **Other engine versions:** pass `--image`, for example `--image redis:8.2.0` or `--image docker.dragonflydb.io/dragonflydb/dragonfly:<tag>`.
- **Your own concurrency and run length:** use `--clients` (comma-separated), `--runs`, and `--duration`.
- **Your own embeddings:** write them to `data/<N>/` in the format `prepare_data.py` produces: `corpus.f32` and `queries.f32` (little-endian FLOAT32, row-major), `meta.npz` (arrays `tenant`, `space`, and `score`), and `texts.jsonl` (one JSON string per document). If your vectors are not 384-dim, change `DIM` in `bench.py`.
- **Your own index settings and queries:** edit `ft_create()` in `bench.py` for the schema and HNSW parameters, and the search phase for the `FT.SEARCH` shapes.
- **Only some phases:** use `--phases ingest,search` to skip replication.

## Checking your results against the blog post

The blog post quotes the best-of-10 cells in `published/2026-11-24-c7g.8xlarge/dragonfly-v2.1.0/tables.md`. Your run writes the same table to `results-v21/tables.md`, so you can compare them line by line:

| Blog section | Table in `tables.md` |
|---|---|
| Result 1: Ingest | Ingest |
| Result 2: Memory footprint | Memory after load (`used_memory` and `used_memory_rss`) |
| FLAT search and HNSW search | FLAT search and HNSW search |
| Recall sanity check | Recall@10 vs. Redis FLAT |
| Result 4: Replication | Replication |

On the same instance type and image versions, expect most cells to land close to the published ones. In the published run, Dragonfly's best and worst run differed by less than 4% in every cell, and Redis's by up to 24%, so compare the margin column rather than single numbers. On different hardware the absolute numbers will change. The margins are the part to compare, and the comparison is only fair if both engines get the same cores.

## Troubleshooting

- **`docker run` fails with exit status 125.** Something else, often a local Redis or Dragonfly, is already using port 6379. Pass `--port <free port>`. The harness removes its own leftover `bench-engine` and `bench-replica` containers before each start.
- **A run stops partway through on a Mac.** Docker Desktop probably has too little memory or too few CPUs. See step 4.
- **`ec2.sh up` fails with `VcpuLimitExceeded`.** Your vCPU quota is below 32. See step 3 of the AWS section.
- **`ec2.sh status` or `fetch` cannot connect.** The security group only allows SSH from the IP address you had at `ec2.sh up`. If your IP changed, add the new one: `aws ec2 authorize-security-group-ingress --group-id $(cat .ec2-state/sg) --protocol tcp --port 22 --cidr $(curl -s https://checkip.amazonaws.com)/32`.
- **`pip install` fails on numpy.** The pinned numpy needs Python 3.12 or later.
- **Recall looks wrong.** Redis FLAT must run before anything else, because its results are the ground truth. `run_all.sh` and `run_local.sh` already run it first.
- **`tables.md` has no "Harness check" line.** That check needs the corpus in `data/`. It is skipped when you summarize results on a machine that does not have the dataset, such as your laptop after `ec2.sh fetch`.

## LlamaIndex compatibility test

`compat/llamaindex_e2e.py` runs the five official LlamaIndex Redis packages end to end against one engine: the vector store (create, add, KNN, tag and text filters, delete, overwrite, and drop), the KV store, the docstore, the index store, and the chat store. This is the test behind the compatibility table in the blog post. It needs Python 3.12 and only the packages in `compat/requirements.txt`, not the benchmark dataset:

```bash
uv venv --python 3.12 .venv-compat && uv pip install -p .venv-compat/bin/python -r compat/requirements.txt
docker run -d --name compat -p 6420:6379 docker.dragonflydb.io/dragonflydb/dragonfly:v2.1.0
.venv-compat/bin/python compat/llamaindex_e2e.py redis://127.0.0.1:6420
docker rm -f compat
```

Swap the image to test another engine, for example `redis:8.8.4`, `valkey/valkey-bundle:latest`, or `eqalpha/keydb:latest`. Plain `valkey/valkey` images ship without search; load the valkey-search module with `--loadmodule <path>/libsearch.so` (the `valkey-bundle` image includes it at `/usr/lib/valkey/libsearch.so`).

Results as of November 30, 2026:

| Engine | Result |
|---|---|
| Dragonfly v2.1.0 | Every step passes. |
| Redis 8.8.4 | Every step passes. |
| Valkey 9.2.1 and `valkey-bundle` 9.2.0, both with valkey-search 1.3.0 | The four non-vector packages pass, and FLAT indexes create, load, search, and filter. Two steps fail. Creating an HNSW index fails because redisvl 0.4.1 adds `EPSILON 0.01`, and Valkey returns `Invalid field type for field 'vector': Unexpected argument 'EPSILON'`. `overwrite=True` and `delete_index()` fail because LlamaIndex sends `FT.DROPINDEX <index> DD`, and Valkey returns `wrong number of arguments for 'FT.DROPINDEX' command`. |
| KeyDB 6.3.4 (latest release, October 2023) | The four non-vector packages pass. The vector store fails before sending any search command, because redisvl finds no search module (`Required Redis db module search >= 20600 ... not installed`). Sent directly, `FT._LIST` returns `unknown command`. |

## Method

- **Dataset:** `yosefw/msmarco-500k-embeddings` (384-dim FLOAT32, COSINE). Rows 0-499,999 are the corpus and rows 500,000-500,499 are the 500 held-out queries.
- **Metadata:** MS MARCO has no tenants, so the harness assigns them. `tenant_id` is uniform over 50 tenants, so one tenant owns about 10,000 documents, or 2% of the corpus. We chose 50 tenants to model a multi-tenant app in which each query searches one customer's documents, and kept the number from the original version of this benchmark. LlamaIndex sets no tenant size, so the share a filter selects depends on your data. The other fields: `space` is split 50% engineering, 25% product, 15% sales, 7% support, and 3% hr, and `score` is a uniform integer from 0 to 100. The draws come from numpy `default_rng(42)`. The `text` field holds the full passage.
- **Index:** FLAT, or HNSW with `M 16 EF_CONSTRUCTION 200 EF_RUNTIME 10`, both COSINE, `ON HASH PREFIX 1 li:`.
- **Ingest:** eight client processes each pipeline batches of 200 `HSET`s into a fresh container. Commands are encoded before the clock starts. The index is ready when `FT.INFO` reports `num_docs` equal to N, `indexing` 0, and `percent_indexed` 1, polled every 10 ms. Memory (`used_memory`, `used_memory_rss`) is read right after each build.
- **Search:** plain KNN (`*=>[KNN 10 @vector $vec AS d]`) and a narrow filter on one tenant, about 2% of the corpus (`(@tenant_id:{<id>})=>[KNN 10 @vector $vec AS d]`), each with `RETURN 2 doc_id d SORTBY d DIALECT 2 LIMIT 0 10`. Query *i* filters on tenant `i mod 50`. Each client is a separate OS process with one connection, starting at a different offset in the 500 queries, with one warm-up query before the clock starts. The sweep uses 1, 32, and 256 clients for 10 s each. Clients are concurrent connections and are separate from the engine's cores: the engine keeps its 24 cores for every client count. The blog post reports 1 and 32 clients, and the 256-client results are in `published/`. ops/s is completed queries divided by elapsed time.
- **What the harness returns versus LlamaIndex:** the filter and KNN clause match what LlamaIndex sends. LlamaIndex's `RedisVectorStore.query()` with `similarity_top_k=10` and a `tenant_id` filter sends `FT.SEARCH llama_index "@tenant_id:{7}=>[KNN 10 @vector $vector AS vector_distance]" RETURN 5 id doc_id text _node_content vector_distance SORTBY vector_distance ASC DIALECT 2 LIMIT 0 10` (captured with `MONITOR` in a separate step; `MONITOR` was off during every timed run). The harness returns only `doc_id` and the distance. Returning the extra fields adds work on both engines, and we did not measure how much it changes the ratios.
- **Recall:** recall@10 against the first Redis FLAT build, which is exact KNN, scored on every build. As a check on that ground truth, `summarize.py` also scores Redis FLAT against an exact numpy top-10 when the corpus is in `data/`.
- **Replication:** a fresh replica with the primary's image and flags runs `REPLICAOF`. `T_data_sync` ends when `master_link_status` is `up`, `master_sync_in_progress` is 0, and `DBSIZE` matches the primary. `T_index_ready` ends when the replica's index reports ready. Redis's default 5 s `repl-diskless-sync-delay` is included.
- **Engines:** Redis runs as `redis-server --io-threads 24 --search-workers 16 --search-min-operation-workers 16 --save "" --appendonly no`. Dragonfly runs as `dragonfly --proactor_threads=24 --serialize_hnsw_index --deserialize_hnsw_index --dbfilename=`. Both get `--ulimit memlock=-1` and host networking, and persistence is off on both.
- **Reporting:** every cell is the best of 10 runs: the minimum for wall-clock, memory, and replication, and the maximum for ops/s and recall.

### Things that can move a number

- **Redis caps its search-worker pool at 16.** Redis 8.8 sizes the pool to the smaller of 16 and the core count by default. You set it with `--search-workers N` at startup, `search-workers N` in `redis.conf`, or `CONFIG SET search-workers N` at runtime. Values above 16 fail: `CONFIG SET` returns `argument must be between 0 and 16 inclusive`, and `redis-server` aborts at startup. So on 24 cores, Redis searches with 16 workers while Dragonfly uses 24 threads. Each Redis query runs on one search worker, and each Dragonfly query is split across all of its threads.
- **Ingest concurrency matters most for ingest time.** The eight-process, 200-command pipeline is a choice. Change `--loaders` and `--batch` to match your client.
- **Dragonfly's filtered-KNN switch.** `--subset_knn_search_threshold` defaults to 8,192. When a filter matches fewer documents than that, Dragonfly searches the subset exactly instead of walking the HNSW graph. One tenant matches about 10,000 documents here, so the narrow HNSW cells still use the graph.
- **The replica shares cores with the client.** The replica runs on cores 24-31, which the client only polls during that phase.

## Files

| File | What it does |
|---|---|
| `resp.py` | A minimal RESP2 client over a raw socket, so no client library sits between the harness and the engine. |
| `prepare_data.py` | Downloads the dataset and writes the corpus, queries, and metadata to `data/<N>/`. |
| `bench.py` | Runs one engine and one index type through ingest, memory, recall, search, and replication, and appends every measurement to `raw.csv`. |
| `summarize.py` | Reduces `raw.csv` to best-of-N cells, scores recall, and writes `summary.csv` and `tables.md`. |
| `run_all.sh` | Runs the full matrix on a 32-vCPU Linux host. |
| `run_local.sh` | Runs the full 500K matrix on a Mac, scaled to six engine threads. |
| `ec2.sh` | Launches, runs, fetches, and terminates an AWS instance from your laptop. |
| `compat/llamaindex_e2e.py` | Runs the five LlamaIndex Redis packages end to end against one engine. |

`raw.csv` has one row per measurement, with columns `label, engine, version, image, algo, n, metric, filter, clients, run, value`. The metrics are `ingest_wall_s`, `ingest_hset_s`, `used_memory_bytes`, `used_memory_rss_bytes`, `search_ops_s`, `repl_data_sync_s`, and `repl_index_ready_s`.

## License

MIT, the same as the rest of this repository. See `LICENSE` at the repository root.
