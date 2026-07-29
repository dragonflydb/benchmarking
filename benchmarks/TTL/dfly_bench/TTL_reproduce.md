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
  --command-template "TTL __key__" --command-name TTL \
  --preload-template "SET __key__ __data__" \
  --key-maximum 100000000 \
  --test-time 60 --warmup-time 10 --trials 1 \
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

**TTL**

| Engine    | Throughput (median) | p50      | p99      | p99.9    | Avg Latency |
| --------- | ------------------- | -------- | -------- | -------- | ----------- |
| dragonfly | 10.63M ops/s        | 0.411 ms | 0.851 ms | 1.076 ms | 0.439 ms    |
| redis     | 1.94M ops/s         | 2.325 ms | 2.980 ms | 3.000 ms | 2.462 ms    |
| valkey    | 2.33M ops/s         | 2.225 ms | 2.495 ms | 2.499 ms | 2.049 ms    |