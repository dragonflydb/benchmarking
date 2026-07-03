package cmd

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/dragonflydb/benchmarking/infra"
	"github.com/dragonflydb/benchmarking/pricing"
)

// newInfoCommand builds `dfbench info`. All output comes from the local
// state file; no AWS calls are made.
func newInfoCommand() *cobra.Command {
	var id string

	cmd := &cobra.Command{
		Use:   "info",
		Short: "Show details about a setup",
		Long: `Prints the setup's current status, instance IPs, SSH commands, installed
engines, and past benchmark runs. Reads state from ~/.dfbench/runs/<id>/
so it returns instantly without contacting AWS.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			if id == "" {
				return fmt.Errorf("--id is required; use 'dfbench list' to see available setups")
			}
			state, err := infra.LoadState(id)
			if err != nil {
				return fmt.Errorf("load setup %q: %w", id, err)
			}
			return printSetupInfo(os.Stdout, state)
		},
	}

	cmd.Flags().StringVar(&id, "id", "", "Setup ID (required)")
	return cmd
}

func printSetupInfo(w io.Writer, s *infra.SetupState) error {
	fmt.Fprintf(w, "Setup: %s\n", s.ID)
	fmt.Fprintf(w, "  Status:       %s\n", s.Status)
	fmt.Fprintf(w, "  Created:      %s (%s ago)\n",
		s.CreatedAt.UTC().Format(time.RFC3339),
		humanizeDuration(time.Since(s.CreatedAt)))
	if !s.UpdatedAt.IsZero() {
		fmt.Fprintf(w, "  Updated:      %s\n", s.UpdatedAt.UTC().Format(time.RFC3339))
	}
	fmt.Fprintf(w, "  Region:       %s\n", s.Config.Region)
	if s.StackName != "" {
		fmt.Fprintf(w, "  Stack:        %s\n", s.StackName)
	}
	if s.AWSAccount != "" {
		fmt.Fprintf(w, "  AWS Account:  %s\n", s.AWSAccount)
	}
	fmt.Fprintln(w)

	fmt.Fprintln(w, "Instances:")
	printInstance(w, "server", s.Server, s.Config.Region)
	printInstance(w, "client", s.Client, s.Config.Region)
	for i, r := range s.Replicas {
		printInstance(w, fmt.Sprintf("replica-%d", i), r, s.Config.Region)
	}

	// Estimated running cost, shown only when all instance types have
	// known pricing.
	srvP, srvOk := pricing.PerHour(s.Server.InstanceType, s.Config.Region)
	cliP, cliOk := pricing.PerHour(s.Client.InstanceType, s.Config.Region)
	allKnown := srvOk && cliOk
	replicaTotal := 0.0
	for _, r := range s.Replicas {
		rp, ok := pricing.PerHour(r.InstanceType, s.Config.Region)
		if !ok {
			allKnown = false
			break
		}
		replicaTotal += rp
	}
	if allKnown {
		hourly := srvP + cliP + replicaTotal
		runningFor := time.Since(s.CreatedAt)
		fmt.Fprintf(w, "  Est. cost:    $%.3f/hr  (running ~%s -> ~$%.2f so far)\n",
			hourly, humanizeDuration(runningFor), hourly*runningFor.Hours())
	}
	fmt.Fprintln(w)

	fmt.Fprintln(w, "SSH:")
	if s.SSH.PrivateKeyPath != "" {
		fmt.Fprintf(w, "  Key:    %s\n", s.SSH.PrivateKeyPath)
		if s.Server.PublicIP != "" {
			fmt.Fprintf(w, "  Server: ssh -i %s %s@%s\n", s.SSH.PrivateKeyPath, s.SSH.User, s.Server.PublicIP)
		}
		if s.Client.PublicIP != "" {
			fmt.Fprintf(w, "  Client: ssh -i %s %s@%s\n", s.SSH.PrivateKeyPath, s.SSH.User, s.Client.PublicIP)
		}
		for i, r := range s.Replicas {
			if r.PublicIP != "" {
				fmt.Fprintf(w, "  Replica-%d: ssh -i %s %s@%s\n", i, s.SSH.PrivateKeyPath, s.SSH.User, r.PublicIP)
			}
		}
	} else {
		fmt.Fprintln(w, "  (no SSH key recorded)")
	}
	fmt.Fprintln(w)

	if len(s.Engines) > 0 {
		fmt.Fprintln(w, "Engines (pre-installed on server):")
		tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
		fmt.Fprintln(tw, "  NAME\tVERSION\tSTATUS")
		for _, e := range s.Engines {
			status := "installed"
			if !e.Installed {
				status = "missing"
			}
			fmt.Fprintf(tw, "  %s\t%s\t%s\n", e.Name, orNA(e.Version), status)
		}
		tw.Flush()
		fmt.Fprintln(w)
	}

	if len(s.Benchmarks) > 0 {
		fmt.Fprintln(w, "Benchmarks run against this setup:")
		tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
		fmt.Fprintln(tw, "  ID\tSTATUS\tENGINES\tTRIALS\tRESULTS")
		for _, b := range s.Benchmarks {
			results := b.ResultsPath
			if results == "" {
				results = "-"
			}
			fmt.Fprintf(tw, "  %s\t%s\t%s\t%d\t%s\n",
				b.ID, b.Status, joinEngines(b.Engines), b.Trials, results)
		}
		tw.Flush()
		fmt.Fprintln(w)
	}

	fmt.Fprintln(w, "Next steps:")
	switch s.Status {
	case infra.StatusReady:
		fmt.Fprintf(w, "  dfbench run     --id %s --engines %s\n", s.ID, availableEngines(s))
		fmt.Fprintf(w, "  dfbench ssh     --id %s --target server\n", s.ID)
		fmt.Fprintf(w, "  dfbench destroy --id %s\n", s.ID)
	case infra.StatusDestroyed:
		fmt.Fprintln(w, "  (setup is already destroyed; state file kept for audit)")
	case infra.StatusFailed:
		fmt.Fprintf(w, "  dfbench destroy --id %s  # clean up partial resources\n", s.ID)
	default:
		fmt.Fprintf(w, "  dfbench info    --id %s  # re-run once status=ready\n", s.ID)
	}

	runDir, err := infra.RunDir(s.ID)
	if err == nil {
		fmt.Fprintln(w)
		fmt.Fprintf(w, "Local artifacts: %s\n", runDir)
		if _, err := os.Stat(filepath.Join(runDir, "stack.yaml")); err == nil {
			fmt.Fprintf(w, "  Template:  %s\n", filepath.Join(runDir, "stack.yaml"))
		}
	}

	return nil
}

func printInstance(w io.Writer, label string, i infra.InstanceInfo, region string) {
	if i.InstanceType == "" && i.PublicIP == "" {
		return
	}
	fmt.Fprintf(w, "  %-7s %s %s   public=%s  private=%s\n",
		label+":", orNA(i.InstanceType), orNA(i.Arch), orNA(i.PublicIP), orNA(i.PrivateIP))
	_ = region
}

func orNA(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

func joinEngines(s []string) string {
	if len(s) == 0 {
		return "-"
	}
	out := ""
	for i, e := range s {
		if i > 0 {
			out += ","
		}
		out += e
	}
	return out
}

func availableEngines(s *infra.SetupState) string {
	if len(s.Engines) == 0 {
		return "dragonfly,redis,valkey"
	}
	out := ""
	for i, e := range s.Engines {
		if !e.Installed {
			continue
		}
		if i > 0 && out != "" {
			out += ","
		}
		out += e.Name
	}
	if out == "" {
		return "dragonfly,redis,valkey"
	}
	return out
}

// humanizeDuration formats a duration compactly, e.g. "7m", "2h14m", "3d4h".
func humanizeDuration(d time.Duration) string {
	if d < 0 {
		d = -d
	}
	days := int(d.Hours()) / 24
	hours := int(d.Hours()) % 24
	mins := int(d.Minutes()) % 60
	secs := int(d.Seconds()) % 60

	switch {
	case days > 0:
		return fmt.Sprintf("%dd%dh", days, hours)
	case hours > 0:
		return fmt.Sprintf("%dh%dm", hours, mins)
	case mins > 0:
		return fmt.Sprintf("%dm", mins)
	default:
		return fmt.Sprintf("%ds", secs)
	}
}
