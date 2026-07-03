package commands

import (
	"bytes"
	"encoding/csv"
	"strings"
	"testing"
	"time"

	"github.com/dragonflydb/benchmarking/bench"
)

func sampleResults() *CommandRunResults {
	return &CommandRunResults{
		Scenario:       ScenarioTag,
		RunID:          "20260706-120000",
		SetupID:        "percmd",
		CreatedAt:      time.Date(2026, 7, 6, 12, 0, 0, 0, time.UTC),
		CompletedAt:    time.Date(2026, 7, 6, 13, 0, 0, 0, time.UTC),
		Status:         "completed",
		Region:         "us-east-1",
		ServerInstance: "m7g.8xlarge",
		ClientInstance: "c6gn.8xlarge",
		Memtier: Metadata{
			Threads: 32, Clients: 5, Pipeline: 20, DataSize: 256,
			KeyMaximum: 1_000_000, TestTime: 30, WarmupTime: 10,
		},
		Trials: 2,
		Commands: []CommandResult{
			{
				Command:  "SET",
				Template: "SET __key__ __data__",
				Engines: []bench.AggregateResult{
					{
						Engine:  "dragonfly",
						Version: "v1.27.0",
						Trials: []bench.TrialResult{
							{Trial: 1, Throughput: 2_600_000, P50: 1.1, P99: 2.2, P999: 3.3, AvgLatency: 1.2},
							{Trial: 2, Throughput: 2_700_000, P50: 1.0, P99: 2.1, P999: 3.2, AvgLatency: 1.1},
						},
						Throughput: bench.Stats{Median: 2_650_000, Min: 2_600_000, Max: 2_700_000},
						P50:        bench.Stats{Median: 1.05, Min: 1.0, Max: 1.1},
						P99:        bench.Stats{Median: 2.15, Min: 2.1, Max: 2.2},
						P999:       bench.Stats{Median: 3.25, Min: 3.2, Max: 3.3},
						AvgLatency: bench.Stats{Median: 1.15, Min: 1.1, Max: 1.2},
					},
				},
			},
			{
				Command:     "DEL",
				Template:    "DEL __key__",
				Approximate: true,
				Engines: []bench.AggregateResult{
					{
						Engine: "redis",
						Trials: []bench.TrialResult{
							{Trial: 1, Throughput: 900_000, P50: 2.0, P99: 4.0, P999: 6.0, AvgLatency: 2.5},
						},
						Throughput: bench.Stats{Median: 900_000, Min: 900_000, Max: 900_000},
					},
				},
			},
		},
	}
}

func TestResults_JSONRoundTrip(t *testing.T) {
	orig := sampleResults()
	var buf bytes.Buffer
	if err := WriteJSON(&buf, orig); err != nil {
		t.Fatalf("WriteJSON: %v", err)
	}

	got, err := ReadJSON(buf.Bytes())
	if err != nil {
		t.Fatalf("ReadJSON: %v", err)
	}
	if got.Scenario != ScenarioTag {
		t.Errorf("scenario = %q, want %q", got.Scenario, ScenarioTag)
	}
	if len(got.Commands) != 2 {
		t.Fatalf("commands = %d, want 2", len(got.Commands))
	}
	if got.Commands[0].Command != "SET" || got.Commands[1].Command != "DEL" {
		t.Errorf("command order not preserved: %s, %s", got.Commands[0].Command, got.Commands[1].Command)
	}
	if !got.Commands[1].Approximate {
		t.Error("DEL should round-trip as approximate")
	}
	set := got.Commands[0].Engines[0]
	if set.Throughput.Median != 2_650_000 {
		t.Errorf("SET dragonfly median throughput = %f, want 2650000", set.Throughput.Median)
	}
	if len(set.Trials) != 2 {
		t.Errorf("SET dragonfly trials = %d, want 2", len(set.Trials))
	}
}

func TestResults_CSV(t *testing.T) {
	var buf bytes.Buffer
	if err := WriteCSV(&buf, sampleResults()); err != nil {
		t.Fatalf("WriteCSV: %v", err)
	}

	rows, err := csv.NewReader(&buf).ReadAll()
	if err != nil {
		t.Fatalf("parse CSV: %v", err)
	}
	// header + (SET: 2 trials + median) + (DEL: 1 trial + median)
	if len(rows) != 6 {
		t.Fatalf("rows = %d, want 6", len(rows))
	}
	wantHeader := "run_id,command,engine,version,trial,throughput_ops_per_sec,p50_ms,p99_ms,p999_ms,avg_latency_ms"
	if strings.Join(rows[0], ",") != wantHeader {
		t.Errorf("header = %q, want %q", strings.Join(rows[0], ","), wantHeader)
	}
	if rows[3][1] != "SET" || rows[3][4] != "median" {
		t.Errorf("row 3 should be the SET median row, got %v", rows[3])
	}
	if rows[5][1] != "DEL" || rows[5][4] != "median" {
		t.Errorf("row 5 should be the DEL median row, got %v", rows[5])
	}
}

func TestResults_PrintTable(t *testing.T) {
	var buf bytes.Buffer
	PrintTable(&buf, sampleResults())
	out := buf.String()

	for _, want := range []string{"SET", "DEL", "dragonfly", "redis", "2.65M ops/s", "approximate"} {
		if !strings.Contains(out, want) {
			t.Errorf("table output missing %q:\n%s", want, out)
		}
	}
}
