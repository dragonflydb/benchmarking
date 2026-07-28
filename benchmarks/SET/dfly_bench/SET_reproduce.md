# SET benchmark (Dragonfly vs Redis vs Valkey) with dfly_bench — reproduce & results

Reproduction of the 128-byte SET workload on `m7g.8xlarge` (Graviton3, 32 vCPU)
using Dragonfly's own load generator, `dfly_bench`, instead of memtier, across all
three engines at 160 connections / pipeline 30 / max load:

- **dragonfly 7.78M ops/s** (p99.9 11.5 ms) — ~7.4x Redis and ~7.4x Valkey.
- **redis 1.06M ops/s** (p99.9 13.4 ms), **valkey 1.05M ops/s** (p99.9 15.8 ms).
- **Near-perfect memtier parity:** dfly_bench SET matches the memtier SET numbers
  within ~2% (Dragonfly 7.78M vs 7.94M), because SET is ingress-bandwidth-bound at
  ~15 Gbps, so both load generators hit the same network ceiling regardless of the
  client-side driver.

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
`us-east-1b/c/d/f`). Server and client share a cluster placement group, so both
instance types must have capacity in the chosen AZ.

| Component | Value |
| --------- | ----- |
| Server | m7g.8xlarge (arm64), Ubuntu 24.04, `--tune-network` |
| Client | c6gn.8xlarge (arm64) |
| Dragonfly build | `s3://df-use1-pub/v2/dragonfly-aarch64.tar.gz` (`i1.39.4-32-gcc0f424a`) |
| Dragonfly flags | `--num_shards 16`, `--conn_use_incoming_cpu` |
| Redis / Valkey | Redis 8.8.0 / Valkey 9.1.0, `io_threads=8` |
| Load generator | `dfly_bench` (ref `main`) |
| Value size | 128 B |
| Keyspace | 100,000,000 keys (`--key_maximum`) |
| Connections | 160 (`--dfly-bench-threads 32` x `--dfly-bench-conns 5`) |
| Key distribution | `U` (uniform, ≈ memtier random pattern `R`) |

## Test command

```
dfbench run-commands-dfly --id maxqps2 --engines dragonfly,redis,valkey --command SET \
  --dragonfly_version s3://df-use1-pub/v2/dragonfly-aarch64.tar.gz \
  --dragonfly_num_shards 16 --dragonfly_conn_use_incoming_cpu=true \
  --key-maximum 100000000 --dfly-bench-key-dist U \
  --dfly-bench-threads 32 --dfly-bench-conns 5 --dfly-bench-pipeline 30 --dfly-bench-data-size 128 \
  --dfly-bench-qps 0 --test-time 300 --warmup-time 10 --trials 1 \
  --redis_io_threads 8 --valkey_io_threads 8
```

## Results

Latest 3-engine run (benchmark `20260721-115805`, pipeline 30, `--dfly-bench-qps 0`, 160
connections, 1 x 300s trial, value size 128B).

| Engine | Throughput (median) | p50 | p99 | p99.9 | Avg latency |
| ------ | ------------------- | --- | --- | ----- | ----------- |
| **dragonfly** | **7.78M ops/s** | 0.483 ms | 3.271 ms | 11.505 ms | 0.600 ms |
| redis  | 1.06M ops/s | 3.896 ms | 7.571 ms | 13.354 ms | 4.534 ms |
| valkey | 1.05M ops/s | 4.461 ms | 11.501 ms | 15.771 ms | 4.541 ms |

**Takeaway:** Dragonfly delivers ~7.4x the write throughput of Redis/Valkey. Redis
and Valkey are effectively single-threaded on the command path, so more `io_threads`
does not lift SET much; Dragonfly spreads writes across its 16 shards. All three
engines' RPS is capped by the server's ~15 Gbps ingress budget at this value size
(the throttling shows up as periodic dips in the redis/valkey RPS trace).

## Comparison with memtier

memtier SET reproduction (see [../memtier/SET_reproduce.md](../memtier/SET_reproduce.md)):

| Engine | memtier throughput | dfly_bench throughput | Δ |
| ------ | ------------------ | --------------------- | - |
| dragonfly | 7.94M ops/s | 7.78M ops/s | -2.0% |
| redis     | 1.06M ops/s | 1.06M ops/s | ~0% |
| valkey    | 1.07M ops/s | 1.05M ops/s | -1.9% |

Unlike GET (where dfly_bench's closed-loop driver pushes noticeably harder than
memtier), **SET reproduces almost exactly** across the two tools. SET is
bandwidth-bound rather than CPU/queue-bound, so both drivers converge on the same
ceiling and the tail latencies line up too (Dragonfly p99.9 11.5 ms vs memtier
10.5 ms).

Both tools' results share the same schema (this run is tagged `tool="dfly_bench"`),
so `dfbench compare <memtier-set.json> <dflybench-set.json>` diffs them directly.
