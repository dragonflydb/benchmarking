package cmd

import (
	"strings"
	"testing"

	"github.com/dragonflydb/benchmarking/infra"
)

func TestShellJoin(t *testing.T) {
	cases := []struct {
		name string
		in   []string
		want string
	}{
		{
			name: "no quoting needed",
			in:   []string{"ssh", "-i", "/tmp/key", "ubuntu@1.2.3.4"},
			want: "ssh -i /tmp/key ubuntu@1.2.3.4",
		},
		{
			name: "space forces quoting",
			in:   []string{"-i", "/tmp/my key"},
			want: "-i '/tmp/my key'",
		},
		{
			name: "embedded single quote uses '\\'' escape",
			in:   []string{"-i", "/home/can't/key"},
			want: `-i '/home/can'\''t/key'`,
		},
		{
			name: "double quote forces single-quote wrap",
			in:   []string{`hello "world"`},
			want: `'hello "world"'`,
		},
		{
			name: "empty string is quoted",
			in:   []string{"", "x"},
			want: "'' x",
		},
	}
	for _, c := range cases {
		c := c
		t.Run(c.name, func(t *testing.T) {
			got := shellJoin(c.in)
			if got != c.want {
				t.Fatalf("shellJoin:\n got: %q\nwant: %q", got, c.want)
			}
		})
	}
}

func TestResolveTarget_Replica(t *testing.T) {
	state := &infra.SetupState{
		Server: infra.InstanceInfo{PublicIP: "10.0.0.1"},
		Client: infra.InstanceInfo{PublicIP: "10.0.0.2"},
		Replicas: []infra.InstanceInfo{
			{PublicIP: "10.0.0.10"},
			{PublicIP: "10.0.0.11"},
		},
	}
	t.Run("server target", func(t *testing.T) {
		got, err := resolveSSHTarget(state, "server")
		if err != nil || got != "10.0.0.1" {
			t.Fatalf("server: got (%q,%v)", got, err)
		}
	})
	t.Run("client target", func(t *testing.T) {
		got, err := resolveSSHTarget(state, "client")
		if err != nil || got != "10.0.0.2" {
			t.Fatalf("client: got (%q,%v)", got, err)
		}
	})
	t.Run("replica-0", func(t *testing.T) {
		got, err := resolveSSHTarget(state, "replica-0")
		if err != nil || got != "10.0.0.10" {
			t.Fatalf("replica-0: got (%q,%v)", got, err)
		}
	})
	t.Run("replica-1", func(t *testing.T) {
		got, err := resolveSSHTarget(state, "replica-1")
		if err != nil || got != "10.0.0.11" {
			t.Fatalf("replica-1: got (%q,%v)", got, err)
		}
	})
	t.Run("replica-2 out of range", func(t *testing.T) {
		_, err := resolveSSHTarget(state, "replica-2")
		if err == nil {
			t.Fatal("expected out-of-range error, got nil")
		}
		if !strings.Contains(err.Error(), "out of range") {
			t.Fatalf("expected out-of-range error, got: %v", err)
		}
	})
	t.Run("replica-bogus number", func(t *testing.T) {
		_, err := resolveSSHTarget(state, "replica-abc")
		if err == nil {
			t.Fatal("expected parse error, got nil")
		}
	})
	t.Run("unknown target", func(t *testing.T) {
		_, err := resolveSSHTarget(state, "monitor")
		if err == nil {
			t.Fatal("expected unknown-target error, got nil")
		}
	})
}
