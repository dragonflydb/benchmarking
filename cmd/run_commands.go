package cmd

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/dragonflydb/benchmarking/bench/commands"
	"github.com/dragonflydb/benchmarking/infra"
)

// newRunCommandsCommand builds `dfbench run-commands`, the per-command
// benchmark sweep. It's a separate command (like run-replication) so the
// classic `dfbench run` memtier flow can keep its flat flag surface.
func newRunCommandsCommand() *cobra.Command {
	var (
		id           string
		enginesFlag  string
		commandFlag  string
		threads      int
		clients      int
		pipeline     int
		dataSize     int
		keyMaximum   int
		testTime     int
		warmupTime   int
		trials       int
		distinctSeed bool
		output       string

		// Custom command spec (alternative to --command; see spec.go).
		commandTemplate   string
		commandName       string
		commandKeyPattern string
		commandMutates    bool
		commandDrains     bool
		preloadTemplate   string
		preloadItems      int
		commandKeyMaximum int

		// Dragonfly-specific tuning.
		dflyNumShards    int
		dflyConnIncoming bool
		dflyVersion      string
		// Redis/Valkey tuning, split per engine.
		redisIOThreads   int
		valkeyIOThreads  int
		redisPinNetwork  bool
		valkeyPinNetwork bool

		// Hidden deprecated aliases for the pre-rename flag names. The
		// engine-prefixed flags above take precedence; these keep existing
		// scripts working. io-threads/pin-network aliases set both engines.
		aliasNumShards    int
		aliasConnIncoming bool
		aliasDflyVersion  string
		aliasIOThreads    int
		aliasPinNetwork   bool
	)

	cmd := &cobra.Command{
		Use:   "run-commands",
		Short: "Benchmark a single Redis command against an existing setup",
		Long: `Runs a dedicated memtier_benchmark pass for one Redis command (SET,
GET, INCR, LPUSH, LRANGE, HSET, ...) against every selected engine,
using memtier's arbitrary-command mode. Benchmark commands one at a
time and diff the result files afterwards. For each engine:

  1. FLUSHALL, then preload the keyspace if the command reads existing
     data (e.g. GET preloads strings, LRANGE preloads 100-element lists).
  2. Optional time-boxed warmup pass (results discarded).
  3. --trials measured trials of --test-time seconds each. Mutating
     commands get a fresh flush + preload before every trial.

Results are aggregated as median [min..max] per engine and written
under ~/.dfbench/runs/<id>/commands/<timestamp>/. Two files for the
same command can be diffed with 'dfbench compare'.

Note: draining commands (DEL, LPOP, RPOP) may empty their preloaded
keyspace mid-trial; their numbers include miss-path operations and are
marked approximate in the output.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			if id == "" {
				return fmt.Errorf("--id is required; use 'dfbench list' to see available setups")
			}
			engines, ok := parseEngines(enginesFlag)
			if !ok {
				return fmt.Errorf("invalid --engines value %q: must be comma-separated list of dragonfly,redis,valkey", enginesFlag)
			}
			spec, err := resolveCommandSpec(cmd.Flags(), commandFlag, commands.CustomSpecInput{
				Name:            commandName,
				Template:        commandTemplate,
				KeyPattern:      commandKeyPattern,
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
			// num_shards must be stated explicitly (via the flag or its
			// deprecated alias) so a config never hides the shard count
			// behind a silent auto default.
			if slices.Contains(engines, "dragonfly") &&
				!cmd.Flags().Changed("dragonfly_num_shards") && !cmd.Flags().Changed("num-shards") {
				return fmt.Errorf("--dragonfly_num_shards is required when benchmarking dragonfly; " +
					"pass an explicit value (-1 auto-derives VCPUS - 2*NUM_RX_QUEUES on the server, 0 uses Dragonfly's default, >0 sets it explicitly)")
			}
			// Resolve engine-specific tuning: the engine-prefixed flag wins,
			// else the deprecated shared alias, else the default.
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
				Clients:            clients,
				Pipeline:           pipeline,
				DataSize:           dataSize,
				KeyMaximum:         keyMaximum,
				TestTime:           testTime,
				WarmupTime:         warmupTime,
				Trials:             trials,
				DistinctClientSeed: distinctSeed,
				IOThreads:          map[string]int{"redis": tuning.redisIO, "valkey": tuning.valkeyIO},
				NumShards:          tuning.numShards,
				ConnUseIncomingCPU: tuning.connIncoming,
				PinNetwork:         map[string]bool{"redis": tuning.redisPin, "valkey": tuning.valkeyPin},
				DflyVersion:        tuning.version,
			}
			return runCommands(cmd.Context(), cfg, output)
		},
	}

	f := cmd.Flags()
	f.StringVar(&id, "id", "", "Setup ID previously created by 'dfbench setup' (required)")
	f.StringVar(&enginesFlag, "engines", "dragonfly,redis,valkey",
		"Comma-separated list of engines to benchmark (must be a subset of the setup's installed engines)")
	f.StringVar(&commandFlag, "command", "",
		"Command to benchmark, one of: "+strings.Join(commands.SupportedNames(), ",")+
			". Not required when --command-template is given.")

	// Custom command spec: define a command not in the built-in registry.
	// Mutually exclusive with --command.
	f.StringVar(&commandTemplate, "command-template", "",
		"Custom command in memtier arbitrary-command form, e.g. \"SETEX __key__ 3600 __data__\". "+
			"Fills __key__/__data__ like the built-in commands. Mutually exclusive with --command.")
	f.StringVar(&commandName, "command-name", "",
		"Label for the custom command (defaults to the first word of --command-template); used in output files and results.")
	f.StringVar(&commandKeyPattern, "memtier-command-key-pattern", "R",
		"memtier --command-key-pattern for a custom --command-template's measured pass: R (random), S (sequential), P (parallel), G (gaussian). Only used with --command-template.")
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

	f.IntVar(&threads, "memtier-threads", 32, "Number of memtier threads")
	f.IntVar(&clients, "memtier-clients", 5, "Number of clients per memtier thread")
	f.IntVar(&pipeline, "memtier-pipeline", 20, "Requests pipelined per response wait")
	f.IntVar(&dataSize, "memtier-data-size", 256, "Data size in bytes (fills __data__ placeholders)")
	f.IntVar(&keyMaximum, "key-maximum", 100_000_000,
		"Key range for keyed commands. Size it to 30-90% of server memory: 100M keys x 256B values is ~26GB of data "+
			"(plus per-key overhead), ~30% of an m7g.8xlarge. Commands with multi-item structured preloads (LRANGE, ZRANGE, ...) "+
			"use a built-in 1M-key range instead.")
	f.IntVar(&testTime, "test-time", 300, "Seconds of measured load per trial")
	f.IntVar(&warmupTime, "warmup-time", 10, "Seconds of discarded warmup load per (engine, command); 0 disables")
	f.IntVar(&trials, "trials", 3, "Number of measured trials per (engine, command) (>=1)")
	f.BoolVar(&distinctSeed, "distinct-client-seed", true,
		"Give each memtier client a distinct RNG seed so clients don't replay the same key sequence. On by default; disable with =false.")

	// Dragonfly-specific tuning (ignored by Redis/Valkey).
	f.IntVar(&dflyNumShards, "dragonfly_num_shards", -1,
		"Dragonfly --num_shards (required when benchmarking dragonfly): -1 auto-derives VCPUS - 2*NUM_RX_QUEUES on the server (keeps shards off the network-I/O CPUs), 0 uses Dragonfly's default (one shard per proactor), >0 sets it explicitly.")
	f.BoolVar(&dflyConnIncoming, "dragonfly_conn_use_incoming_cpu", true,
		"Run Dragonfly with --conn_use_incoming_cpu so each connection's I/O runs on the CPU that received its NIC interrupt. Pair with 'dfbench setup --tune-network'. Disable with =false.")
	f.StringVar(&dflyVersion, "dragonfly_version", "",
		"Reinstall Dragonfly at this build before benchmarking so you can A/B binaries on identical tuning: a release tag like v1.31.0, 'latest', a full http(s):// or s3:// tarball URL, or a path to a local binary/.tar.gz in the repo (uploaded to the server). Empty keeps whatever 'dfbench setup' installed.")

	// Redis/Valkey tuning, split per engine (ignored by Dragonfly).
	f.IntVar(&redisIOThreads, "redis_io_threads", 0,
		"Override --io-threads for Redis (0 = one per vCPU). Redis docs suggest ~8 can outperform higher counts.")
	f.IntVar(&valkeyIOThreads, "valkey_io_threads", 0,
		"Override --io-threads for Valkey (0 = one per vCPU). Valkey docs suggest ~8 can outperform higher counts.")
	f.BoolVar(&redisPinNetwork, "redis_pin_network", true,
		"Best-effort taskset pinning for Redis onto CPU 0 plus the network-I/O CPUs. Disable with =false.")
	f.BoolVar(&valkeyPinNetwork, "valkey_pin_network", true,
		"Best-effort taskset pinning for Valkey onto CPU 0 plus the network-I/O CPUs. Disable with =false.")

	// Deprecated aliases kept working for existing scripts; hidden from help.
	// The engine-prefixed flags above take precedence when both are set.
	f.IntVar(&aliasNumShards, "num-shards", -1, "deprecated: use --dragonfly_num_shards")
	f.BoolVar(&aliasConnIncoming, "conn-use-incoming-cpu", true, "deprecated: use --dragonfly_conn_use_incoming_cpu")
	f.StringVar(&aliasDflyVersion, "dfly-version", "", "deprecated: use --dragonfly_version")
	f.IntVar(&aliasIOThreads, "io-threads", 0, "deprecated: use --redis_io_threads and/or --valkey_io_threads (sets both)")
	f.BoolVar(&aliasPinNetwork, "pin-network", true, "deprecated: use --redis_pin_network and/or --valkey_pin_network (sets both)")
	for _, name := range []string{"num-shards", "conn-use-incoming-cpu", "dfly-version", "io-threads", "pin-network"} {
		_ = f.MarkHidden(name)
	}

	f.StringVar(&output, "output", "table", "Stdout format: table|json|csv (results.json is always written)")

	return cmd
}

// resolveCommandSpec picks between a built-in registry command (--command)
// and a fully custom spec (--command-template). The two are mutually
// exclusive and exactly one must be provided. Shared by run-commands and
// run-commands-dfly.
func resolveCommandSpec(f *pflag.FlagSet, commandFlag string, custom commands.CustomSpecInput) (commands.CommandSpec, error) {
	hasName := strings.TrimSpace(commandFlag) != ""
	hasTemplate := f.Changed("command-template") || strings.TrimSpace(custom.Template) != ""

	switch {
	case hasName && hasTemplate:
		return commands.CommandSpec{}, fmt.Errorf("--command and --command-template are mutually exclusive; pass only one")
	case hasTemplate:
		spec, err := commands.BuildCustom(custom)
		if err != nil {
			return commands.CommandSpec{}, fmt.Errorf("invalid custom command: %w", err)
		}
		return spec, nil
	case hasName:
		spec, err := commands.Lookup(commandFlag)
		if err != nil {
			return commands.CommandSpec{}, fmt.Errorf("invalid --command: %w", err)
		}
		return spec, nil
	default:
		return commands.CommandSpec{}, fmt.Errorf(
			"provide either --command <name> (one of: %s) or --command-template",
			strings.Join(commands.SupportedNames(), ", "))
	}
}

// engineTuning holds the per-engine tuning knobs resolved from the
// engine-prefixed flags and their deprecated shared aliases.
type engineTuning struct {
	numShards    int
	connIncoming bool
	version      string
	redisIO      int
	valkeyIO     int
	redisPin     bool
	valkeyPin    bool
}

// resolveEngineTuning applies the precedence engine-prefixed flag > shared
// alias > default for every engine-specific knob. The io-threads/pin-network
// aliases feed both Redis and Valkey.
func resolveEngineTuning(f *pflag.FlagSet) (engineTuning, error) {
	getInt := func(name string) int { v, _ := f.GetInt(name); return v }
	getBool := func(name string) bool { v, _ := f.GetBool(name); return v }
	getStr := func(name string) string { v, _ := f.GetString(name); return v }

	t := engineTuning{
		numShards:    pickInt(f.Changed("dragonfly_num_shards"), getInt("dragonfly_num_shards"), f.Changed("num-shards"), getInt("num-shards")),
		connIncoming: pickBool(f.Changed("dragonfly_conn_use_incoming_cpu"), getBool("dragonfly_conn_use_incoming_cpu"), f.Changed("conn-use-incoming-cpu"), getBool("conn-use-incoming-cpu")),
		version:      strings.TrimSpace(pickString(f.Changed("dragonfly_version"), getStr("dragonfly_version"), f.Changed("dfly-version"), getStr("dfly-version"))),
		redisIO:      pickInt(f.Changed("redis_io_threads"), getInt("redis_io_threads"), f.Changed("io-threads"), getInt("io-threads")),
		valkeyIO:     pickInt(f.Changed("valkey_io_threads"), getInt("valkey_io_threads"), f.Changed("io-threads"), getInt("io-threads")),
		redisPin:     pickBool(f.Changed("redis_pin_network"), getBool("redis_pin_network"), f.Changed("pin-network"), getBool("pin-network")),
		valkeyPin:    pickBool(f.Changed("valkey_pin_network"), getBool("valkey_pin_network"), f.Changed("pin-network"), getBool("pin-network")),
	}
	if t.redisIO < 0 || t.valkeyIO < 0 {
		return t, fmt.Errorf("io_threads must be >= 0, got redis=%d valkey=%d", t.redisIO, t.valkeyIO)
	}
	return t, nil
}

// pickInt resolves an engine-prefixed flag against its deprecated shared
// alias: the engine flag wins when set, else the alias when set, else the
// engine flag's default (which engineVal already holds).
func pickInt(engineChanged bool, engineVal int, aliasChanged bool, aliasVal int) int {
	if !engineChanged && aliasChanged {
		return aliasVal
	}
	return engineVal
}

func pickBool(engineChanged bool, engineVal bool, aliasChanged bool, aliasVal bool) bool {
	if !engineChanged && aliasChanged {
		return aliasVal
	}
	return engineVal
}

func pickString(engineChanged bool, engineVal string, aliasChanged bool, aliasVal string) string {
	if !engineChanged && aliasChanged {
		return aliasVal
	}
	return engineVal
}

// numShardsDesc renders the --dragonfly_num_shards value for the run banner.
func numShardsDesc(n int) string {
	switch {
	case n < 0:
		return "auto"
	case n == 0:
		return "default"
	default:
		return fmt.Sprintf("%d", n)
	}
}

// ioThreadsDesc renders the per-engine io-threads settings for the banner,
// e.g. "redis=8 valkey=auto" (0 means one per vCPU).
func ioThreadsDesc(m map[string]int) string {
	val := func(n int) string {
		if n > 0 {
			return strconv.Itoa(n)
		}
		return "auto"
	}
	return fmt.Sprintf("redis=%s valkey=%s", val(m["redis"]), val(m["valkey"]))
}

// pinNetworkDesc renders the per-engine pin-network settings for the banner.
func pinNetworkDesc(m map[string]bool) string {
	return fmt.Sprintf("redis=%t valkey=%t", m["redis"], m["valkey"])
}

// runCommands wraps commands.Run with state locking, status transitions
// and result emission, the same way the other stateful benchmark commands
// do.
func runCommands(ctx context.Context, cfg *commands.Config, output string) error {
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
	fmt.Fprintln(logTo, "║                dfbench run-commands                  ║")
	fmt.Fprintln(logTo, "╚══════════════════════════════════════════════════════╝")
	fmt.Fprintln(logTo)
	fmt.Fprintf(logTo, "  Setup:        %s\n", cfg.SetupID)
	fmt.Fprintf(logTo, "  Benchmark ID: %s\n", bmID)
	fmt.Fprintf(logTo, "  Engines:      %s\n", strings.Join(cfg.Engines, ", "))
	fmt.Fprintf(logTo, "  Command:      %s (%s)\n", cfg.Command.Name, cfg.Command.Template)
	fmt.Fprintf(logTo, "  Server:       %s (%s) %s\n", state.Server.InstanceType, state.Server.Arch, state.Server.PublicIP)
	fmt.Fprintf(logTo, "  Client:       %s (%s) %s\n", state.Client.InstanceType, state.Client.Arch, state.Client.PublicIP)
	fmt.Fprintf(logTo, "  Trials:       %d x %ds (warmup=%ds)\n", cfg.Trials, cfg.TestTime, cfg.WarmupTime)
	fmt.Fprintf(logTo, "  Memtier:      threads=%d clients=%d pipeline=%d data-size=%d key-maximum=%d distinct-seed=%t\n",
		cfg.Threads, cfg.Clients, cfg.Pipeline, cfg.DataSize, cfg.KeyMaximum, cfg.DistinctClientSeed)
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

	// Flip status back to ready on any exit so the setup stays usable.
	defer func() {
		state.Status = infra.StatusReady
		_ = state.Save()
	}()

	// Trap SIGINT/SIGTERM so the defer above still runs; otherwise an
	// interrupted run leaves state.json stuck at "benchmarking".
	ctx, stopSignals := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stopSignals()

	preinstalled := make(map[string]string, len(state.Engines))
	for _, e := range state.Engines {
		preinstalled[e.Name] = e.Version
	}

	results, runErr := commands.Run(ctx, logTo, state, cfg, preinstalled)
	if runErr != nil {
		bmRecord.Status = "failed"
		bmRecord.CompletedAt = time.Now()
		state.Benchmarks = append(state.Benchmarks, bmRecord)
		return runErr
	}

	bmRecord.CompletedAt = time.Now()
	bmRecord.Status = "completed"
	// Store this relative to the setup dir so the record survives moving
	// ~/.dfbench between machines.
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
