package commands

import (
	"strings"
	"testing"
)

func TestSupported_Valid(t *testing.T) {
	validPatterns := map[string]bool{"R": true, "S": true, "P": true, "G": true}
	seen := make(map[string]bool, len(Supported))

	for _, s := range Supported {
		if s.Name == "" {
			t.Fatal("spec with empty name")
		}
		if s.Name != strings.ToUpper(s.Name) {
			t.Errorf("%s: name must be upper-case", s.Name)
		}
		if seen[s.Name] {
			t.Errorf("%s: duplicate spec", s.Name)
		}
		seen[s.Name] = true

		if s.Template == "" {
			t.Errorf("%s: empty template", s.Name)
		}
		if !strings.HasPrefix(s.Template, s.Name+" ") && s.Template != s.Name {
			t.Errorf("%s: template %q does not start with the command name", s.Name, s.Template)
		}
		if !validPatterns[s.KeyPattern] {
			t.Errorf("%s: invalid key pattern %q", s.Name, s.KeyPattern)
		}
		if s.Drains && !s.Mutates {
			t.Errorf("%s: drains the keyspace but is not marked mutating", s.Name)
		}
		if s.Drains && s.Preload == nil {
			t.Errorf("%s: drains the keyspace but has no preload", s.Name)
		}
		if s.Preload != nil {
			if s.Preload.Template == "" {
				t.Errorf("%s: preload with empty template", s.Name)
			}
			if !strings.Contains(s.Preload.Template, "__key__") {
				t.Errorf("%s: preload template %q has no __key__ placeholder", s.Name, s.Preload.Template)
			}
			if s.Preload.Items() < 1 {
				t.Errorf("%s: preload Items() = %d, want >= 1", s.Name, s.Preload.Items())
			}
			// Multi-item preloads must bound the key range or preload
			// cost explodes (keyMax * items ops).
			if s.Preload.Items() > 1 && s.KeyMaximum == 0 {
				t.Errorf("%s: preload writes %d items/key but has no KeyMaximum override", s.Name, s.Preload.Items())
			}
		}
	}
}

func TestSupported_ContainsCoreCommands(t *testing.T) {
	for _, want := range []string{"PING", "SET", "GET", "INCR", "LPUSH", "LRANGE", "HSET", "SADD", "ZADD", "DEL"} {
		if _, ok := specByName[want]; !ok {
			t.Errorf("registry missing %s", want)
		}
	}
}

func TestLookup_CaseInsensitive(t *testing.T) {
	for _, raw := range []string{"SET", "set", " Set "} {
		spec, err := Lookup(raw)
		if err != nil {
			t.Fatalf("Lookup(%q): %v", raw, err)
		}
		if spec.Name != "SET" {
			t.Errorf("Lookup(%q).Name = %q, want SET", raw, spec.Name)
		}
	}
}

func TestLookup_Unknown(t *testing.T) {
	if _, err := Lookup("FLUSHDB"); err == nil {
		t.Fatal("expected error for unknown command")
	}
}

func TestLookup_Empty(t *testing.T) {
	if _, err := Lookup(""); err == nil {
		t.Fatal("expected error for empty command")
	}
	if _, err := Lookup("  "); err == nil {
		t.Fatal("expected error for blank command")
	}
}

func TestLookup_RejectsLists(t *testing.T) {
	if _, err := Lookup("SET,GET"); err == nil {
		t.Fatal("expected error: run-commands benchmarks one command per invocation")
	}
}

func TestSupportedNames_MatchesRegistry(t *testing.T) {
	names := SupportedNames()
	if len(names) != len(Supported) {
		t.Fatalf("SupportedNames() length %d, want %d", len(names), len(Supported))
	}
	for i, s := range Supported {
		if names[i] != s.Name {
			t.Errorf("SupportedNames()[%d] = %q, want %q", i, names[i], s.Name)
		}
	}
}
