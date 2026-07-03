package cmd

import (
	"strings"
	"testing"
)

func TestDetectArch(t *testing.T) {
	tests := []struct {
		instance string
		want     string
	}{
		{"c5.2xlarge", "x86_64"},
		{"c6i.2xlarge", "x86_64"},
		{"m5.large", "x86_64"},
		{"c5a.2xlarge", "x86_64"},
		{"m6a.xlarge", "x86_64"},
		{"c7g.2xlarge", "arm64"},
		{"c6gn.2xlarge", "arm64"},
		{"c6gd.xlarge", "arm64"},
		{"t4g.large", "arm64"},
		{"m7g.xlarge", "arm64"},
		{"r7gd.2xlarge", "arm64"},
		{"a1.medium", "arm64"},
		{"c7g", "arm64"},
		{"c5", "x86_64"},
	}

	for _, tc := range tests {
		t.Run(tc.instance, func(t *testing.T) {
			got := DetectArch(tc.instance)
			if got != tc.want {
				t.Fatalf("DetectArch(%q) = %q, want %q", tc.instance, got, tc.want)
			}
		})
	}
}

func TestValidateClusterPlacementCompatible(t *testing.T) {
	badCases := []string{
		"t2.micro", "t3.small", "t3.medium", "t3a.large", "t4g.small",
		"a1.medium", "a1.2xlarge",
		"mac1.metal", "mac2.metal",
		"T3.Medium", "T4G.LARGE",
	}
	for _, it := range badCases {
		t.Run("bad/"+it, func(t *testing.T) {
			err := ValidateClusterPlacementCompatible("server", it)
			if err == nil {
				t.Fatalf("expected error for %q, got nil", it)
			}
			if !strings.Contains(err.Error(), "--server-instance") {
				t.Errorf("error should mention role flag, got: %v", err)
			}
			if !strings.Contains(err.Error(), "cluster placement group") {
				t.Errorf("error should mention cluster placement group, got: %v", err)
			}
		})
	}

	goodCases := []string{
		"c5.large", "c5.2xlarge", "c5n.9xlarge",
		"c6i.2xlarge", "c6in.4xlarge", "c7i.xlarge",
		"c6g.2xlarge", "c7g.4xlarge", "c7gn.16xlarge",
		"m5.xlarge", "m6i.2xlarge", "m7g.xlarge",
		"r5.large", "r6i.4xlarge", "r7g.2xlarge",
		"c8i.large", "m8g.xlarge",
	}
	for _, it := range goodCases {
		t.Run("good/"+it, func(t *testing.T) {
			if err := ValidateClusterPlacementCompatible("client", it); err != nil {
				t.Fatalf("expected nil for %q, got %v", it, err)
			}
		})
	}

	t.Run("role-in-message", func(t *testing.T) {
		err := ValidateClusterPlacementCompatible("replica", "t3.medium")
		if err == nil || !strings.Contains(err.Error(), "--replica-instance") {
			t.Fatalf("expected --replica-instance in error, got: %v", err)
		}
	})
}
