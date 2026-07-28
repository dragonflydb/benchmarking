// Package commands implements the dfbench run-commands scenario. Each
// invocation benchmarks a single Redis command in its own
// memtier_benchmark pass (arbitrary-command mode) against every selected
// engine.
package commands

import (
	"fmt"
	"strings"
)

// CommandSpec describes how one Redis command is benchmarked. Template is
// a memtier_benchmark arbitrary-command string; __key__ and __data__ are
// filled in from the key/object options.
type CommandSpec struct {
	// Name is the canonical upper-case command name, e.g. "SET".
	Name string
	// Template is the memtier --command value, e.g. "SET __key__ __data__".
	Template string
	// KeyPattern is the memtier --command-key-pattern for the measured
	// pass: R (uniform random), S (sequential), P (parallel), G (gaussian).
	KeyPattern string
	// Mutates reports whether the command changes the keyspace. Mutating
	// commands are flushed and re-preloaded before every trial; read-only
	// ones are preloaded once and left alone.
	Mutates bool
	// Drains reports whether the command consumes preloaded data (DEL,
	// LPOP, and friends). Their numbers are approximate: once the keyspace
	// empties, the remaining ops just measure the miss path.
	Drains bool
	// Preload, when non-nil, populates the keyspace before measuring.
	Preload *PreloadSpec
	// KeyMaximum overrides the run-level --key-maximum for this command
	// when > 0. Mainly there to keep structured preloads (lists, sets and
	// sorted sets with many items per key) from getting expensive.
	KeyMaximum int
}

// PreloadSpec describes the memtier pass that fills the keyspace before a
// command is measured. Preloads always use the parallel ("P") key pattern
// so every key gets covered exactly once per item.
type PreloadSpec struct {
	// Template is the memtier --command value used for preloading,
	// e.g. "SET __key__ __data__" or "LPUSH __key__ __data__".
	Template string
	// ItemsPerKey is how many preload ops hit each key (list/set/zset
	// cardinality). 0 is treated as 1.
	ItemsPerKey int
}

// Items returns ItemsPerKey with the zero-value default applied.
func (p *PreloadSpec) Items() int {
	if p.ItemsPerKey <= 0 {
		return 1
	}
	return p.ItemsPerKey
}

// structuredKeyMax caps the key range for commands whose preload writes
// many items per key. At 1M keys x 100 items that's a 100M-op preload
// (~26GB of 256B list elements), enough to blow past CPU caches and hit
// realistic memory use while keeping the preload phase down to tens of
// seconds rather than tens of minutes.
const structuredKeyMax = 1_000_000

// preloadStrings populates plain string values. Shared by every
// string-family read command.
var preloadStrings = &PreloadSpec{Template: "SET __key__ __data__"}

// Supported is the ordered registry of commands run-commands can
// benchmark, grouped by data type. Each invocation measures one of them.
var Supported = []CommandSpec{
	// Connection
	{Name: "PING", Template: "PING", KeyPattern: "R"},

	// Strings
	{Name: "SET", Template: "SET __key__ __data__", KeyPattern: "R", Mutates: true},
	{Name: "GET", Template: "GET __key__", KeyPattern: "R", Preload: preloadStrings},
	{Name: "MSET", Template: "MSET __key__ __data__", KeyPattern: "R", Mutates: true},
	{Name: "MGET", Template: "MGET __key__", KeyPattern: "R", Preload: preloadStrings},
	{Name: "INCR", Template: "INCR __key__", KeyPattern: "R", Mutates: true},
	{Name: "APPEND", Template: "APPEND __key__ __data__", KeyPattern: "R", Mutates: true},

	// Keyspace
	{Name: "EXISTS", Template: "EXISTS __key__", KeyPattern: "R", Preload: preloadStrings},
	{Name: "EXPIRE", Template: "EXPIRE __key__ 3600", KeyPattern: "R", Mutates: true, Preload: preloadStrings},
	{Name: "TTL", Template: "TTL __key__", KeyPattern: "R", Preload: preloadStrings},
	{Name: "DEL", Template: "DEL __key__", KeyPattern: "R", Mutates: true, Drains: true, Preload: preloadStrings},

	// Lists
	{Name: "LPUSH", Template: "LPUSH __key__ __data__", KeyPattern: "R", Mutates: true},
	{Name: "RPUSH", Template: "RPUSH __key__ __data__", KeyPattern: "R", Mutates: true},
	{Name: "LPOP", Template: "LPOP __key__", KeyPattern: "R", Mutates: true, Drains: true,
		Preload: &PreloadSpec{Template: "LPUSH __key__ __data__", ItemsPerKey: 100}, KeyMaximum: structuredKeyMax},
	{Name: "RPOP", Template: "RPOP __key__", KeyPattern: "R", Mutates: true, Drains: true,
		Preload: &PreloadSpec{Template: "RPUSH __key__ __data__", ItemsPerKey: 100}, KeyMaximum: structuredKeyMax},
	{Name: "LRANGE", Template: "LRANGE __key__ 0 99", KeyPattern: "R",
		Preload: &PreloadSpec{Template: "RPUSH __key__ __data__", ItemsPerKey: 100}, KeyMaximum: structuredKeyMax},

	// Hashes
	{Name: "HSET", Template: "HSET __key__ field __data__", KeyPattern: "R", Mutates: true},
	{Name: "HGET", Template: "HGET __key__ field", KeyPattern: "R",
		Preload: &PreloadSpec{Template: "HSET __key__ field __data__"}},
	{Name: "HGETALL", Template: "HGETALL __key__", KeyPattern: "R",
		Preload: &PreloadSpec{Template: "HSET __key__ field __data__"}},

	// Sets
	{Name: "SADD", Template: "SADD __key__ __data__", KeyPattern: "R", Mutates: true},
	{Name: "SISMEMBER", Template: "SISMEMBER __key__ __data__", KeyPattern: "R",
		Preload: &PreloadSpec{Template: "SADD __key__ __data__", ItemsPerKey: 10}, KeyMaximum: structuredKeyMax},
	{Name: "SMEMBERS", Template: "SMEMBERS __key__", KeyPattern: "R",
		Preload: &PreloadSpec{Template: "SADD __key__ __data__", ItemsPerKey: 10}, KeyMaximum: structuredKeyMax},

	// Sorted sets
	{Name: "ZADD", Template: "ZADD __key__ 1 __data__", KeyPattern: "R", Mutates: true},
	{Name: "ZSCORE", Template: "ZSCORE __key__ __data__", KeyPattern: "R",
		Preload: &PreloadSpec{Template: "ZADD __key__ 1 __data__", ItemsPerKey: 10}, KeyMaximum: structuredKeyMax},
	{Name: "ZRANGE", Template: "ZRANGE __key__ 0 99", KeyPattern: "R",
		Preload: &PreloadSpec{Template: "ZADD __key__ 1 __data__", ItemsPerKey: 100}, KeyMaximum: structuredKeyMax},
}

// specByName indexes Supported for Lookup.
var specByName = func() map[string]CommandSpec {
	m := make(map[string]CommandSpec, len(Supported))
	for _, s := range Supported {
		m[s.Name] = s
	}
	return m
}()

// SupportedNames returns the command names in registry order, for use in
// help text and error messages.
func SupportedNames() []string {
	names := make([]string, len(Supported))
	for i, s := range Supported {
		names[i] = s.Name
	}
	return names
}

// Lookup resolves the --command flag. It takes a single command name and
// is case-insensitive.
func Lookup(raw string) (CommandSpec, error) {
	name := strings.ToUpper(strings.TrimSpace(raw))
	if name == "" {
		return CommandSpec{}, fmt.Errorf("no command given: supported commands are %s",
			strings.Join(SupportedNames(), ", "))
	}
	spec, ok := specByName[name]
	if !ok {
		return CommandSpec{}, fmt.Errorf("unknown command %q: supported commands are %s",
			raw, strings.Join(SupportedNames(), ", "))
	}
	return spec, nil
}

// validKeyPatterns is the set of memtier --command-key-pattern values a spec
// may use: R (uniform random), S (sequential), P (parallel), G (gaussian).
var validKeyPatterns = map[string]bool{"R": true, "S": true, "P": true, "G": true}

// Validate checks the invariants every CommandSpec must satisfy, whether it
// comes from the built-in registry or from user-supplied CLI flags. It is
// the single source of truth for what makes a spec runnable.
func (s CommandSpec) Validate() error {
	if s.Name == "" {
		return fmt.Errorf("command name is empty")
	}
	if s.Name != strings.ToUpper(s.Name) {
		return fmt.Errorf("command name %q must be upper-case", s.Name)
	}
	if s.Template == "" {
		return fmt.Errorf("%s: empty template", s.Name)
	}
	if !validKeyPatterns[s.KeyPattern] {
		return fmt.Errorf("%s: invalid key pattern %q (want one of R, S, P, G)", s.Name, s.KeyPattern)
	}
	if s.Drains && !s.Mutates {
		return fmt.Errorf("%s: drains the keyspace but is not marked mutating", s.Name)
	}
	if s.Drains && s.Preload == nil {
		return fmt.Errorf("%s: drains the keyspace but has no preload", s.Name)
	}
	if s.Preload != nil {
		if s.Preload.Template == "" {
			return fmt.Errorf("%s: preload with empty template", s.Name)
		}
		if !strings.Contains(s.Preload.Template, "__key__") {
			return fmt.Errorf("%s: preload template %q has no __key__ placeholder", s.Name, s.Preload.Template)
		}
		if s.Preload.Items() < 1 {
			return fmt.Errorf("%s: preload Items() = %d, want >= 1", s.Name, s.Preload.Items())
		}
		// Multi-item preloads must bound the key range or the preload cost
		// explodes (keyMax * items ops against the default 100M range).
		if s.Preload.Items() > 1 && s.KeyMaximum == 0 {
			return fmt.Errorf("%s: preload writes %d items/key but has no key-maximum override "+
				"(set --command-key-maximum)", s.Name, s.Preload.Items())
		}
	}
	return nil
}

// CustomSpecInput carries the raw, CLI-provided fields for a user-defined
// command spec. BuildCustom fills in defaults and validates the result.
type CustomSpecInput struct {
	Name            string
	Template        string
	KeyPattern      string
	Mutates         bool
	Drains          bool
	PreloadTemplate string
	PreloadItems    int
	KeyMaximum      int
}

// BuildCustom assembles a CommandSpec from CLI-provided fields, applying
// defaults (name derived from the template's first word, key pattern R,
// Drains implying Mutates) and validating the result. It lets run-commands
// benchmark a command that isn't in the built-in registry.
func BuildCustom(in CustomSpecInput) (CommandSpec, error) {
	template := strings.TrimSpace(in.Template)
	if template == "" {
		return CommandSpec{}, fmt.Errorf("custom command needs a non-empty --command-template")
	}

	name := sanitizeName(in.Name)
	if name == "" {
		name = sanitizeName(firstToken(template))
	}
	if name == "" {
		return CommandSpec{}, fmt.Errorf("could not derive a command name from template %q; pass --command-name", template)
	}

	keyPattern := strings.ToUpper(strings.TrimSpace(in.KeyPattern))
	if keyPattern == "" {
		keyPattern = "R"
	}

	spec := CommandSpec{
		Name:       name,
		Template:   template,
		KeyPattern: keyPattern,
		Mutates:    in.Mutates || in.Drains,
		Drains:     in.Drains,
		KeyMaximum: in.KeyMaximum,
	}
	if pt := strings.TrimSpace(in.PreloadTemplate); pt != "" {
		spec.Preload = &PreloadSpec{Template: pt, ItemsPerKey: in.PreloadItems}
	}

	if err := spec.Validate(); err != nil {
		return CommandSpec{}, err
	}
	return spec, nil
}

// firstToken returns the first whitespace-delimited word of s.
func firstToken(s string) string {
	fields := strings.Fields(s)
	if len(fields) == 0 {
		return ""
	}
	return fields[0]
}

// sanitizeName upper-cases the command name and strips it to characters safe
// for result labels and file paths (labels look like "<engine>-<name>-t1").
func sanitizeName(raw string) string {
	var b strings.Builder
	for _, r := range strings.ToUpper(strings.TrimSpace(raw)) {
		switch {
		case r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_', r == '-':
			b.WriteRune(r)
		}
	}
	return b.String()
}
