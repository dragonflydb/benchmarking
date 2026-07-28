### Stateful setup:

```
dfbench setup --id maxqps2 --tune-network --ubuntu-version 24.04 \
  --server-instance m7g.8xlarge  --server-arch arm64 \
  --client-instance c6gn.8xlarge --client-arch arm64 \
  --engines dragonfly,redis,valkey --availability-zone us-east-1
```

### Test run:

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

### Expected results:

Server: m7g.8xlarge (arm64) | Client: c6gn.8xlarge (arm64) | value size 128B, pipeline 120, clients=5 (160 connections)

Engine comparison (Dragonfly build `s3://df-use1-pub/v2/dragonfly-aarch64.tar.gz`, Redis/Valkey with `--io_threads 8`):

| Engine | Throughput (median) | p50 | p99 | p99.9 | Avg latency |
| ------ | ------------------- | --- | --- | ----- | ----------- |
| **dragonfly** | **11.63M ops/s** | 1.471 ms | 4.575 ms | 7.967 ms | 1.634 ms |
| valkey | 1.98M ops/s | 9.727 ms | 9.983 ms | 10.111 ms | 9.677 ms |
| redis | 1.52M ops/s | 10.431 ms | 21.119 ms | 38.143 ms | 12.653 ms |


### Dragonfly connection sweep (why clients=5)

| Connections | Throughput | p50 | p99 | p99.9 | Avg latency |
| ----------- | ---------- | --- | --- | ----- | ----------- |
| 160 (clients=5)  | **11.44–11.63M ops/s** | 1.46 ms | 4.58–5.44 ms | 7.6–10.0 ms | 1.63 ms |
| 320 (clients=10) | 9.35M ops/s | 3.74 ms | 9.66 ms | 13.05 ms | 4.09 ms |

**clients=5 is the sweet spot.** Doubling connections to clients=10 is a regression (congestion
collapse): throughput drops ~18% and latency ~2.5×, while server CPU utilization also drops — a
sign of too much in-flight work, not a capacity gain. Use `--memtier-clients 5`.