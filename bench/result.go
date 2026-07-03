package bench

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"sort"
	"strings"
	"text/tabwriter"
)

// BenchmarkResult holds the metrics from a single memtier run.
// Latency fields are in milliseconds; Throughput is ops/sec.
type BenchmarkResult struct {
	Engine     string
	Throughput float64
	P50        float64
	P99        float64
	P999       float64
	AvgLatency float64
}

// TrialResult is the measurement from a single trial.
type TrialResult struct {
	Trial      int     `json:"trial"`
	Throughput float64 `json:"throughput"`
	P50        float64 `json:"p50"`
	P99        float64 `json:"p99"`
	P999       float64 `json:"p999"`
	AvgLatency float64 `json:"avg_latency"`
	RawJSON    []byte  `json:"-"`
}

// Stats summarises a numeric series across trials.
type Stats struct {
	Median float64 `json:"median"`
	Min    float64 `json:"min"`
	Max    float64 `json:"max"`
	Stddev float64 `json:"stddev"`
}

// AggregateResult summarises the per-trial results for one engine.
// Median is the headline metric because it is robust to outlier trials.
type AggregateResult struct {
	Engine     string        `json:"engine"`
	Version    string        `json:"version,omitempty"`
	Trials     []TrialResult `json:"trials"`
	Throughput Stats         `json:"throughput"`
	P50        Stats         `json:"p50"`
	P99        Stats         `json:"p99"`
	P999       Stats         `json:"p999"`
	AvgLatency Stats         `json:"avg_latency"`
}

// ParseMemtierJSON parses the JSON output from memtier_benchmark. Key names
// vary across memtier versions, so the parser walks the tree to find the
// "Totals" object and tries several key variants for each metric.
func ParseMemtierJSON(engineName string, data []byte) (*BenchmarkResult, error) {
	var raw map[string]any
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("unmarshal memtier JSON: %w", err)
	}
	return extractFromGenericJSON(engineName, raw)
}

func extractFromGenericJSON(engineName string, raw map[string]any) (*BenchmarkResult, error) {
	result := &BenchmarkResult{Engine: engineName}

	var walk func(m map[string]any, depth int) bool
	walk = func(m map[string]any, depth int) bool {
		if depth > 5 {
			return false
		}
		for k, v := range m {
			if strings.EqualFold(k, "totals") {
				if totals, ok := v.(map[string]any); ok {
					if ops, ok := totals["Ops/sec"].(float64); ok {
						result.Throughput = ops
					}
					// Avg latency lives under different keys depending on the
					// memtier version. The generic "Latency" key is skipped:
					// some versions emit it as a rounded integer placeholder.
					result.AvgLatency = floatFromMap(totals,
						"Avg. Latency", "Avg Latency", "Average Latency")
					if result.AvgLatency == 0 {
						if lat, ok := totals["Latencies"].(map[string]any); ok {
							result.AvgLatency = floatFromMap(lat,
								"Avg", "AVG", "average", "Average")
						}
					}
					if pcts, ok := totals["Percentile Latencies"].(map[string]any); ok {
						result.P50 = floatFromMap(pcts, "p50.00", "p50.0", "p50")
						result.P99 = floatFromMap(pcts, "p99.00", "p99.0", "p99")
						result.P999 = floatFromMap(pcts, "p99.90", "p99.9", "p99.99")
						if result.AvgLatency == 0 {
							result.AvgLatency = floatFromMap(pcts,
								"AVG", "Avg", "average", "Average")
						}
					}
					return true
				}
			}
			if sub, ok := v.(map[string]any); ok {
				if walk(sub, depth+1) {
					return true
				}
			}
		}
		return false
	}

	if !walk(raw, 0) {
		return nil, fmt.Errorf("could not find Totals in memtier JSON output")
	}
	return result, nil
}

func floatFromMap(m map[string]any, keys ...string) float64 {
	for _, k := range keys {
		if v, ok := m[k].(float64); ok {
			return v
		}
	}
	return 0
}

// ParseWithFallback parses memtier JSON and, if the avg-latency value is
// missing or looks like a rounded placeholder, recovers it from the
// plain-text stdout captured by RunMemtier.
func ParseWithFallback(engineName string, jsonData []byte, stdoutText string) (*BenchmarkResult, error) {
	res, err := ParseMemtierJSON(engineName, jsonData)
	if err != nil {
		return nil, err
	}
	if stdoutText != "" && shouldUseTextAvg(res) {
		if text, terr := ParseMemtierText(engineName, stdoutText); terr == nil && text.AvgLatency > 0 {
			res.AvgLatency = text.AvgLatency
			if res.Throughput == 0 {
				res.Throughput = text.Throughput
			}
			if res.P50 == 0 {
				res.P50 = text.P50
			}
			if res.P99 == 0 {
				res.P99 = text.P99
			}
			if res.P999 == 0 {
				res.P999 = text.P999
			}
		}
	}
	return res, nil
}

// shouldUseTextAvg reports whether the JSON avg-latency is missing, or is an
// integer while the percentiles carry sub-millisecond precision.
func shouldUseTextAvg(r *BenchmarkResult) bool {
	if r.AvgLatency == 0 {
		return true
	}
	looksRounded := r.AvgLatency == float64(int(r.AvgLatency))
	anyPercentileFractional := hasFraction(r.P50) || hasFraction(r.P99) || hasFraction(r.P999)
	return looksRounded && anyPercentileFractional
}

func hasFraction(f float64) bool {
	return f > 0 && f != float64(int(f))
}

// Aggregate reduces per-trial results into summary statistics. An all-zero
// series produces a zero Stats, which callers should treat as no data.
func Aggregate(engine, version string, trials []TrialResult) AggregateResult {
	agg := AggregateResult{
		Engine:  engine,
		Version: version,
		Trials:  trials,
	}
	if len(trials) == 0 {
		return agg
	}
	agg.Throughput = statsOver(trials, func(t TrialResult) float64 { return t.Throughput })
	agg.P50 = statsOver(trials, func(t TrialResult) float64 { return t.P50 })
	agg.P99 = statsOver(trials, func(t TrialResult) float64 { return t.P99 })
	agg.P999 = statsOver(trials, func(t TrialResult) float64 { return t.P999 })
	agg.AvgLatency = statsOver(trials, func(t TrialResult) float64 { return t.AvgLatency })
	return agg
}

func statsOver(trials []TrialResult, pick func(TrialResult) float64) Stats {
	if len(trials) == 0 {
		return Stats{}
	}
	xs := make([]float64, len(trials))
	for i, t := range trials {
		xs[i] = pick(t)
	}
	return Stats{
		Median: median(xs),
		Min:    minOf(xs),
		Max:    maxOf(xs),
		Stddev: stddev(xs),
	}
}

func median(xs []float64) float64 {
	if len(xs) == 0 {
		return 0
	}
	sorted := append([]float64(nil), xs...)
	sort.Float64s(sorted)
	n := len(sorted)
	if n%2 == 1 {
		return sorted[n/2]
	}
	return (sorted[n/2-1] + sorted[n/2]) / 2
}

func stddev(xs []float64) float64 {
	if len(xs) < 2 {
		return 0
	}
	var sum float64
	for _, x := range xs {
		sum += x
	}
	mean := sum / float64(len(xs))
	var ss float64
	for _, x := range xs {
		d := x - mean
		ss += d * d
	}
	return math.Sqrt(ss / float64(len(xs)-1))
}

func minOf(xs []float64) float64 {
	if len(xs) == 0 {
		return 0
	}
	m := xs[0]
	for _, x := range xs[1:] {
		if x < m {
			m = x
		}
	}
	return m
}

func maxOf(xs []float64) float64 {
	if len(xs) == 0 {
		return 0
	}
	m := xs[0]
	for _, x := range xs[1:] {
		if x > m {
			m = x
		}
	}
	return m
}

// PrintComparisonTable prints a side-by-side comparison to stdout, showing
// the median per metric plus the [min..max] range across trials.
func PrintComparisonTable(aggregates []AggregateResult) {
	fmt.Println()
	fmt.Println("══════════════════════════════════════════════════════════════════")
	fmt.Println("  BENCHMARK RESULTS")
	fmt.Println("══════════════════════════════════════════════════════════════════")
	fmt.Println()

	w := tabwriter.NewWriter(os.Stdout, 2, 4, 3, ' ', 0)
	fmt.Fprintf(w, "  Engine\tThroughput (median)\tp50\tp99\tp99.9\tAvg Latency\n")
	fmt.Fprintf(w, "  ──────\t───────────────────\t───\t───\t─────\t───────────\n")

	for _, a := range aggregates {
		fmt.Fprintf(w, "  %s\t%s ops/s\t%.3f ms\t%.3f ms\t%.3f ms\t%.3f ms\n",
			a.Engine,
			formatOps(a.Throughput.Median),
			a.P50.Median, a.P99.Median, a.P999.Median, a.AvgLatency.Median,
		)
		if len(a.Trials) > 1 {
			fmt.Fprintf(w, "  \t[%s..%s]\t[%.2f..%.2f]\t[%.2f..%.2f]\t[%.2f..%.2f]\t[%.2f..%.2f]\n",
				formatOps(a.Throughput.Min), formatOps(a.Throughput.Max),
				a.P50.Min, a.P50.Max,
				a.P99.Min, a.P99.Max,
				a.P999.Min, a.P999.Max,
				a.AvgLatency.Min, a.AvgLatency.Max,
			)
		}
	}
	w.Flush()
	fmt.Println()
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
