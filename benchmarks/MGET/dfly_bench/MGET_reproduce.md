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
  --command-template "MGET __key__" --command-name MGET \
  --preload-template "SET __key__ __data__" \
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

**MGET**

| Engine    | Throughput (median) | p50      | p99      | p99.9    | Avg Latency |
| --------- | ------------------- | -------- | -------- | -------- | ----------- |
| dragonfly | 8.09M ops/s         | 0.549 ms | 1.114 ms | 1.432 ms | 0.570 ms    |
| redis     | 1.37M ops/s         | 3.408 ms | 6.658 ms | 7.939 ms | 3.478 ms    |
| valkey    | 1.49M ops/s         | 2.754 ms | 8.701 ms | 9.487 ms | 3.211 ms    |

### Optional improvement:

increasing --dfly-bench-conns from 5 to 7:

increases throughput a little but, but also almost double p99.9 latency

**MGET**

| Engine    | Throughput (median) | p50      | p99      | p99.9    | Avg Latency |
| --------- | ------------------- | -------- | -------- | -------- | ----------- |
| dragonfly | 8.58M ops/s         | 0.715 ms | 1.667 ms | 2.920 ms | 0.756 ms    |
