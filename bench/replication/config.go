// Package replication implements the dfbench run-replication scenario:
// a Dragonfly master, one replica, a client running dfly_bench, and a
// RESP orchestrator that coordinates handshake and teardown.
package replication

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// ReplicationConfig holds the parameters for the run-replication command.
type ReplicationConfig struct {
	SetupID     string
	Cases       []Case
	TestTime    time.Duration
	PreloadKeys int
	ValueSize   int
	// Ratio is the SET:GET mix for the load phase, e.g. "1:0" for
	// write-only. The preload phase is always 1:0.
	Ratio        string
	MasterFlags  []string
	ReplicaFlags []string
	DflyRef      string
	OutputDir    string
}

// DefaultRatio is the SET:GET mix used when --ratio is not set.
const DefaultRatio = "1:1"

// Case is one row in the QPS sweep. QPS == 0 means run dfly_bench
// unthrottled (the "maxload" case).
type Case struct {
	Name string
	QPS  int
}

// DefaultCases mirrors the QPS levels in playground/replication-bench/benchmark.py
// so results are comparable with the Python prototype.
var DefaultCases = []Case{
	{Name: "qps=100000", QPS: 100000},
	{Name: "qps=80000", QPS: 80000},
	{Name: "qps=50000", QPS: 50000},
	{Name: "qps=30000", QPS: 30000},
	{Name: "maxload", QPS: 0},
}

// ParseCases parses the comma-separated --cases flag value. Supported tokens
// are qps=<int> (a "k" suffix is allowed, e.g. qps=100k) and maxload.
// An empty input returns DefaultCases.
func ParseCases(raw string) ([]Case, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		// Copy so callers can't mutate DefaultCases.
		out := make([]Case, len(DefaultCases))
		copy(out, DefaultCases)
		return out, nil
	}
	tokens := strings.Split(raw, ",")
	cases := make([]Case, 0, len(tokens))
	for _, tok := range tokens {
		tok = strings.TrimSpace(tok)
		if tok == "" {
			continue
		}
		c, err := parseOneCase(tok)
		if err != nil {
			return nil, err
		}
		cases = append(cases, c)
	}
	if len(cases) == 0 {
		return nil, fmt.Errorf("no valid cases parsed from %q", raw)
	}
	return cases, nil
}

func parseOneCase(tok string) (Case, error) {
	if tok == "maxload" {
		return Case{Name: "maxload", QPS: 0}, nil
	}
	if !strings.HasPrefix(tok, "qps=") {
		return Case{}, fmt.Errorf("invalid case %q: expected qps=<int> or maxload", tok)
	}
	num := strings.TrimPrefix(tok, "qps=")
	multiplier := 1
	switch {
	case strings.HasSuffix(num, "k"), strings.HasSuffix(num, "K"):
		multiplier = 1000
		num = num[:len(num)-1]
	}
	n, err := strconv.Atoi(num)
	if err != nil {
		return Case{}, fmt.Errorf("invalid case %q: %w", tok, err)
	}
	if n <= 0 {
		return Case{}, fmt.Errorf("invalid case %q: qps must be > 0", tok)
	}
	qps := n * multiplier
	return Case{Name: fmt.Sprintf("qps=%d", qps), QPS: qps}, nil
}

// ValidateRatio parses a SET:GET ratio string like "1:1" and returns the
// canonical "<set>:<get>" form. Both sides must be non-negative integers
// and at least one must be positive.
func ValidateRatio(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return DefaultRatio, nil
	}
	parts := strings.SplitN(raw, ":", 2)
	if len(parts) != 2 {
		return "", fmt.Errorf("invalid ratio %q: want SET:GET (e.g. 1:1 or 1:0)", raw)
	}
	setN, err := strconv.Atoi(strings.TrimSpace(parts[0]))
	if err != nil || setN < 0 {
		return "", fmt.Errorf("invalid ratio %q: SET side must be a non-negative integer", raw)
	}
	getN, err := strconv.Atoi(strings.TrimSpace(parts[1]))
	if err != nil || getN < 0 {
		return "", fmt.Errorf("invalid ratio %q: GET side must be a non-negative integer", raw)
	}
	if setN == 0 && getN == 0 {
		return "", fmt.Errorf("invalid ratio %q: at least one side must be > 0", raw)
	}
	return fmt.Sprintf("%d:%d", setN, getN), nil
}
