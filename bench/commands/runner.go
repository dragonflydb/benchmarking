package commands

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/dragonflydb/benchmarking/bench"
	"github.com/dragonflydb/benchmarking/engine"
	"github.com/dragonflydb/benchmarking/infra"
	"github.com/dragonflydb/benchmarking/remote"
)

// Config holds the parameters for the run-commands scenario. Each
// invocation benchmarks exactly one command.
type Config struct {
	SetupID string
	Command CommandSpec
	Engines []string

	Threads  int
	Clients  int
	Pipeline int
	DataSize int
	// KeyMaximum is the run-level key range; the command's KeyMaximum
	// override (structured preloads) takes precedence.
	KeyMaximum int
	// TestTime is the seconds of measured load per trial.
	TestTime int
	// WarmupTime is the seconds of discarded load run before each engine's
	// trials. 0 disables the warmup pass.
	WarmupTime int
	Trials     int
	// DistinctClientSeed gives every memtier client its own RNG seed so the
	// clients don't all replay the same key sequence, which widens the
	// effective working set.
	DistinctClientSeed bool
	// IOThreads overrides --io-threads for Redis and Valkey (default is one
	// per vCPU), keyed by engine name; a missing entry or value <= 0 keeps
	// the default. Dragonfly ignores this since its proactor threads always
	// match the vCPU count.
	IOThreads map[string]int

	// NumShards sets Dragonfly's --num_shards: >0 explicit, 0 is the
	// Dragonfly default (one shard per proactor), <0 auto-derives it on
	// the server (VCPUS - 2*NUM_RX_QUEUES). Redis/Valkey ignore it.
	NumShards int
	// ConnUseIncomingCPU toggles Dragonfly's --conn_use_incoming_cpu.
	ConnUseIncomingCPU bool
	// PinNetwork turns on best-effort taskset pinning for Redis/Valkey
	// onto CPU 0 plus the network-I/O CPUs, keyed by engine name. Dragonfly
	// ignores it; its own flags already place shards and connection I/O.
	PinNetwork map[string]bool
	// DflyVersion reinstalls Dragonfly at this build before benchmarking so
	// you can A/B binaries on the same tuning setup. Accepts a release tag
	// like "v1.31.0", "latest", or a full tarball URL. Empty keeps whatever
	// dfbench setup installed. Redis/Valkey ignore it.
	DflyVersion string

	// The fields below are only read by RunDfly (dfbench run-commands-dfly).
	// The memtier Run ignores them.

	// KeyDist is dfly_bench --key_dist: U (uniform, the memtier "R"
	// equivalent), N (normal), Z (zipfian), S (sequential). Empty defaults
	// to U for the measured pass.
	KeyDist string
	// QPS is dfly_bench --qps, a per-connection rate cap; 0 means closed-loop
	// max load (coordinated omission).
	QPS int
	// DflyBenchRef is the dragonflydb/dragonfly git ref used to (re)build
	// dfly_bench on the client if it isn't already installed.
	DflyBenchRef string

	OutputDir string
}

// Inter-phase pauses. Kept as variables so tests can skip the waiting.
var (
	trialPause   = 10 * time.Second
	enginePause  = 30 * time.Second
	sleepBetween = func(d time.Duration) { time.Sleep(d) }
)

// Run benchmarks a single command against an existing dfbench setup. Each
// engine is started once and taken through its own
// flush -> preload -> warmup -> trials cycle.
func Run(
	ctx context.Context,
	out io.Writer,
	state *infra.SetupState,
	cfg *Config,
	preinstalledVersions map[string]string,
) (*CommandRunResults, error) {
	if cfg.Command.Name == "" {
		return nil, fmt.Errorf("no command configured")
	}
	if len(cfg.Engines) == 0 {
		return nil, fmt.Errorf("no engines configured")
	}

	serverSSH := remote.NewSSHClient(state.SSH.PrivateKeyPath, state.Server.PublicIP, state.SSH.User)
	clientSSH := remote.NewSSHClient(state.SSH.PrivateKeyPath, state.Client.PublicIP, state.SSH.User)
	defer serverSSH.Close()
	defer clientSSH.Close()

	fmt.Fprintln(out, "[1/3] Checking SSH connectivity...")
	if err := serverSSH.WaitForReady(ctx, 30*time.Second); err != nil {
		return nil, fmt.Errorf("server SSH: %w", err)
	}
	if err := clientSSH.WaitForReady(ctx, 30*time.Second); err != nil {
		return nil, fmt.Errorf("client SSH: %w", err)
	}

	run := &CommandRunResults{
		Scenario:       ScenarioTag,
		Tool:           "memtier",
		RunID:          time.Now().UTC().Format("20060102-150405"),
		SetupID:        state.ID,
		CreatedAt:      time.Now().UTC(),
		Status:         "completed",
		Region:         state.Config.Region,
		AWSAccount:     state.AWSAccount,
		ServerInstance: state.Server.InstanceType,
		ClientInstance: state.Client.InstanceType,
		Memtier: Metadata{
			Threads:            cfg.Threads,
			Clients:            cfg.Clients,
			Pipeline:           cfg.Pipeline,
			DataSize:           cfg.DataSize,
			KeyMaximum:         cfg.KeyMaximum,
			TestTime:           cfg.TestTime,
			WarmupTime:         cfg.WarmupTime,
			DistinctClientSeed: cfg.DistinctClientSeed,
			IOThreads:          cfg.IOThreads,
			NumShards:          cfg.NumShards,
			ConnUseIncomingCPU: cfg.ConnUseIncomingCPU,
			PinNetwork:         cfg.PinNetwork,
		},
		Trials: cfg.Trials,
	}

	spec := cfg.Command

	// Keep the Commands array shape even for a single command so dfbench
	// compare can reuse the same comparator.
	run.Commands = append(run.Commands, CommandResult{
		Command:     spec.Name,
		Template:    spec.Template,
		Approximate: spec.Drains,
	})
	result := &run.Commands[0]

	memtierDir := filepath.Join(cfg.OutputDir, "memtier")
	if err := os.MkdirAll(memtierDir, 0o755); err != nil {
		return nil, fmt.Errorf("create memtier dir: %w", err)
	}

	fmt.Fprintf(out, "[2/3] Benchmarking %s (%d engines x %d trials)...\n",
		spec.Name, len(cfg.Engines), cfg.Trials)

	for ei, engineName := range cfg.Engines {
		fmt.Fprintf(out, "\n  -> [%d/%d] Engine %s\n", ei+1, len(cfg.Engines), engineName)

		eng, err := engine.New(engineName)
		if err != nil {
			return run, err
		}
		if n := cfg.IOThreads[engineName]; n > 0 {
			if tunable, ok := eng.(interface{ SetIOThreads(int) }); ok {
				tunable.SetIOThreads(n)
			}
		}
		// Dragonfly high-throughput knobs; no-op on Redis/Valkey.
		if shardable, ok := eng.(interface{ SetNumShards(int) }); ok {
			shardable.SetNumShards(cfg.NumShards)
		}
		if connable, ok := eng.(interface{ SetConnUseIncomingCPU(bool) }); ok {
			connable.SetConnUseIncomingCPU(cfg.ConnUseIncomingCPU)
		}
		// Best-effort CPU pinning for Redis/Valkey; no-op on Dragonfly.
		if pin, ok := cfg.PinNetwork[engineName]; ok {
			if pinnable, ok := eng.(interface{ SetPinNetwork(bool) }); ok {
				pinnable.SetPinNetwork(pin)
			}
		}

		// Optional binary pin: reinstall the engine at the requested build
		// before starting, so version deltas are measured on the same
		// tuning. Only Dragonfly implements SetInstallVersion.
		if versioner, ok := eng.(interface{ SetInstallVersion(string) }); ok && cfg.DflyVersion != "" {
			versioner.SetInstallVersion(cfg.DflyVersion)
			fmt.Fprintf(out, "    Installing %s %s...\n", engineName, cfg.DflyVersion)
			if err := eng.Install(ctx, serverSSH); err != nil {
				return run, fmt.Errorf("install %s %s: %w", engineName, cfg.DflyVersion, err)
			}
		}

		fmt.Fprintf(out, "    Starting %s...\n", engineName)
		if err := eng.Start(ctx, serverSSH); err != nil {
			return run, fmt.Errorf("start %s: %w", engineName, err)
		}

		version := eng.Version()
		if version == "" {
			version = preinstalledVersions[engineName]
		}

		trials, engErr := runCommand(ctx, out, cfg, spec, eng, serverSSH, clientSSH,
			state.Server.PrivateIP, memtierDir, engineName)
		if engErr == nil {
			if len(trials) > 0 {
				result.Engines = append(result.Engines, bench.Aggregate(engineName, version, trials))
			} else {
				fmt.Fprintf(out, "      No successful trials for %s/%s\n", engineName, spec.Name)
			}
		}

		fmt.Fprintf(out, "\n    Stopping %s...\n", engineName)
		if err := eng.Stop(ctx, serverSSH); err != nil {
			fmt.Fprintf(out, "    Warning: stop %s: %v\n", engineName, err)
		}
		if engErr != nil {
			return run, engErr
		}

		if ei < len(cfg.Engines)-1 {
			fmt.Fprintf(out, "    Cooldown (%s)...\n", enginePause)
			sleepBetween(enginePause)
		}
	}

	run.CompletedAt = time.Now().UTC()

	fmt.Fprintln(out, "\n[3/3] Writing results...")
	if err := persistResults(cfg.OutputDir, run); err != nil {
		return run, fmt.Errorf("persist results: %w", err)
	}
	fmt.Fprintf(out, "      results.json + results.csv -> %s\n", cfg.OutputDir)

	return run, nil
}

// runCommand drives the flush/preload/warmup/trials cycle for a single
// (engine, command) pair and returns the parsed trial results.
func runCommand(
	ctx context.Context,
	out io.Writer,
	cfg *Config,
	spec CommandSpec,
	eng engine.Engine,
	serverSSH, clientSSH *remote.SSHClient,
	serverHost, memtierDir, engineName string,
) ([]bench.TrialResult, error) {
	keyMax := cfg.KeyMaximum
	if spec.KeyMaximum > 0 {
		keyMax = spec.KeyMaximum
	}

	measureCfg := &bench.MemtierConfig{
		ServerHost:         serverHost,
		ServerPort:         eng.Port(),
		Threads:            cfg.Threads,
		Clients:            cfg.Clients,
		Pipeline:           cfg.Pipeline,
		DataSize:           cfg.DataSize,
		Command:            spec.Template,
		CommandKeyPattern:  spec.KeyPattern,
		TestTime:           cfg.TestTime,
		KeyMaximum:         keyMax,
		DistinctClientSeed: cfg.DistinctClientSeed,
	}

	reset := func(phase string) error {
		if err := eng.Flush(ctx, serverSSH); err != nil {
			fmt.Fprintf(out, "      Warning: flush before %s: %v\n", phase, err)
		}
		if spec.Preload == nil {
			return nil
		}
		fmt.Fprintf(out, "      Preloading (%s, %d keys x %d items)...\n",
			spec.Preload.Template, keyMax, spec.Preload.Items())
		preloadCfg := buildPreloadConfig(cfg, spec, measureCfg.ServerHost, eng.Port(), keyMax)
		label := fmt.Sprintf("%s-%s-preload", engineName, spec.Name)
		if _, _, err := bench.RunMemtier(ctx, clientSSH, preloadCfg, label); err != nil {
			return fmt.Errorf("preload %s/%s: %w", engineName, spec.Name, err)
		}
		return nil
	}

	// Build the initial keyspace, shared by the warmup pass and trial 1.
	if err := reset("warmup"); err != nil {
		return nil, err
	}

	if cfg.WarmupTime > 0 {
		fmt.Fprintf(out, "      Warming up (%ds, results discarded)...\n", cfg.WarmupTime)
		warmCfg := *measureCfg
		warmCfg.TestTime = cfg.WarmupTime
		label := fmt.Sprintf("%s-%s-warmup", engineName, spec.Name)
		if _, _, err := bench.RunMemtier(ctx, clientSSH, &warmCfg, label); err != nil {
			return nil, fmt.Errorf("warmup %s/%s: %w", engineName, spec.Name, err)
		}
		// Warmup dirtied the keyspace for mutating commands, so rebuild it
		// and let trial 1 start from the same state as the rest.
		if spec.Mutates {
			if err := reset("trial 1"); err != nil {
				return nil, err
			}
		}
	}

	var trials []bench.TrialResult
	for trial := 1; trial <= cfg.Trials; trial++ {
		fmt.Fprintf(out, "      Trial %d/%d...\n", trial, cfg.Trials)
		if trial > 1 {
			// Read-only commands keep their preloaded keyspace across
			// trials; mutating commands start each trial from scratch.
			if spec.Mutates {
				if err := reset(fmt.Sprintf("trial %d", trial)); err != nil {
					return nil, err
				}
			}
			sleepBetween(trialPause)
		}

		label := fmt.Sprintf("%s-%s-t%d", engineName, spec.Name, trial)
		jsonData, stdout, err := bench.RunMemtier(ctx, clientSSH, measureCfg, label)
		if err != nil {
			return nil, fmt.Errorf("benchmark %s/%s trial %d: %w", engineName, spec.Name, trial, err)
		}

		rawPath := filepath.Join(memtierDir, label+".json")
		if werr := os.WriteFile(rawPath, jsonData, 0o644); werr != nil {
			fmt.Fprintf(out, "      Warning: save raw JSON: %v\n", werr)
		}

		parsed, perr := bench.ParseWithFallback(engineName, jsonData, stdout)
		if perr != nil {
			fmt.Fprintf(out, "      Warning: parse trial %d: %v\n", trial, perr)
			continue
		}
		trials = append(trials, bench.TrialResult{
			Trial:      trial,
			Throughput: parsed.Throughput,
			P50:        parsed.P50,
			P99:        parsed.P99,
			P999:       parsed.P999,
			AvgLatency: parsed.AvgLatency,
			RawJSON:    jsonData,
		})
		fmt.Fprintf(out, "      ✓ trial %d: %.0f ops/s, p99=%.3fms, avg=%.3fms\n",
			trial, parsed.Throughput, parsed.P99, parsed.AvgLatency)
	}

	return trials, nil
}

// buildPreloadConfig builds the memtier config that populates the keyspace
// before measuring. It uses the parallel ("P") key pattern (sequential
// within a per-client subrange) so keyMax*items total ops cover the whole
// range exactly items times.
func buildPreloadConfig(cfg *Config, spec CommandSpec, host string, port, keyMax int) *bench.MemtierConfig {
	totalOps := keyMax * spec.Preload.Items()
	perClient := totalOps / (cfg.Threads * cfg.Clients)
	if totalOps%(cfg.Threads*cfg.Clients) != 0 {
		perClient++
	}
	if perClient < 1 {
		perClient = 1
	}
	return &bench.MemtierConfig{
		ServerHost:        host,
		ServerPort:        port,
		Threads:           cfg.Threads,
		Clients:           cfg.Clients,
		Pipeline:          cfg.Pipeline,
		DataSize:          cfg.DataSize,
		Requests:          perClient,
		Command:           spec.Preload.Template,
		CommandKeyPattern: "P",
		KeyMaximum:        keyMax,
	}
}

func persistResults(dir string, r *CommandRunResults) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("mkdir: %w", err)
	}
	jsonPath := filepath.Join(dir, "results.json")
	jf, err := os.Create(jsonPath)
	if err != nil {
		return fmt.Errorf("create json: %w", err)
	}
	defer jf.Close()
	if err := WriteJSON(jf, r); err != nil {
		return fmt.Errorf("write json: %w", err)
	}

	csvPath := filepath.Join(dir, "results.csv")
	cf, err := os.Create(csvPath)
	if err != nil {
		return fmt.Errorf("create csv: %w", err)
	}
	defer cf.Close()
	if err := WriteCSV(cf, r); err != nil {
		return fmt.Errorf("write csv: %w", err)
	}
	return nil
}
