## Redis 8.8.4 vs. Dragonfly df-v2.1

Redis from `redis:8.8`, Dragonfly from `docker.dragonflydb.io/dragonflydb/dragonfly:v2.1.0`. Each cell is the best of the runs in `raw.csv`; `summary.csv` has the min, median, and max for every cell. The margin column says which engine won and by how much.

### Ingest (wall-clock, lower is better)

| Algo | Redis | Dragonfly | Margin |
|---|---|---|---|
| FLAT | 26.92 s | 2.31 s | Dragonfly 11.7x |
| HNSW | 109.46 s | 61.55 s | Dragonfly 1.8x |

### Memory after load (GiB, lower is better)

| Configuration | Redis | Dragonfly | Margin |
|---|---|---|---|
| FLAT used_memory | 2.55 | 2.78 | Redis +9% |
| FLAT used_memory_rss | 2.51 | 2.54 | tie (1% apart) |
| HNSW used_memory | 2.72 | 1.78 | Dragonfly 1.5x |
| HNSW used_memory_rss | 2.71 | 1.95 | Dragonfly +39% |

### FLAT search (ops/s, higher is better)

| Filter | Clients | Redis | Dragonfly | Margin |
|---|---|---|---|---|
| none (plain KNN) | 1 | 32.2 | 197.8 | Dragonfly 6.1x |
| none (plain KNN) | 32 | 239.5 | 213.2 | Redis +12% |
| none (plain KNN) | 256 | 234.6 | 211.0 | Redis +11% |
| narrow (~2%, 1 tenant) | 1 | 181.3 | 1,982.8 | Dragonfly 10.9x |
| narrow (~2%, 1 tenant) | 32 | 1,494.0 | 3,615.5 | Dragonfly 2.4x |
| narrow (~2%, 1 tenant) | 256 | 1,435.8 | 3,618.4 | Dragonfly 2.5x |

### HNSW search (ops/s, higher is better)

| Filter | Clients | Redis | Dragonfly | Margin |
|---|---|---|---|---|
| none (plain KNN) | 1 | 2,879.7 | 2,968.1 | tie (3% apart) |
| none (plain KNN) | 32 | 8,885.1 | 29,379.4 | Dragonfly 3.3x |
| none (plain KNN) | 256 | 8,260.0 | 21,281.3 | Dragonfly 2.6x |
| narrow (~2%, 1 tenant) | 1 | 163.4 | 312.0 | Dragonfly 1.9x |
| narrow (~2%, 1 tenant) | 32 | 1,365.0 | 1,248.1 | Redis +9% |
| narrow (~2%, 1 tenant) | 256 | 1,316.9 | 1,358.5 | tie (3% apart) |

### Recall@10 vs. Redis FLAT (best of the builds)

| Engine | Best build | Worst build |
|---|---|---|
| Redis HNSW | 72.0% | 69.9% |
| Dragonfly HNSW | 72.7% | 70.2% |
| Dragonfly FLAT (sanity check) | 100.0% | 100.0% |

Harness check: Redis FLAT matches an exact numpy cosine top-10 on 99.98% of results.


### Replication (seconds, lower is better)

| Algo | Metric | Redis | Dragonfly | Margin |
|---|---|---|---|---|
| FLAT | T_data_sync | 47.61 | 10.58 | Dragonfly 4.5x |
| FLAT | T_index_ready | 47.61 | 10.58 | Dragonfly 4.5x |
| HNSW | T_data_sync | 176.97 | 36.85 | Dragonfly 4.8x |
| HNSW | T_index_ready | 176.97 | 36.85 | Dragonfly 4.8x |
