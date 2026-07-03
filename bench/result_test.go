package bench

import (
	"math"
	"os"
	"path/filepath"
	"testing"
)

func TestParseMemtierJSON_LegacyAvgLatency(t *testing.T) {
	data := readFixture(t, "memtier-legacy.json")
	r, err := ParseMemtierJSON("dragonfly", data)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if r.Throughput != 1234567 {
		t.Errorf("throughput: got %v want 1234567", r.Throughput)
	}
	if !approxEqual(r.AvgLatency, 2.32) {
		t.Errorf("avg latency: got %v want 2.32", r.AvgLatency)
	}
	if !approxEqual(r.P50, 2.10) || !approxEqual(r.P99, 3.74) || !approxEqual(r.P999, 5.18) {
		t.Errorf("percentiles wrong: %+v", r)
	}
}

func TestParseMemtierJSON_LatenciesBlock(t *testing.T) {
	data := readFixture(t, "memtier-latencies.json")
	r, err := ParseMemtierJSON("redis", data)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if !approxEqual(r.AvgLatency, 4.72) {
		t.Errorf("avg latency from Latencies.Avg: got %v want 4.72", r.AvgLatency)
	}
	if !approxEqual(r.P99, 7.10) {
		t.Errorf("p99: got %v want 7.10", r.P99)
	}
}

func TestParseMemtierJSON_PercentileLatenciesAvg(t *testing.T) {
	data := readFixture(t, "memtier-pctavg.json")
	r, err := ParseMemtierJSON("valkey", data)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if !approxEqual(r.AvgLatency, 3.43) {
		t.Errorf("avg latency from Percentile Latencies.AVG: got %v want 3.43", r.AvgLatency)
	}
}

func TestParseMemtierText_Fallback(t *testing.T) {
	data := readFixture(t, "memtier-totals.txt")
	r, err := ParseMemtierText("dragonfly", string(data))
	if err != nil {
		t.Fatalf("parse text: %v", err)
	}
	if !approxEqual(r.Throughput, 1234567) {
		t.Errorf("throughput: got %v", r.Throughput)
	}
	if !approxEqual(r.AvgLatency, 2.32) {
		t.Errorf("avg latency: got %v", r.AvgLatency)
	}
	if !approxEqual(r.P50, 2.10) || !approxEqual(r.P99, 3.74) || !approxEqual(r.P999, 5.18) {
		t.Errorf("percentiles wrong: %+v", r)
	}
}

func TestParseWithFallback_RecoversAvgLatency(t *testing.T) {
	jsonBad := []byte(`{"ALL STATS":{"Totals":{"Ops/sec":1234567.0,"Percentile Latencies":{"p50.00":2.10,"p99.00":3.74,"p99.90":5.18}}}}`)
	stdout := string(readFixture(t, "memtier-totals.txt"))
	r, err := ParseWithFallback("dragonfly", jsonBad, stdout)
	if err != nil {
		t.Fatalf("fallback: %v", err)
	}
	if !approxEqual(r.AvgLatency, 2.32) {
		t.Errorf("expected fallback to recover avg latency 2.32, got %v", r.AvgLatency)
	}
	if !approxEqual(r.P99, 3.74) {
		t.Errorf("expected p99 from JSON to win, got %v", r.P99)
	}
}

func TestParseWithFallback_DetectsRoundedAvg(t *testing.T) {
	jsonBuggy := []byte(`{"ALL STATS":{"Totals":{"Ops/sec":1234567.0,"Latency":2,"Percentile Latencies":{"p50.00":2.10,"p99.00":3.74,"p99.90":5.18}}}}`)
	stdout := string(readFixture(t, "memtier-totals.txt"))
	r, err := ParseWithFallback("dragonfly", jsonBuggy, stdout)
	if err != nil {
		t.Fatalf("fallback: %v", err)
	}
	if !approxEqual(r.AvgLatency, 2.32) {
		t.Errorf("expected fallback to override rounded avg, got %v", r.AvgLatency)
	}
}

func TestAggregate_MedianMinMaxStddev(t *testing.T) {
	trials := []TrialResult{
		{Trial: 1, Throughput: 1000, P50: 2.0, P99: 4.0, P999: 6.0, AvgLatency: 2.5},
		{Trial: 2, Throughput: 1100, P50: 2.2, P99: 4.2, P999: 6.2, AvgLatency: 2.6},
		{Trial: 3, Throughput: 1200, P50: 2.4, P99: 4.4, P999: 6.4, AvgLatency: 2.7},
	}
	agg := Aggregate("dragonfly", "v1", trials)
	if agg.Engine != "dragonfly" || agg.Version != "v1" {
		t.Errorf("header wrong: %+v", agg)
	}
	if !approxEqual(agg.Throughput.Median, 1100) {
		t.Errorf("median throughput: got %v want 1100", agg.Throughput.Median)
	}
	if !approxEqual(agg.Throughput.Min, 1000) || !approxEqual(agg.Throughput.Max, 1200) {
		t.Errorf("throughput min/max: got [%v..%v]", agg.Throughput.Min, agg.Throughput.Max)
	}
	if !approxEqual(agg.Throughput.Stddev, 100.0) {
		t.Errorf("throughput stddev: got %v want 100", agg.Throughput.Stddev)
	}
	if !approxEqual(agg.AvgLatency.Median, 2.6) {
		t.Errorf("avg latency median: got %v want 2.6", agg.AvgLatency.Median)
	}
}

func TestAggregate_EvenSampleCount(t *testing.T) {
	trials := []TrialResult{
		{Trial: 1, Throughput: 100},
		{Trial: 2, Throughput: 200},
		{Trial: 3, Throughput: 300},
		{Trial: 4, Throughput: 400},
	}
	agg := Aggregate("x", "", trials)
	if !approxEqual(agg.Throughput.Median, 250) {
		t.Errorf("even-count median: got %v want 250", agg.Throughput.Median)
	}
}

func TestAggregate_Empty(t *testing.T) {
	agg := Aggregate("x", "", nil)
	if agg.Throughput.Median != 0 || len(agg.Trials) != 0 {
		t.Errorf("expected zero aggregate for empty trials, got %+v", agg)
	}
}

func readFixture(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatalf("read fixture %s: %v", name, err)
	}
	return data
}

func approxEqual(a, b float64) bool {
	return math.Abs(a-b) < 1e-6
}
