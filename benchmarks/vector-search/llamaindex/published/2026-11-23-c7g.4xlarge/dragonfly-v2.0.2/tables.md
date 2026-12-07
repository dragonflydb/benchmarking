## Redis 8.8.4 vs. Dragonfly df-v2.0.2

Redis from `redis:8.8`, Dragonfly from `docker.dragonflydb.io/dragonflydb/dragonfly:v2.0.2`. Each cell is the best of the runs in `raw.csv`; `summary.csv` has the min, median, and max for every cell. The margin column says which engine won and by how much.

### Ingest (wall-clock, lower is better)

| Algo | Redis | Dragonfly | Margin |
|---|---|---|---|
| FLAT | 26.92 s | 2.51 s | Dragonfly 10.7x |
| HNSW | 109.46 s | 60.50 s | Dragonfly 1.8x |

### Memory after load (GiB, lower is better)

| Configuration | Redis | Dragonfly | Margin |
|---|---|---|---|
| FLAT used_memory | 2.55 | 2.78 | Redis +9% |
| FLAT used_memory_rss | 2.51 | 2.48 | tie (1% apart) |
| HNSW used_memory | 2.72 | 1.78 | Dragonfly 1.5x |
| HNSW used_memory_rss | 2.71 | 1.89 | Dragonfly +44% |

### FLAT search (ops/s, higher is better)

| Filter | Clients | Redis | Dragonfly | Margin |
|---|---|---|---|---|
| none (plain KNN) | 1 | 32.2 | 215.1 | Dragonfly 6.7x |
| none (plain KNN) | 32 | 239.5 | 236.3 | tie (1% apart) |
| none (plain KNN) | 256 | 234.6 | 231.7 | tie (1% apart) |
| narrow (~2%, 1 tenant) | 1 | 181.3 | 2,040.6 | Dragonfly 11.3x |
| narrow (~2%, 1 tenant) | 32 | 1,494.0 | 3,876.1 | Dragonfly 2.6x |
| narrow (~2%, 1 tenant) | 256 | 1,435.8 | 3,903.5 | Dragonfly 2.7x |

### HNSW search (ops/s, higher is better)

| Filter | Clients | Redis | Dragonfly | Margin |
|---|---|---|---|---|
| none (plain KNN) | 1 | 2,879.7 | 3,040.3 | tie (6% apart) |
| none (plain KNN) | 32 | 8,885.1 | 29,647.1 | Dragonfly 3.3x |
| none (plain KNN) | 256 | 8,260.0 | 21,136.3 | Dragonfly 2.6x |
| narrow (~2%, 1 tenant) | 1 | 163.4 | 332.1 | Dragonfly 2.0x |
| narrow (~2%, 1 tenant) | 32 | 1,365.0 | 1,266.9 | Redis +8% |
| narrow (~2%, 1 tenant) | 256 | 1,316.9 | 1,381.2 | tie (5% apart) |

### Recall@10 vs. Redis FLAT (best of the builds)

| Engine | Best build | Worst build |
|---|---|---|
| Redis HNSW | 72.0% | 69.9% |
| Dragonfly HNSW | 72.9% | 70.2% |
| Dragonfly FLAT (sanity check) | 100.0% | 100.0% |

Harness check: Redis FLAT matches an exact numpy cosine top-10 on 99.98% of results.


### Replication (seconds, lower is better)

| Algo | Metric | Redis | Dragonfly | Margin |
|---|---|---|---|---|
| FLAT | T_data_sync | 47.61 | 10.82 | Dragonfly 4.4x |
| FLAT | T_index_ready | 47.61 | 10.82 | Dragonfly 4.4x |
| HNSW | T_data_sync | 176.97 | 37.26 | Dragonfly 4.8x |
| HNSW | T_index_ready | 176.97 | 37.26 | Dragonfly 4.7x |
