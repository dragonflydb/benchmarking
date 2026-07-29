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
  --command-template "RPOP __key__" --command-name RPOP --command-mutates \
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

**RPOP**

| Engine    | Throughput (median) | p50      | p99       | p99.9     | Avg Latency |
| --------- | ------------------- | -------- | --------- | --------- | ----------- |
| dragonfly | 10.67M ops/s        | 0.416 ms | 0.792 ms  | 3.282 ms  | 0.437 ms    |
| redis     | 1.49M ops/s         | 1.550 ms | 11.361 ms | 11.985 ms | 3.217 ms    |
| valkey    | 1.81M ops/s         | 1.532 ms | 9.645 ms  | 11.570 ms | 2.639 ms    |