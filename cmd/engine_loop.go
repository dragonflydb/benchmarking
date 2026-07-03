package cmd

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/dragonflydb/benchmarking/bench"
	"github.com/dragonflydb/benchmarking/engine"
	"github.com/dragonflydb/benchmarking/remote"
)

// runEnginesLoop drives the install/start/warmup/trials/stop cycle for
// each engine against a single server. It is the common core shared by
// quickstart and run. Returns one AggregateResult per engine with at
// least one successful trial; errors are fatal and discard partial
// results.
func runEnginesLoop(
	ctx context.Context,
	logTo io.Writer,
	cfg *RunConfig,
	engines []string,
	serverPrivateIP string,
	serverSSH *remote.SSHClient,
	clientSSH *remote.SSHClient,
	memtierDir string,
) ([]bench.AggregateResult, error) {
	return runEnginesLoopEx(ctx, logTo, cfg, engines, serverPrivateIP, serverSSH, clientSSH, memtierDir, false, nil)
}

// runEnginesLoopEx is runEnginesLoop with an install-skip knob.
// preinstalledVersions supplies engine versions recorded at setup time;
// eng.Version() is only populated as a side effect of Install.
func runEnginesLoopEx(
	ctx context.Context,
	logTo io.Writer,
	cfg *RunConfig,
	engines []string,
	serverPrivateIP string,
	serverSSH *remote.SSHClient,
	clientSSH *remote.SSHClient,
	memtierDir string,
	alreadyInstalled bool,
	preinstalledVersions map[string]string,
) ([]bench.AggregateResult, error) {
	var aggregates []bench.AggregateResult

	for i, engineName := range engines {
		fmt.Fprintf(logTo, "\n  -> [%d/%d] Benchmarking %s\n", i+1, len(engines), engineName)

		eng, err := engine.New(engineName)
		if err != nil {
			return aggregates, err
		}

		if !alreadyInstalled {
			fmt.Fprintf(logTo, "    Installing %s...\n", engineName)
			if err := eng.Install(ctx, serverSSH); err != nil {
				return aggregates, fmt.Errorf("install %s: %w", engineName, err)
			}
		}

		fmt.Fprintf(logTo, "    Starting %s...\n", engineName)
		if err := eng.Start(ctx, serverSSH); err != nil {
			return aggregates, fmt.Errorf("start %s: %w", engineName, err)
		}

		baseMem := &bench.MemtierConfig{
			ServerHost:         serverPrivateIP,
			ServerPort:         eng.Port(),
			Threads:            cfg.MemtierThreads,
			Clients:            cfg.MemtierClients,
			Requests:           cfg.MemtierRequests,
			Ratio:              cfg.MemtierRatio,
			DataSize:           cfg.MemtierDataSize,
			Pipeline:           cfg.MemtierPipeline,
			DistinctClientSeed: cfg.DistinctClientSeed,
		}

		if cfg.WarmupRequests > 0 {
			fmt.Fprintf(logTo, "    Warming up (%d requests, results discarded)...\n", cfg.WarmupRequests)
			warmCfg := *baseMem
			warmCfg.Requests = cfg.WarmupRequests
			if _, _, werr := bench.RunMemtier(ctx, clientSSH, &warmCfg, engineName+"-warmup"); werr != nil {
				return aggregates, fmt.Errorf("warmup %s: %w", engineName, werr)
			}
			if ferr := eng.Flush(ctx, serverSSH); ferr != nil {
				fmt.Fprintf(logTo, "    Warning: flush after warmup: %v\n", ferr)
			}
		}

		var trials []bench.TrialResult
		for trial := 1; trial <= cfg.Trials; trial++ {
			fmt.Fprintf(logTo, "    Trial %d/%d...\n", trial, cfg.Trials)
			if trial > 1 {
				if ferr := eng.Flush(ctx, serverSSH); ferr != nil {
					fmt.Fprintf(logTo, "    Warning: flush before trial %d: %v\n", trial, ferr)
				}
				time.Sleep(10 * time.Second)
			}

			label := fmt.Sprintf("%s-t%d", engineName, trial)
			jsonData, stdout, rerr := bench.RunMemtier(ctx, clientSSH, baseMem, label)
			if rerr != nil {
				return aggregates, fmt.Errorf("benchmark %s trial %d: %w", engineName, trial, rerr)
			}

			rawPath := filepath.Join(memtierDir, fmt.Sprintf("%s-t%d.json", engineName, trial))
			if werr := os.WriteFile(rawPath, jsonData, 0o644); werr != nil {
				fmt.Fprintf(logTo, "    Warning: save raw JSON: %v\n", werr)
			}

			parsed, perr := bench.ParseWithFallback(engineName, jsonData, stdout)
			if perr != nil {
				fmt.Fprintf(logTo, "    Warning: parse trial %d: %v\n", trial, perr)
				fmt.Fprintf(logTo, "    Raw JSON (first 500 chars): %s\n", truncate(string(jsonData), 500))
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
			fmt.Fprintf(logTo, "    ✓ trial %d: %.0f ops/s, p99=%.3fms, avg=%.3fms\n",
				trial, parsed.Throughput, parsed.P99, parsed.AvgLatency)
		}

		if len(trials) > 0 {
			version := eng.Version()
			if version == "" {
				if v, ok := preinstalledVersions[engineName]; ok {
					version = v
				}
			}
			aggregates = append(aggregates, bench.Aggregate(engineName, version, trials))
		} else {
			fmt.Fprintf(logTo, "    No successful trials for %s\n", engineName)
		}

		fmt.Fprintf(logTo, "    Stopping %s...\n", engineName)
		if err := eng.Stop(ctx, serverSSH); err != nil {
			fmt.Fprintf(logTo, "    Warning: stop %s: %v\n", engineName, err)
		}

		if i < len(engines)-1 {
			fmt.Fprintln(logTo, "    Cooldown (30s)...")
			time.Sleep(30 * time.Second)
		}
	}

	return aggregates, nil
}

// emitResults writes results to stdout in the requested format.
// results.json is written separately by the caller.
func emitResults(output string, runResults *bench.RunResults, aggregates []bench.AggregateResult, logTo io.Writer) {
	switch output {
	case "json":
		if err := bench.WriteJSON(os.Stdout, runResults); err != nil {
			fmt.Fprintf(logTo, "  Warning: emit JSON: %v\n", err)
		}
	case "csv":
		if err := bench.WriteCSV(os.Stdout, runResults); err != nil {
			fmt.Fprintf(logTo, "  Warning: emit CSV: %v\n", err)
		}
	default:
		if len(aggregates) > 0 {
			bench.PrintComparisonTable(aggregates)
		} else {
			fmt.Fprintln(logTo, "\n  No benchmark results collected.")
		}
	}
}
