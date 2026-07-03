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
