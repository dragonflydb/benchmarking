package replication

import (
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"time"
)

// ReplicationRunResults is the results.json schema for a single
// dfbench run-replication invocation.
type ReplicationRunResults struct {
	Scenario        string            `json:"scenario"` // always "replication"
	RunID           string            `json:"run_id"`
	SetupID         string            `json:"setup_id"`
	CreatedAt       time.Time         `json:"created_at"`
	CompletedAt     time.Time         `json:"completed_at"`
	Region          string            `json:"region"`
	MasterInstance  string            `json:"master_instance"`
	ReplicaInstance string            `json:"replica_instance"`
	ClientInstance  string            `json:"client_instance"`
	DflyBenchRef    string            `json:"dfly_bench_ref"`
	Cases           []ReplicationCase `json:"cases"`
}

// ReplicationCase is the result of one case in the QPS sweep. Series is the
// time-ordered list of samples scraped from dfly_bench stdout.
type ReplicationCase struct {
	Name              string      `json:"run_name"`
	PreloadArgs       string      `json:"preload_args"`
	LoadArgs          string      `json:"load_args"`
	MasterFlags       []string    `json:"master_flags"`
	ReplicaFlags      []string    `json:"replica_flags"`
	Series            []RepSample `json:"series"`
	SyncDurationMs    int64       `json:"sync_duration_ms"`
	TerminationReason string      `json:"termination_reason"`
}

// RepSample is one (time, RPS, p99) sample from dfly_bench stdout.
// Short JSON names keep the series arrays compact.
type RepSample struct {
	TSec        int `json:"t_sec"`
	RPS         int `json:"rps"`
	P99MicroSec int `json:"p99_us"`
}

// PlaygroundCSVHeader matches the column order of
// playground/replication-bench/benchmark_results.csv so the upstream
// compare.py works unchanged against dfbench output.
var PlaygroundCSVHeader = []string{"Run_Name", "Time_Seconds", "RPS_Now", "p99_Latency_us"}

// WriteJSON writes r as indented JSON.
func WriteJSON(w io.Writer, r *ReplicationRunResults) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(r)
}

// WriteCSV writes one row per sample across every case, in the playground
// CSV column order.
func WriteCSV(w io.Writer, r *ReplicationRunResults) error {
	cw := csv.NewWriter(w)
	defer cw.Flush()
	if err := cw.Write(PlaygroundCSVHeader); err != nil {
		return err
	}
	for _, c := range r.Cases {
		for _, s := range c.Series {
			row := []string{
				c.Name,
				strconv.Itoa(s.TSec),
				strconv.Itoa(s.RPS),
				strconv.Itoa(s.P99MicroSec),
			}
			if err := cw.Write(row); err != nil {
				return err
			}
		}
	}
	cw.Flush()
	return cw.Error()
}

// ReadJSON parses a ReplicationRunResults from JSON.
func ReadJSON(data []byte) (*ReplicationRunResults, error) {
	var r ReplicationRunResults
	if err := json.Unmarshal(data, &r); err != nil {
		return nil, fmt.Errorf("unmarshal replication results: %w", err)
	}
	return &r, nil
}
