package cmd

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/dragonflydb/benchmarking/bench/commands"
	"github.com/dragonflydb/benchmarking/infra"
)

// newRunCommandsDflyCommand builds `dfbench run-commands-dfly`, the
// dfly_bench counterpart to run-commands. It drives the same per-command
// flush/preload/warmup/trials cycle but with Dragonfly's own load
// generator, so the two tools can be compared on identical workloads. The
// existing memtier run-commands flow is untouched.
func newRunCommandsDflyCommand() *cobra.Command {
	var (
		id           string
		enginesFlag  string
		commandFlag  string
		threads      int
		conns        int
		pipeline     int
		dataSize     int
		keyMaximum   int
		keyDist      string
		qps          int
		testTime     int
		warmupTime   int
		trials       int
		dflyBenchRef string
		output       string

		// Custom command spec (alternative to --command; see spec.go).
		commandTemplate   string
		commandName       string
		commandMutates    bool
		commandDrains     bool
		preloadTemplate   string
		preloadItems      int
		commandKeyMaximum int

		// Dragonfly-specific server tuning (identical to run-commands).
		dflyNumShards    int
		dflyConnIncoming bool
		dflyVersion      string
		redisIOThreads   int
		valkeyIOThreads  int
		redisPinNetwork  bool
		valkeyPinNetwork bool
	)

	cmd := &cobra.Command{
		Use:   "run-commands-dfly",
		Short: "Benchmark a single Redis command with dfly_bench against an existing setup",
		Long: `Runs a dedicated dfly_bench pass for one Redis command (SET, GET,
INCR, LPUSH, ...) against every selected engine, mirroring the memtier
'dfbench run-commands' flow but using Dragonfly's own load generator.

dfly_bench uses its own key prefix (--key_prefix, default "key:"), so
read commands (GET, ...) are preloaded by dfly_bench itself rather than
memtier. For each engine:

  1. FLUSHALL, then preload the keyspace with dfly_bench if the command
     reads existing data.
  2. Optional time-boxed warmup pass (results discarded).
  3. --trials measured trials of --test-time seconds each.

Results use the same schema as run-commands (tagged tool="dfly_bench")
and land under ~/.dfbench/runs/<id>/commands/<timestamp>/, so a memtier
file and a dfly_bench file for the same command diff with 'dfbench
compare'.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			if id == "" {
				return fmt.Errorf("--id is required; use 'dfbench list' to see available setups")
			}
			engines, ok := parseEngines(enginesFlag)
			if !ok {
				return fmt.Errorf("invalid --engines value %q: must be comma-separated list of dragonfly,redis,valkey", enginesFlag)
			}
			// No KeyPattern here: dfly_bench drives the measured distribution
			// via --dfly-bench-key-dist, not memtier's key pattern. BuildCustom
			// defaults the (unused) spec KeyPattern to R.
			spec, err := resolveCommandSpec(cmd.Flags(), commandFlag, commands.CustomSpecInput{
				Name:            commandName,
				Template:        commandTemplate,
				Mutates:         commandMutates,
				Drains:          commandDrains,
				PreloadTemplate: preloadTemplate,
				PreloadItems:    preloadItems,
				KeyMaximum:      commandKeyMaximum,
			})
			if err != nil {
				return err
			}
			if trials < 1 {
				return fmt.Errorf("--trials must be >= 1, got %d", trials)
			}
			if testTime <= 0 {
				return fmt.Errorf("--test-time must be > 0 seconds, got %d", testTime)
			}
			if warmupTime < 0 {
				return fmt.Errorf("--warmup-time must be >= 0 seconds, got %d", warmupTime)
			}
			if keyMaximum <= 0 {
				return fmt.Errorf("--key-maximum must be > 0, got %d", keyMaximum)
			}
			if slices.Contains(engines, "dragonfly") && !cmd.Flags().Changed("dragonfly_num_shards") {
				return fmt.Errorf("--dragonfly_num_shards is required when benchmarking dragonfly; " +
					"pass an explicit value (-1 auto-derives VCPUS - 2*NUM_RX_QUEUES on the server, 0 uses Dragonfly's default, >0 sets it explicitly)")
			}
			tuning, err := resolveEngineTuning(cmd.Flags())
			if err != nil {
				return err
			}
			if !ValidOutput[output] {
				return fmt.Errorf("invalid --output %q: must be one of table|json|csv", output)
			}

			cfg := &commands.Config{
				SetupID:            id,
				Command:            spec,
				Engines:            engines,
				Threads:            threads,
				Clients:            conns,
				Pipeline:           pipeline,
				DataSize:           dataSize,
				KeyMaximum:         keyMaximum,
				KeyDist:            keyDist,
				QPS:                qps,
				TestTime:           testTime,
				WarmupTime:         warmupTime,
				Trials:             trials,
				DflyBenchRef:       dflyBenchRef,
				IOThreads:          map[string]int{"redis": tuning.redisIO, "valkey": tuning.valkeyIO},
				NumShards:          tuning.numShards,
				ConnUseIncomingCPU: tuning.connIncoming,
				PinNetwork:         map[string]bool{"redis": tuning.redisPin, "valkey": tuning.valkeyPin},
				DflyVersion:        tuning.version,
			}
			return runCommandsDfly(cmd.Context(), cfg, output)
		},
	}

	f := cmd.Flags()
	f.StringVar(&id, "id", "", "Setup ID previously created by 'dfbench setup' (required)")
	f.StringVar(&enginesFlag, "engines", "dragonfly",
		"Comma-separated list of engines to benchmark (must be a subset of the setup's installed engines)")
	f.StringVar(&commandFlag, "command", "",
		"Command to benchmark, one of: "+strings.Join(commands.SupportedNames(), ",")+
			". Not required when --command-template is given.")

	// Custom command spec: define a command not in the built-in registry.
	// Mutually exclusive with --command.
	f.StringVar(&commandTemplate, "command-template", "",
		"Custom command in dfly_bench arbitrary-command form, e.g. \"SETEX __key__ 3600 __data__\". "+
			"Fills __key__/__data__ like the built-in commands. Mutually exclusive with --command.")
	f.StringVar(&commandName, "command-name", "",
		"Label for the custom command (defaults to the first word of --command-template); used in output files and results.")
	f.BoolVar(&commandMutates, "command-mutates", false,
		"Mark the custom command as mutating the keyspace: flush + re-preload before every trial.")
	f.BoolVar(&commandDrains, "command-drains", false,
		"Mark the custom command as draining preloaded data (DEL, LPOP, ...); implies --command-mutates and marks results approximate.")
	f.StringVar(&preloadTemplate, "preload-template", "",
		"Optional preload command for the custom command, e.g. \"SET __key__ __data__\"; must contain __key__.")
	f.IntVar(&preloadItems, "preload-items", 1,
		"Items written per key by --preload-template (list/set/zset cardinality).")
	f.IntVar(&commandKeyMaximum, "command-key-maximum", 0,
		"Per-command key range override for the custom command (0 = use --key-maximum). Required when --preload-items > 1.")
	// dfly_bench (client load generator) flags. Named --dfly-bench-* to make
	// it explicit these tune the dfly_bench tool, not the Dragonfly server
	// (--dragonfly_*), and to parallel run-commands' --memtier-* flags.
	f.IntVar(&threads, "dfly-bench-threads", 32, "dfly_bench --proactor_threads (analogous to memtier threads)")
	f.IntVar(&conns, "dfly-bench-conns", 5, "dfly_bench -c, connections per thread (analogous to memtier clients)")
	f.IntVar(&pipeline, "dfly-bench-pipeline", 20, "dfly_bench --pipeline: max pending requests per connection")
	f.IntVar(&dataSize, "dfly-bench-data-size", 256, "dfly_bench -d: value size in bytes (fills __data__ placeholders)")

	// Deprecated pre-rename aliases: keep old commands working. Hidden from
	// help and print a deprecation notice when used.
	f.IntVar(&threads, "dfly-threads", 32, "Deprecated alias for --dfly-bench-threads")
	f.IntVar(&conns, "dfly-conns", 5, "Deprecated alias for --dfly-bench-conns")
	f.IntVar(&pipeline, "dfly-pipeline", 20, "Deprecated alias for --dfly-bench-pipeline")
	f.IntVar(&dataSize, "dfly-data-size", 256, "Deprecated alias for --dfly-bench-data-size")
	_ = f.MarkDeprecated("dfly-threads", "use --dfly-bench-threads")
	_ = f.MarkDeprecated("dfly-conns", "use --dfly-bench-conns")
	_ = f.MarkDeprecated("dfly-pipeline", "use --dfly-bench-pipeline")
	_ = f.MarkDeprecated("dfly-data-size", "use --dfly-bench-data-size")
	f.IntVar(&keyMaximum, "key-maximum", 100_000_000,
		"Key range (--key_maximum). Size it to 30-90% of server memory. Commands with multi-item structured preloads use a built-in 1M-key range instead.")
	f.StringVar(&keyDist, "dfly-bench-key-dist", "U",
		"dfly_bench --key_dist for the measured pass: U (uniform, the memtier random equivalent), N (normal), Z (zipfian), S (sequential)")
	f.IntVar(&qps, "dfly-bench-qps", 0, "dfly_bench --qps per connection; 0 means closed-loop max load (coordinated omission)")

	// Deprecated pre-prefix aliases: keep old commands working. Hidden from
	// help and print a deprecation notice when used.
	f.StringVar(&keyDist, "key-dist", "U", "Deprecated alias for --dfly-bench-key-dist")
	f.IntVar(&qps, "qps", 0, "Deprecated alias for --dfly-bench-qps")
	_ = f.MarkDeprecated("key-dist", "use --dfly-bench-key-dist")
	_ = f.MarkDeprecated("qps", "use --dfly-bench-qps")
	f.IntVar(&testTime, "test-time", 300, "Seconds of measured load per trial")
	f.IntVar(&warmupTime, "warmup-time", 10, "Seconds of discarded warmup load per (engine, command); 0 disables")
	f.IntVar(&trials, "trials", 3, "Number of measured trials per (engine, command) (>=1)")
	f.StringVar(&dflyBenchRef, "dfly-bench-ref", "main",
		"Git ref (branch/tag/sha) of dragonflydb/dragonfly to build dfly_bench from if it isn't already installed on the client")

	// Dragonfly-specific server tuning (ignored by Redis/Valkey).
	f.IntVar(&dflyNumShards, "dragonfly_num_shards", -1,
		"Dragonfly --num_shards (required when benchmarking dragonfly): -1 auto-derives VCPUS - 2*NUM_RX_QUEUES on the server, 0 uses Dragonfly's default, >0 sets it explicitly.")
	f.BoolVar(&dflyConnIncoming, "dragonfly_conn_use_incoming_cpu", true,
		"Run Dragonfly with --conn_use_incoming_cpu. Pair with 'dfbench setup --tune-network'. Disable with =false.")
	f.StringVar(&dflyVersion, "dragonfly_version", "",
		"Reinstall Dragonfly at this build before benchmarking: a release tag, 'latest', a full http(s):// or s3:// tarball URL, or a local path. Empty keeps whatever 'dfbench setup' installed.")

	// Redis/Valkey tuning, split per engine (ignored by Dragonfly).
	f.IntVar(&redisIOThreads, "redis_io_threads", 0,
		"Override --io-threads for Redis (0 = one per vCPU).")
	f.IntVar(&valkeyIOThreads, "valkey_io_threads", 0,
		"Override --io-threads for Valkey (0 = one per vCPU).")
	f.BoolVar(&redisPinNetwork, "redis_pin_network", true,
		"Best-effort taskset pinning for Redis onto CPU 0 plus the network-I/O CPUs. Disable with =false.")
	f.BoolVar(&valkeyPinNetwork, "valkey_pin_network", true,
		"Best-effort taskset pinning for Valkey onto CPU 0 plus the network-I/O CPUs. Disable with =false.")

	f.StringVar(&output, "output", "table", "Stdout format: table|json|csv (results.json is always written)")

	return cmd
}

// runCommandsDfly wraps commands.RunDfly with state locking, status
// transitions and result emission, mirroring runCommands.
func runCommandsDfly(ctx context.Context, cfg *commands.Config, output string) error {
	state, err := infra.LoadState(cfg.SetupID)
	if err != nil {
		return fmt.Errorf("load setup %q: %w (use 'dfbench list' to see available setups)", cfg.SetupID, err)
	}
	if state.Status != infra.StatusReady {
		return fmt.Errorf("setup %q is not ready (status=%q); only a ready setup can be benchmarked", cfg.SetupID, state.Status)
	}
	if err := requireEnginesInstalled(state, cfg.Engines); err != nil {
		return err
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

	bmID := time.Now().UTC().Format("20060102-150405")
	startedAt := time.Now()
	cfg.OutputDir = filepath.Join(runDir, "commands", bmID)

	logTo := logWriter(output)

	fmt.Fprintln(logTo)
	fmt.Fprintln(logTo, "╔══════════════════════════════════════════════════════╗")
	fmt.Fprintln(logTo, "║              dfbench run-commands-dfly               ║")
	fmt.Fprintln(logTo, "╚══════════════════════════════════════════════════════╝")
	fmt.Fprintln(logTo)
	fmt.Fprintf(logTo, "  Setup:        %s\n", cfg.SetupID)
	fmt.Fprintf(logTo, "  Benchmark ID: %s\n", bmID)
	fmt.Fprintf(logTo, "  Engines:      %s\n", strings.Join(cfg.Engines, ", "))
	fmt.Fprintf(logTo, "  Command:      %s (%s)\n", cfg.Command.Name, cfg.Command.Template)
	fmt.Fprintf(logTo, "  Server:       %s (%s) %s\n", state.Server.InstanceType, state.Server.Arch, state.Server.PublicIP)
	fmt.Fprintf(logTo, "  Client:       %s (%s) %s\n", state.Client.InstanceType, state.Client.Arch, state.Client.PublicIP)
	fmt.Fprintf(logTo, "  Trials:       %d x %ds (warmup=%ds)\n", cfg.Trials, cfg.TestTime, cfg.WarmupTime)
	fmt.Fprintf(logTo, "  dfly_bench:   threads=%d conns=%d pipeline=%d data-size=%d key-maximum=%d key-dist=%s qps=%d\n",
		cfg.Threads, cfg.Clients, cfg.Pipeline, cfg.DataSize, cfg.KeyMaximum, cfg.KeyDist, cfg.QPS)
	fmt.Fprintf(logTo, "  dfly-bench-ref: %s\n", cfg.DflyBenchRef)
	fmt.Fprintf(logTo, "  IO threads:   %s (dragonfly unaffected)\n", ioThreadsDesc(cfg.IOThreads))
	fmt.Fprintf(logTo, "  Dragonfly:    num_shards=%s conn_use_incoming_cpu=%t\n", numShardsDesc(cfg.NumShards), cfg.ConnUseIncomingCPU)
	if cfg.DflyVersion != "" {
		fmt.Fprintf(logTo, "  Dfly version: %s (reinstalled before run; redis/valkey unaffected)\n", cfg.DflyVersion)
	}
	fmt.Fprintf(logTo, "  Pin network:  %s (redis/valkey taskset; dragonfly unaffected)\n", pinNetworkDesc(cfg.PinNetwork))
	fmt.Fprintf(logTo, "  Output dir:   %s\n", cfg.OutputDir)
	fmt.Fprintln(logTo)

	state.Status = infra.StatusBenchmarking
	_ = state.Save()

	bmRecord := infra.BenchmarkRun{
		ID:        bmID,
		StartedAt: startedAt,
		Status:    "running",
		Engines:   cfg.Engines,
		Trials:    cfg.Trials,
	}

	defer func() {
		state.Status = infra.StatusReady
		_ = state.Save()
	}()

	ctx, stopSignals := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stopSignals()

	preinstalled := make(map[string]string, len(state.Engines))
	for _, e := range state.Engines {
		preinstalled[e.Name] = e.Version
	}

	results, runErr := commands.RunDfly(ctx, logTo, state, cfg, preinstalled)
	if runErr != nil {
		bmRecord.Status = "failed"
		bmRecord.CompletedAt = time.Now()
		state.Benchmarks = append(state.Benchmarks, bmRecord)
		return runErr
	}

	bmRecord.CompletedAt = time.Now()
	bmRecord.Status = "completed"
	bmRecord.ResultsPath = filepath.Join("commands", bmID, "results.json")
	state.Benchmarks = append(state.Benchmarks, bmRecord)

	switch output {
	case "json":
		if err := commands.WriteJSON(os.Stdout, results); err != nil {
			fmt.Fprintf(logTo, "  Warning: emit JSON: %v\n", err)
		}
	case "csv":
		if err := commands.WriteCSV(os.Stdout, results); err != nil {
			fmt.Fprintf(logTo, "  Warning: emit CSV: %v\n", err)
		}
	default:
		commands.PrintTable(os.Stdout, results)
	}

	fmt.Fprintf(logTo, "  Results: %s\n", filepath.Join(cfg.OutputDir, "results.json"))
	fmt.Fprintln(logTo)
	fmt.Fprintf(logTo, "  Setup %q is still running. Destroy with: dfbench destroy --id %s\n", cfg.SetupID, cfg.SetupID)

	return nil
}
