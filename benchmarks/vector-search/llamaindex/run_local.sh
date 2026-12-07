#!/bin/bash
# Full 500K corpus on a Mac (Docker Desktop VM: 10 CPUs, 10 GB), scaled down.
# Engine pinned to VM cores 0-5 with 6 threads (Redis: 6 io-threads, 4 search
# workers, keeping the full run's 3:2 ratio); replica on VM cores 6-9. The client
# runs on macOS and cannot be pinned. Throughput, ingest, and replication times
# from this run are directional only. Recall and memory carry over.
set -euo pipefail
cd "$(dirname "$0")"
mkdir -p results-local
for combo in "redis flat" "redis hnsw" "dragonfly flat" "dragonfly hnsw"; do
  set -- $combo
  .venv/bin/python bench.py --engine "$1" --algo "$2" --n 500000 \
    --threads 6 --search-workers 4 --engine-cpus 0-5 --replica-cpus 6-9 \
    --network benchnet --out results-local --label local-mac 2>&1 | tee -a results-local/run.log
done
.venv/bin/python summarize.py --dir results-local --n 500000
