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
  --command-template "HSET __key__ field __data__" --command-name HSET --command-mutates \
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

**HSET**

| Engine    | Throughput (median) | p50      | p99       | p99.9     | Avg Latency |
| --------- | ------------------- | -------- | --------- | --------- | ----------- |
| dragonfly | 7.99M ops/s         | 0.507 ms | 1.985 ms  | 7.332 ms  | 0.583 ms    |
| redis     | 638.5K ops/s        | 6.839 ms | 11.613 ms | 18.655 ms | 7.503 ms    |
| valkey    | 704.0K ops/s        | 6.573 ms | 13.470 ms | 17.760 ms | 6.804 ms    |


