package commands

import (
	"strings"
	"testing"
)

func TestBuildPreloadConfig(t *testing.T) {
	cfg := &Config{Threads: 4, Clients: 10, Pipeline: 20, DataSize: 256}
	spec := CommandSpec{
		Name:    "LRANGE",
		Preload: &PreloadSpec{Template: "RPUSH __key__ __data__", ItemsPerKey: 100},
	}

	got := buildPreloadConfig(cfg, spec, "10.0.0.1", 6379, 10_000)

	// 10k keys x 100 items = 1M ops over 40 clients = 25k requests/client.
	if got.Requests != 25_000 {
		t.Errorf("Requests = %d, want 25000", got.Requests)
	}
	if got.Command != "RPUSH __key__ __data__" {
		t.Errorf("Command = %q", got.Command)
	}
	if got.CommandKeyPattern != "P" {
		t.Errorf("CommandKeyPattern = %q, want P (parallel covers the whole range)", got.CommandKeyPattern)
	}
	if got.KeyMaximum != 10_000 {
		t.Errorf("KeyMaximum = %d, want 10000", got.KeyMaximum)
	}
	if got.TestTime != 0 {
		t.Errorf("TestTime = %d, want 0 (preload is request-bounded)", got.TestTime)
	}
}

func TestBuildPreloadConfig_RoundsUp(t *testing.T) {
	cfg := &Config{Threads: 3, Clients: 7, Pipeline: 20, DataSize: 256}
	spec := CommandSpec{
		Name:    "GET",
		Preload: &PreloadSpec{Template: "SET __key__ __data__"},
	}

	got := buildPreloadConfig(cfg, spec, "10.0.0.1", 6379, 1_000)

	// 1000 ops over 21 clients = 47.6 -> 48 requests/client so the whole
	// key range is covered.
	if got.Requests != 48 {
		t.Errorf("Requests = %d, want 48", got.Requests)
	}
	if got.Requests*cfg.Threads*cfg.Clients < 1_000 {
		t.Errorf("total preload ops %d do not cover the key range", got.Requests*cfg.Threads*cfg.Clients)
	}
}

func TestRun_RejectsEmptyConfig(t *testing.T) {
	if _, err := Run(nil, nil, nil, &Config{Engines: []string{"redis"}}, nil); err == nil ||
		!strings.Contains(err.Error(), "no command") {
		t.Errorf("expected 'no command' error, got %v", err)
	}
	if _, err := Run(nil, nil, nil, &Config{Command: Supported[0]}, nil); err == nil ||
		!strings.Contains(err.Error(), "no engines") {
		t.Errorf("expected 'no engines' error, got %v", err)
	}
}
