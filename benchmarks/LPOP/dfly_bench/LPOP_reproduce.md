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
  --command-template "LPOP __key__" --command-name LPOP --command-drains \
  --preload-template "LPUSH __key__ __data__" --preload-items 100 \
  --command-key-maximum 1000000 \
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

**LPOP**

| Engine    | Throughput (median) | p50      | p99       | p99.9     | Avg Latency |
| --------- | ------------------- | -------- | --------- | --------- | ----------- |
| dragonfly | 10.25M ops/s        | 0.432 ms | 0.871 ms  | 3.507 ms  | 0.456 ms    |
| redis     | 1.33M ops/s         | 1.562 ms | 11.894 ms | 13.783 ms | 3.588 ms    |
| valkey    | 1.69M ops/s         | 1.535 ms | 10.042 ms | 11.804 ms | 2.822 ms    |