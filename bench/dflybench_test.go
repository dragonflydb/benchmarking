package bench

import (
	"strings"
	"testing"
)

func TestBuildDflyBenchCmd_SET(t *testing.T) {
	cfg := &DflyBenchConfig{
		ServerHost:      "10.0.0.1",
		ServerPort:      6379,
		ProactorThreads: 32,
		ConnsPerThread:  5,
		Pipeline:        30,
		DataSize:        128,
		Command:         "SET __key__ __data__",
		KeyMaximum:      100_000_000,
		TestTime:        300,
		QPS:             0,
	}
	got := BuildDflyBenchCmd(cfg, "/tmp/out.json")
	want := "dfly_bench --h=10.0.0.1 --p=6379 --proactor_threads=32 -c=5 " +
		"--test_time=300 " +
		`--command="SET __key__ __data__" --key_dist=U -d 128 --pipeline=30 ` +
		"--key_maximum=100000000 " +
		"--qps=0 " +
		"--json_out_file=/tmp/out.json"
	if got != want {
		t.Fatalf("SET command drift:\n got: %q\nwant: %q", got, want)
	}
	// dfly_bench --command mode drives its own key distribution; --ratio
	// must not appear.
	if strings.Contains(got, "--ratio") {
		t.Fatalf("command mode must not emit --ratio: %q", got)
	}
}

func TestBuildDflyBenchCmd_GET(t *testing.T) {
	cfg := &DflyBenchConfig{
		ServerHost:      "10.0.0.1",
		ServerPort:      6379,
		ProactorThreads: 32,
		ConnsPerThread:  5,
		Pipeline:        120,
		DataSize:        128,
		Command:         "GET __key__",
		KeyDist:         "U",
		KeyMaximum:      100_000_000,
		TestTime:        60,
		QPS:             0,
	}
	got := BuildDflyBenchCmd(cfg, "/tmp/get.json")
	want := "dfly_bench --h=10.0.0.1 --p=6379 --proactor_threads=32 -c=5 " +
		"--test_time=60 " +
		`--command="GET __key__" --key_dist=U -d 128 --pipeline=120 ` +
		"--key_maximum=100000000 " +
		"--qps=0 " +
		"--json_out_file=/tmp/get.json"
	if got != want {
		t.Fatalf("GET command drift:\n got: %q\nwant: %q", got, want)
	}
}

func TestBuildDflyBenchCmd_PreloadRequestBounded(t *testing.T) {
	// TestTime == 0 => request-bounded (--n) preload with sequential keys.
	cfg := &DflyBenchConfig{
		ServerHost:      "10.0.0.1",
		ServerPort:      6379,
		ProactorThreads: 32,
		ConnsPerThread:  1,
		Pipeline:        30,
		DataSize:        128,
		Command:         "SET __key__ __data__",
		KeyDist:         "S",
		KeyMaximum:      100_000_000,
		Requests:        3_125_000,
		QPS:             0,
	}
	got := BuildDflyBenchCmd(cfg, "/tmp/preload.json")
	if !strings.Contains(got, "--n=3125000") {
		t.Fatalf("expected request-bounded preload (--n=3125000), got: %q", got)
	}
	if strings.Contains(got, "--test_time") {
		t.Fatalf("TestTime=0 must not emit --test_time: %q", got)
	}
	if !strings.Contains(got, "--key_dist=S") {
		t.Fatalf("expected sequential preload (--key_dist=S), got: %q", got)
	}
	if !strings.Contains(got, "-c=1") {
		t.Fatalf("expected one connection per thread for preload (-c=1), got: %q", got)
	}
}

func TestBuildDflyBenchCmd_DefaultsKeyDistToUniform(t *testing.T) {
	cfg := &DflyBenchConfig{
		ServerHost:      "10.0.0.1",
		ServerPort:      6379,
		ProactorThreads: 4,
		ConnsPerThread:  10,
		Pipeline:        20,
		DataSize:        256,
		Command:         "GET __key__",
		TestTime:        30,
	}
	got := BuildDflyBenchCmd(cfg, "/tmp/out.json")
	if !strings.Contains(got, "--key_dist=U") {
		t.Fatalf("empty KeyDist should default to U, got: %q", got)
	}
}
