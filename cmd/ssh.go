package cmd

import (
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/dragonflydb/benchmarking/infra"
)

// newSSHCommand builds `dfbench ssh`, which execs ssh into an instance
// of a setup using the key path and IP from the state file.
func newSSHCommand() *cobra.Command {
	var (
		id     string
		target string
		print  bool
	)

	cmd := &cobra.Command{
		Use:   "ssh",
		Short: "SSH into the server or client EC2 of a setup",
		Long: `Replaces the current process with an interactive ssh session on the
chosen target (server or client). The SSH key path is taken from the
setup's state file; no arguments are required beyond --id and --target.

With --print the command is printed instead of executed.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			if id == "" {
				return fmt.Errorf("--id is required")
			}
			state, err := infra.LoadState(id)
			if err != nil {
				return fmt.Errorf("load setup %q: %w", id, err)
			}
			ip, err := resolveSSHTarget(state, target)
			if err != nil {
				return err
			}
			if ip == "" {
				return fmt.Errorf("setup %q has no %s public IP (status=%s)", id, target, state.Status)
			}
			if state.SSH.PrivateKeyPath == "" {
				return fmt.Errorf("setup %q has no SSH key path recorded", id)
			}
			if state.SSH.User == "" {
				state.SSH.User = "ubuntu"
			}

			sshArgs := []string{
				"-i", state.SSH.PrivateKeyPath,
				// Ephemeral EC2 host keys would pollute known_hosts;
				// the IP comes from the stack dfbench created.
				"-o", "StrictHostKeyChecking=no",
				"-o", "UserKnownHostsFile=/dev/null",
				"-o", "LogLevel=ERROR",
				fmt.Sprintf("%s@%s", state.SSH.User, ip),
			}

			if print {
				fmt.Printf("ssh %s\n", shellJoin(sshArgs))
				return nil
			}

			sshBin, err := exec.LookPath("ssh")
			if err != nil {
				return fmt.Errorf("ssh binary not found on PATH: %w", err)
			}
			// Exec replaces dfbench with ssh; on success it does not
			// return.
			return syscall.Exec(sshBin, append([]string{"ssh"}, sshArgs...), os.Environ())
		},
	}

	f := cmd.Flags()
	f.StringVar(&id, "id", "", "Setup ID (required)")
	f.StringVar(&target, "target", "server", "Which instance to SSH into: server | client | replica-N (N is 0-based)")
	f.BoolVar(&print, "print", false, "Print the ssh command instead of executing it")

	return cmd
}

// resolveSSHTarget maps "server", "client", or "replica-N" to the
// public IP recorded in the setup state.
func resolveSSHTarget(state *infra.SetupState, target string) (string, error) {
	switch target {
	case "server":
		return state.Server.PublicIP, nil
	case "client":
		return state.Client.PublicIP, nil
	}
	if strings.HasPrefix(target, "replica-") {
		idxStr := strings.TrimPrefix(target, "replica-")
		idx, err := strconv.Atoi(idxStr)
		if err != nil {
			return "", fmt.Errorf("invalid replica target %q: %w", target, err)
		}
		if idx < 0 || idx >= len(state.Replicas) {
			return "", fmt.Errorf("replica index %d out of range (setup has %d replica(s))", idx, len(state.Replicas))
		}
		return state.Replicas[idx].PublicIP, nil
	}
	return "", fmt.Errorf("--target must be 'server', 'client', or 'replica-N', got %q", target)
}

// shellJoin quotes args so the result can be copy-pasted into a POSIX
// shell.
func shellJoin(args []string) string {
	var b strings.Builder
	for i, a := range args {
		if i > 0 {
			b.WriteByte(' ')
		}
		if needsQuoting(a) {
			b.WriteByte('\'')
			b.WriteString(strings.ReplaceAll(a, "'", `'\''`))
			b.WriteByte('\'')
		} else {
			b.WriteString(a)
		}
	}
	return b.String()
}

func needsQuoting(s string) bool {
	if s == "" {
		return true
	}
	for _, r := range s {
		if r == ' ' || r == '\t' || r == '\'' || r == '"' || r == '$' || r == '`' {
			return true
		}
	}
	return false
}
