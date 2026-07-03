package engine

import "testing"

func TestRedisLike_ThreadsExpr(t *testing.T) {
	r := NewRedisLike("redis", "redis/redis", "redis-server", "redis-cli")

	if got := r.threadsExpr(); got != "$(nproc)" {
		t.Errorf("default threadsExpr = %q, want $(nproc)", got)
	}

	r.SetIOThreads(8)
	if got := r.threadsExpr(); got != "8" {
		t.Errorf("threadsExpr after SetIOThreads(8) = %q, want 8", got)
	}

	r.SetIOThreads(0)
	if got := r.threadsExpr(); got != "$(nproc)" {
		t.Errorf("threadsExpr after SetIOThreads(0) = %q, want $(nproc)", got)
	}
}

func TestSetIOThreads_InterfaceAssertion(t *testing.T) {
	// The commands runner applies the override through this anonymous
	// interface; make sure both redis-likes satisfy it and Dragonfly
	// does not (its proactor threads are not an io-thread knob).
	for _, name := range []string{"redis", "valkey"} {
		eng, err := New(name)
		if err != nil {
			t.Fatalf("New(%s): %v", name, err)
		}
		if _, ok := eng.(interface{ SetIOThreads(int) }); !ok {
			t.Errorf("%s does not implement SetIOThreads", name)
		}
	}
	dfly, err := New("dragonfly")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := dfly.(interface{ SetIOThreads(int) }); ok {
		t.Error("dragonfly unexpectedly implements SetIOThreads")
	}
}
