package engine

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDragonflyResolveURLScript(t *testing.T) {
	tests := []struct {
		name    string
		ref     string
		wantSub string
	}{
		{"default latest", "", "releases/latest"},
		{"explicit latest", "latest", "releases/latest"},
		{"release tag", "v1.31.0", "releases/tags/$TAG"},
		{"tarball url", "https://example.com/dragonfly-aarch64.tar.gz", "https://example.com/dragonfly-aarch64.tar.gz"},
		{"s3 uri", "s3://df-use1-pub/v2/dragonfly-aarch64.tar.gz", "https://df-use1-pub.s3.amazonaws.com/v2/dragonfly-aarch64.tar.gz"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := &Dragonfly{}
			d.SetInstallVersion(tt.ref)
			got := d.resolveURLScript()
			if !strings.Contains(got, tt.wantSub) {
				t.Fatalf("resolveURLScript(%q) = %q, want substring %q", tt.ref, got, tt.wantSub)
			}
			// Every branch must define RELEASE_URL for Install to consume.
			if !strings.Contains(got, "RELEASE_URL=") {
				t.Fatalf("resolveURLScript(%q) does not set RELEASE_URL: %q", tt.ref, got)
			}
		})
	}
}

func TestDragonflyIsLocalFile(t *testing.T) {
	binPath := filepath.Join(t.TempDir(), "dragonfly")
	if err := os.WriteFile(binPath, []byte("elf"), 0o755); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name string
		ref  string
		want bool
	}{
		{"empty", "", false},
		{"latest", "latest", false},
		{"release tag", "v1.31.0", false},
		{"http url", "https://example.com/dragonfly-aarch64.tar.gz", false},
		{"missing path", filepath.Join(t.TempDir(), "nope"), false},
		{"existing dir", t.TempDir(), false},
		{"existing file", binPath, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := &Dragonfly{}
			d.SetInstallVersion(tt.ref)
			if got := d.isLocalFile(); got != tt.want {
				t.Fatalf("isLocalFile(%q) = %v, want %v", tt.ref, got, tt.want)
			}
		})
	}
}
