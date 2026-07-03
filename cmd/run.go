package cmd

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/dragonflydb/benchmarking/bench"
	"github.com/dragonflydb/benchmarking/infra"
	"github.com/dragonflydb/benchmarking/remote"
)

// newRunCommand builds `dfbench run`, which benchmarks an existing
// setup. The setup is not torn down afterwards.
func newRunCommand() *cobra.Command {
	var cfg RunConfig
	var id, enginesFlag string

	cmd := &cobra.Command{
		Use:   "run",
		Short: "Run a benchmark against an existing setup",
		Long: `Executes memtier_benchmark against the engines you select on a setup
previously created by 'dfbench setup'. Does not provision or destroy
any AWS resources - setup lifecycle is explicit.

Each invocation writes its artifacts under
~/.dfbench/runs/<setup-id>/benchmarks/<timestamp>/ and appends a record
to the setup's state.json so 'dfbench info' can list past runs.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			if id == "" {
				return fmt.Errorf("--id is required; use 'dfbench list' to see available setups")
			}
			engines, ok := parseEngines(enginesFlag)
			if !ok {
				return fmt.Errorf("invalid --engines value %q: must be comma-separated list of dragonfly,redis,valkey", enginesFlag)
			}
			cfg.Engines = engines
			if cfg.Trials < 1 {
				return fmt.Errorf("--trials must be >= 1, got %d", cfg.Trials)
			}
			if cfg.WarmupRequests < 0 {
				return fmt.Errorf("--warmup-requests must be >= 0, got %d", cfg.WarmupRequests)
			}
			if !ValidOutput[cfg.Output] {
				return fmt.Errorf("invalid --output %q: must be one of table|json|csv", cfg.Output)
			}
			return runStateful(cmd.Context(), id, &cfg)
		},
	}

	f := cmd.Flags()
	f.StringVar(&id, "id", "", "Setup ID previously created by 'dfbench setup' (required)")
	f.StringVar(&enginesFlag, "engines", "dragonfly,redis,valkey", "Comma-separated list of engines to benchmark (must be a subset of the setup's installed engines)")
	f.IntVar(&cfg.MemtierThreads, "memtier-threads", 4, "Number of memtier threads")
	f.StringVar(&cfg.MemtierRatio, "memtier-ratio", "1:10", "SET:GET ratio for memtier")
	f.IntVar(&cfg.MemtierDataSize, "memtier-data-size", 256, "Data size in bytes for memtier")
	f.IntVar(&cfg.MemtierPipeline, "memtier-pipeline", 30, "Pipeline depth for memtier")
	f.IntVar(&cfg.MemtierClients, "memtier-clients", 50, "Number of clients per memtier thread")
	f.IntVar(&cfg.MemtierRequests, "memtier-requests", 1000000, "Total requests per engine")
	f.IntVar(&cfg.WarmupRequests, "warmup-requests", 100000, "Requests for the warmup pass (0 disables)")
	f.BoolVar(&cfg.DistinctClientSeed, "distinct-client-seed", false,
		"Give each memtier client a distinct RNG seed. Wider key space -> lower cache-hit rate and slightly lower throughput (~5-15%), but more representative of multi-tenant workloads. May require a larger --warmup-requests to fully populate the dataset. Default off for backward-compatible results.")
	f.IntVar(&cfg.Trials, "trials", 3, "Number of measured trials per engine (>=1)")
	f.StringVar(&cfg.Output, "output", "table", "Stdout format: table|json|csv (results.json is always written)")

	return cmd
}

func runStateful(ctx context.Context, id string, cfg *RunConfig) error {
	state, err := infra.LoadState(id)
	if err != nil {
		return fmt.Errorf("load setup %q: %w (use 'dfbench list' to see available setups)", id, err)
	}
	if state.Status != infra.StatusReady {
		return fmt.Errorf("setup %q is not ready (status=%q); only a ready setup can be benchmarked", id, state.Status)
	}
	if err := requireEnginesInstalled(state, cfg.Engines); err != nil {
		return err
	}

	runDir, err := infra.RunDir(id)
	if err != nil {
		return err
	}

	lock, err := infra.AcquireLock(runDir)
	if err != nil {
		return err
	}
	defer lock.Release()

	logTo := logWriter(cfg.Output)
	bmID := time.Now().Format("20060102-150405")
	startedAt := time.Now()

	benchmarksDir, err := infra.BenchmarksDir(id)
	if err != nil {
		return err
	}
	bmDir := filepath.Join(benchmarksDir, bmID)
	memtierDir := filepath.Join(bmDir, "memtier")
	if err := os.MkdirAll(memtierDir, 0o755); err != nil {
		return fmt.Errorf("create benchmark dir: %w", err)
	}

	fmt.Fprintln(logTo)
	fmt.Fprintln(logTo, "╔══════════════════════════════════════════════════════╗")
	fmt.Fprintln(logTo, "║                  dfbench run                         ║")
	fmt.Fprintln(logTo, "╚══════════════════════════════════════════════════════╝")
	fmt.Fprintln(logTo)
	fmt.Fprintf(logTo, "  Setup:        %s\n", id)
	fmt.Fprintf(logTo, "  Benchmark ID: %s\n", bmID)
	fmt.Fprintf(logTo, "  Engines:      %s\n", strings.Join(cfg.Engines, ", "))
	fmt.Fprintf(logTo, "  Server:       %s (%s) %s\n", state.Server.InstanceType, state.Server.Arch, state.Server.PublicIP)
	fmt.Fprintf(logTo, "  Client:       %s (%s) %s\n", state.Client.InstanceType, state.Client.Arch, state.Client.PublicIP)
	fmt.Fprintf(logTo, "  Trials:       %d (warmup=%d requests)\n", cfg.Trials, cfg.WarmupRequests)
	fmt.Fprintf(logTo, "  Memtier:      threads=%d clients=%d requests=%d ratio=%s data-size=%d pipeline=%d distinct-seed=%t\n",
		cfg.MemtierThreads, cfg.MemtierClients, cfg.MemtierRequests, cfg.MemtierRatio, cfg.MemtierDataSize, cfg.MemtierPipeline, cfg.DistinctClientSeed)
	fmt.Fprintln(logTo)

	state.Status = infra.StatusBenchmarking
	state.Save()

	bmRecord := infra.BenchmarkRun{
		ID:        bmID,
		StartedAt: startedAt,
		Status:    "running",
		Engines:   cfg.Engines,
		Trials:    cfg.Trials,
	}

	// Restore status to ready on any exit so the setup stays usable.
	defer func() {
		state.Status = infra.StatusReady
		state.Save()
	}()

	serverSSH := remote.NewSSHClient(state.SSH.PrivateKeyPath, state.Server.PublicIP, state.SSH.User)
	clientSSH := remote.NewSSHClient(state.SSH.PrivateKeyPath, state.Client.PublicIP, state.SSH.User)
	defer serverSSH.Close()
	defer clientSSH.Close()

	fmt.Fprintln(logTo, "[1/2] Checking SSH connectivity...")
	if err := serverSSH.WaitForReady(ctx, 30*time.Second); err != nil {
		bmRecord.Status = "failed"
		state.Benchmarks = append(state.Benchmarks, bmRecord)
		return fmt.Errorf("server SSH: %w", err)
	}
	if err := clientSSH.WaitForReady(ctx, 30*time.Second); err != nil {
		bmRecord.Status = "failed"
		state.Benchmarks = append(state.Benchmarks, bmRecord)
		return fmt.Errorf("client SSH: %w", err)
	}

	fmt.Fprintf(logTo, "[2/2] Running benchmarks (%d engines x %d trials)...\n", len(cfg.Engines), cfg.Trials)

	// Engines were pre-installed by setup, so skip Install and pass the
	// recorded versions; eng.Version() is only populated by Install.
	preinstalled := make(map[string]string, len(state.Engines))
	for _, e := range state.Engines {
		preinstalled[e.Name] = e.Version
	}
	aggregates, runErr := runEnginesLoopEx(ctx, logTo, cfg, cfg.Engines, state.Server.PrivateIP, serverSSH, clientSSH, memtierDir, true, preinstalled)
	if runErr != nil {
		bmRecord.Status = "failed"
		bmRecord.CompletedAt = time.Now()
		state.Benchmarks = append(state.Benchmarks, bmRecord)
		return runErr
	}

	runResults := &bench.RunResults{
		RunID:          bmID,
		CreatedAt:      startedAt,
		CompletedAt:    time.Now(),
		Status:         "completed",
		Region:         state.Config.Region,
		AWSAccount:     state.AWSAccount,
		ServerInstance: state.Server.InstanceType,
		ClientInstance: state.Client.InstanceType,
		Memtier: bench.MemtierMetadata{
			Threads:            cfg.MemtierThreads,
			Clients:            cfg.MemtierClients,
			Requests:           cfg.MemtierRequests,
			Ratio:              cfg.MemtierRatio,
			DataSize:           cfg.MemtierDataSize,
			Pipeline:           cfg.MemtierPipeline,
			DistinctClientSeed: cfg.DistinctClientSeed,
		},
		WarmupRequests: cfg.WarmupRequests,
		Trials:         cfg.Trials,
		Engines:        aggregates,
	}

	resultsPath := filepath.Join(bmDir, "results.json")
	if f, err := os.Create(resultsPath); err != nil {
		fmt.Fprintf(logTo, "  Warning: open results.json: %v\n", err)
	} else {
		if werr := bench.WriteJSON(f, runResults); werr != nil {
			fmt.Fprintf(logTo, "  Warning: write results.json: %v\n", werr)
		}
		f.Close()
	}

	writeRunConfig(bmDir, id, bmID, cfg)

	bmRecord.CompletedAt = time.Now()
	bmRecord.Status = "completed"
	// Stored relative to the setup dir so the record survives moving
	// ~/.dfbench between machines.
	bmRecord.ResultsPath = filepath.Join("benchmarks", bmID, "results.json")
	state.Benchmarks = append(state.Benchmarks, bmRecord)

	emitResults(cfg.Output, runResults, aggregates, logTo)
	fmt.Fprintf(logTo, "  Results: %s\n", resultsPath)
	fmt.Fprintln(logTo)
	fmt.Fprintf(logTo, "  Setup %q is still running. Destroy with: dfbench destroy --id %s\n", id, id)

	return nil
}

// requireEnginesInstalled verifies that every requested engine was
// pre-installed during setup. Installing here would mutate a ready
// setup behind the user's back, so it is an error instead.
func requireEnginesInstalled(state *infra.SetupState, requested []string) error {
	installed := make(map[string]bool, len(state.Engines))
	for _, e := range state.Engines {
		if e.Installed {
			installed[e.Name] = true
		}
	}
	// Legacy setups have no Engines recorded; let them through.
	if len(installed) == 0 {
		return nil
	}
	var missing []string
	for _, want := range requested {
		if !installed[want] {
			missing = append(missing, want)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("engines %v are not installed on setup; re-run `dfbench setup --id %s --engines %s,...` or drop them from --engines",
			missing, state.ID, strings.Join(requested, ","))
	}
	return nil
}

// writeRunConfig saves the flags used so each benchmark directory is
// self-describing. Best-effort.
func writeRunConfig(bmDir, setupID, bmID string, cfg *RunConfig) {
	path := filepath.Join(bmDir, "config.json")
	payload := struct {
		SetupID            string   `json:"setup_id"`
		BenchmarkID        string   `json:"benchmark_id"`
		Engines            []string `json:"engines"`
		Trials             int      `json:"trials"`
		WarmupRequests     int      `json:"warmup_requests"`
		MemtierThreads     int      `json:"memtier_threads"`
		MemtierClients     int      `json:"memtier_clients"`
		MemtierRequests    int      `json:"memtier_requests"`
		MemtierRatio       string   `json:"memtier_ratio"`
		MemtierDataSize    int      `json:"memtier_data_size"`
		MemtierPipeline    int      `json:"memtier_pipeline"`
		DistinctClientSeed bool     `json:"distinct_client_seed"`
	}{
		SetupID:            setupID,
		BenchmarkID:        bmID,
		Engines:            cfg.Engines,
		Trials:             cfg.Trials,
		WarmupRequests:     cfg.WarmupRequests,
		MemtierThreads:     cfg.MemtierThreads,
		MemtierClients:     cfg.MemtierClients,
		MemtierRequests:    cfg.MemtierRequests,
		MemtierRatio:       cfg.MemtierRatio,
		MemtierDataSize:    cfg.MemtierDataSize,
		MemtierPipeline:    cfg.MemtierPipeline,
		DistinctClientSeed: cfg.DistinctClientSeed,
	}
	f, err := os.Create(path)
	if err != nil {
		return
	}
	defer f.Close()
	enc := json.NewEncoder(f)
	enc.SetIndent("", "  ")
	_ = enc.Encode(payload)
}
