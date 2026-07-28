### Stateful setup:

```
dfbench setup --id maxqps2 --tune-network --ubuntu-version 24.04 \
  --server-instance m7g.8xlarge  --server-arch arm64 \
  --client-instance c6gn.8xlarge --client-arch arm64 \
  --engines dragonfly,redis,valkey --availability-zone us-east-1c
```

### Test run:

```
dfbench run-commands-dfly \
  --id maxqps2 --engines dragonfly,redis,valkey \
  \
  --command-template "ZSCORE __key__ __data__" --command-name ZSCORE \
  --preload-template "ZADD __key__ 1 __data__" --preload-items 10 \
  --command-key-maximum 1000000 \
  --key-maximum 100000000 \
  --test-time 60 --warmup-time 10 --trials 1 \
  \
  --dfly-bench-threads 32 --dfly-bench-conns 5 --dfly-bench-pipeline 30 \
  --dfly-bench-data-size 128 --dfly-bench-key-dist U --dfly-bench-qps 0 \
  \
  --dragonfly_version s3://df-use1-pub/v2/dragonfly-aarch64.tar.gz \
  --dragonfly_num_shards 16
```

### Expected results:

**ZSCORE**

| Engine    | Throughput (median) | p50      | p99      | p99.9     | Avg Latency |
| --------- | ------------------- | -------- | -------- | --------- | ----------- |
| dragonfly | 9.10M ops/s         | 0.483 ms | 0.996 ms | 2.325 ms  | 0.509 ms    |
| redis     | 692.7K ops/s        | 6.796 ms | 7.992 ms | 13.916 ms | 6.916 ms    |
| valkey    | 910.4K ops/s        | 5.434 ms | 6.000 ms | 6.902 ms  | 5.259 ms    |