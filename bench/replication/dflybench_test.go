package replication

import (
	"strings"
	"testing"
	"time"
)

func TestParseDflyBenchLine(t *testing.T) {
	cases := []struct {
		name     string
		line     string
		wantRPS  int
		wantP99  int
		matchRPS bool
		matchP99 bool
	}{
		{
			name:     "rps line",
			line:     "I20260101 RPS(now/agg): 98421/97215",
			wantRPS:  98421,
			matchRPS: true,
		},
		{
			name:     "p99 line",
			line:     "I20260101 p99_lat(us): 1230",
			wantP99:  1230,
			matchP99: true,
		},
		{
			name:     "combined metrics line",
			line:     "stat: RPS(now/agg): 50000/49000 p99_lat(us): 500",
			wantRPS:  50000,
			wantP99:  500,
			matchRPS: true,
			matchP99: true,
		},
		{
			name: "unrelated line produces no match",
			line: "Connected to host 10.0.1.5:6379",
		},
		{
			name: "malformed rps (non-digit) does not match",
			line: "RPS(now/agg): abc/xyz",
		},
	}
	for _, c := range cases {
		c := c
		t.Run(c.name, func(t *testing.T) {
			rps, p99, mr, mp := ParseDflyBenchLine(c.line)
			if mr != c.matchRPS {
				t.Errorf("matchRPS: got %v want %v (line=%q)", mr, c.matchRPS, c.line)
			}
			if mp != c.matchP99 {
				t.Errorf("matchP99: got %v want %v (line=%q)", mp, c.matchP99, c.line)
			}
			if mr && rps != c.wantRPS {
				t.Errorf("rps: got %d want %d", rps, c.wantRPS)
			}
			if mp && p99 != c.wantP99 {
				t.Errorf("p99: got %d want %d", p99, c.wantP99)
			}
		})
	}
}

func TestBuildDflyBenchArgs(t *testing.T) {
	cfg := &ReplicationConfig{
		PreloadKeys: 1_000_000,
		ValueSize:   256,
		TestTime:    60 * time.Second,
	}

	t.Run("preload mode mirrors upstream PRELOAD_BASE", func(t *testing.T) {
		got := BuildDflyBenchArgs("10.0.1.5", 6379, "preload", cfg, Case{QPS: 100000})
		for _, must := range []string{
			"dfly_bench",
			"--h=10.0.1.5",
			"--p=6379",
			"-d 256",
			"--ratio=1:0",
			"--proactor_threads=4",
			"-c=15",
			"--pipeline=10",
			"--key_maximum=1000000",
			"--test_time=30",
			"--qps=0",
		} {
			if !strings.Contains(got, must) {
				t.Errorf("preload missing %q in %q", must, got)
			}
		}
		for _, forbidden := range []string{"--host=", "--port=", "--clients=", "--sequential_key", "--key_dist=S", "--c=1", "--n="} {
			if strings.Contains(got, forbidden) {
				t.Errorf("preload must not use legacy flag %q, got %q", forbidden, got)
			}
		}
	})

	t.Run("load mode with qps, default ratio", func(t *testing.T) {
		got := BuildDflyBenchArgs("10.0.1.5", 6379, "load", cfg, Case{QPS: 100000})
		for _, must := range []string{
			"--h=10.0.1.5", "--p=6379",
			"-d 256",
			"--test_time=60", "--qps=100000", "--ratio=1:1",
			"--proactor_threads=1",
			"-c=2",
			"--pipeline=5",
			"--key_maximum=1000000",
		} {
			if !strings.Contains(got, must) {
				t.Errorf("load missing %q in %q", must, got)
			}
		}
		for _, forbidden := range []string{"--host=", "--port=", "--clients=", "-c=32", "--pipeline=20"} {
			if strings.Contains(got, forbidden) {
				t.Errorf("load must not use legacy flag %q, got %q", forbidden, got)
			}
		}
	})

	t.Run("load mode custom ratio threads through (1:0 for SET-only workload)", func(t *testing.T) {
		setOnlyCfg := *cfg
		setOnlyCfg.Ratio = "1:0"
		got := BuildDflyBenchArgs("10.0.1.5", 6379, "load", &setOnlyCfg, Case{QPS: 100000})
		if !strings.Contains(got, "--ratio=1:0") {
			t.Errorf("expected --ratio=1:0 to thread through, got %q", got)
		}
		if strings.Contains(got, "--ratio=1:1") {
			t.Errorf("expected default 1:1 to be overridden, still present in %q", got)
		}
	})

	t.Run("load mode maxload emits --qps=0 (unbounded)", func(t *testing.T) {
		got := BuildDflyBenchArgs("10.0.1.5", 6379, "load", cfg, Case{QPS: 0})
		if !strings.Contains(got, "--qps=0") {
			t.Errorf("maxload must carry --qps=0 (unbounded), got %q", got)
		}
		if !strings.Contains(got, "--test_time=60") {
			t.Errorf("maxload missing --test_time, got %q", got)
		}
	})

	t.Run("preload mode ignores cfg.Ratio and stays 1:0", func(t *testing.T) {
		cfgWithRatio := *cfg
		cfgWithRatio.Ratio = "1:1"
		got := BuildDflyBenchArgs("10.0.1.5", 6379, "preload", &cfgWithRatio, Case{QPS: 100000})
		if !strings.Contains(got, "--ratio=1:0") {
			t.Errorf("preload must stay --ratio=1:0 regardless of cfg.Ratio, got %q", got)
		}
	})

	t.Run("unknown mode returns empty", func(t *testing.T) {
		got := BuildDflyBenchArgs("x", 1, "bogus", cfg, Case{})
		if got != "" {
			t.Errorf("unknown mode should be empty, got %q", got)
		}
	})
}
