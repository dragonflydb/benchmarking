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
dfbench run-commands-dfly \
  --id maxqps2 --engines dragonfly,redis,valkey \
  \
  --command-template "INCR __key__" --command-name INCR --command-mutates \
  --key-maximum 100000000 \
  --test-time 300 --warmup-time 10 --trials 1 \
  \
  --dfly-bench-threads 32 --dfly-bench-conns 5 --dfly-bench-pipeline 30 \
  --dfly-bench-data-size 128 --dfly-bench-key-dist U --dfly-bench-qps 0 \
  \
  --dragonfly_version s3://df-use1-pub/v2/dragonfly-aarch64.tar.gz \
  --dragonfly_num_shards 16 --dragonfly_conn_use_incoming_cpu=true \
  \
  --redis_io_threads 8 --valkey_io_threads 8
```

### Expected results:

**INCR**

| Engine    | Throughput (median) | p50      | p99      | p99.9     | Avg Latency |
| --------- | ------------------- | -------- | -------- | --------- | ----------- |
| dragonfly | 10.78M ops/s        | 0.413 ms | 0.831 ms | 1.188 ms  | 0.433 ms    |
| redis     | 1.56M ops/s         | 2.803 ms | 5.972 ms | 9.891 ms  | 3.074 ms    |
| valkey    | 1.92M ops/s         | 2.317 ms | 7.349 ms | 10.855 ms | 2.495 ms    |