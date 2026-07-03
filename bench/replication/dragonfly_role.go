package replication

import (
	"fmt"
	"strings"
)

// BuildMasterStartCmd returns the shell script that starts a Dragonfly
// master on the server instance. Extra flags are appended verbatim.
func BuildMasterStartCmd(extraFlags []string) string {
	return buildStartCmd("master", "dragonfly-master", 6379, extraFlags)
}

// BuildReplicaStartCmd returns the shell script that starts a Dragonfly
// replica pointed at masterHost:6379, logging to /tmp/dragonfly-replica.log.
// --replicaof takes a single "host:port" value; Dragonfly rejects it if the
// colon is missing.
func BuildReplicaStartCmd(masterHost string, extraFlags []string) string {
	// --replicaof goes first so the user's extra flags can't shadow it.
	flags := append([]string{fmt.Sprintf("--replicaof=%s:6379", masterHost)}, extraFlags...)
	return buildStartCmd("replica", "dragonfly-replica", 6379, flags)
}

// buildStartCmd renders the shell script that starts a Dragonfly process
// under nohup and verifies it stays up.
func buildStartCmd(role, nameTag string, port int, extraFlags []string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "set -e\n")
	fmt.Fprintf(&b, "THREADS=$(nproc)\n")
	fmt.Fprintf(&b, "echo \"Starting Dragonfly %s with $THREADS proactor threads\"\n", role)
	// pkill -x matches the process name exactly; -f would match this
	// script's own text in the shell's cmdline and kill the shell.
	fmt.Fprintf(&b, "pkill -x dragonfly 2>/dev/null || true\n")
	fmt.Fprintf(&b, "sleep 1\n")
	fmt.Fprintf(&b, "nohup dragonfly \\\n")
	fmt.Fprintf(&b, "  --logtostderr \\\n")
	fmt.Fprintf(&b, "  --port %d \\\n", port)
	fmt.Fprintf(&b, "  --proactor_threads=$THREADS \\\n")
	fmt.Fprintf(&b, "  --dbfilename= \\\n")
	for _, f := range extraFlags {
		fmt.Fprintf(&b, "  %s \\\n", f)
	}
	fmt.Fprintf(&b, "  > /tmp/%s.log 2>&1 &\n", nameTag)
	fmt.Fprintf(&b, "echo $! > /tmp/%s.pid\n", nameTag)
	fmt.Fprintf(&b, "sleep 2\n")
	fmt.Fprintf(&b, "if ! kill -0 $(cat /tmp/%s.pid) 2>/dev/null; then\n", nameTag)
	fmt.Fprintf(&b, "  echo \"ERROR: Dragonfly %s failed to start\"\n", role)
	fmt.Fprintf(&b, "  cat /tmp/%s.log\n", nameTag)
	fmt.Fprintf(&b, "  exit 1\n")
	fmt.Fprintf(&b, "fi\n")
	fmt.Fprintf(&b, "echo \"Dragonfly %s started (PID=$(cat /tmp/%s.pid))\"\n", role, nameTag)
	return b.String()
}

// BuildStopCmd returns a shell script that kills the Dragonfly process by
// its pid file. Missing pid files and already-dead processes are not errors.
func BuildStopCmd(nameTag string) string {
	// pkill -x avoids the self-kill hazard described in buildStartCmd.
	return fmt.Sprintf(`if [ -f /tmp/%s.pid ]; then
  kill $(cat /tmp/%s.pid) 2>/dev/null || true
  rm -f /tmp/%s.pid
fi
pkill -x dragonfly 2>/dev/null || true
`, nameTag, nameTag, nameTag)
}
