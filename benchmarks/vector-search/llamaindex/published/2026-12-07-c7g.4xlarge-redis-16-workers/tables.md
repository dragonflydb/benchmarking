## Redis 8.8.4 vs. Dragonfly df-v2.1

Redis from `redis:8.8.4`, Dragonfly from `docker.dragonflydb.io/dragonflydb/dragonfly:v2.1.0`. Each cell is the best of the runs in `raw.csv`; `summary.csv` has the min, median, and max for every cell. The margin column says which engine won and by how much.

### Ingest (wall-clock, lower is better)

| Algo | Redis | Dragonfly | Margin |
|---|---|---|---|
| FLAT | 33.03 s | 2.31 s | Dragonfly 14.3x |
| HNSW | 131.12 s | 61.55 s | Dragonfly 2.1x |

### Memory after load (GiB, lower is better)

| Configuration | Redis | Dragonfly | Margin |
|---|---|---|---|
| FLAT used_memory | 2.55 | 2.78 | Redis +9% |
| FLAT used_memory_rss | 2.51 | 2.54 | tie (1% apart) |
| HNSW used_memory | 2.73 | 1.78 | Dragonfly 1.5x |
| HNSW used_memory_rss | 2.86 | 1.95 | Dragonfly +47% |

### FLAT search (ops/s, higher is better)

| Filter | Clients | Redis | Dragonfly | Margin |
|---|---|---|---|---|
| none (plain KNN) | 1 | 30.2 | 197.8 | Dragonfly 6.6x |
| none (plain KNN) | 32 | 246.6 | 213.2 | Redis +16% |
| none (plain KNN) | 256 | 245.1 | 211.0 | Redis +16% |
| narrow (~2%, 1 tenant) | 1 | 154.2 | 1,982.8 | Dragonfly 12.9x |
| narrow (~2%, 1 tenant) | 32 | 1,581.4 | 3,615.5 | Dragonfly 2.3x |
| narrow (~2%, 1 tenant) | 256 | 1,514.8 | 3,618.4 | Dragonfly 2.4x |

### HNSW search (ops/s, higher is better)

| Filter | Clients | Redis | Dragonfly | Margin |
|---|---|---|---|---|
| none (plain KNN) | 1 | 2,674.2 | 2,968.1 | Dragonfly +11% |
| none (plain KNN) | 32 | 8,191.6 | 29,379.4 | Dragonfly 3.6x |
| none (plain KNN) | 256 | 7,545.7 | 21,281.3 | Dragonfly 2.8x |
| narrow (~2%, 1 tenant) | 1 | 139.3 | 312.0 | Dragonfly 2.2x |
| narrow (~2%, 1 tenant) | 32 | 1,400.4 | 1,248.1 | Redis +12% |
| narrow (~2%, 1 tenant) | 256 | 1,379.7 | 1,358.5 | tie (2% apart) |

### Recall@10 vs. Redis FLAT (best of the builds)

| Engine | Best build | Worst build |
|---|---|---|
| Redis HNSW | 72.2% | 70.7% |
| Dragonfly HNSW | 72.7% | 70.2% |
| Dragonfly FLAT (sanity check) | 100.0% | 100.0% |

### Replication (seconds, lower is better)

| Algo | Metric | Redis | Dragonfly | Margin |
|---|---|---|---|---|
| FLAT | T_data_sync | 55.41 | 10.58 | Dragonfly 5.2x |
| FLAT | T_index_ready | 55.41 | 10.58 | Dragonfly 5.2x |
| HNSW | T_data_sync | 185.61 | 36.85 | Dragonfly 5.0x |
| HNSW | T_index_ready | 185.61 | 36.85 | Dragonfly 5.0x |
