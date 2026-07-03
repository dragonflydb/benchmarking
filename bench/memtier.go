package bench

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"

	"github.com/dragonflydb/benchmarking/remote"
)

// MemtierConfig maps to memtier_benchmark CLI flags. Total connections is
// Threads * Clients.
type MemtierConfig struct {
	ServerHost string
	ServerPort int
	Threads    int
	Clients    int
	Requests   int    // per client; ignored when TestTime > 0
	Ratio      string // SET:GET ratio, e.g. "1:10"
	DataSize   int    // value size in bytes
	Pipeline   int
	// DistinctClientSeed gives each client its own RNG seed. Off by
	// default so results stay comparable with earlier runs.
	DistinctClientSeed bool

	// Command switches memtier into arbitrary-command mode when set,
	// e.g. --command="SET __key__ __data__". memtier rejects --ratio and
	// --key-pattern here, so we drop Ratio and drive the key distribution
	// through CommandKeyPattern instead.
	Command string
	// CommandKeyPattern is the --command-key-pattern value: R (uniform
	// random), S (sequential), P (parallel), G (gaussian). Defaults to R.
	CommandKeyPattern string
	// TestTime runs for a fixed number of seconds (--test-time) instead of
	// a fixed request count. 0 falls back to --requests.
	TestTime int
	// KeyMaximum sets --key-maximum when > 0. memtier defaults to 10M.
	KeyMaximum int
}

// InstallMemtier builds memtier_benchmark from source on the client.
func InstallMemtier(ctx context.Context, ssh *remote.SSHClient) error {
	script := `set -e
if command -v memtier_benchmark >/dev/null 2>&1; then
  echo "memtier_benchmark already installed"
  memtier_benchmark --version 2>&1 | head -1
  exit 0
fi

# Remove malformed lines from sources.list (some AMIs ship with corrupted entries)
sudo sed -i -E '/^[[:space:]]*(deb|#|$)/!d' /etc/apt/sources.list 2>/dev/null || true

echo "Installing build dependencies..."
sudo apt-get update -qq
sudo apt-get install -y -qq build-essential autoconf automake libpcre3-dev libevent-dev pkg-config zlib1g-dev libssl-dev git

echo "Cloning memtier_benchmark..."
cd /tmp
rm -rf memtier_benchmark
git clone --depth 1 https://github.com/RedisLabs/memtier_benchmark.git
cd memtier_benchmark

echo "Building memtier_benchmark..."
autoreconf -ivf > /dev/null 2>&1
./configure > /dev/null 2>&1
make -j$(nproc) > /dev/null 2>&1
sudo make install > /dev/null 2>&1

echo "memtier_benchmark installed: $(memtier_benchmark --version 2>&1 | head -1)"
`
	out, err := ssh.Execute(ctx, script)
	if err != nil {
		return fmt.Errorf("install memtier: %w\n%s", err, out)
	}
	fmt.Fprintf(os.Stderr, "      %s\n", lastNonEmptyLine(out))
	return nil
}

// RunMemtier runs memtier_benchmark against the target server and pulls the
// JSON results file back over SSH. Stdout is captured too, for the
// plain-text fallback parser.
func RunMemtier(ctx context.Context, ssh *remote.SSHClient, cfg *MemtierConfig, engineName string) ([]byte, string, error) {
	jsonFile := fmt.Sprintf("/tmp/memtier-results-%s.json", engineName)
	cmd := buildMemtierCmd(cfg, jsonFile)

	fmt.Fprintf(os.Stderr, "      Running: %s\n", cmd)

	// Send live output to stderr so --output json|csv keeps stdout clean.
	var captured bytes.Buffer
	tee := io.MultiWriter(os.Stderr, &captured)
	stderr, err := ssh.ExecuteStream(ctx, cmd, tee)
	if err != nil {
		return nil, captured.String(), fmt.Errorf("memtier failed: %w\nstderr: %s", err, stderr)
	}

	data, err := ssh.CopyFrom(ctx, jsonFile)
	if err != nil {
		return nil, captured.String(), fmt.Errorf("read memtier results: %w", err)
	}

	return data, captured.String(), nil
}

func buildMemtierCmd(cfg *MemtierConfig, jsonFile string) string {
	cmd := fmt.Sprintf(
		`memtier_benchmark --server=%s --port=%d --threads=%d --clients=%d `,
		cfg.ServerHost, cfg.ServerPort, cfg.Threads, cfg.Clients,
	)

	if cfg.TestTime > 0 {
		cmd += fmt.Sprintf(`--test-time=%d `, cfg.TestTime)
	} else {
		cmd += fmt.Sprintf(`--requests=%d `, cfg.Requests)
	}

	if cfg.Command != "" {
		// In arbitrary-command mode memtier errors out if --ratio or
		// --key-pattern show up next to --command.
		keyPattern := cfg.CommandKeyPattern
		if keyPattern == "" {
			keyPattern = "R"
		}
		cmd += fmt.Sprintf(`--command=%q --command-key-pattern=%s --data-size=%d --pipeline=%d `,
			cfg.Command, keyPattern, cfg.DataSize, cfg.Pipeline)
	} else {
		cmd += fmt.Sprintf(`--ratio=%s --data-size=%d --pipeline=%d `,
			cfg.Ratio, cfg.DataSize, cfg.Pipeline)
	}

	if cfg.KeyMaximum > 0 {
		cmd += fmt.Sprintf(`--key-maximum=%d `, cfg.KeyMaximum)
	}

	cmd += fmt.Sprintf(`--json-out-file=%s --hide-histogram`, jsonFile)
	if cfg.DistinctClientSeed {
		cmd += " --distinct-client-seed"
	}
	return cmd
}

func lastNonEmptyLine(s string) string {
	lines := splitLines(s)
	for i := len(lines) - 1; i >= 0; i-- {
		if lines[i] != "" {
			return lines[i]
		}
	}
	return ""
}

func splitLines(s string) []string {
	var lines []string
	start := 0
	for i := 0; i < len(s); i++ {
		if s[i] == '\n' {
			lines = append(lines, s[start:i])
			start = i + 1
		}
	}
	if start < len(s) {
		lines = append(lines, s[start:])
	}
	return lines
}
