package commands

import (
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"text/tabwriter"
	"time"

	"github.com/dragonflydb/benchmarking/bench"
)

// ScenarioTag is the top-level "scenario" value that tells dfbench compare
// it's looking at a per-command results file.
const ScenarioTag = "commands"

// CommandRunResults is the results.json schema for one dfbench
// run-commands invocation.
type CommandRunResults struct {
	Scenario string `json:"scenario"` // always "commands"
	// Tool is the load generator that produced these numbers: "memtier"
	// (dfbench run-commands) or "dfly_bench" (dfbench run-commands-dfly).
	// It lets 'dfbench compare' diff a memtier file against a dfly_bench one.
	Tool           string          `json:"tool,omitempty"`
	RunID          string          `json:"run_id"`
	SetupID        string          `json:"setup_id"`
	CreatedAt      time.Time       `json:"created_at"`
	CompletedAt    time.Time       `json:"completed_at"`
	Status         string          `json:"status"`
	Region         string          `json:"region"`
	AWSAccount     string          `json:"aws_account,omitempty"`
	ServerInstance string          `json:"server_instance"`
	ClientInstance string          `json:"client_instance"`
	Memtier        Metadata        `json:"memtier"`
	Trials         int             `json:"trials"`
	Commands       []CommandResult `json:"commands"`
}

// Metadata captures the memtier knobs shared by every measured pass, so
// the results file describes itself.
type Metadata struct {
	Threads            int  `json:"threads"`
	Clients            int  `json:"clients"`
	Pipeline           int  `json:"pipeline"`
	DataSize           int  `json:"data_size"`
	KeyMaximum         int  `json:"key_maximum"`
	TestTime           int  `json:"test_time_sec"`
	WarmupTime         int  `json:"warmup_time_sec"`
	DistinctClientSeed bool `json:"distinct_client_seed"`
	// IOThreads records the Redis/Valkey --io-threads override per engine;
	// a missing entry or 0 means one per vCPU.
	IOThreads map[string]int `json:"io_threads,omitempty"`
	// NumShards is Dragonfly's --num_shards: >0 explicit, 0 the Dragonfly
	// default, <0 auto-derived on the server.
	NumShards int `json:"num_shards,omitempty"`
	// ConnUseIncomingCPU records whether Dragonfly ran with
	// --conn_use_incoming_cpu.
	ConnUseIncomingCPU bool `json:"conn_use_incoming_cpu,omitempty"`
	// PinNetwork records whether Redis/Valkey were pinned via taskset, per
	// engine.
	PinNetwork map[string]bool `json:"pin_network,omitempty"`
}

// CommandResult holds the per-engine aggregates for one command.
type CommandResult struct {
	Command string `json:"command"`
	// Template is the memtier --command string we actually measured, kept
	// around for reproducibility.
	Template string `json:"template"`
	// Approximate flags draining commands (DEL, LPOP, ...) whose numbers
	// pick up miss-path ops once the preloaded keyspace runs dry.
	Approximate bool                    `json:"approximate,omitempty"`
	Engines     []bench.AggregateResult `json:"engines"`
}

// WriteJSON writes r as indented JSON.
func WriteJSON(w io.Writer, r *CommandRunResults) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(r)
}

// ReadJSON parses a CommandRunResults from JSON.
func ReadJSON(data []byte) (*CommandRunResults, error) {
	var r CommandRunResults
	if err := json.Unmarshal(data, &r); err != nil {
		return nil, fmt.Errorf("unmarshal commands results: %w", err)
	}
	return &r, nil
}

// WriteCSV writes a row per (command, engine, trial), plus a "median"
// summary row for each (command, engine).
func WriteCSV(w io.Writer, r *CommandRunResults) error {
	cw := csv.NewWriter(w)
	defer cw.Flush()

	header := []string{
		"run_id", "command", "engine", "version", "trial",
		"throughput_ops_per_sec", "p50_ms", "p99_ms", "p999_ms", "avg_latency_ms",
	}
	if err := cw.Write(header); err != nil {
		return err
	}

	for _, c := range r.Commands {
		for _, eng := range c.Engines {
			for _, t := range eng.Trials {
				row := []string{
					r.RunID, c.Command, eng.Engine, eng.Version,
					strconv.Itoa(t.Trial),
					ftoa(t.Throughput),
					ftoa(t.P50), ftoa(t.P99), ftoa(t.P999), ftoa(t.AvgLatency),
				}
				if err := cw.Write(row); err != nil {
					return err
				}
			}
			row := []string{
				r.RunID, c.Command, eng.Engine, eng.Version,
				"median",
				ftoa(eng.Throughput.Median),
				ftoa(eng.P50.Median), ftoa(eng.P99.Median),
				ftoa(eng.P999.Median), ftoa(eng.AvgLatency.Median),
			}
			if err := cw.Write(row); err != nil {
				return err
			}
		}
	}
	cw.Flush()
	return cw.Error()
}

// PrintTable writes a side-by-side engine comparison per command, using
// the median of each metric.
func PrintTable(w io.Writer, r *CommandRunResults) {
	fmt.Fprintln(w)
	fmt.Fprintln(w, "══════════════════════════════════════════════════════════════════")
	fmt.Fprintln(w, "  PER-COMMAND BENCHMARK RESULTS")
	fmt.Fprintln(w, "══════════════════════════════════════════════════════════════════")

	for _, c := range r.Commands {
		fmt.Fprintln(w)
		if c.Approximate {
			fmt.Fprintf(w, "  %s  (approximate: keyspace drains during the run)\n", c.Command)
		} else {
			fmt.Fprintf(w, "  %s\n", c.Command)
		}
		tw := tabwriter.NewWriter(w, 2, 4, 3, ' ', 0)
		fmt.Fprintf(tw, "  Engine\tThroughput (median)\tp50\tp99\tp99.9\tAvg Latency\n")
		fmt.Fprintf(tw, "  ──────\t───────────────────\t───\t───\t─────\t───────────\n")
		for _, a := range c.Engines {
			fmt.Fprintf(tw, "  %s\t%s ops/s\t%.3f ms\t%.3f ms\t%.3f ms\t%.3f ms\n",
				a.Engine,
				formatOps(a.Throughput.Median),
				a.P50.Median, a.P99.Median, a.P999.Median, a.AvgLatency.Median,
			)
			if len(a.Trials) > 1 {
				fmt.Fprintf(tw, "  \t[%s..%s]\t[%.2f..%.2f]\t[%.2f..%.2f]\t[%.2f..%.2f]\t[%.2f..%.2f]\n",
					formatOps(a.Throughput.Min), formatOps(a.Throughput.Max),
					a.P50.Min, a.P50.Max,
					a.P99.Min, a.P99.Max,
					a.P999.Min, a.P999.Max,
					a.AvgLatency.Min, a.AvgLatency.Max,
				)
			}
		}
		tw.Flush()
	}
	fmt.Fprintln(w)
}

func ftoa(f float64) string {
	return fmt.Sprintf("%.4f", f)
}

func formatOps(ops float64) string {
	switch {
	case ops >= 1_000_000:
		return fmt.Sprintf("%.2fM", ops/1_000_000)
	case ops >= 1_000:
		return fmt.Sprintf("%.1fK", ops/1_000)
	default:
		return fmt.Sprintf("%.0f", ops)
	}
}
