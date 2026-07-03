package replication

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestWriteCSV_MatchesPlaygroundSchema(t *testing.T) {
	r := &ReplicationRunResults{
		Cases: []ReplicationCase{
			{
				Name: "qps=100000",
				Series: []RepSample{
					{TSec: 0, RPS: 98421, P99MicroSec: 1230},
					{TSec: 1, RPS: 99102, P99MicroSec: 1180},
				},
			},
			{
				Name: "maxload",
				Series: []RepSample{
					{TSec: 0, RPS: 150000, P99MicroSec: 800},
				},
			},
		},
	}
	var buf bytes.Buffer
	if err := WriteCSV(&buf, r); err != nil {
		t.Fatalf("WriteCSV: %v", err)
	}

	rdr := csv.NewReader(&buf)
	rows, err := rdr.ReadAll()
	if err != nil {
		t.Fatalf("csv parse: %v", err)
	}
	if len(rows) != 4 {
		t.Fatalf("expected 4 rows, got %d: %+v", len(rows), rows)
	}

	wantHeader := []string{"Run_Name", "Time_Seconds", "RPS_Now", "p99_Latency_us"}
	for i, col := range wantHeader {
		if rows[0][i] != col {
			t.Errorf("header col %d: got %q want %q", i, rows[0][i], col)
		}
	}

	wantRows := [][]string{
		{"qps=100000", "0", "98421", "1230"},
		{"qps=100000", "1", "99102", "1180"},
		{"maxload", "0", "150000", "800"},
	}
	for i, want := range wantRows {
		for j, col := range want {
			if rows[i+1][j] != col {
				t.Errorf("row %d col %d: got %q want %q", i+1, j, rows[i+1][j], col)
			}
		}
	}
}

func TestWriteJSON_RoundTrip(t *testing.T) {
	r := &ReplicationRunResults{
		Scenario:     "replication",
		RunID:        "20260101-000000",
		SetupID:      "test-setup",
		CreatedAt:    time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
		CompletedAt:  time.Date(2026, 1, 1, 0, 5, 0, 0, time.UTC),
		DflyBenchRef: "main",
		Cases: []ReplicationCase{
			{
				Name:              "qps=100000",
				SyncDurationMs:    2345,
				TerminationReason: "timeout",
				Series: []RepSample{
					{TSec: 0, RPS: 100000, P99MicroSec: 1000},
				},
			},
		},
	}
	var buf bytes.Buffer
	if err := WriteJSON(&buf, r); err != nil {
		t.Fatalf("WriteJSON: %v", err)
	}
	if !strings.Contains(buf.String(), `"scenario": "replication"`) {
		t.Errorf("expected scenario tag in JSON: %s", buf.String())
	}

	got, err := ReadJSON(buf.Bytes())
	if err != nil {
		t.Fatalf("ReadJSON: %v", err)
	}
	if got.Scenario != "replication" {
		t.Errorf("scenario: got %q want replication", got.Scenario)
	}
	if len(got.Cases) != 1 {
		t.Fatalf("cases: got %d want 1", len(got.Cases))
	}
	if got.Cases[0].SyncDurationMs != 2345 {
		t.Errorf("sync_duration_ms: got %d want 2345", got.Cases[0].SyncDurationMs)
	}
	if got.Cases[0].TerminationReason != "timeout" {
		t.Errorf("termination_reason mismatch: %q", got.Cases[0].TerminationReason)
	}
}

func TestReadJSON_Invalid(t *testing.T) {
	_, err := ReadJSON([]byte("not json"))
	if err == nil {
		t.Fatal("expected error on invalid JSON, got nil")
	}
}

func TestRepSample_JSONShape(t *testing.T) {
	b, err := json.Marshal(RepSample{TSec: 1, RPS: 2, P99MicroSec: 3})
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != `{"t_sec":1,"rps":2,"p99_us":3}` {
		t.Errorf("unexpected JSON shape: %s", b)
	}
}
