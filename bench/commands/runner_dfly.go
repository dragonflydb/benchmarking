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

// RunDfly benchmarks a single command against an existing dfbench setup
// using dfly_bench instead of memtier. It mirrors Run: each engine goes
// through its own flush -> preload -> warmup -> trials cycle, and results
// land in the same CommandRunResults schema (tagged tool="dfly_bench") so a
// dfly_bench run and a memtier run can be diffed with 'dfbench compare'.
//
// dfly_bench uses its own key prefix (--key_prefix, default "key:"), so the
// preload must run through dfly_bench too; a memtier SET preload would write
// keys dfly_bench never reads.
func RunDfly(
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

	// dfly_bench is installed at setup time, but ensure it's present for
	// setups created before that; the installer no-ops if it's on PATH.
	fmt.Fprintf(out, "      Ensuring dfly_bench is installed (ref=%s)...\n", cfg.DflyBenchRef)
	if err := bench.InstallDflyBench(ctx, clientSSH, cfg.DflyBenchRef); err != nil {
		return nil, fmt.Errorf("install dfly_bench: %w", err)
	}

	run := &CommandRunResults{
		Scenario:       ScenarioTag,
		Tool:           "dfly_bench",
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
	run.Commands = append(run.Commands, CommandResult{
		Command:     spec.Name,
		Template:    spec.Template,
		Approximate: spec.Drains,
	})
	result := &run.Commands[0]

	outDir := filepath.Join(cfg.OutputDir, "dflybench")
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return nil, fmt.Errorf("create dflybench dir: %w", err)
	}

	fmt.Fprintf(out, "[2/3] Benchmarking %s with dfly_bench (%d engines x %d trials)...\n",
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
		if shardable, ok := eng.(interface{ SetNumShards(int) }); ok {
			shardable.SetNumShards(cfg.NumShards)
		}
		if connable, ok := eng.(interface{ SetConnUseIncomingCPU(bool) }); ok {
			connable.SetConnUseIncomingCPU(cfg.ConnUseIncomingCPU)
		}
		if pin, ok := cfg.PinNetwork[engineName]; ok {
			if pinnable, ok := eng.(interface{ SetPinNetwork(bool) }); ok {
				pinnable.SetPinNetwork(pin)
			}
		}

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

		trials, engErr := runCommandDfly(ctx, out, cfg, spec, eng, serverSSH, clientSSH,
			state.Server.PrivateIP, outDir, engineName)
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

// runCommandDfly drives the flush/preload/warmup/trials cycle for a single
// (engine, command) pair using dfly_bench and returns the parsed trials.
func runCommandDfly(
	ctx context.Context,
	out io.Writer,
	cfg *Config,
	spec CommandSpec,
	eng engine.Engine,
	serverSSH, clientSSH *remote.SSHClient,
	serverHost, outDir, engineName string,
) ([]bench.TrialResult, error) {
	keyMax := cfg.KeyMaximum
	if spec.KeyMaximum > 0 {
		keyMax = spec.KeyMaximum
	}

	keyDist := cfg.KeyDist
	if keyDist == "" {
		keyDist = "U"
	}

	measureCfg := &bench.DflyBenchConfig{
		ServerHost:      serverHost,
		ServerPort:      eng.Port(),
		ProactorThreads: cfg.Threads,
		ConnsPerThread:  cfg.Clients,
		Pipeline:        cfg.Pipeline,
		DataSize:        cfg.DataSize,
		Command:         spec.Template,
		KeyDist:         keyDist,
		KeyMaximum:      keyMax,
		TestTime:        cfg.TestTime,
		QPS:             cfg.QPS,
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
		preloadCfg := buildDflyPreloadConfig(cfg, spec, serverHost, eng.Port(), keyMax)
		label := fmt.Sprintf("%s-%s-preload", engineName, spec.Name)
		if _, _, err := bench.RunDflyBench(ctx, clientSSH, preloadCfg, label); err != nil {
			return fmt.Errorf("preload %s/%s: %w", engineName, spec.Name, err)
		}
		return nil
	}

	if err := reset("warmup"); err != nil {
		return nil, err
	}

	if cfg.WarmupTime > 0 {
		fmt.Fprintf(out, "      Warming up (%ds, results discarded)...\n", cfg.WarmupTime)
		warmCfg := *measureCfg
		warmCfg.TestTime = cfg.WarmupTime
		label := fmt.Sprintf("%s-%s-warmup", engineName, spec.Name)
		if _, _, err := bench.RunDflyBench(ctx, clientSSH, &warmCfg, label); err != nil {
			return nil, fmt.Errorf("warmup %s/%s: %w", engineName, spec.Name, err)
		}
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
			if spec.Mutates {
				if err := reset(fmt.Sprintf("trial %d", trial)); err != nil {
					return nil, err
				}
			}
			sleepBetween(trialPause)
		}

		label := fmt.Sprintf("%s-%s-t%d", engineName, spec.Name, trial)
		jsonData, stdout, err := bench.RunDflyBench(ctx, clientSSH, measureCfg, label)
		if err != nil {
			return nil, fmt.Errorf("benchmark %s/%s trial %d: %w", engineName, spec.Name, trial, err)
		}

		rawPath := filepath.Join(outDir, label+".json")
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

// buildDflyPreloadConfig builds the dfly_bench config that populates the
// keyspace before measuring. It uses the sequential ("S") key distribution
// with one connection per thread so each proactor thread walks its own
// key subrange exactly once, covering [0, keyMax) with keyMax*items total
// writes (no per-connection overlap).
func buildDflyPreloadConfig(cfg *Config, spec CommandSpec, host string, port, keyMax int) *bench.DflyBenchConfig {
	totalOps := keyMax * spec.Preload.Items()
	perThread := totalOps / cfg.Threads
	if totalOps%cfg.Threads != 0 {
		perThread++
	}
	if perThread < 1 {
		perThread = 1
	}
	return &bench.DflyBenchConfig{
		ServerHost:      host,
		ServerPort:      port,
		ProactorThreads: cfg.Threads,
		ConnsPerThread:  1,
		Pipeline:        cfg.Pipeline,
		DataSize:        cfg.DataSize,
		Command:         spec.Preload.Template,
		KeyDist:         "S",
		KeyMaximum:      keyMax,
		Requests:        perThread,
		QPS:             0,
	}
}
