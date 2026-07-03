package engine

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/dragonflydb/benchmarking/remote"
)

type Dragonfly struct {
	version string
	// installRef pins the build Install downloads. Empty or "latest"
	// tracks the newest GitHub release, a release tag like "v1.31.0" pulls
	// that specific release, and a full http(s) URL downloads the tarball
	// directly (for nightly/custom builds). See SetInstallVersion.
	installRef string
	// numShards drives --num_shards: >0 sets it explicitly, 0 leaves
	// Dragonfly's default (one shard per proactor thread), and <0
	// auto-derives it on the server (see SetNumShards).
	numShards int
	// connUseIncomingCPU toggles --conn_use_incoming_cpu.
	connUseIncomingCPU bool
}

func (d *Dragonfly) Name() string    { return "dragonfly" }
func (d *Dragonfly) Port() int       { return 6379 }
func (d *Dragonfly) Version() string { return d.version }

// SetNumShards overrides Dragonfly's --num_shards. A value > 0 sets the
// shard count explicitly, 0 keeps Dragonfly's default (one shard per
// proactor thread), and a negative value auto-derives it on the server as
// VCPUS - 2*NUM_RX_QUEUES (which keeps shards off the network-I/O CPUs),
// falling back to the vCPU count if NIC-queue detection fails or comes back
// <= 0.
func (d *Dragonfly) SetNumShards(n int) { d.numShards = n }

// SetConnUseIncomingCPU toggles --conn_use_incoming_cpu, which runs each
// connection's I/O on the CPU that took its NIC interrupt. Pair it with
// net_tune.sh (dfbench setup --tune-network) and a derived --num_shards to
// reproduce the high-throughput layout where the low CPUs run shards and
// the high CPUs handle network I/O.
func (d *Dragonfly) SetConnUseIncomingCPU(b bool) { d.connUseIncomingCPU = b }

// SetInstallVersion pins which Dragonfly build Install downloads, so you can
// A/B binaries on an identical tuning setup. Accepted values:
//   - "" or "latest": the newest GitHub release (the default).
//   - a release tag such as "v1.31.0": that specific release.
//   - a full http(s):// URL: that tarball directly (nightly/custom builds).
//   - an s3://bucket/key URI: rewritten to the bucket's HTTPS endpoint and
//     pulled with curl (works for public buckets, no AWS CLI needed).
//   - a path to a local file (./bin/dragonfly or a .tar.gz): uploaded to
//     the server and installed, for builds the tool can't download itself.
func (d *Dragonfly) SetInstallVersion(ref string) { d.installRef = strings.TrimSpace(ref) }

// isLocalFile reports whether installRef points at an existing local file
// (rather than a release tag or remote URL) that Install should upload.
func (d *Dragonfly) isLocalFile() bool {
	ref := d.installRef
	if ref == "" ||
		strings.HasPrefix(ref, "http://") ||
		strings.HasPrefix(ref, "https://") ||
		strings.HasPrefix(ref, "s3://") {
		return false
	}
	info, err := os.Stat(ref)
	return err == nil && !info.IsDir()
}

// s3ToHTTPS rewrites an s3://bucket/key URI to a virtual-hosted-style HTTPS
// URL. It leaves out the region so S3 redirects to the correct regional
// endpoint (which curl -L follows), working for public buckets without AWS
// credentials.
func s3ToHTTPS(s3url string) string {
	rest := strings.TrimPrefix(s3url, "s3://")
	bucket, key, _ := strings.Cut(rest, "/")
	return fmt.Sprintf("https://%s.s3.amazonaws.com/%s", bucket, key)
}

// resolveURLScript emits the shell that sets RELEASE_URL for the requested
// installRef. The caller defines ASSET (the arch-specific asset name).
func (d *Dragonfly) resolveURLScript() string {
	ref := d.installRef
	switch {
	case strings.HasPrefix(ref, "s3://"):
		return fmt.Sprintf(`RELEASE_URL=%q
echo "Pinned Dragonfly tarball: $RELEASE_URL"`, s3ToHTTPS(ref))
	case strings.HasPrefix(ref, "http://") || strings.HasPrefix(ref, "https://"):
		return fmt.Sprintf(`RELEASE_URL=%q
echo "Pinned Dragonfly tarball: $RELEASE_URL"`, ref)
	case ref == "" || ref == "latest":
		return `RELEASE_URL=$(curl -s https://api.github.com/repos/dragonflydb/dragonfly/releases/latest \
  | grep -o "\"browser_download_url\": \"[^\"]*${ASSET}\"" \
  | head -1 \
  | cut -d'"' -f4)`
	default:
		return fmt.Sprintf(`TAG=%q
echo "Pinned Dragonfly release tag: $TAG"
RELEASE_URL=$(curl -s "https://api.github.com/repos/dragonflydb/dragonfly/releases/tags/$TAG" \
  | grep -o "\"browser_download_url\": \"[^\"]*${ASSET}\"" \
  | head -1 \
  | cut -d'"' -f4)`, ref)
	}
}

// Install places a Dragonfly binary on the server. By default it downloads
// the pre-built release for the instance's CPU architecture. Depending on
// SetInstallVersion it may instead pull a specific tag/URL, or upload a
// local file for builds the tool can't download.
func (d *Dragonfly) Install(ctx context.Context, ssh *remote.SSHClient) error {
	if d.isLocalFile() {
		return d.installLocal(ctx, ssh)
	}
	script := fmt.Sprintf(`set -e
ARCH=$(uname -m)
case "$ARCH" in
  x86_64)  ASSET="dragonfly-x86_64.tar.gz"  BIN="dragonfly-x86_64"  ;;
  aarch64) ASSET="dragonfly-aarch64.tar.gz" BIN="dragonfly-aarch64" ;;
  *) echo "ERROR: unsupported arch: $ARCH"; exit 1 ;;
esac

%s

if [ -z "$RELEASE_URL" ]; then
  echo "ERROR: could not resolve a dragonfly download URL for ${ASSET}"
  exit 1
fi

echo "Downloading $RELEASE_URL"
cd /tmp
curl -sL -o dragonfly.tar.gz "$RELEASE_URL"
tar xzf dragonfly.tar.gz

# The tarball extracts either as the arch-suffixed binary or plain 'dragonfly'.
if [ -f "$BIN" ]; then
  sudo mv "$BIN" /usr/local/bin/dragonfly
elif [ -f dragonfly ]; then
  sudo mv dragonfly /usr/local/bin/dragonfly
else
  echo "ERROR: dragonfly binary not found after extraction"
  ls -la /tmp
  exit 1
fi

sudo chmod +x /usr/local/bin/dragonfly

# redis-tools gives us redis-cli for inter-trial FLUSHALL. Dragonfly speaks
# the Redis wire protocol so the stock Ubuntu CLI works against it.
if ! command -v redis-cli >/dev/null 2>&1; then
  sudo sed -i -E '/^[[:space:]]*(deb|#|$)/!d' /etc/apt/sources.list 2>/dev/null || true
  sudo apt-get update -qq
  sudo apt-get install -y -qq redis-tools
fi

echo "Dragonfly installed: $(dragonfly --version 2>&1 | head -1)"
`, d.resolveURLScript())
	out, err := ssh.Execute(ctx, script)
	if err != nil {
		return fmt.Errorf("install dragonfly: %w\n%s", err, out)
	}
	// The script's last line is "Dragonfly installed: <version>".
	last := lastLine(out)
	d.version = strings.TrimPrefix(last, "Dragonfly installed: ")
	fmt.Fprintf(os.Stderr, "      %s\n", last)
	return nil
}

// installLocal uploads a local Dragonfly artifact (a raw binary or a
// .tar.gz/.tgz holding one) and installs it to /usr/local/bin. It's on the
// caller to make sure the binary matches the server's architecture.
func (d *Dragonfly) installLocal(ctx context.Context, ssh *remote.SSHClient) error {
	const remoteSrc = "/tmp/dragonfly-upload"
	fmt.Fprintf(os.Stderr, "      Uploading local Dragonfly artifact %s ...\n", d.installRef)
	if err := ssh.Upload(ctx, d.installRef, remoteSrc); err != nil {
		return fmt.Errorf("upload dragonfly artifact: %w", err)
	}

	// Tarballs get extracted; anything else is treated as a raw binary.
	var place string
	if strings.HasSuffix(d.installRef, ".tar.gz") || strings.HasSuffix(d.installRef, ".tgz") {
		place = `cd /tmp
tar xzf ` + remoteSrc + `
if [ -f dragonfly-x86_64 ]; then sudo mv dragonfly-x86_64 /usr/local/bin/dragonfly
elif [ -f dragonfly-aarch64 ]; then sudo mv dragonfly-aarch64 /usr/local/bin/dragonfly
elif [ -f dragonfly ]; then sudo mv dragonfly /usr/local/bin/dragonfly
else echo "ERROR: dragonfly binary not found in uploaded tarball"; ls -la /tmp; exit 1
fi`
	} else {
		place = `sudo mv ` + remoteSrc + ` /usr/local/bin/dragonfly`
	}

	script := fmt.Sprintf(`set -e
%s
sudo chmod +x /usr/local/bin/dragonfly

if ! command -v redis-cli >/dev/null 2>&1; then
  sudo sed -i -E '/^[[:space:]]*(deb|#|$)/!d' /etc/apt/sources.list 2>/dev/null || true
  sudo apt-get update -qq
  sudo apt-get install -y -qq redis-tools
fi

echo "Dragonfly installed: $(dragonfly --version 2>&1 | head -1)"
`, place)
	out, err := ssh.Execute(ctx, script)
	if err != nil {
		return fmt.Errorf("install local dragonfly: %w\n%s", err, out)
	}
	last := lastLine(out)
	d.version = strings.TrimPrefix(last, "Dragonfly installed: ")
	fmt.Fprintf(os.Stderr, "      %s\n", last)
	return nil
}

// Flush empties the keyspace with redis-cli, which Install makes sure is
// present.
func (d *Dragonfly) Flush(ctx context.Context, ssh *remote.SSHClient) error {
	if _, err := ssh.Execute(ctx, "redis-cli -p 6379 FLUSHALL"); err != nil {
		return fmt.Errorf("flush dragonfly: %w", err)
	}
	return nil
}

// Start launches Dragonfly with one proactor thread per vCPU and
// persistence disabled. --num_shards and --conn_use_incoming_cpu are added
// according to the SetNumShards / SetConnUseIncomingCPU knobs.
func (d *Dragonfly) Start(ctx context.Context, ssh *remote.SSHClient) error {
	// Build the optional flag lines. Each is a full line ending in a
	// backslash continuation so it slots cleanly into the nohup invocation.
	var shardSetup, shardFlag string
	switch {
	case d.numShards > 0:
		shardSetup = fmt.Sprintf("SHARDS=%d\n", d.numShards)
		shardFlag = "  --num_shards=$SHARDS \\\n"
	case d.numShards < 0:
		// Derive on the server, keeping shards off the top 2*NUM_RX_QUEUES
		// CPUs that net_tune.sh reserves for IRQs and connection I/O.
		shardSetup = `IFACE=$(ls -l /sys/class/net/ | grep -v virtual | tail -1 | awk -F'/' '{print $NF}')
NUM_RX_QUEUES=$(ls -1d /sys/class/net/$IFACE/queues/rx-* 2>/dev/null | wc -l)
SHARDS=$(( $(nproc) - 2 * NUM_RX_QUEUES ))
if [ "$NUM_RX_QUEUES" -le 0 ] || [ "$SHARDS" -le 0 ]; then SHARDS=$(nproc); fi
echo "Derived num_shards=$SHARDS (nproc=$(nproc), rx_queues=$NUM_RX_QUEUES)"
`
		shardFlag = "  --num_shards=$SHARDS \\\n"
	}

	connFlag := ""
	if d.connUseIncomingCPU {
		connFlag = "  --conn_use_incoming_cpu \\\n"
	}

	script := fmt.Sprintf(`set -e
THREADS=$(nproc)
%secho "Starting Dragonfly with $THREADS proactor threads"
nohup dragonfly \
  --logtostderr \
  --port 6379 \
  --proactor_threads=$THREADS \
%s%s  --dbfilename= \
  > /tmp/dragonfly.log 2>&1 &
echo $! > /tmp/dragonfly.pid
sleep 2
# Verify it started.
if ! kill -0 $(cat /tmp/dragonfly.pid) 2>/dev/null; then
  echo "ERROR: Dragonfly failed to start"
  cat /tmp/dragonfly.log
  exit 1
fi
echo "Dragonfly started (PID=$(cat /tmp/dragonfly.pid), threads=$THREADS)"
`, shardSetup, shardFlag, connFlag)

	out, err := ssh.Execute(ctx, script)
	if err != nil {
		return fmt.Errorf("start dragonfly: %w\n%s", err, out)
	}
	fmt.Fprintf(os.Stderr, "      %s\n", lastLine(out))

	return waitForPort(ctx, ssh, 6379)
}

func (d *Dragonfly) Stop(ctx context.Context, ssh *remote.SSHClient) error {
	ssh.Execute(ctx, "pkill -f 'dragonfly.*--port' || true")
	time.Sleep(2 * time.Second)
	return nil
}

// waitForPort polls until the engine starts accepting TCP connections on
// port.
func waitForPort(ctx context.Context, ssh *remote.SSHClient, port int) error {
	cmd := fmt.Sprintf(`for i in $(seq 1 30); do
  if nc -z localhost %d 2>/dev/null; then
    echo "Port %d is ready"
    exit 0
  fi
  sleep 1
done
echo "ERROR: port %d not ready after 30s"
exit 1`, port, port, port)

	out, err := ssh.Execute(ctx, cmd)
	if err != nil {
		return fmt.Errorf("wait for port %d: %w\n%s", port, err, out)
	}
	return nil
}

func lastLine(s string) string {
	s = strings.TrimSpace(s)
	lines := strings.Split(s, "\n")
	if len(lines) == 0 {
		return ""
	}
	return lines[len(lines)-1]
}
