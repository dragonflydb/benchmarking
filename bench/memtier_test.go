package bench

import (
	"strings"
	"testing"
)

func TestBuildMemtierCmd_Baseline(t *testing.T) {
	cfg := &MemtierConfig{
		ServerHost: "10.0.0.1",
		ServerPort: 6379,
		Threads:    4,
		Clients:    50,
		Requests:   1000,
		Ratio:      "1:10",
		DataSize:   256,
		Pipeline:   30,
	}
	got := buildMemtierCmd(cfg, "/tmp/out.json")
	want := "memtier_benchmark " +
		"--server=10.0.0.1 --port=6379 " +
		"--threads=4 --clients=50 --requests=1000 " +
		"--ratio=1:10 --data-size=256 --pipeline=30 " +
		"--json-out-file=/tmp/out.json " +
		"--hide-histogram"
	if got != want {
		t.Fatalf("baseline command drift:\n got: %q\nwant: %q", got, want)
	}
	if strings.Contains(got, "--distinct-client-seed") {
		t.Fatalf("baseline command unexpectedly contains --distinct-client-seed: %q", got)
	}
}

func TestBuildMemtierCmd_DistinctClientSeed(t *testing.T) {
	cfg := &MemtierConfig{
		ServerHost:         "10.0.0.1",
		ServerPort:         6379,
		Threads:            4,
		Clients:            50,
		Requests:           1000,
		Ratio:              "1:10",
		DataSize:           256,
		Pipeline:           30,
		DistinctClientSeed: true,
	}
	got := buildMemtierCmd(cfg, "/tmp/out.json")
	if !strings.HasSuffix(got, " --distinct-client-seed") {
		t.Fatalf("expected command to end with --distinct-client-seed, got: %q", got)
	}
}

func TestBuildMemtierCmd_ArbitraryCommand(t *testing.T) {
	cfg := &MemtierConfig{
		ServerHost: "10.0.0.1",
		ServerPort: 6379,
		Threads:    32,
		Clients:    5,
		DataSize:   256,
		Pipeline:   20,
		Command:    "SET __key__ __data__",
		TestTime:   30,
		KeyMaximum: 1_000_000,
	}
	got := buildMemtierCmd(cfg, "/tmp/out.json")
	want := "memtier_benchmark " +
		"--server=10.0.0.1 --port=6379 --threads=32 --clients=5 " +
		"--test-time=30 " +
		`--command="SET __key__ __data__" --command-key-pattern=R ` +
		"--data-size=256 --pipeline=20 " +
		"--key-maximum=1000000 " +
		"--json-out-file=/tmp/out.json --hide-histogram"
	if got != want {
		t.Fatalf("arbitrary-command drift:\n got: %q\nwant: %q", got, want)
	}
	// arbitrary-command mode must not emit --ratio or --key-pattern.
	if strings.Contains(got, "--ratio") {
		t.Fatalf("arbitrary-command mode must not emit --ratio: %q", got)
	}
	if strings.Contains(got, "--key-pattern=") && !strings.Contains(got, "--command-key-pattern=") {
		t.Fatalf("arbitrary-command mode must not emit --key-pattern: %q", got)
	}
	if strings.Contains(got, "--requests") {
		t.Fatalf("time-boxed run must not emit --requests: %q", got)
	}
}

func TestBuildMemtierCmd_ArbitraryCommandKeyPattern(t *testing.T) {
	cfg := &MemtierConfig{
		ServerHost:        "10.0.0.1",
		ServerPort:        6379,
		Threads:           4,
		Clients:           10,
		Requests:          25000,
		DataSize:          256,
		Pipeline:          20,
		Command:           "LPUSH __key__ __data__",
		CommandKeyPattern: "P",
		KeyMaximum:        10000,
	}
	got := buildMemtierCmd(cfg, "/tmp/out.json")
	if !strings.Contains(got, "--command-key-pattern=P") {
		t.Fatalf("expected --command-key-pattern=P, got: %q", got)
	}
	if !strings.Contains(got, "--requests=25000") {
		t.Fatalf("expected request-bounded preload (--requests=25000), got: %q", got)
	}
	if strings.Contains(got, "--test-time") {
		t.Fatalf("TestTime=0 must not emit --test-time: %q", got)
	}
}

func TestBuildMemtierCmd_TestTimeLegacyRatioMode(t *testing.T) {
	cfg := &MemtierConfig{
		ServerHost: "10.0.0.1",
		ServerPort: 6379,
		Threads:    4,
		Clients:    50,
		Ratio:      "1:10",
		DataSize:   256,
		Pipeline:   30,
		TestTime:   60,
	}
	got := buildMemtierCmd(cfg, "/tmp/out.json")
	if !strings.Contains(got, "--test-time=60") {
		t.Fatalf("expected --test-time=60, got: %q", got)
	}
	if !strings.Contains(got, "--ratio=1:10") {
		t.Fatalf("ratio mode must keep --ratio, got: %q", got)
	}
	if strings.Contains(got, "--requests") {
		t.Fatalf("time-boxed run must not emit --requests: %q", got)
	}
}
