package commands

import (
	"strings"
	"testing"
)

func TestSupported_Valid(t *testing.T) {
	seen := make(map[string]bool, len(Supported))

	for _, s := range Supported {
		// Validate is the shared source of truth for the core invariants.
		if err := s.Validate(); err != nil {
			t.Errorf("%s: %v", s.Name, err)
		}
		// Registry-only expectations Validate does not enforce.
		if seen[s.Name] {
			t.Errorf("%s: duplicate spec", s.Name)
		}
		seen[s.Name] = true
		if !strings.HasPrefix(s.Template, s.Name+" ") && s.Template != s.Name {
			t.Errorf("%s: template %q does not start with the command name", s.Name, s.Template)
		}
	}
}

func TestValidate_Rejections(t *testing.T) {
	cases := []struct {
		name string
		spec CommandSpec
	}{
		{"empty name", CommandSpec{Template: "SET __key__ __data__", KeyPattern: "R"}},
		{"lower-case name", CommandSpec{Name: "set", Template: "SET __key__", KeyPattern: "R"}},
		{"empty template", CommandSpec{Name: "SET", KeyPattern: "R"}},
		{"bad key pattern", CommandSpec{Name: "SET", Template: "SET __key__", KeyPattern: "X"}},
		{"drains without mutates", CommandSpec{Name: "DEL", Template: "DEL __key__", KeyPattern: "R", Drains: true,
			Preload: &PreloadSpec{Template: "SET __key__ __data__"}}},
		{"drains without preload", CommandSpec{Name: "DEL", Template: "DEL __key__", KeyPattern: "R", Mutates: true, Drains: true}},
		{"preload without __key__", CommandSpec{Name: "GET", Template: "GET __key__", KeyPattern: "R",
			Preload: &PreloadSpec{Template: "SET foo __data__"}}},
		{"multi-item preload without key-maximum", CommandSpec{Name: "LRANGE", Template: "LRANGE __key__ 0 99", KeyPattern: "R",
			Preload: &PreloadSpec{Template: "RPUSH __key__ __data__", ItemsPerKey: 100}}},
	}
	for _, c := range cases {
		if err := c.spec.Validate(); err == nil {
			t.Errorf("%s: expected validation error, got nil", c.name)
		}
	}
}

func TestBuildCustom_Defaults(t *testing.T) {
	spec, err := BuildCustom(CustomSpecInput{Template: "SETEX __key__ 3600 __data__"})
	if err != nil {
		t.Fatalf("BuildCustom: %v", err)
	}
	if spec.Name != "SETEX" {
		t.Errorf("Name = %q, want SETEX (derived from template)", spec.Name)
	}
	if spec.KeyPattern != "R" {
		t.Errorf("KeyPattern = %q, want default R", spec.KeyPattern)
	}
	if spec.Preload != nil {
		t.Errorf("Preload = %+v, want nil when no preload template given", spec.Preload)
	}
}

func TestBuildCustom_NameSanitizedAndUppercased(t *testing.T) {
	spec, err := BuildCustom(CustomSpecInput{Name: "my cmd!", Template: "GET __key__"})
	if err != nil {
		t.Fatalf("BuildCustom: %v", err)
	}
	if spec.Name != "MYCMD" {
		t.Errorf("Name = %q, want MYCMD (upper-cased, stripped of unsafe chars)", spec.Name)
	}
}

func TestBuildCustom_DrainsImpliesMutates(t *testing.T) {
	spec, err := BuildCustom(CustomSpecInput{
		Template:        "DEL __key__",
		Drains:          true,
		PreloadTemplate: "SET __key__ __data__",
	})
	if err != nil {
		t.Fatalf("BuildCustom: %v", err)
	}
	if !spec.Mutates {
		t.Error("Drains should imply Mutates")
	}
}

func TestBuildCustom_Preload(t *testing.T) {
	spec, err := BuildCustom(CustomSpecInput{
		Template:        "LRANGE __key__ 0 99",
		PreloadTemplate: "RPUSH __key__ __data__",
		PreloadItems:    100,
		KeyMaximum:      1_000_000,
	})
	if err != nil {
		t.Fatalf("BuildCustom: %v", err)
	}
	if spec.Preload == nil || spec.Preload.Items() != 100 {
		t.Errorf("Preload = %+v, want template with 100 items/key", spec.Preload)
	}
	if spec.KeyMaximum != 1_000_000 {
		t.Errorf("KeyMaximum = %d, want 1000000", spec.KeyMaximum)
	}
}

func TestBuildCustom_Rejections(t *testing.T) {
	cases := []struct {
		name string
		in   CustomSpecInput
	}{
		{"empty template", CustomSpecInput{}},
		{"blank template", CustomSpecInput{Template: "   "}},
		{"bad key pattern", CustomSpecInput{Template: "GET __key__", KeyPattern: "Z"}},
		{"multi-item preload without key-maximum", CustomSpecInput{
			Template: "LRANGE __key__ 0 99", PreloadTemplate: "RPUSH __key__ __data__", PreloadItems: 100}},
		{"preload without __key__", CustomSpecInput{
			Template: "GET __key__", PreloadTemplate: "SET foo __data__"}},
	}
	for _, c := range cases {
		if _, err := BuildCustom(c.in); err == nil {
			t.Errorf("%s: expected error, got nil", c.name)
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
