package replication

import (
	"testing"
)

func TestParseCases(t *testing.T) {
	cases := []struct {
		name    string
		in      string
		want    []Case
		wantErr bool
	}{
		{
			name: "empty returns defaults",
			in:   "",
			want: DefaultCases,
		},
		{
			name: "single qps",
			in:   "qps=100000",
			want: []Case{{Name: "qps=100000", QPS: 100000}},
		},
		{
			name: "mixed qps and maxload",
			in:   "qps=50000, maxload, qps=30000",
			want: []Case{
				{Name: "qps=50000", QPS: 50000},
				{Name: "maxload", QPS: 0},
				{Name: "qps=30000", QPS: 30000},
			},
		},
		{
			name: "k suffix is expanded",
			in:   "qps=100k,qps=80K",
			want: []Case{
				{Name: "qps=100000", QPS: 100000},
				{Name: "qps=80000", QPS: 80000},
			},
		},
		{
			name:    "missing qps= prefix",
			in:      "100000",
			wantErr: true,
		},
		{
			name:    "zero qps is rejected",
			in:      "qps=0",
			wantErr: true,
		},
		{
			name:    "non-numeric qps",
			in:      "qps=abc",
			wantErr: true,
		},
	}
	for _, c := range cases {
		c := c
		t.Run(c.name, func(t *testing.T) {
			got, err := ParseCases(c.in)
			if c.wantErr {
				if err == nil {
					t.Fatalf("expected error, got %+v", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if len(got) != len(c.want) {
				t.Fatalf("len mismatch: got %d want %d (%+v)", len(got), len(c.want), got)
			}
			for i := range got {
				if got[i] != c.want[i] {
					t.Errorf("case %d: got %+v want %+v", i, got[i], c.want[i])
				}
			}
		})
	}
}

func TestParseCases_DefaultCopy(t *testing.T) {
	got, err := ParseCases("")
	if err != nil {
		t.Fatal(err)
	}
	got[0].Name = "mutated"
	if DefaultCases[0].Name == "mutated" {
		t.Fatal("ParseCases must deep-copy DefaultCases; caller mutation leaked into the package var")
	}
}

func TestValidateRatio(t *testing.T) {
	cases := []struct {
		name    string
		in      string
		want    string
		wantErr bool
	}{
		{name: "empty returns default", in: "", want: DefaultRatio},
		{name: "default 1:1 round-trips", in: "1:1", want: "1:1"},
		{name: "set-only matches upstream baseline", in: "1:0", want: "1:0"},
		{name: "get-only is valid", in: "0:1", want: "0:1"},
		{name: "multi-digit is preserved", in: "3:7", want: "3:7"},
		{name: "surrounding whitespace is trimmed", in: "  1:0  ", want: "1:0"},
		{name: "inner whitespace is tolerated", in: "1 : 0", want: "1:0"},

		{name: "no colon is rejected", in: "10", wantErr: true},
		{name: "too many colons is rejected", in: "1:2:3", wantErr: true},
		{name: "non-numeric SET is rejected", in: "a:1", wantErr: true},
		{name: "non-numeric GET is rejected", in: "1:b", wantErr: true},
		{name: "negative SET is rejected", in: "-1:1", wantErr: true},
		{name: "negative GET is rejected", in: "1:-1", wantErr: true},
		{name: "0:0 is rejected (nothing to do)", in: "0:0", wantErr: true},
	}
	for _, c := range cases {
		c := c
		t.Run(c.name, func(t *testing.T) {
			got, err := ValidateRatio(c.in)
			if c.wantErr {
				if err == nil {
					t.Fatalf("expected error, got %q", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != c.want {
				t.Errorf("got %q want %q", got, c.want)
			}
		})
	}
}
