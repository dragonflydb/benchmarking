package cmd

import (
	"testing"

	"github.com/spf13/pflag"

	"github.com/dragonflydb/benchmarking/bench/commands"
)

// newCommandFlags returns a flag set with just the --command-template flag
// registered, matching what resolveCommandSpec inspects via Changed.
func newCommandFlags(templateChanged bool, template string) *pflag.FlagSet {
	f := pflag.NewFlagSet("test", pflag.ContinueOnError)
	var tmpl string
	f.StringVar(&tmpl, "command-template", "", "")
	if templateChanged {
		_ = f.Set("command-template", template)
	}
	return f
}

func TestResolveCommandSpec_Registry(t *testing.T) {
	f := newCommandFlags(false, "")
	spec, err := resolveCommandSpec(f, "SET", commands.CustomSpecInput{})
	if err != nil {
		t.Fatalf("resolveCommandSpec: %v", err)
	}
	if spec.Name != "SET" {
		t.Errorf("Name = %q, want SET", spec.Name)
	}
}

func TestResolveCommandSpec_Custom(t *testing.T) {
	f := newCommandFlags(true, "GET __key__")
	spec, err := resolveCommandSpec(f, "", commands.CustomSpecInput{Template: "GET __key__"})
	if err != nil {
		t.Fatalf("resolveCommandSpec: %v", err)
	}
	if spec.Name != "GET" || spec.Template != "GET __key__" {
		t.Errorf("spec = %+v, want custom GET", spec)
	}
}

func TestResolveCommandSpec_MutuallyExclusive(t *testing.T) {
	f := newCommandFlags(true, "GET __key__")
	if _, err := resolveCommandSpec(f, "SET", commands.CustomSpecInput{Template: "GET __key__"}); err == nil {
		t.Fatal("expected error when both --command and --command-template are set")
	}
}

func TestResolveCommandSpec_Neither(t *testing.T) {
	f := newCommandFlags(false, "")
	if _, err := resolveCommandSpec(f, "", commands.CustomSpecInput{}); err == nil {
		t.Fatal("expected error when neither --command nor --command-template is set")
	}
}
