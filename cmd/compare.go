package cmd

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"sort"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/dragonflydb/benchmarking/bench"
	"github.com/dragonflydb/benchmarking/bench/commands"
	"github.com/dragonflydb/benchmarking/bench/replication"
)

// newCompareCommand builds `dfbench compare`. It auto-detects the result
// file shape, so it takes output from both `run` and `run-replication`.
//
// Exit codes: 0 no regression, 1 regression beyond --regression-pct,
// 2 input error.
func newCompareCommand() *cobra.Command {
	var regressionPct float64
	var format string

	cmd := &cobra.Command{
		Use:   "compare <baseline.json> <candidate.json>",
		Short: "Diff two dfbench result files (memtier, per-command, or replication)",
		Long: `Compares two results.json files produced by 'dfbench run',
'dfbench run-commands', or 'dfbench run-replication'. Prints per-metric
deltas and exits non-zero when the candidate regresses beyond
--regression-pct vs the baseline.

The file shape is auto-detected:

  * Top-level "engines" -> memtier comparator (throughput, p50, p99, p999,
    avg latency; median across trials).
  * Top-level "scenario":"commands" or "commands" -> per-command
    comparator (same five metrics, per command x engine).
  * Top-level "scenario":"replication" or "cases" -> replication
    comparator (median RPS during sync window, sync duration).

Both files must be the same shape; otherwise compare reports an input
error and exits 2.`,
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			rc, err := runCompare(args[0], args[1], regressionPct, format, os.Stdout)
			if err != nil {
				return err
			}
			if rc != 0 {
				os.Exit(rc)
			}
			return nil
		},
	}
	f := cmd.Flags()
	f.Float64Var(&regressionPct, "regression-pct", 5.0,
		"Percent regression vs baseline that triggers a non-zero exit (candidate worse than baseline)")
	f.StringVar(&format, "format", "table", "Output format: table|json")
	return cmd
}

// runCompare picks the right comparator and returns the process exit code.
func runCompare(baselinePath, candidatePath string, regressionPct float64, format string, out *os.File) (int, error) {
	baseData, err := os.ReadFile(baselinePath)
	if err != nil {
		fmt.Fprintf(out, "error: read baseline: %v\n", err)
		return 2, nil
	}
	candData, err := os.ReadFile(candidatePath)
	if err != nil {
		fmt.Fprintf(out, "error: read candidate: %v\n", err)
		return 2, nil
	}

	baseShape, err := sniffShape(baseData)
	if err != nil {
		fmt.Fprintf(out, "error: sniff baseline: %v\n", err)
		return 2, nil
	}
	candShape, err := sniffShape(candData)
	if err != nil {
		fmt.Fprintf(out, "error: sniff candidate: %v\n", err)
		return 2, nil
	}
	if baseShape != candShape {
		fmt.Fprintf(out, "error: baseline shape=%q but candidate shape=%q; compare can't mix scenarios\n",
			baseShape, candShape)
		return 2, nil
	}

	switch baseShape {
	case shapeMemtier:
		return compareMemtier(baseData, candData, regressionPct, format, out)
	case shapeReplication:
		return compareReplication(baseData, candData, regressionPct, format, out)
	case shapeCommands:
		return compareCommands(baseData, candData, regressionPct, format, out)
	}
	fmt.Fprintf(out, "error: unrecognised shape %q\n", baseShape)
	return 2, nil
}

const (
	shapeMemtier     = "memtier"
	shapeReplication = "replication"
	shapeCommands    = "commands"
)

// sniffShape looks at the top-level JSON fields to decide which comparator
// should handle the file.
func sniffShape(data []byte) (string, error) {
	var head struct {
		Scenario string          `json:"scenario"`
		Engines  json.RawMessage `json:"engines"`
		Cases    json.RawMessage `json:"cases"`
		Commands json.RawMessage `json:"commands"`
	}
	if err := json.Unmarshal(data, &head); err != nil {
		return "", fmt.Errorf("invalid json: %w", err)
	}
	// An explicit scenario tag beats field sniffing.
	if head.Scenario == "replication" {
		return shapeReplication, nil
	}
	if head.Scenario == commands.ScenarioTag {
		return shapeCommands, nil
	}
	if len(head.Cases) > 0 && string(head.Cases) != "null" {
		return shapeReplication, nil
	}
	if len(head.Commands) > 0 && string(head.Commands) != "null" {
		return shapeCommands, nil
	}
	if len(head.Engines) > 0 && string(head.Engines) != "null" {
		return shapeMemtier, nil
	}
	return "", fmt.Errorf("neither 'engines', 'cases' nor 'commands' found; not a dfbench result file")
}

// compareMemtier diffs per-engine median throughput and latency, returning
// exit code 1 if any metric regresses beyond regressionPct.
func compareMemtier(baseData, candData []byte, regressionPct float64, format string, out *os.File) (int, error) {
	var base, cand bench.RunResults
	if err := json.Unmarshal(baseData, &base); err != nil {
		fmt.Fprintf(out, "error: parse baseline memtier JSON: %v\n", err)
		return 2, nil
	}
	if err := json.Unmarshal(candData, &cand); err != nil {
		fmt.Fprintf(out, "error: parse candidate memtier JSON: %v\n", err)
		return 2, nil
	}

	baseByEngine := indexEngines(base.Engines)
	candByEngine := indexEngines(cand.Engines)

	engines := sortedKeys(baseByEngine, candByEngine)
	regressed := false
	type row struct {
		Engine, Metric          string
		Base, Cand, DeltaPct    float64
		RegressionLimitExceeded bool
	}
	rows := make([]row, 0, len(engines)*5)

	for _, e := range engines {
		b := baseByEngine[e]
		c := candByEngine[e]
		if b == nil || c == nil {
			rows = append(rows, row{Engine: e, Metric: "(missing in one file)", Base: math.NaN(), Cand: math.NaN()})
			continue
		}
		// Normalize throughput (higher is better) and latencies (lower is
		// better) to a single "percent worse" number.
		tpWorse := pctWorseHigherBetter(b.Throughput.Median, c.Throughput.Median)
		p50Worse := pctWorseLowerBetter(b.P50.Median, c.P50.Median)
		p99Worse := pctWorseLowerBetter(b.P99.Median, c.P99.Median)
		p999Worse := pctWorseLowerBetter(b.P999.Median, c.P999.Median)
		avgWorse := pctWorseLowerBetter(b.AvgLatency.Median, c.AvgLatency.Median)

		for _, m := range []struct {
			name       string
			base, cand float64
			worse      float64
		}{
			{"throughput_ops_per_sec", b.Throughput.Median, c.Throughput.Median, tpWorse},
			{"p50_ms", b.P50.Median, c.P50.Median, p50Worse},
			{"p99_ms", b.P99.Median, c.P99.Median, p99Worse},
			{"p999_ms", b.P999.Median, c.P999.Median, p999Worse},
			{"avg_latency_ms", b.AvgLatency.Median, c.AvgLatency.Median, avgWorse},
		} {
			exceeded := m.worse > regressionPct
			if exceeded {
				regressed = true
			}
			rows = append(rows, row{
				Engine:                  e,
				Metric:                  m.name,
				Base:                    m.base,
				Cand:                    m.cand,
				DeltaPct:                m.worse,
				RegressionLimitExceeded: exceeded,
			})
		}
	}

	if format == "json" {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		_ = enc.Encode(map[string]any{
			"scenario":       "memtier",
			"regression_pct": regressionPct,
			"regressed":      regressed,
			"rows":           rows,
		})
	} else {
		tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
		fmt.Fprintln(tw, "engine\tmetric\tbaseline\tcandidate\tdelta_pct_worse\tstatus")
		for _, r := range rows {
			status := "ok"
			if r.RegressionLimitExceeded {
				status = "REGRESSION"
			}
			fmt.Fprintf(tw, "%s\t%s\t%.4f\t%.4f\t%.2f\t%s\n",
				r.Engine, r.Metric, r.Base, r.Cand, r.DeltaPct, status)
		}
		tw.Flush()
	}

	if regressed {
		return 1, nil
	}
	return 0, nil
}

// compareReplication diffs per-case median RPS, p99, and sync duration.
func compareReplication(baseData, candData []byte, regressionPct float64, format string, out *os.File) (int, error) {
	base, err := replication.ReadJSON(baseData)
	if err != nil {
		fmt.Fprintf(out, "error: parse baseline replication JSON: %v\n", err)
		return 2, nil
	}
	cand, err := replication.ReadJSON(candData)
	if err != nil {
		fmt.Fprintf(out, "error: parse candidate replication JSON: %v\n", err)
		return 2, nil
	}

	baseByCase := indexCases(base.Cases)
	candByCase := indexCases(cand.Cases)
	cases := sortedKeys(baseByCase, candByCase)

	regressed := false
	type row struct {
		Case, Metric            string
		Base, Cand, DeltaPct    float64
		RegressionLimitExceeded bool
	}
	var rows []row
	for _, name := range cases {
		b := baseByCase[name]
		c := candByCase[name]
		if b == nil || c == nil {
			rows = append(rows, row{Case: name, Metric: "(missing in one file)", Base: math.NaN(), Cand: math.NaN()})
			continue
		}
		baseRPS := medianRPS(b.Series)
		candRPS := medianRPS(c.Series)
		baseP99 := medianP99(b.Series)
		candP99 := medianP99(c.Series)

		rpsWorse := pctWorseHigherBetter(baseRPS, candRPS)
		p99Worse := pctWorseLowerBetter(baseP99, candP99)
		syncWorse := pctWorseLowerBetter(float64(b.SyncDurationMs), float64(c.SyncDurationMs))

		for _, m := range []struct {
			name       string
			base, cand float64
			worse      float64
		}{
			{"median_rps", baseRPS, candRPS, rpsWorse},
			{"median_p99_us", baseP99, candP99, p99Worse},
			{"sync_duration_ms", float64(b.SyncDurationMs), float64(c.SyncDurationMs), syncWorse},
		} {
			exceeded := m.worse > regressionPct
			if exceeded {
				regressed = true
			}
			rows = append(rows, row{
				Case:                    name,
				Metric:                  m.name,
				Base:                    m.base,
				Cand:                    m.cand,
				DeltaPct:                m.worse,
				RegressionLimitExceeded: exceeded,
			})
		}
	}

	if format == "json" {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		_ = enc.Encode(map[string]any{
			"scenario":       "replication",
			"regression_pct": regressionPct,
			"regressed":      regressed,
			"rows":           rows,
		})
	} else {
		tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
		fmt.Fprintln(tw, "case\tmetric\tbaseline\tcandidate\tdelta_pct_worse\tstatus")
		for _, r := range rows {
			status := "ok"
			if r.RegressionLimitExceeded {
				status = "REGRESSION"
			}
			fmt.Fprintf(tw, "%s\t%s\t%.4f\t%.4f\t%.2f\t%s\n",
				r.Case, r.Metric, r.Base, r.Cand, r.DeltaPct, status)
		}
		tw.Flush()
	}

	if regressed {
		return 1, nil
	}
	return 0, nil
}

// compareCommands diffs median throughput and latency percentiles per
// (command, engine) across two run-commands result files.
func compareCommands(baseData, candData []byte, regressionPct float64, format string, out *os.File) (int, error) {
	base, err := commands.ReadJSON(baseData)
	if err != nil {
		fmt.Fprintf(out, "error: parse baseline commands JSON: %v\n", err)
		return 2, nil
	}
	cand, err := commands.ReadJSON(candData)
	if err != nil {
		fmt.Fprintf(out, "error: parse candidate commands JSON: %v\n", err)
		return 2, nil
	}

	baseByCmd := indexCommandResults(base.Commands)
	candByCmd := indexCommandResults(cand.Commands)
	cmdNames := sortedKeys(baseByCmd, candByCmd)

	regressed := false
	type row struct {
		Command, Engine, Metric string
		Base, Cand, DeltaPct    float64
		RegressionLimitExceeded bool
	}
	var rows []row

	for _, name := range cmdNames {
		b := baseByCmd[name]
		c := candByCmd[name]
		if b == nil || c == nil {
			rows = append(rows, row{Command: name, Metric: "(missing in one file)", Base: math.NaN(), Cand: math.NaN()})
			continue
		}
		baseByEngine := indexEngines(b.Engines)
		candByEngine := indexEngines(c.Engines)
		for _, e := range sortedKeys(baseByEngine, candByEngine) {
			be := baseByEngine[e]
			ce := candByEngine[e]
			if be == nil || ce == nil {
				rows = append(rows, row{Command: name, Engine: e, Metric: "(missing in one file)", Base: math.NaN(), Cand: math.NaN()})
				continue
			}
			for _, m := range []struct {
				name       string
				base, cand float64
				worse      float64
			}{
				{"throughput_ops_per_sec", be.Throughput.Median, ce.Throughput.Median, pctWorseHigherBetter(be.Throughput.Median, ce.Throughput.Median)},
				{"p50_ms", be.P50.Median, ce.P50.Median, pctWorseLowerBetter(be.P50.Median, ce.P50.Median)},
				{"p99_ms", be.P99.Median, ce.P99.Median, pctWorseLowerBetter(be.P99.Median, ce.P99.Median)},
				{"p999_ms", be.P999.Median, ce.P999.Median, pctWorseLowerBetter(be.P999.Median, ce.P999.Median)},
				{"avg_latency_ms", be.AvgLatency.Median, ce.AvgLatency.Median, pctWorseLowerBetter(be.AvgLatency.Median, ce.AvgLatency.Median)},
			} {
				exceeded := m.worse > regressionPct
				if exceeded {
					regressed = true
				}
				rows = append(rows, row{
					Command:                 name,
					Engine:                  e,
					Metric:                  m.name,
					Base:                    m.base,
					Cand:                    m.cand,
					DeltaPct:                m.worse,
					RegressionLimitExceeded: exceeded,
				})
			}
		}
	}

	if format == "json" {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		_ = enc.Encode(map[string]any{
			"scenario":       "commands",
			"regression_pct": regressionPct,
			"regressed":      regressed,
			"rows":           rows,
		})
	} else {
		tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
		fmt.Fprintln(tw, "command\tengine\tmetric\tbaseline\tcandidate\tdelta_pct_worse\tstatus")
		for _, r := range rows {
			status := "ok"
			if r.RegressionLimitExceeded {
				status = "REGRESSION"
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%.4f\t%.4f\t%.2f\t%s\n",
				r.Command, r.Engine, r.Metric, r.Base, r.Cand, r.DeltaPct, status)
		}
		tw.Flush()
	}

	if regressed {
		return 1, nil
	}
	return 0, nil
}

func indexCommandResults(cs []commands.CommandResult) map[string]*commands.CommandResult {
	m := make(map[string]*commands.CommandResult, len(cs))
	for i := range cs {
		m[cs[i].Command] = &cs[i]
	}
	return m
}

func indexEngines(es []bench.AggregateResult) map[string]*bench.AggregateResult {
	m := make(map[string]*bench.AggregateResult, len(es))
	for i := range es {
		m[es[i].Engine] = &es[i]
	}
	return m
}

func indexCases(cs []replication.ReplicationCase) map[string]*replication.ReplicationCase {
	m := make(map[string]*replication.ReplicationCase, len(cs))
	for i := range cs {
		m[cs[i].Name] = &cs[i]
	}
	return m
}

func sortedKeys[V any](a, b map[string]V) []string {
	set := map[string]struct{}{}
	for k := range a {
		set[k] = struct{}{}
	}
	for k := range b {
		set[k] = struct{}{}
	}
	keys := make([]string, 0, len(set))
	for k := range set {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// pctWorseHigherBetter returns (base-cand)/base*100, clamped at 0.
func pctWorseHigherBetter(base, cand float64) float64 {
	if base <= 0 {
		return 0
	}
	delta := (base - cand) / base * 100
	if delta < 0 {
		return 0
	}
	return delta
}

// pctWorseLowerBetter returns (cand-base)/base*100, clamped at 0.
func pctWorseLowerBetter(base, cand float64) float64 {
	if base <= 0 {
		return 0
	}
	delta := (cand - base) / base * 100
	if delta < 0 {
		return 0
	}
	return delta
}

func medianRPS(series []replication.RepSample) float64 {
	if len(series) == 0 {
		return 0
	}
	vals := make([]float64, len(series))
	for i, s := range series {
		vals[i] = float64(s.RPS)
	}
	return medianFloat(vals)
}

func medianP99(series []replication.RepSample) float64 {
	if len(series) == 0 {
		return 0
	}
	vals := make([]float64, len(series))
	for i, s := range series {
		vals[i] = float64(s.P99MicroSec)
	}
	return medianFloat(vals)
}

func medianFloat(v []float64) float64 {
	if len(v) == 0 {
		return 0
	}
	sort.Float64s(v)
	mid := len(v) / 2
	if len(v)%2 == 1 {
		return v[mid]
	}
	return (v[mid-1] + v[mid]) / 2
}

var _ = strings.Builder{} // keeps the strings import around
