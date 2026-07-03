package replication

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/dragonflydb/benchmarking/remote"
)

// rpsPattern and p99Pattern match dfly_bench's periodic stdout lines, taken
// verbatim from playground/replication-bench/benchmark.py. Only the
// instantaneous ("now") RPS value is captured, not the aggregate.
var (
	rpsPattern = regexp.MustCompile(`RPS\(now/agg\):\s*(\d+)/\d+`)
	p99Pattern = regexp.MustCompile(`p99_lat\(us\):\s*(\d+)`)
)

// InstallDflyBench builds dfly_bench from the Dragonfly repo at the git ref
// dflyRef (branch, tag, or sha) and installs it on the given host, skipping
// the build if a binary is already on PATH. Pinning the ref matters because
// dfly_bench's stdout format has changed and the parsing regexes are coupled
// to it.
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

// BuildDflyBenchArgs renders the dfly_bench command string for one case.
// Mode is either "preload" (populate the keyspace) or "load" (sustained
// traffic for cfg.TestTime). Flag choices mirror
// playground/replication-bench/benchmark.py so results are comparable with
// the Python prototype. PreloadKeys is the keyspace range (--key_maximum),
// not the number of keys written.
func BuildDflyBenchArgs(masterHost string, masterPort int, mode string, cfg *ReplicationConfig, c Case) string {
	switch mode {
	case "preload":
		// PRELOAD_BASE from benchmark.py: 4 threads * 15 conns writing
		// random keys over [0, PreloadKeys) for a fixed 30s.
		return fmt.Sprintf(
			"dfly_bench --h=%s --p=%d -d %d --ratio=1:0 --proactor_threads=4 -c=15 --pipeline=10 --key_maximum=%d --test_time=30 --qps=0",
			masterHost, masterPort, cfg.ValueSize, cfg.PreloadKeys,
		)
	case "load":
		// LOAD_BASE from benchmark.py. --qps is a per-connection cap and
		// there are 2 connections, so qps=100000 schedules 200k total ops/s.
		ratio := cfg.Ratio
		if ratio == "" {
			ratio = DefaultRatio
		}
		// --qps is always emitted: 0 means unbounded (maxload), whereas
		// omitting the flag would use dfly_bench's built-in default of 20/sec.
		return fmt.Sprintf(
			"dfly_bench --h=%s --p=%d -d %d --ratio=%s --proactor_threads=1 -c=2 --pipeline=5 --test_time=%d --key_maximum=%d --qps=%d",
			masterHost, masterPort, cfg.ValueSize, ratio, int(cfg.TestTime.Seconds()), cfg.PreloadKeys, c.QPS,
		)
	}
	return ""
}

// RunDflyBenchStream runs dfly_bench on the client instance and emits one
// RepSample per (RPS, p99) pair parsed from its stdout. The samples channel
// is closed when dfly_bench exits; the error channel receives at most one
// value.
func RunDflyBenchStream(ctx context.Context, ssh *remote.SSHClient, cmd string) (<-chan RepSample, <-chan error) {
	samples := make(chan RepSample, 128)
	errs := make(chan error, 1)

	pr, pw := io.Pipe()
	started := time.Now()

	go func() {
		defer close(samples)
		scanner := bufio.NewScanner(pr)
		scanner.Buffer(make([]byte, 1024*1024), 1024*1024)
		var curRPS, curP99 int
		var haveRPS, haveP99 bool
		for scanner.Scan() {
			line := scanner.Text()
			if m := rpsPattern.FindStringSubmatch(line); m != nil {
				if n, err := strconv.Atoi(m[1]); err == nil {
					curRPS = n
					haveRPS = true
				}
			}
			if m := p99Pattern.FindStringSubmatch(line); m != nil {
				if n, err := strconv.Atoi(m[1]); err == nil {
					curP99 = n
					haveP99 = true
				}
			}
			if haveRPS && haveP99 {
				samples <- RepSample{
					TSec:        int(time.Since(started).Seconds()),
					RPS:         curRPS,
					P99MicroSec: curP99,
				}
				haveRPS, haveP99 = false, false
			}
		}
	}()

	go func() {
		// Tee stdout to both the parser and the operator's terminal.
		stderr, err := ssh.ExecuteStream(ctx, cmd, io.MultiWriter(pw, os.Stderr))
		pw.Close()
		if err != nil {
			errs <- fmt.Errorf("dfly_bench: %w\n%s", err, stderr)
			return
		}
		errs <- nil
	}()

	return samples, errs
}

// ParseDflyBenchLine extracts the RPS and p99 values, if present, from one
// line of dfly_bench stdout.
func ParseDflyBenchLine(line string) (rps int, p99us int, matchedRPS, matchedP99 bool) {
	if m := rpsPattern.FindStringSubmatch(line); m != nil {
		if n, err := strconv.Atoi(m[1]); err == nil {
			rps = n
			matchedRPS = true
		}
	}
	if m := p99Pattern.FindStringSubmatch(line); m != nil {
		if n, err := strconv.Atoi(m[1]); err == nil {
			p99us = n
			matchedP99 = true
		}
	}
	return
}

func lastNonEmptyLine(s string) string {
	s = strings.TrimRight(s, "\n")
	idx := strings.LastIndex(s, "\n")
	if idx < 0 {
		return strings.TrimSpace(s)
	}
	return strings.TrimSpace(s[idx+1:])
}
