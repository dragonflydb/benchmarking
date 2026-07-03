package bench

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// totalsRowRe matches the "Totals" line of memtier's ALL STATS table.
// Spacing and column counts drift between versions, so it anchors on the
// word "Totals" followed by whitespace-separated numeric columns:
//
//	Totals       123456.78      0.00      2.32000     2.10000     3.74300     5.18300     30.45
//
// (ops/sec, hits/sec, avg_latency, p50, p99, p99.9, ...)
var totalsRowRe = regexp.MustCompile(`(?m)^\s*Totals\s+` +
	`([\d\.]+)\s+` + // ops/sec
	`[\d\.]+\s+` + // hits/sec (ignored)
	`(?:[\d\.]+\s+)?` + // optional misses column in some versions
	`([\d\.]+)\s+` + // avg latency
	`([\d\.]+)\s+` + // p50
	`([\d\.]+)\s+` + // p99
	`([\d\.]+)`) // p99.9

// ParseMemtierText extracts headline metrics from the ALL STATS table on
// memtier's stdout. It is the fallback for when the JSON output lacks a
// usable avg-latency value.
func ParseMemtierText(engineName, stdout string) (*BenchmarkResult, error) {
	if stdout == "" {
		return nil, fmt.Errorf("empty memtier stdout")
	}
	m := totalsRowRe.FindStringSubmatch(stdout)
	if m == nil {
		return nil, fmt.Errorf("no Totals row found in memtier stdout")
	}
	parse := func(s string) float64 {
		f, _ := strconv.ParseFloat(strings.TrimSpace(s), 64)
		return f
	}
	return &BenchmarkResult{
		Engine:     engineName,
		Throughput: parse(m[1]),
		AvgLatency: parse(m[2]),
		P50:        parse(m[3]),
		P99:        parse(m[4]),
		P999:       parse(m[5]),
	}, nil
}
