### Stateful setup:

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

### Test run:

```
dfbench run-commands-dfly --id maxqps2 --engines dragonfly,redis,valkey --command GET \
  --dragonfly_version s3://df-use1-pub/v2/dragonfly-aarch64.tar.gz \
  --dragonfly_num_shards 16 \
  --key-maximum 100000000 --test-time 60 --warmup-time 10 --trials 1 \
  --dfly-bench-threads 32 --dfly-bench-conns 5 --dfly-bench-pipeline 30 --dfly-bench-data-size 128 \
  --dfly-bench-key-dist U --dfly-bench-qps 0
```


### Expected results:

| Engine | Throughput (median) | p50 | p99 | p99.9 | Avg latency |
| ------ | ------------------- | --- | --- | ----- | ----------- |
| **dragonfly** | **9.88M ops/s** | 0.457 ms | 0.785 ms | 1.123 ms | 0.463 ms |
| valkey | 1.61M ops/s | 2.544 ms | 7.885 ms | 8.791 ms | 2.959 ms |
| redis  | 1.48M ops/s | 3.250 ms | 6.076 ms | 6.956 ms | 3.218 ms |



### Results (Dragonfly, pipeline sweep)

Server: m7g.8xlarge (arm64) | Client: c6gn.8xlarge (arm64) | value size 128B, 160 connections, 60s trial

| Pipeline | Rate       | Throughput | p50      | p99      | p99.9      | Avg latency |
| -------- | ---------- | ---------- | -------- | -------- | ---------- | ----------- |
| 120      | `--dfly-bench-qps 0`  | 13.47M ops/s | 1.064 ms | 7.435 ms | 33.307 ms | 1.344 ms |
| 80       | `--dfly-bench-qps 0`  | 12.98M ops/s | 0.780 ms | 3.971 ms | 15.049 ms | 0.928 ms |
| 30       | `--dfly-bench-qps 68750` (~11M) | 11.82M ops/s | 1.064 ms | 3.669 ms | 7.666 ms | 1.173 ms |
| **30**   | **`--dfly-bench-qps 0`** | **10.31M ops/s** | **0.431 ms** | **0.765 ms** | **0.996 ms** | **0.442 ms** |


