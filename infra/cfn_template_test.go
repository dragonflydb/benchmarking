package infra

import (
	"strings"
	"testing"
)

func baseParams() TemplateParams {
	return TemplateParams{
		RunID:          "test-stable",
		ServerInstance: "m7g.large",
		ClientInstance: "c7g.large",
		ServerArch:     "arm64",
		ClientArch:     "arm64",
		SSHPublicKey:   "ssh-ed25519 AAAAC3TEST test@dfbench",
	}
}

func TestSSMPathForArch(t *testing.T) {
	tests := []struct {
		arch    string
		version string
		want    string
	}{
		{"arm64", "", "/aws/service/canonical/ubuntu/server/22.04/stable/current/arm64/hvm/ebs-gp2/ami-id"},
		{"x86_64", "22.04", "/aws/service/canonical/ubuntu/server/22.04/stable/current/amd64/hvm/ebs-gp2/ami-id"},
		{"arm64", "24.04", "/aws/service/canonical/ubuntu/server/24.04/stable/current/arm64/hvm/ebs-gp3/ami-id"},
		{"amd64-alias", "20.04", "/aws/service/canonical/ubuntu/server/20.04/stable/current/amd64/hvm/ebs-gp2/ami-id"},
	}
	for _, tt := range tests {
		if got := ssmPathForArch(tt.arch, tt.version); got != tt.want {
			t.Errorf("ssmPathForArch(%q, %q) = %q, want %q", tt.arch, tt.version, got, tt.want)
		}
	}
}

func TestRenderTemplate_Ubuntu2404UsesGP3(t *testing.T) {
	p := baseParams()
	p.UbuntuVersion = "24.04"
	out, err := RenderTemplate(p)
	if err != nil {
		t.Fatalf("RenderTemplate: %v", err)
	}
	if !strings.Contains(out, "/aws/service/canonical/ubuntu/server/24.04/stable/current/arm64/hvm/ebs-gp3/ami-id") {
		t.Errorf("expected 24.04 gp3 SSM path in template, got:\n%s", out)
	}
}

func TestRenderTemplate_NoReplicasUnchanged(t *testing.T) {
	out, err := RenderTemplate(baseParams())
	if err != nil {
		t.Fatalf("RenderTemplate: %v", err)
	}
	bannedMarkers := []string{
		"ReplicaAMI",
		"ReplicaInstance0",
		"Replica0PublicIP",
		"Replica0PrivateIP",
		"replica-0",
	}
	for _, banned := range bannedMarkers {
		if strings.Contains(out, banned) {
			t.Errorf("Replicas=0 must not emit %q; template contains it.", banned)
		}
	}
	for _, must := range []string{
		"ServerInstance",
		"ClientInstance",
		"ServerPublicIP",
		"ClientPublicIP",
	} {
		if !strings.Contains(out, must) {
			t.Errorf("Replicas=0 missing baseline marker %q", must)
		}
	}
}

func TestRenderTemplate_AvailabilityZoneOptional(t *testing.T) {
	out, err := RenderTemplate(baseParams())
	if err != nil {
		t.Fatalf("RenderTemplate: %v", err)
	}
	if strings.Contains(out, "AvailabilityZone") {
		t.Fatalf("default template should let AWS choose the subnet AZ; got:\n%s", out)
	}

	p := baseParams()
	p.AvailabilityZone = "us-east-1b"
	out, err = RenderTemplate(p)
	if err != nil {
		t.Fatalf("RenderTemplate with AvailabilityZone: %v", err)
	}
	for _, must := range []string{"AvailabilityZone", "us-east-1b"} {
		if !strings.Contains(out, must) {
			t.Fatalf("template with AvailabilityZone missing %q; got:\n%s", must, out)
		}
	}
}

func TestRenderTemplate_TwoReplicas(t *testing.T) {
	p := baseParams()
	p.Replicas = 2
	p.ReplicaInstance = "m7g.large"
	p.ReplicaArch = "arm64"
	out, err := RenderTemplate(p)
	if err != nil {
		t.Fatalf("RenderTemplate: %v", err)
	}
	required := []string{
		"ReplicaAMI",
		"ReplicaInstance0",
		"ReplicaInstance1",
		"Replica0PublicIP", "Replica0PrivateIP",
		"Replica1PublicIP", "Replica1PrivateIP",
		"replica-0", "replica-1",
	}
	for _, must := range required {
		if !strings.Contains(out, must) {
			t.Errorf("Replicas=2 template missing %q; template:\n%s", must, out)
		}
	}
}

func TestRenderTemplate_ReplicaValidation(t *testing.T) {
	p := baseParams()
	p.Replicas = 1
	_, err := RenderTemplate(p)
	if err == nil {
		t.Fatal("expected error when Replicas > 0 but ReplicaInstance is empty; got nil")
	}
}

func TestRenderTemplate_NegativeReplicasRejected(t *testing.T) {
	p := baseParams()
	p.Replicas = -1
	_, err := RenderTemplate(p)
	if err == nil {
		t.Fatal("expected error on Replicas=-1, got nil")
	}
}
