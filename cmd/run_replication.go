package cmd

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/dragonflydb/benchmarking/bench/replication"
	"github.com/dragonflydb/benchmarking/infra"
)

// newRunReplicationCommand builds `dfbench run-replication`. It is a
// separate command rather than an extension of `dfbench run` so the
// memtier flow keeps its flat flag surface.
func newRunReplicationCommand() *cobra.Command {
	var (
		id           string
		casesFlag    string
		testTime     int
		preloadKeys  int
		valueSize    int
		ratio        string
		masterFlags  string
		replicaFlags string
		dflyRef      string
		outputDir    string
	)

	cmd := &cobra.Command{
		Use:   "run-replication",
		Short: "Run the master-replica replication benchmark scenario",
		Long: `Runs dfly_bench against a Dragonfly master-replica pair provisioned
by 'dfbench setup --replicas >= 1'. For each QPS level in --cases:

  1. Start Dragonfly on the server as master.
  2. Preload the configured number of keys at the given value size.
  3. Start Dragonfly on the replica (--replicaof server:6379) and wait
     for the "Transitioned into stable sync" log marker.
  4. Drive sustained load from the client for --test-time seconds,
     capturing RPS + p99 latency every second.
  5. FLUSHALL and tear down both processes.

Results are written both as a native results.json and as the upstream
playground benchmark_results.csv so its compare.py drops in unchanged.
No changes are made to the existing 'dfbench run' memtier flow.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			if id == "" {
				return fmt.Errorf("--id is required; use 'dfbench list' to see available setups")
			}
			cases, err := replication.ParseCases(casesFlag)
			if err != nil {
				return fmt.Errorf("invalid --cases: %w", err)
			}
			if testTime <= 0 {
				return fmt.Errorf("--test-time must be > 0 seconds, got %d", testTime)
			}
			if preloadKeys <= 0 {
				return fmt.Errorf("--preload-keys must be > 0, got %d", preloadKeys)
			}
			if valueSize <= 0 {
				return fmt.Errorf("--value-size must be > 0, got %d", valueSize)
			}
			normRatio, err := replication.ValidateRatio(ratio)
			if err != nil {
				return fmt.Errorf("invalid --ratio: %w", err)
			}

			cfg := &replication.ReplicationConfig{
				SetupID:      id,
				Cases:        cases,
				TestTime:     time.Duration(testTime) * time.Second,
				PreloadKeys:  preloadKeys,
				ValueSize:    valueSize,
				Ratio:        normRatio,
				MasterFlags:  splitFlags(masterFlags),
				ReplicaFlags: splitFlags(replicaFlags),
				DflyRef:      dflyRef,
				OutputDir:    outputDir,
			}
			return runReplication(cmd.Context(), cfg)
		},
	}

	f := cmd.Flags()
	f.StringVar(&id, "id", "", "Setup ID previously created by 'dfbench setup --replicas >= 1' (required)")
	f.StringVar(&casesFlag, "cases", "",
		"Comma-separated QPS levels, e.g. 'qps=100000,qps=80000,maxload'. Empty uses the upstream playground's five defaults.")
	f.IntVar(&testTime, "test-time", 60, "Seconds of sustained load per case")
	f.IntVar(&preloadKeys, "preload-keys", 1_000_000, "Keys to write during the preload phase")
	f.IntVar(&valueSize, "value-size", 256, "Value size in bytes for both preload and load phases")
	f.StringVar(&ratio, "ratio", replication.DefaultRatio,
		"SET:GET ratio for the load phase, e.g. '1:1' (default) or '1:0' to reproduce the upstream playground SET-only workload. "+
			"Preload is always 1:0 by definition.")
	f.StringVar(&masterFlags, "master-flags", "",
		"Extra flags appended to the master Dragonfly process (space-separated)")
	f.StringVar(&replicaFlags, "replica-flags", "",
		"Extra flags appended to the replica Dragonfly process, e.g. '--replication_stream_compression=zstd'")
	f.StringVar(&dflyRef, "dfly-ref", "main",
		"Git ref (branch/tag/sha) of dragonflydb/dragonfly used when building dfly_bench on the client")
	f.StringVar(&outputDir, "output-dir", "",
		"Where to write results.json + benchmark_results.csv. Default ~/.dfbench/runs/<id>/replications/<ts>/")

	return cmd
}

// runReplication wraps replication.Run with state locking, status
// transitions, and output-dir defaulting.
func runReplication(ctx context.Context, cfg *replication.ReplicationConfig) error {
	state, err := infra.LoadState(cfg.SetupID)
	if err != nil {
		return fmt.Errorf("load setup %q: %w (use 'dfbench list' to see available setups)", cfg.SetupID, err)
	}
	if state.Status != infra.StatusReady {
		return fmt.Errorf("setup %q is not ready (status=%q); only a ready setup can be benchmarked", cfg.SetupID, state.Status)
	}
	if len(state.Replicas) == 0 {
		return fmt.Errorf("setup %q has no replicas; re-run 'dfbench setup --replicas 1' to provision one", cfg.SetupID)
	}

	runDir, err := infra.RunDir(cfg.SetupID)
	if err != nil {
		return err
	}
	lock, err := infra.AcquireLock(runDir)
	if err != nil {
		return err
	}
	defer lock.Release()

	if cfg.OutputDir == "" {
		ts := time.Now().UTC().Format("20060102-150405")
		cfg.OutputDir = filepath.Join(runDir, "replications", ts)
	}

	// Mark the setup as benchmarking so a concurrent destroy sees an
	// unambiguous state; restore ready on exit.
	state.Status = infra.StatusBenchmarking
	_ = state.Save()
	defer func() {
		state.Status = infra.StatusReady
		_ = state.Save()
	}()

	// Catch SIGINT/SIGTERM so the defer above runs; otherwise an
	// interrupted run leaves state.json stuck at "benchmarking".
	ctx, stopSignals := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stopSignals()

	logTo := os.Stderr

	fmt.Fprintln(logTo)
	fmt.Fprintln(logTo, "╔══════════════════════════════════════════════════════╗")
	fmt.Fprintln(logTo, "║              dfbench run-replication                 ║")
	fmt.Fprintln(logTo, "╚══════════════════════════════════════════════════════╝")
	fmt.Fprintln(logTo)
	fmt.Fprintf(logTo, "  Setup:         %s\n", cfg.SetupID)
	fmt.Fprintf(logTo, "  Master:        %s (%s)\n", state.Server.InstanceType, state.Server.PrivateIP)
	fmt.Fprintf(logTo, "  Replica:       %s (%s)\n", state.Replicas[0].InstanceType, state.Replicas[0].PrivateIP)
	fmt.Fprintf(logTo, "  Client:        %s (%s)\n", state.Client.InstanceType, state.Client.PublicIP)
	fmt.Fprintf(logTo, "  Cases:         %s\n", caseNames(cfg.Cases))
	fmt.Fprintf(logTo, "  Test time:     %s per case\n", cfg.TestTime)
	fmt.Fprintf(logTo, "  Preload keys:  %d (value size=%d bytes)\n", cfg.PreloadKeys, cfg.ValueSize)
	fmt.Fprintf(logTo, "  Load ratio:    %s (SET:GET)\n", cfg.Ratio)
	fmt.Fprintf(logTo, "  Master flags:  %s\n", replication.StringifyFlags(cfg.MasterFlags))
	fmt.Fprintf(logTo, "  Replica flags: %s\n", replication.StringifyFlags(cfg.ReplicaFlags))
	fmt.Fprintf(logTo, "  dfly-ref:      %s\n", cfg.DflyRef)
	fmt.Fprintf(logTo, "  Output dir:    %s\n", cfg.OutputDir)
	fmt.Fprintln(logTo)

	results, runErr := replication.Run(ctx, state, cfg, logTo)
	if runErr != nil {
		return runErr
	}

	fmt.Fprintln(logTo)
	fmt.Fprintf(logTo, "  %d case(s) completed.\n", len(results.Cases))
	fmt.Fprintf(logTo, "  Compare runs with: dfbench compare <baseline.json> %s/results.json\n", cfg.OutputDir)
	return nil
}

func splitFlags(raw string) []string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	fields := strings.Fields(raw)
	return fields
}

func caseNames(cs []replication.Case) string {
	names := make([]string, 0, len(cs))
	for _, c := range cs {
		names = append(names, c.Name)
	}
	return strings.Join(names, ", ")
}
