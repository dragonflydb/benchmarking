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
  --command-template "HGET __key__ field" --command-name HGET \
  --preload-template "HSET __key__ field __data__" \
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

**HGET**

| Engine    | Throughput (median) | p50      | p99      | p99.9     | Avg Latency |
| --------- | ------------------- | -------- | -------- | --------- | ----------- |
| dragonfly | 9.31M ops/s         | 0.468 ms | 0.875 ms | 1.163 ms  | 0.489 ms    |
| redis     | 744.4K ops/s        | 6.522 ms | 9.979 ms | 13.329 ms | 6.429 ms    |
| valkey    | 791.8K ops/s        | 6.483 ms | 6.990 ms | 6.999 ms  | 6.044 ms    |
  
### With improvements:

--dfly-bench-conns 7

--redis_io_threads 8 --valkey_io_threads 8

```
dfbench run-commands-dfly \
  --id maxqps2 --engines dragonfly,redis,valkey \
  \
  --command-template "HGET __key__ field" --command-name HGET \
  --preload-template "HSET __key__ field __data__" \
  --key-maximum 100000000 \
  --test-time 60 --warmup-time 10 --trials 1 \
  \
  --dfly-bench-threads 32 --dfly-bench-conns 7 --dfly-bench-pipeline 30 \
  --dfly-bench-data-size 128 --dfly-bench-key-dist U --dfly-bench-qps 0 \
  \
  --dragonfly_version s3://df-use1-pub/v2/dragonfly-aarch64.tar.gz \
  --dragonfly_num_shards 16 \
  \
  --redis_io_threads 8 --valkey_io_threads 8
```

### Expected results after improvements:


**HGET**

| Engine    | Throughput (median) | p50      | p99       | p99.9     | Avg Latency |
| --------- | ------------------- | -------- | --------- | --------- | ----------- |
| dragonfly | 9.62M ops/s         | 0.636 ms | 1.380 ms  | 2.460 ms  | 0.671 ms    |
| redis     | 733.7K ops/s        | 8.567 ms | 13.988 ms | 17.445 ms | 9.138 ms    |
| valkey    | 804.0K ops/s        | 8.504 ms | 8.998 ms  | 9.884 ms  | 8.339 ms    |