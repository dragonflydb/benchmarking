## Redis 8.8.4 vs. Dragonfly df-v2.0.2

Redis from `redis:8.8`, Dragonfly from `docker.dragonflydb.io/dragonflydb/dragonfly:v2.0.2`. Each cell is the best of the runs in `raw.csv`; `summary.csv` has the min, median, and max for every cell. The margin column says which engine won and by how much.

### Ingest (wall-clock, lower is better)

| Algo | Redis | Dragonfly | Margin |
|---|---|---|---|
| FLAT | 28.20 s | 1.56 s | Dragonfly 18.0x |
| HNSW | 47.88 s | 37.35 s | Dragonfly +28% |

### Memory after load (GiB, lower is better)

| Configuration | Redis | Dragonfly | Margin |
|---|---|---|---|
| FLAT used_memory | 2.55 | 2.85 | Redis +11% |
| FLAT used_memory_rss | 2.51 | 2.61 | tie (4% apart) |
| HNSW used_memory | 2.73 | 1.84 | Dragonfly +48% |
| HNSW used_memory_rss | 3.05 | 1.98 | Dragonfly 1.5x |

### FLAT search (ops/s, higher is better)

| Filter | Clients | Redis | Dragonfly | Margin |
|---|---|---|---|---|
| none (plain KNN) | 1 | 32.1 | 259.3 | Dragonfly 8.1x |
| none (plain KNN) | 32 | 375.9 | 290.6 | Redis +29% |
| none (plain KNN) | 256 | 395.9 | 291.9 | Redis +36% |
| narrow (~2%, 1 tenant) | 1 | 172.3 | 2,326.0 | Dragonfly 13.5x |
| narrow (~2%, 1 tenant) | 32 | 2,802.7 | 5,746.6 | Dragonfly 2.1x |
| narrow (~2%, 1 tenant) | 256 | 2,730.7 | 5,894.0 | Dragonfly 2.2x |

### HNSW search (ops/s, higher is better)

| Filter | Clients | Redis | Dragonfly | Margin |
|---|---|---|---|---|
| none (plain KNN) | 1 | 2,770.3 | 2,642.4 | tie (5% apart) |
| none (plain KNN) | 32 | 8,506.3 | 37,385.9 | Dragonfly 4.4x |
| none (plain KNN) | 256 | 8,278.2 | 43,214.7 | Dragonfly 5.2x |
| narrow (~2%, 1 tenant) | 1 | 155.0 | 303.1 | Dragonfly 2.0x |
| narrow (~2%, 1 tenant) | 32 | 2,562.7 | 1,855.2 | Redis +38% |
| narrow (~2%, 1 tenant) | 256 | 2,519.7 | 2,184.5 | Redis +15% |

### Recall@10 vs. Redis FLAT (best of the builds)

| Engine | Best build | Worst build |
|---|---|---|
| Redis HNSW | 71.6% | 69.4% |
| Dragonfly HNSW | 72.1% | 70.4% |
| Dragonfly FLAT (sanity check) | 100.0% | 100.0% |

Harness check: Redis FLAT matches an exact numpy cosine top-10 on 99.98% of results.


### Replication (seconds, lower is better)

| Algo | Metric | Redis | Dragonfly | Margin |
|---|---|---|---|---|
| FLAT | T_data_sync | 49.75 | 5.62 | Dragonfly 8.8x |
| FLAT | T_index_ready | 49.75 | 5.62 | Dragonfly 8.8x |
| HNSW | T_data_sync | 102.99 | 14.21 | Dragonfly 7.2x |
| HNSW | T_index_ready | 102.99 | 14.21 | Dragonfly 7.2x |
