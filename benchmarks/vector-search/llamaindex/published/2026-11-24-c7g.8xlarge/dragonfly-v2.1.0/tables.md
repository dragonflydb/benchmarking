## Redis 8.8.4 vs. Dragonfly df-v2.1

Redis from `redis:8.8`, Dragonfly from `docker.dragonflydb.io/dragonflydb/dragonfly:v2.1.0`. Each cell is the best of the runs in `raw.csv`; `summary.csv` has the min, median, and max for every cell. The margin column says which engine won and by how much.

### Ingest (wall-clock, lower is better)

| Algo | Redis | Dragonfly | Margin |
|---|---|---|---|
| FLAT | 28.20 s | 1.41 s | Dragonfly 20.0x |
| HNSW | 47.88 s | 36.65 s | Dragonfly +31% |

### Memory after load (GiB, lower is better)

| Configuration | Redis | Dragonfly | Margin |
|---|---|---|---|
| FLAT used_memory | 2.55 | 2.85 | Redis +11% |
| FLAT used_memory_rss | 2.51 | 2.72 | Redis +8% |
| HNSW used_memory | 2.73 | 1.84 | Dragonfly +48% |
| HNSW used_memory_rss | 3.05 | 2.10 | Dragonfly +45% |

### FLAT search (ops/s, higher is better)

| Filter | Clients | Redis | Dragonfly | Margin |
|---|---|---|---|---|
| none (plain KNN) | 1 | 32.1 | 255.3 | Dragonfly 7.9x |
| none (plain KNN) | 32 | 375.9 | 287.6 | Redis +31% |
| none (plain KNN) | 256 | 395.9 | 286.7 | Redis +38% |
| narrow (~2%, 1 tenant) | 1 | 172.3 | 2,275.3 | Dragonfly 13.2x |
| narrow (~2%, 1 tenant) | 32 | 2,802.7 | 5,367.1 | Dragonfly 1.9x |
| narrow (~2%, 1 tenant) | 256 | 2,730.7 | 5,451.1 | Dragonfly 2.0x |

### HNSW search (ops/s, higher is better)

| Filter | Clients | Redis | Dragonfly | Margin |
|---|---|---|---|---|
| none (plain KNN) | 1 | 2,770.3 | 2,609.3 | tie (6% apart) |
| none (plain KNN) | 32 | 8,506.3 | 29,930.2 | Dragonfly 3.5x |
| none (plain KNN) | 256 | 8,278.2 | 37,001.7 | Dragonfly 4.5x |
| narrow (~2%, 1 tenant) | 1 | 155.0 | 286.7 | Dragonfly 1.8x |
| narrow (~2%, 1 tenant) | 32 | 2,562.7 | 1,823.8 | Redis +41% |
| narrow (~2%, 1 tenant) | 256 | 2,519.7 | 2,128.0 | Redis +18% |

### Recall@10 vs. Redis FLAT (best of the builds)

| Engine | Best build | Worst build |
|---|---|---|
| Redis HNSW | 71.6% | 69.4% |
| Dragonfly HNSW | 73.1% | 70.9% |
| Dragonfly FLAT (sanity check) | 100.0% | 100.0% |

Harness check: Redis FLAT matches an exact numpy cosine top-10 on 99.98% of results.


### Replication (seconds, lower is better)

| Algo | Metric | Redis | Dragonfly | Margin |
|---|---|---|---|---|
| FLAT | T_data_sync | 49.75 | 5.48 | Dragonfly 9.1x |
| FLAT | T_index_ready | 49.75 | 5.48 | Dragonfly 9.1x |
| HNSW | T_data_sync | 102.99 | 14.02 | Dragonfly 7.3x |
| HNSW | T_index_ready | 102.99 | 14.02 | Dragonfly 7.3x |
