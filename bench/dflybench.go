package bench

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"

	"github.com/dragonflydb/benchmarking/remote"
)

// DflyBenchConfig maps to dfly_bench CLI flags. Total connections is
// ProactorThreads * ConnsPerThread, mirroring memtier's Threads * Clients.
type DflyBenchConfig struct {
	ServerHost string
	ServerPort int
	// ProactorThreads is dfly_bench --proactor_threads (analogous to
	// memtier --threads).
	ProactorThreads int
	// ConnsPerThread is dfly_bench -c, connections per thread (analogous to
	// memtier --clients).
	ConnsPerThread int
	Pipeline       int
	DataSize       int // value size in bytes (-d)

	// Command is the arbitrary command template, e.g.
	// "SET __key__ __data__". dfly_bench shares memtier's __key__/__data__
	// placeholders, so the same CommandSpec templates work for both tools.
	Command string
	// KeyDist is dfly_bench --key_dist: U (uniform), N (normal), Z
	// (zipfian), S (sequential). Defaults to U (≈ memtier's random pattern).
	KeyDist string
	// KeyMaximum sets --key_maximum when > 0.
	KeyMaximum int
	// TestTime runs for a fixed number of seconds (--test_time) instead of a
	// fixed request count. 0 falls back to Requests (--n, per connection).
	TestTime int
	// Requests is --n, the number of requests per connection. Used only when
	// TestTime == 0 (preload passes).
	Requests int
	// QPS is dfly_bench --qps, a per-connection rate cap. 0 means
	// coordinated-omission / closed-loop, i.e. maximum load.
	QPS int
}

// InstallDflyBench builds dfly_bench from the Dragonfly repo at the git ref
// dflyRef (branch, tag, or sha) and installs it on the given host, skipping
// the build if a binary is already on PATH. Pinning the ref matters because
// dfly_bench's output format has changed over time; the memtier-compatible
// --json_out_file report this package parses is only present on recent refs.
func InstallDflyBench(ctx context.Context, ssh *remote.SSHClient, dflyRef string) error {
	if dflyRef == "" {
		dflyRef = "main"
	}
	// A shallow clone can leave the helio/ submodule empty, so submodules
	// are initialized explicitly. `git clone --branch` only accepts
	// branch/tag names, so a full clone + checkout is the fallback for shas.
	script := fmt.Sprintf(`set -e
if command -v dfly_bench >/dev/null 2>&1; then
  echo "dfly_bench already installed: $(dfly_bench --version 2>&1 | head -1 || true)"
  exit 0
fi

sudo sed -i -E '/^[[:space:]]*(deb|#|$)/!d' /etc/apt/sources.list 2>/dev/null || true
sudo apt-get update -qq
# Full Dragonfly build toolchain: dfly_bench is built out of the same
# tree as the server so it needs the same deps.
# Deps mirror Dragonfly's official build-from-source instructions:
# https://github.com/dragonflydb/dragonfly#building-from-source
# libboost-fiber-dev is the headline Boost package that pulls in the
# rest of Boost Fiber + dependencies the helio third_party cmake needs.
sudo apt-get install -y -qq \
  git cmake ninja-build build-essential bison \
  autoconf-archive libtool libssl-dev \
  libboost-fiber-dev \
  pkg-config zlib1g-dev libunwind-dev

cd /tmp
rm -rf dragonfly

# Try the fast path first (branch/tag + shallow submodules, ~10-20s).
# Fall back to a full clone + explicit checkout so --dfly-ref can be a
# sha too.
if git clone --depth 1 --shallow-submodules --recurse-submodules \
     --branch %q https://github.com/dragonflydb/dragonfly.git 2>/dev/null; then
  echo "shallow clone at branch/tag %q"
else
  echo "falling back to full clone to resolve ref %q"
  git clone https://github.com/dragonflydb/dragonfly.git
  cd dragonfly
  git checkout %q
  git submodule update --init --recursive
  cd /tmp
fi
cd dragonfly

# Belt and suspenders: ensure submodules are populated even if the
# shallow --recurse-submodules clone skipped them for some reason.
if [ ! -f helio/blaze.sh ]; then
  git submodule update --init --recursive
fi
if [ ! -f helio/blaze.sh ]; then
  echo "ERROR: helio/blaze.sh missing after submodule init; check repo state"
  ls -la helio/ || true
  exit 1
fi

# Build only the dfly_bench target; skip the server to keep the build
# under ~3 minutes on the client instance.
./helio/blaze.sh -release
cd build-opt
ninja dfly_bench

# dfly_bench lands at either ./dfly_bench or ./tools/dfly_bench depending
# on the Dragonfly revision; install whichever ninja produced.
if [ -x ./dfly_bench ]; then
  sudo install -m 0755 ./dfly_bench /usr/local/bin/dfly_bench
elif [ -x ./tools/dfly_bench ]; then
  sudo install -m 0755 ./tools/dfly_bench /usr/local/bin/dfly_bench
else
  echo "ERROR: dfly_bench binary not found after build"
  find . -name dfly_bench -type f -executable 2>/dev/null || true
  exit 1
fi
echo "dfly_bench installed: $(dfly_bench --version 2>&1 | head -1 || true)"
`, dflyRef, dflyRef, dflyRef, dflyRef)

	out, err := ssh.Execute(ctx, script)
	if err != nil {
		return fmt.Errorf("install dfly_bench: %w\n%s", err, out)
	}
	fmt.Fprintf(os.Stderr, "      %s\n", lastNonEmptyLine(out))
	return nil
}

// RunDflyBench runs dfly_bench against the target server and pulls the
// memtier-compatible JSON results file back over SSH. Stdout is captured too
// so callers can reuse the plain-text fallback parser if needed.
func RunDflyBench(ctx context.Context, ssh *remote.SSHClient, cfg *DflyBenchConfig, label string) ([]byte, string, error) {
	jsonFile := fmt.Sprintf("/tmp/dflybench-results-%s.json", label)
	cmd := BuildDflyBenchCmd(cfg, jsonFile)

	fmt.Fprintf(os.Stderr, "      Running: %s\n", cmd)

	// dfly_bench writes its periodic progress to the console; tee it to the
	// operator's terminal while capturing it for the fallback parser.
	var captured bytes.Buffer
	tee := io.MultiWriter(os.Stderr, &captured)
	stderr, err := ssh.ExecuteStream(ctx, cmd, tee)
	if err != nil {
		return nil, captured.String(), fmt.Errorf("dfly_bench failed: %w\nstderr: %s", err, stderr)
	}

	data, err := ssh.CopyFrom(ctx, jsonFile)
	if err != nil {
		return nil, captured.String(), fmt.Errorf("read dfly_bench results: %w", err)
	}

	return data, captured.String(), nil
}

// BuildDflyBenchCmd renders the dfly_bench command string. Flag names are
// dfly_bench-native (--h/--p/-c/-d/--pipeline/--key_maximum/...), but the
// --command template and connection math line up with memtier so the two
// tools can be compared on the same workload.
func BuildDflyBenchCmd(cfg *DflyBenchConfig, jsonFile string) string {
	cmd := fmt.Sprintf(
		`dfly_bench --h=%s --p=%d --proactor_threads=%d -c=%d `,
		cfg.ServerHost, cfg.ServerPort, cfg.ProactorThreads, cfg.ConnsPerThread,
	)

	if cfg.TestTime > 0 {
		cmd += fmt.Sprintf(`--test_time=%d `, cfg.TestTime)
	} else {
		cmd += fmt.Sprintf(`--n=%d `, cfg.Requests)
	}

	keyDist := cfg.KeyDist
	if keyDist == "" {
		keyDist = "U"
	}
	cmd += fmt.Sprintf(`--command=%q --key_dist=%s -d %d --pipeline=%d `,
		cfg.Command, keyDist, cfg.DataSize, cfg.Pipeline)

	if cfg.KeyMaximum > 0 {
		cmd += fmt.Sprintf(`--key_maximum=%d `, cfg.KeyMaximum)
	}

	// --qps is always emitted: 0 means coordinated omission (closed-loop max
	// load), whereas omitting it uses dfly_bench's built-in default of 20/sec.
	cmd += fmt.Sprintf(`--qps=%d `, cfg.QPS)
	cmd += fmt.Sprintf(`--json_out_file=%s`, jsonFile)
	return cmd
}
