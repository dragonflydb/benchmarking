package cmd

import (
	"os"
	"path/filepath"
	"testing"
)

func mkTemp(t *testing.T, name, data string) string {
	t.Helper()
	dir := t.TempDir()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte(data), 0o644); err != nil {
		t.Fatalf("write temp: %v", err)
	}
	return p
}

func memtierFixture(throughput float64) string {
	tpl := `{
      "run_id": "t",
      "created_at": "2026-01-01T00:00:00Z",
      "completed_at": "2026-01-01T00:00:01Z",
      "status": "completed",
      "region": "us-east-1",
      "server_instance": "m7g.large",
      "client_instance": "c7g.large",
      "memtier": {"threads":1,"clients":1,"requests":1,"ratio":"1:10","data_size":1,"pipeline":1,"distinct_client_seed":false},
      "warmup_requests": 0,
      "trials": 1,
      "engines": [
        {"engine":"dragonfly","trials":[],"throughput":{"median":` + f2s(throughput) + `,"min":0,"max":0,"stddev":0},
         "p50":{"median":1,"min":0,"max":0,"stddev":0},
         "p99":{"median":2,"min":0,"max":0,"stddev":0},
         "p999":{"median":3,"min":0,"max":0,"stddev":0},
         "avg_latency":{"median":1.5,"min":0,"max":0,"stddev":0}}
      ]
    }`
	return tpl
}

func f2s(f float64) string {
	return trimTrailingZeros(floatStr(f))
}
func floatStr(f float64) string {
	s := ""
	if f == 0 {
		return "0"
	}
	n := int64(f * 10000)
	sign := ""
	if n < 0 {
		sign = "-"
		n = -n
	}
	whole := n / 10000
	frac := n % 10000
	fracStr := ""
	for i := 0; i < 4; i++ {
		fracStr = string(rune('0'+frac%10)) + fracStr
		frac /= 10
	}
	wholeStr := ""
	if whole == 0 {
		wholeStr = "0"
	} else {
		for whole > 0 {
			wholeStr = string(rune('0'+whole%10)) + wholeStr
			whole /= 10
		}
	}
	s = sign + wholeStr + "." + fracStr
	return s
}
func trimTrailingZeros(s string) string { return s }

func TestCompare_MemtierNoRegression(t *testing.T) {
	base := mkTemp(t, "base.json", memtierFixture(100000))
	cand := mkTemp(t, "cand.json", memtierFixture(100000))
	dev, _ := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	defer dev.Close()
	rc, err := runCompare(base, cand, 5, "table", dev)
	if err != nil {
		t.Fatalf("runCompare: %v", err)
	}
	if rc != 0 {
		t.Errorf("expected rc=0 for no regression, got %d", rc)
	}
}

func TestCompare_MemtierBigRegression(t *testing.T) {
	base := mkTemp(t, "base.json", memtierFixture(100000))
	cand := mkTemp(t, "cand.json", memtierFixture(80000))
	dev, _ := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	defer dev.Close()
	rc, err := runCompare(base, cand, 5, "table", dev)
	if err != nil {
		t.Fatalf("runCompare: %v", err)
	}
	if rc != 1 {
		t.Errorf("expected rc=1 for big regression, got %d", rc)
	}
}

func TestCompare_SmallChangeWithinThreshold(t *testing.T) {
	base := mkTemp(t, "base.json", memtierFixture(100000))
	cand := mkTemp(t, "cand.json", memtierFixture(97000))
	dev, _ := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	defer dev.Close()
	rc, err := runCompare(base, cand, 5, "table", dev)
	if err != nil {
		t.Fatalf("runCompare: %v", err)
	}
	if rc != 0 {
		t.Errorf("expected rc=0 for within-threshold change, got %d", rc)
	}
}

func TestCompare_ShapeMismatch(t *testing.T) {
	base := mkTemp(t, "base.json", memtierFixture(100000))
	cand := mkTemp(t, "cand.json", `{"scenario":"replication","cases":[]}`)
	dev, _ := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	defer dev.Close()
	rc, err := runCompare(base, cand, 5, "table", dev)
	if err != nil {
		t.Fatalf("runCompare: %v", err)
	}
	if rc != 2 {
		t.Errorf("expected rc=2 for shape mismatch, got %d", rc)
	}
}

func TestCompare_ReplicationNoRegression(t *testing.T) {
	payload := `{
  "scenario":"replication",
  "cases":[{"run_name":"qps=100000","series":[{"t_sec":0,"rps":100000,"p99_us":500},{"t_sec":1,"rps":99000,"p99_us":510}],"sync_duration_ms":1000,"termination_reason":"timeout"}]
}`
	base := mkTemp(t, "base.json", payload)
	cand := mkTemp(t, "cand.json", payload)
	dev, _ := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	defer dev.Close()
	rc, err := runCompare(base, cand, 5, "table", dev)
	if err != nil {
		t.Fatalf("runCompare: %v", err)
	}
	if rc != 0 {
		t.Errorf("expected rc=0 for no regression, got %d", rc)
	}
}

func TestCompare_ReplicationRPSRegression(t *testing.T) {
	basePayload := `{"scenario":"replication","cases":[{"run_name":"qps=100000","series":[{"t_sec":0,"rps":100000,"p99_us":500}],"sync_duration_ms":1000}]}`
	candPayload := `{"scenario":"replication","cases":[{"run_name":"qps=100000","series":[{"t_sec":0,"rps":50000,"p99_us":500}],"sync_duration_ms":1000}]}`
	base := mkTemp(t, "base.json", basePayload)
	cand := mkTemp(t, "cand.json", candPayload)
	dev, _ := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	defer dev.Close()
	rc, err := runCompare(base, cand, 10, "table", dev)
	if err != nil {
		t.Fatalf("runCompare: %v", err)
	}
	if rc != 1 {
		t.Errorf("expected rc=1 for RPS regression, got %d", rc)
	}
}

func commandsFixture(setThroughput float64) string {
	return `{
  "scenario": "commands",
  "run_id": "t",
  "setup_id": "percmd",
  "created_at": "2026-07-06T12:00:00Z",
  "completed_at": "2026-07-06T13:00:00Z",
  "status": "completed",
  "region": "us-east-1",
  "server_instance": "m7g.8xlarge",
  "client_instance": "c6gn.8xlarge",
  "memtier": {"threads":32,"clients":5,"pipeline":20,"data_size":256,"key_maximum":1000000,"test_time_sec":30,"warmup_time_sec":10},
  "trials": 1,
  "commands": [
    {"command":"SET","template":"SET __key__ __data__","engines":[
      {"engine":"dragonfly","trials":[],"throughput":{"median":` + f2s(setThroughput) + `,"min":0,"max":0,"stddev":0},
       "p50":{"median":1,"min":0,"max":0,"stddev":0},
       "p99":{"median":2,"min":0,"max":0,"stddev":0},
       "p999":{"median":3,"min":0,"max":0,"stddev":0},
       "avg_latency":{"median":1.5,"min":0,"max":0,"stddev":0}}
    ]},
    {"command":"GET","template":"GET __key__","engines":[
      {"engine":"dragonfly","trials":[],"throughput":{"median":3000000,"min":0,"max":0,"stddev":0},
       "p50":{"median":1,"min":0,"max":0,"stddev":0},
       "p99":{"median":2,"min":0,"max":0,"stddev":0},
       "p999":{"median":3,"min":0,"max":0,"stddev":0},
       "avg_latency":{"median":1.5,"min":0,"max":0,"stddev":0}}
    ]}
  ]
}`
}

func TestCompare_CommandsNoRegression(t *testing.T) {
	base := mkTemp(t, "base.json", commandsFixture(2_000_000))
	cand := mkTemp(t, "cand.json", commandsFixture(2_000_000))
	dev, _ := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	defer dev.Close()
	rc, err := runCompare(base, cand, 5, "table", dev)
	if err != nil {
		t.Fatalf("runCompare: %v", err)
	}
	if rc != 0 {
		t.Errorf("expected rc=0 for no regression, got %d", rc)
	}
}

func TestCompare_CommandsThroughputRegression(t *testing.T) {
	base := mkTemp(t, "base.json", commandsFixture(2_000_000))
	cand := mkTemp(t, "cand.json", commandsFixture(1_500_000))
	dev, _ := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	defer dev.Close()
	rc, err := runCompare(base, cand, 5, "table", dev)
	if err != nil {
		t.Fatalf("runCompare: %v", err)
	}
	if rc != 1 {
		t.Errorf("expected rc=1 for SET throughput regression, got %d", rc)
	}
}

func TestCompare_CommandsVsMemtierShapeMismatch(t *testing.T) {
	base := mkTemp(t, "base.json", commandsFixture(2_000_000))
	cand := mkTemp(t, "cand.json", memtierFixture(100000))
	dev, _ := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	defer dev.Close()
	rc, err := runCompare(base, cand, 5, "table", dev)
	if err != nil {
		t.Fatalf("runCompare: %v", err)
	}
	if rc != 2 {
		t.Errorf("expected rc=2 for shape mismatch, got %d", rc)
	}
}

func TestSniffShape_Commands(t *testing.T) {
	shape, err := sniffShape([]byte(commandsFixture(1)))
	if err != nil {
		t.Fatalf("sniffShape: %v", err)
	}
	if shape != shapeCommands {
		t.Errorf("shape = %q, want %q", shape, shapeCommands)
	}
	// Sniffing must also work without the explicit scenario tag.
	shape, err = sniffShape([]byte(`{"commands":[{"command":"SET"}]}`))
	if err != nil {
		t.Fatalf("sniffShape (no tag): %v", err)
	}
	if shape != shapeCommands {
		t.Errorf("shape (no tag) = %q, want %q", shape, shapeCommands)
	}
}

func TestCompare_MissingFile(t *testing.T) {
	dev, _ := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	defer dev.Close()
	rc, err := runCompare("/nope/a.json", "/nope/b.json", 5, "table", dev)
	if err != nil {
		t.Fatalf("runCompare: %v", err)
	}
	if rc != 2 {
		t.Errorf("expected rc=2 for missing file, got %d", rc)
	}
}

func TestCompare_InvalidJSON(t *testing.T) {
	base := mkTemp(t, "base.json", "not json")
	cand := mkTemp(t, "cand.json", memtierFixture(1))
	dev, _ := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	defer dev.Close()
	rc, err := runCompare(base, cand, 5, "table", dev)
	if err != nil {
		t.Fatalf("runCompare: %v", err)
	}
	if rc != 2 {
		t.Errorf("expected rc=2 for invalid JSON, got %d", rc)
	}
}
