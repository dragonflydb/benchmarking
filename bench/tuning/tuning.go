// Package tuning applies host-level network tuning (IRQ/RPS/XPS affinity)
// to a benchmark server. The goal is to let Dragonfly run shards on the
// low CPUs while network I/O stays on the high CPUs.
package tuning

import (
	"context"
	_ "embed"
	"fmt"
	"os"

	"github.com/dragonflydb/benchmarking/remote"
)

// netTuneScript is an embedded copy of the bakery net_tune.sh. It pins the
// NIC IRQs and RPS/XPS steering to the top CPUs, leaving the lower CPUs
// free for Dragonfly shards. The script header is the source of truth.
//
//go:embed net_tune.sh
var netTuneScript string

// TuneServerNetwork uploads and runs the network tuning script on the
// server over SSH. It makes sure ethtool is installed first (the script
// leans on `ethtool -L/-C`), drops the script into /tmp via a heredoc,
// and runs it as root.
//
// The IRQ affinities and /etc/default/irqbalance edits survive reboots,
// so running this once at setup time is enough.
func TuneServerNetwork(ctx context.Context, ssh *remote.SSHClient) error {
	// The script body goes in a quoted heredoc ('NETTUNE_EOF') so the
	// outer shell doesn't expand $VCPUS and friends before net_tune.sh
	// gets to run.
	script := fmt.Sprintf(`set -e
if ! command -v ethtool >/dev/null 2>&1; then
  echo "Installing ethtool..."
  sudo sed -i -E '/^[[:space:]]*(deb|#|$)/!d' /etc/apt/sources.list 2>/dev/null || true
  sudo apt-get update -qq
  sudo apt-get install -y -qq ethtool
fi

cat > /tmp/net_tune.sh <<'NETTUNE_EOF'
%s
NETTUNE_EOF
chmod +x /tmp/net_tune.sh
sudo bash /tmp/net_tune.sh
`, netTuneScript)

	out, err := ssh.Execute(ctx, script)
	if err != nil {
		return fmt.Errorf("network tuning: %w\n%s", err, out)
	}
	fmt.Fprintf(os.Stderr, "      %s\n", lastNonEmptyLine(out))
	return nil
}

func lastNonEmptyLine(s string) string {
	last := ""
	start := 0
	for i := 0; i <= len(s); i++ {
		if i == len(s) || s[i] == '\n' {
			if line := s[start:i]; line != "" {
				last = line
			}
			start = i + 1
		}
	}
	return last
}
