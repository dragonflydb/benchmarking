package engine

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/dragonflydb/benchmarking/remote"
)

// RedisLike implements Engine for Redis and Valkey. They share a build
// system and CLI flags; only the GitHub repo and binary names differ.
type RedisLike struct {
	name       string
	githubRepo string
	serverBin  string
	cliBin     string
	version    string
	ioThreads  int  // 0 = one per vCPU ($(nproc))
	pinNetwork bool // best-effort taskset onto CPU 0 + the network-I/O CPUs
}

// SetIOThreads overrides the --io-threads count Start uses. Redis and
// Valkey run commands on a single main thread, and their docs note that
// io-thread counts past ~8 tend to add contention rather than throughput,
// so trying an explicit lower count is a real tuning experiment. 0 restores
// the default of one thread per vCPU.
func (r *RedisLike) SetIOThreads(n int) { r.ioThreads = n }

// SetPinNetwork turns on best-effort CPU pinning: the server process is
// wrapped in `taskset -c 0,<IO_START>-<VCPUS-1>`, keeping the main thread
// and io-threads on CPU 0 plus the top 2*NUM_RX_QUEUES CPUs that
// net_tune.sh reserves for network I/O. Redis/Valkey give no per-thread
// affinity guarantee, so this only limits the cpuset the kernel can
// schedule on. If detection fails, pinning is skipped.
func (r *RedisLike) SetPinNetwork(b bool) { r.pinNetwork = b }

// threadsExpr is the shell expression for the --io-threads value.
func (r *RedisLike) threadsExpr() string {
	if r.ioThreads > 0 {
		return fmt.Sprintf("%d", r.ioThreads)
	}
	return "$(nproc)"
}

func NewRedisLike(name, githubRepo, serverBin, cliBin string) *RedisLike {
	return &RedisLike{
		name:       name,
		githubRepo: githubRepo,
		serverBin:  serverBin,
		cliBin:     cliBin,
	}
}

func (r *RedisLike) Name() string    { return r.name }
func (r *RedisLike) Port() int       { return 6379 }
func (r *RedisLike) Version() string { return r.version }

// Install builds the latest release from source on the instance. Redis and
// Valkey don't publish pre-built Linux binaries.
func (r *RedisLike) Install(ctx context.Context, ssh *remote.SSHClient) error {
	script := fmt.Sprintf(`set -e
REPO="%s"
NAME="%s"

# Some AMIs ship without gcc/make; some have corrupted apt sources.list entries
# (e.g. truncated URLs). Strip invalid lines before installing build tools.
if ! command -v make >/dev/null 2>&1 || ! command -v gcc >/dev/null 2>&1; then
  sudo sed -i -E '/^[[:space:]]*(deb|#|$)/!d' /etc/apt/sources.list 2>/dev/null || true
  sudo apt-get update -qq
  sudo apt-get install -y -qq build-essential pkg-config
fi

# Get the latest release tag and tarball URL.
RELEASE_JSON=$(curl -s "https://api.github.com/repos/$REPO/releases/latest")
TARBALL_URL=$(echo "$RELEASE_JSON" | grep '"tarball_url"' | head -1 | cut -d'"' -f4)
TAG=$(echo "$RELEASE_JSON" | grep '"tag_name"' | head -1 | cut -d'"' -f4)

if [ -z "$TARBALL_URL" ]; then
  echo "ERROR: could not find tarball URL for $REPO"
  exit 1
fi

echo "Downloading $NAME $TAG source from $TARBALL_URL"
cd /tmp
rm -rf "$NAME-src"
mkdir "$NAME-src"
curl -sL "$TARBALL_URL" | tar xz -C "$NAME-src" --strip-components=1

cd "$NAME-src"
echo "Building $NAME (this may take 1-2 minutes)..."
make -j$(nproc) BUILD_TLS=no > /tmp/$NAME-build.log 2>&1

echo "$NAME $TAG built successfully"
`, r.githubRepo, r.name)

	out, err := ssh.Execute(ctx, script)
	if err != nil {
		return fmt.Errorf("install %s: %w\n%s", r.name, err, out)
	}
	// The script's last line is "<name> <tag> built successfully".
	last := lastLine(out)
	r.version = extractTag(last, r.name)
	fmt.Fprintf(os.Stderr, "      %s\n", last)
	return nil
}

// Flush empties the keyspace using the engine's CLI from the build tree.
func (r *RedisLike) Flush(ctx context.Context, ssh *remote.SSHClient) error {
	cmd := fmt.Sprintf(`cd /tmp/%s-src && ./src/%s -p 6379 FLUSHALL`, r.name, r.cliBin)
	if _, err := ssh.Execute(ctx, cmd); err != nil {
		return fmt.Errorf("flush %s: %w", r.name, err)
	}
	return nil
}

// extractTag pulls the release tag out of "<name> <tag> built successfully".
func extractTag(line, name string) string {
	line = strings.TrimSpace(line)
	prefix := name + " "
	if !strings.HasPrefix(line, prefix) {
		return line
	}
	rest := strings.TrimPrefix(line, prefix)
	if idx := strings.Index(rest, " "); idx > 0 {
		return rest[:idx]
	}
	return rest
}

// Start launches the server with persistence disabled. The io-thread count
// defaults to one per vCPU (see SetIOThreads).
func (r *RedisLike) Start(ctx context.Context, ssh *remote.SSHClient) error {
	pinSetup := "TASKSET=\"\"\nPIN_DESC=\"\"\n"
	if r.pinNetwork {
		pinSetup = `TASKSET=""
PIN_DESC=""
VCPUS=$(nproc)
IFACE=$(ls -l /sys/class/net/ | grep -v virtual | tail -1 | awk -F'/' '{print $NF}')
NUM_RX_QUEUES=$(ls -1d /sys/class/net/$IFACE/queues/rx-* 2>/dev/null | wc -l)
IO_START=$(( VCPUS - 2 * NUM_RX_QUEUES ))
if [ "$NUM_RX_QUEUES" -gt 0 ] && [ "$IO_START" -gt 0 ] && command -v taskset >/dev/null 2>&1; then
  CPUSET="0,${IO_START}-$((VCPUS-1))"
  TASKSET="taskset -c $CPUSET"
  PIN_DESC=" pinned to CPUs $CPUSET"
fi
`
	}

	script := fmt.Sprintf(`set -e
THREADS=%s
cd /tmp/%s-src

%secho "Starting %s with $THREADS io-threads$PIN_DESC"
nohup $TASKSET ./src/%s \
  --port 6379 \
  --io-threads $THREADS \
  --save "" \
  --appendonly no \
  --daemonize no \
  --protected-mode no \
  > /tmp/%s.log 2>&1 &
echo $! > /tmp/%s.pid
sleep 2

if ! kill -0 $(cat /tmp/%s.pid) 2>/dev/null; then
  echo "ERROR: %s failed to start"
  cat /tmp/%s.log
  exit 1
fi
echo "%s started (PID=$(cat /tmp/%s.pid), io-threads=$THREADS)"
`, r.threadsExpr(), r.name, pinSetup, r.name, r.serverBin, r.name, r.name, r.name, r.name, r.name, r.name, r.name)

	out, err := ssh.Execute(ctx, script)
	if err != nil {
		return fmt.Errorf("start %s: %w\n%s", r.name, err, out)
	}
	fmt.Fprintf(os.Stderr, "      %s\n", lastLine(out))

	return waitForPort(ctx, ssh, 6379)
}

func (r *RedisLike) Stop(ctx context.Context, ssh *remote.SSHClient) error {
	cmd := fmt.Sprintf(`cd /tmp/%s-src 2>/dev/null
./src/%s shutdown nosave 2>/dev/null || true
sleep 1
pkill -f '%s.*--port' || true
sleep 1
`, r.name, r.cliBin, r.serverBin)

	ssh.Execute(ctx, cmd)
	time.Sleep(2 * time.Second)
	return nil
}
