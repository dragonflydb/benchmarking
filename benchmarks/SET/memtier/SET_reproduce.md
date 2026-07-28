### Stateful setup:

dfbench setup --id test --tune-network --ubuntu-version 24.04 \                
  --server-instance m7g.8xlarge  --server-arch arm64 \         
  --client-instance c6gn.8xlarge --client-arch arm64 \
  --engines dragonfly,redis,valkey --availability-zone us-east-1c 

### Test run:

dfbench run-commands --id test --engines dragonfly,redis,valkey --command SET \
  --dragonfly_version s3://df-use1-pub/v2/dragonfly-aarch64.tar.gz \
  --dragonfly_num_shards 16 \
  --memtier-threads 32 --memtier-clients 5 --memtier-pipeline 30 \
  --memtier-data-size 128 --key-maximum 100000000 \
  --test-time 300 --trials 1 --distinct-client-seed \
  --redis_io_threads 8 --valkey_io_threads 8 \
  --dragonfly_conn_use_incoming_cpu=true

### Expected results:

Server: m7g.8xlarge (arm64) | Client: c6gn.8xlarge (arm64)

| Engine    | Throughput (median) | p50      | p99       | p99.9     | Avg Latency |
| --------- | ------------------- | -------- | --------- | --------- | ----------- |
| dragonfly | 7.94M ops/s         | 0.503 ms | 2.127 ms  | 10.495 ms | 0.592 ms    |
| redis     | 1.06M ops/s         | 3.935 ms | 7.583 ms  | 12.735 ms | 4.511 ms    |
| valkey    | 1.07M ops/s         | 4.479 ms | 10.815 ms | 15.039 ms | 4.493 ms    |

### Same run with dfly_bench

`dfbench run-commands-dfly` reproduces the same workload with Dragonfly's own
load generator instead of memtier. dfly_bench is installed on the client at
`dfbench setup` time (alongside memtier); override the build with
`--dfly-bench-ref`.

```
dfbench run-commands-dfly --id test --engines dragonfly --command SET \
  --dragonfly_version s3://df-use1-pub/v2/dragonfly-aarch64.tar.gz \
  --dragonfly_num_shards 16 \
  --key-maximum 100000000 --test-time 300 --trials 1 \
  --dfly-bench-threads 32 --dfly-bench-conns 5 --dfly-bench-pipeline 30 --dfly-bench-data-size 128 \
  --dfly-bench-qps 0
```

Flag mapping vs memtier: `--dfly-bench-threads` -> `--proactor_threads`, `--dfly-bench-conns`
-> `-c` (so 32x5 = 160 connections, same as memtier threadsxclients), `--dfly-bench-qps 0`
= closed-loop max load. Results use the same schema (tagged `tool="dfly_bench"`),
so `dfbench compare <memtier-set.json> <dflybench-set.json>` diffs the two tools.
