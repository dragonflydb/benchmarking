# GET benchmark (Dragonfly) — reproduce & analysis

## TL;DR
On `m7g.8xlarge` (Graviton3, 32 vCPU, 8 ENA queues), 128-byte **GET peaks at ~11.4–11.5M ops/s and is CPU-bound, not network-bound.** All 32 cores sit at ~0% idle while the ENA network-allowance counters never trip. This is the opposite of SET on the same box, which is ingress-bandwidth-bound at ~15 Gbps.

## Stateful setup

```
dfbench setup --id maxqps2 --tune-network --ubuntu-version 24.04 \
  --server-instance m7g.8xlarge  --server-arch arm64 \
  --client-instance c6gn.8xlarge --client-arch arm64 \
  --engines dragonfly,redis,valkey --availability-zone us-east-1
```

## Test run (best config: clients=5)

```
dfbench run-commands --id maxqps2 --engines dragonfly,redis,valkey --command GET \
  --dragonfly_version s3://df-use1-pub/v2/dragonfly-aarch64.tar.gz \
  --dragonfly_num_shards 16 \
  --redis_io_threads 8 --valkey_io_threads 8 \
  --key-maximum 100000000 \
  --memtier-threads 32 --memtier-clients 5 --memtier-pipeline 120 \
  --memtier-data-size 128 \
  --test-time 60 --warmup-time 10 --trials 1 --distinct-client-seed
```

## Results

Server: m7g.8xlarge (arm64) | Client: c6gn.8xlarge (arm64) | value size 128B, pipeline 120, clients=5 (160 connections)

Engine comparison (Dragonfly build `s3://df-use1-pub/v2/dragonfly-aarch64.tar.gz`, Redis/Valkey with `--io_threads 8`):

| Engine | Throughput (median) | p50 | p99 | p99.9 | Avg latency |
| ------ | ------------------- | --- | --- | ----- | ----------- |
| **dragonfly** | **11.63M ops/s** | 1.471 ms | 4.575 ms | 7.967 ms | 1.634 ms |
| valkey | 1.98M ops/s | 9.727 ms | 9.983 ms | 10.111 ms | 9.677 ms |
| redis | 1.52M ops/s | 10.431 ms | 21.119 ms | 38.143 ms | 12.653 ms |

Dragonfly is **~5.9× Valkey and ~7.7× Redis** on 128B GET. Redis/Valkey are single-threaded for
command execution, so they cannot use the 32 cores the way Dragonfly's shards do.

### Dragonfly connection sweep (why clients=5)

| Connections | Throughput | p50 | p99 | p99.9 | Avg latency |
| ----------- | ---------- | --- | --- | ----- | ----------- |
| 160 (clients=5)  | **11.44–11.63M ops/s** | 1.46 ms | 4.58–5.44 ms | 7.6–10.0 ms | 1.63 ms |
| 320 (clients=10) | 9.35M ops/s | 3.74 ms | 9.66 ms | 13.05 ms | 4.09 ms |

**clients=5 is the sweet spot.** Doubling connections to clients=10 is a regression (congestion
collapse): throughput drops ~18% and latency ~2.5×, while server CPU utilization also drops — a
sign of too much in-flight work, not a capacity gain. Use `--memtier-clients 5`.

### Same run with dfly_bench

`dfbench run-commands-dfly` reproduces this GET workload with Dragonfly's own
load generator instead of memtier. dfly_bench is installed on the client at
`dfbench setup` time (alongside memtier); override the build with
`--dfly-bench-ref`.

```
dfbench run-commands-dfly --id maxqps2 --engines dragonfly --command GET \
  --dragonfly_version s3://df-use1-pub/v2/dragonfly-aarch64.tar.gz \
  --dragonfly_num_shards 16 \
  --dfly-bench-threads 32 --dfly-bench-conns 5 --dfly-bench-pipeline 120 --dfly-bench-data-size 128 \
  --key-maximum 100000000 --dfly-bench-key-dist U --dfly-bench-qps 0 \
  --test-time 60 --warmup-time 10 --trials 1
```

Notes:
- **dfly_bench self-preloads.** dfly_bench uses its own key prefix
  (`--key_prefix`, default `key:`), which differs from memtier's keys, so GET's
  SET preload is run by dfly_bench (sequential distribution, one connection per
  thread covering the whole `--key_maximum` range) rather than reused from a
  memtier preload.
- **Flag mapping:** `--dfly-bench-threads` -> `--proactor_threads`, `--dfly-bench-conns` ->
  `-c` (32x5 = 160 connections), `--dfly-bench-key-dist U` approximates memtier's random
  key pattern `R`, `--dfly-bench-qps 0` = closed-loop max load.
- Results use the same schema (tagged `tool="dfly_bench"`), so
  `dfbench compare <memtier-get.json> <dflybench-get.json>` diffs the two tools.
- dfly_bench's `--json_out_file` writes a memtier-compatible latency report, so
  the same parser produces the throughput / p50 / p99 / p99.9 / avg columns.

## Bottleneck: CPU, not network (verified)

Two independent measurements taken during the same 60s measured trial.

### mpstat (server, aggregate over the trial)

```
usr=75.2  sys=8.9  irq=9.5  soft=6.3  iowait=0.0  idle=0.12   (busy 99.9%)
per-core idle across all 32 CPUs: min=0.00  avg=0.12  max=0.31
```

Every core is saturated. The per-core split also confirms the tuned layout
(`--dragonfly_num_shards 16` + `--dragonfly_conn_use_incoming_cpu` + `--tune-network`):

| Cores | Role | %usr | %soft |
| ----- | ---- | ---- | ----- |
| cpu0–15  | 16 Dragonfly shards | ~90–92% | 0% |
| cpu16–23 | connection I/O | ~57–68% | ~6–7% |
| cpu24–31 | network softirq (8 ENA RX queues) | ~48–57% | ~17–19% |

The low 16 CPUs run shards (pure userspace), the top 8 CPUs absorb the NIC softirq — exactly the
intended shard/network separation — and nothing is left idle.

### ethtool ENA allowance counters

`ethtool -S ens5` before/after plus a 1 Hz time-series, split by phase:

| Phase | egress (tx) | ingress (rx) | `bw_in_exceeded` | `bw_out_exceeded` | `pps_exceeded` |
| ----- | ----------- | ------------ | ---------------- | ----------------- | -------------- |
| Preload (SET 100M) | ~0.5 Gbps | **~15.0 Gbps** | **climbs (throttled)** | 0 | 0 |
| GET trial | ~12.2 Gbps avg (12.9 peak) | ~3.5 Gbps | **0** | **0** | **0** |

Whole-run before→after: `bw_in_allowance_exceeded` Δ ≈ +1.8M (100% during the SET preload),
`bw_out_allowance_exceeded` Δ = 0, `pps_allowance_exceeded` Δ = 0.

**Interpretation:** during GET the server sends ~12.2 Gbps and AWS never throttles it — there is
~2–3 Gbps of headroom versus the ~15 Gbps the NIC demonstrably sustains on ingress during the SET
preload. So GET is limited by Dragonfly CPU (idle ≈ 0), not by the network allowance. SET/writes
are the workload that hits the network wall on this instance.

## Consequences
- **To push GET higher:** more/faster server cores (e.g. `m8g.16xlarge`, Graviton4/64 vCPU). GET
  scales with CPU here, so a network-optimized box is *not* what GET needs.
- **SET/writes** are the ones that want a network-optimized instance (`m8gn.16xlarge`, up to 32 ENA
  queues), since their ingress genuinely saturates the ~15 Gbps allowance.

## Underlying memtier commands
dfbench prints each memtier invocation to stderr. For this run:

```
# preload (populate 100M keys with 128B values)
memtier_benchmark --server=<server-ip> --port=6379 --threads=32 --clients=5 \
  --requests=625000 --command="SET __key__ __data__" --command-key-pattern=P \
  --data-size=128 --pipeline=120 --key-maximum=100000000

# warmup (10s, discarded)
memtier_benchmark --server=<server-ip> --port=6379 --threads=32 --clients=5 \
  --test-time=10 --command="GET __key__" --command-key-pattern=R \
  --data-size=128 --pipeline=120 --key-maximum=100000000 --distinct-client-seed

# measured trial (60s)
memtier_benchmark --server=<server-ip> --port=6379 --threads=32 --clients=5 \
  --test-time=60 --command="GET __key__" --command-key-pattern=R \
  --data-size=128 --pipeline=120 --key-maximum=100000000 --distinct-client-seed
```

## How to re-verify (raw captures kept)
Raw data from the analyzed run lives alongside this doc:
- `benchmarks/GET/ena/before.txt`, `after.txt`, `timeseries.txt` — ENA counters (1 Hz series).
- `benchmarks/GET/mpstat/get-mpstat.log` — per-core mpstat (1s) across the whole run.

To reproduce the capture, in one server session (`dfbench ssh --id maxqps2 --target server`):

```
# ENA allowance counters, 1 Hz
IFACE=$(ip -o -4 route show to default | awk '{print $5}')   # ens5
for i in $(seq 1 150); do echo "=== ts=$(date +%s) ==="; ethtool -S $IFACE; sleep 1; done

# per-core CPU, 1s
mpstat -P ALL 1 150
```

Then launch the `run-commands` GET test above from the client machine and look at the counters
during the final 60s (the measured trial). If `%idle`≈0 and `bw_out/pps_allowance_exceeded` stay
flat, GET is CPU-bound; if `bw_out_allowance_exceeded` climbs, it has become network-bound.
