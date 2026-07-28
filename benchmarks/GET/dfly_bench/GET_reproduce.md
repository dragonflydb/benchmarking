# GET benchmark (Dragonfly) with dfly_bench — reproduce & analysis

Reproduction of the 128-byte GET workload on `m7g.8xlarge` (Graviton3, 32 vCPU)
using Dragonfly's own load generator, `dfly_bench`, instead of memtier. At the
same 160 connections, GET throughput and tail latency trade off directly against
the pipeline depth:

- **Unthrottled, deep pipeline (120):** ~13.5M ops/s but p99.9 blows up to ~33 ms.
- **Recommended (pipeline 30, unthrottled):** **10.31M ops/s at p99.9 = 0.996 ms** —
  best tail, still above 10M ops/s.
- **Pipeline 30 throttled to ~11M:** 11.82M ops/s at p99.9 = 7.67 ms.
- **Engine comparison (pipeline 30, unthrottled):** Dragonfly **9.88M ops/s** vs
  valkey **1.61M** and redis **1.48M** — Dragonfly is ~6.1–6.7x the throughput at a
  fraction of the latency (p99.9 1.12 ms vs 8.79 ms / 6.96 ms).

All configs are CPU-bound on the server (Dragonfly saturates its shards); the tail
is governed by how many requests are kept in flight (`conns x pipeline`).

## Setup

Provisioned with `dfbench setup` (installs both memtier and dfly_bench on the
client; `dfly_bench` is built from `dragonflydb/dragonfly` at `--dfly-bench-ref`,
default `main`):

```
dfbench setup --id maxqps2 --tune-network --ubuntu-version 24.04 \
  --server-instance m7g.8xlarge  --server-arch arm64 \
  --client-instance c6gn.8xlarge --client-arch arm64 \
  --engines dragonfly,redis,valkey --availability-zone us-east-1c
```

Note: pick an availability zone that has `c6gn.8xlarge` capacity (AWS suggested
`us-east-1b/c/d/f`; `us-east-1a`/`1e` were unavailable at run time). Server and
client share a cluster placement group, so both instance types must have capacity
in the chosen AZ.

| Component | Value |
| --------- | ----- |
| Server | m7g.8xlarge (arm64), Ubuntu 24.04, `--tune-network` |
| Client | c6gn.8xlarge (arm64) |
| Dragonfly build | `s3://df-use1-pub/v2/dragonfly-aarch64.tar.gz` (`i1.39.4-32-gcc0f424a`) |
| Dragonfly flags | `--num_shards 16`, `--conn_use_incoming_cpu` |
| Load generator | `dfly_bench` (ref `main`) |
| Value size | 128 B |
| Keyspace | 100,000,000 keys (`--key_maximum`) |
| Connections | 160 (`--dfly-bench-threads 32` x `--dfly-bench-conns 5`) |
| Key distribution | `U` (uniform, ≈ memtier random pattern `R`) |

## Test command (recommended config: pipeline 30, unthrottled)

```
dfbench run-commands-dfly --id maxqps2 --engines dragonfly,redis,valkey --command GET \
  --dragonfly_version s3://df-use1-pub/v2/dragonfly-aarch64.tar.gz \
  --dragonfly_num_shards 16 \
  --key-maximum 100000000 --test-time 60 --warmup-time 10 --trials 1 \
  --dfly-bench-threads 32 --dfly-bench-conns 5 --dfly-bench-pipeline 30 --dfly-bench-data-size 128 \
  --dfly-bench-key-dist U --dfly-bench-qps 0
```

`--dfly-bench-qps 0` is closed-loop max load (coordinated omission). To pin throughput near a
target rate instead, set `--dfly-bench-qps` per connection = target_total / 160 (e.g.
`--dfly-bench-qps 68750` ≈ 11M ops/s total). Redis/Valkey are the preinstalled builds started
with `io_threads=32` (auto); only Dragonfly is reinstalled from `--dragonfly_version`.

## Engine comparison (dragonfly vs redis vs valkey)

Latest 3-engine run (benchmark `20260721-114528`, pipeline 30, `--qps 0`, 160
connections, 60s trial, value size 128B). Redis 8.8.0 and Valkey 9.1.0 with
`io_threads=32`; each engine is preloaded to 100M keys by dfly_bench, then measured
back-to-back with a 30s cooldown between engines.

| Engine | Throughput (median) | p50 | p99 | p99.9 | Avg latency |
| ------ | ------------------- | --- | --- | ----- | ----------- |
| **dragonfly** | **9.88M ops/s** | 0.457 ms | 0.785 ms | 1.123 ms | 0.463 ms |
| valkey | 1.61M ops/s | 2.544 ms | 7.885 ms | 8.791 ms | 2.959 ms |
| redis  | 1.48M ops/s | 3.250 ms | 6.076 ms | 6.956 ms | 3.218 ms |

**Takeaway:** at the same client config Dragonfly delivers ~6.1x Valkey and ~6.7x
Redis throughput while keeping p99.9 near 1 ms (vs ~7–9 ms). Redis/Valkey are
single-shard event loops that cannot spread a uniform GET load across all 32 cores
the way Dragonfly's 16 shards do, so they saturate a small number of threads well
below the box's capacity. (Dragonfly here reads 9.88M ops/s vs the 10.31M in the
pipeline sweep below — the two runs are on different EC2 instances from separate
`dfbench setup`s, so expect ~5% run-to-run variance.)

## Results (Dragonfly, pipeline sweep)

Server: m7g.8xlarge (arm64) | Client: c6gn.8xlarge (arm64) | value size 128B, 160 connections, 60s trial

| Pipeline | Rate       | Throughput | p50      | p99      | p99.9      | Avg latency |
| -------- | ---------- | ---------- | -------- | -------- | ---------- | ----------- |
| 120      | `--dfly-bench-qps 0`  | 13.47M ops/s | 1.064 ms | 7.435 ms | 33.307 ms | 1.344 ms |
| 80       | `--dfly-bench-qps 0`  | 12.98M ops/s | 0.780 ms | 3.971 ms | 15.049 ms | 0.928 ms |
| 30       | `--dfly-bench-qps 68750` (~11M) | 11.82M ops/s | 1.064 ms | 3.669 ms | 7.666 ms | 1.173 ms |
| **30**   | **`--dfly-bench-qps 0`** | **10.31M ops/s** | **0.431 ms** | **0.765 ms** | **0.996 ms** | **0.442 ms** |

**Reading the sweep:** with 160 connections at max load, tail latency scales with
in-flight depth (`conns x pipeline`). Dropping the pipeline from 120 to 30 cuts
p99.9 by ~33x (33.3 ms -> 1.0 ms) while only trimming throughput ~24% (13.5M ->
10.3M), because Dragonfly is CPU-bound and 160x30 still keeps every shard busy.
Throttling pipeline-30 up toward 11M (`--dfly-bench-qps 68750`) recovers throughput but
re-inflates the tail to ~7.7 ms — still under 10 ms, if you want the extra ops/s.

## Comparison with memtier

The memtier reproduction (see [../memtier/GET_reproduce.md](../memtier/GET_reproduce.md))
measured Dragonfly at **11.63M ops/s, p99.9 = 7.97 ms** with pipeline 120. dfly_bench
at pipeline 120 pushes harder (13.5M ops/s) but with a much longer tail, so the two
tools are not directly comparable at identical pipeline settings — dfly_bench's
closed-loop driver keeps deeper queues. For a memtier-like tail, use a lower
pipeline (30) or throttle with `--dfly-bench-qps`.

Both tools' results share the same schema (this run is tagged `tool="dfly_bench"`),
so a memtier GET file and a dfly_bench GET file diff with `dfbench compare`.

