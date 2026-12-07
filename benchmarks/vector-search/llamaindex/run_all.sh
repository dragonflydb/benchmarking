#!/bin/bash
# Full benchmark run, executed ON the instance (Ubuntu 24.04 arm64).
# PROFILE=full (default): c7g.8xlarge, engine on cores 0-23, client and replica
#   on 24-31, Redis 24 io-threads / 16 search workers (its maximum).
# PROFILE=c7g4x: c7g.4xlarge, engine on cores 0-11, client and replica on 12-15,
#   Redis 12 io-threads / 8 search workers (same 3:2 ratio). Directional only.
# PROFILE=c7g4x-w16: the c7g4x layout with Redis at 16 search workers (its
#   maximum). Redis only, since Dragonfly does not use search workers.
# Persistence is off. Redis FLAT runs first because its top-10 results are the
# recall ground truth.
set -euo pipefail
cd "$(dirname "$0")"
PROFILE="${PROFILE:-full}"
case "$PROFILE" in
  full)  ECPU=0-23; ACPU=24-31; THREADS=24; WORKERS=16; RES=results ;;
  c7g4x) ECPU=0-11; ACPU=12-15; THREADS=12; WORKERS=8;  RES=results-c7g4x ;;
  c7g4x-w16) ECPU=0-11; ACPU=12-15; THREADS=12; WORKERS=16; RES=results-c7g4x-w16; REDIS_ONLY=1 ;;
  *) echo "unknown PROFILE $PROFILE"; exit 1 ;;
esac
RES21="$RES-v21"
PIN="--threads $THREADS --search-workers $WORKERS --engine-cpus $ECPU --replica-cpus $ACPU --client-cpus $ACPU"

# Ubuntu prerequisites: Docker and python3-venv, each installed only if missing.
NEED=""
command -v docker >/dev/null || NEED="$NEED docker.io"
python3 -c "import ensurepip" 2>/dev/null || NEED="$NEED python3-venv"
if [ -n "$NEED" ]; then
  sudo apt-get update -q
  sudo apt-get install -y -q $NEED
fi
command -v docker >/dev/null && ! id -nG | grep -qw docker && sudo usermod -aG docker "$USER" || true
DOCKER="sudo docker"; docker ps >/dev/null 2>&1 && DOCKER="docker"

python3 -m venv .venv
.venv/bin/pip install -q -r requirements.txt
.venv/bin/python prepare_data.py --n 500000

$DOCKER pull -q redis:8.8.4
$DOCKER pull -q docker.dragonflydb.io/dragonflydb/dragonfly:v2.0.2
$DOCKER pull -q docker.dragonflydb.io/dragonflydb/dragonfly:v2.1.0
nproc; lscpu | grep -E "Model name|^CPU\(s\)"

mkdir -p "$RES"
if [ "${REDIS_ONLY:-0}" = 1 ]; then
  for algo in flat hnsw; do
    sudo -E .venv/bin/python bench.py --engine redis --algo "$algo" --n 500000 \
      $PIN --network host --out "$RES" --label "$PROFILE" 2>&1 | tee -a "$RES/run.log" || echo "COMBO FAILED: redis $algo" | tee -a "$RES/run.log"
  done
  sudo chown -R "$USER" "$RES"
  echo "RUN COMPLETE"
  exit 0
fi
# First pass: Redis 8.8.4 and Dragonfly v2.0.2.
for combo in "redis flat" "redis hnsw" "dragonfly flat" "dragonfly hnsw"; do
  set -- $combo
  IMG=""; [ "$1" = dragonfly ] && IMG="--image docker.dragonflydb.io/dragonflydb/dragonfly:v2.0.2"
  sudo -E .venv/bin/python bench.py --engine "$1" --algo "$2" --n 500000 $IMG \
    $PIN --network host --out "$RES" --label "$PROFILE" 2>&1 | tee -a "$RES/run.log" || echo "COMBO FAILED: $1 $2" | tee -a "$RES/run.log"
done

.venv/bin/python summarize.py --dir "$RES" --n 500000

# Dragonfly v2.1.0 gets its own directory because summarize.py keys rows by engine.
# The Redis rows and Redis FLAT ground truth are copied in, so its tables compare
# Redis 8.8 against Dragonfly v2.1.0 with the same recall baseline.
mkdir -p "$RES21"
for algo in flat hnsw; do
  sudo -E .venv/bin/python bench.py --engine dragonfly --algo "$algo" --n 500000 \
    --image docker.dragonflydb.io/dragonflydb/dragonfly:v2.1.0 \
    $PIN --network host --out "$RES21" --label "$PROFILE-v21" 2>&1 | tee -a "$RES21/run.log" || echo "COMBO FAILED: dragonfly $algo v2.1.0" | tee -a "$RES21/run.log"
done
sudo cp "$RES"/knn_redis_*.json "$RES21"/
grep ',redis,' "$RES/raw.csv" | sudo tee -a "$RES21/raw.csv" >/dev/null
sudo chown -R "$USER" "$RES" "$RES21"
.venv/bin/python summarize.py --dir "$RES21" --n 500000
echo "RUN COMPLETE"
