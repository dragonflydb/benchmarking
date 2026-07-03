package infra

import (
	"encoding/json"
	"testing"
)

func TestSetupState_LegacyFileCompat(t *testing.T) {
	legacy := []byte(`{
      "id": "legacy-setup",
      "created_at": "2026-01-01T00:00:00Z",
      "updated_at": "2026-01-01T00:00:00Z",
      "status": "ready",
      "config": {
        "region": "us-east-1",
        "server_instance": "m7g.large",
        "client_instance": "c7g.large",
        "server_arch": "arm64",
        "client_arch": "arm64",
        "ssh_user": "ubuntu"
      },
      "server": {"instance_type":"m7g.large","arch":"arm64","public_ip":"1.1.1.1","private_ip":"10.0.0.1"},
      "client": {"instance_type":"c7g.large","arch":"arm64","public_ip":"2.2.2.2","private_ip":"10.0.0.2"},
      "ssh": {"private_key_path":"/tmp/key","public_key_path":"/tmp/key.pub","user":"ubuntu"}
    }`)
	var st SetupState
	if err := json.Unmarshal(legacy, &st); err != nil {
		t.Fatalf("unmarshal legacy: %v", err)
	}
	if st.Replicas != nil {
		t.Errorf("legacy state must have Replicas == nil, got %+v", st.Replicas)
	}
	if st.Config.Replicas != 0 {
		t.Errorf("legacy state must have Config.Replicas == 0, got %d", st.Config.Replicas)
	}
	out, err := json.Marshal(&st)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if containsReplicasKey(out) {
		t.Errorf("marshalled legacy state must not contain a 'replicas' key, got: %s", out)
	}
}

func TestSetupState_WithReplicasRoundTrip(t *testing.T) {
	st := SetupState{
		ID:     "with-replicas",
		Status: StatusReady,
		Replicas: []InstanceInfo{
			{InstanceType: "m7g.large", Arch: "arm64", PublicIP: "3.3.3.3", PrivateIP: "10.0.0.10"},
		},
		Config: SetupConfig{
			Replicas:        1,
			ReplicaInstance: "m7g.large",
			ReplicaArch:     "arm64",
		},
	}
	b, err := json.Marshal(&st)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var got SetupState
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(got.Replicas) != 1 || got.Replicas[0].PublicIP != "3.3.3.3" {
		t.Errorf("replicas round-trip failed: %+v", got.Replicas)
	}
	if got.Config.Replicas != 1 || got.Config.ReplicaInstance != "m7g.large" {
		t.Errorf("config replicas round-trip failed: %+v", got.Config)
	}
}

func containsReplicasKey(b []byte) bool {
	needle := []byte(`"replicas"`)
	for i := 0; i+len(needle) <= len(b); i++ {
		match := true
		for j := 0; j < len(needle); j++ {
			if b[i+j] != needle[j] {
				match = false
				break
			}
		}
		if match {
			return true
		}
	}
	return false
}
