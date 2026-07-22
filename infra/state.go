package infra

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// Status values for SetupState.Status. The lifecycle is:
//
//	provisioning -> installing -> ready <-> benchmarking
//	ready/failed -> destroying -> destroyed
const (
	StatusProvisioning = "provisioning"
	StatusInstalling   = "installing"
	StatusReady        = "ready"
	StatusBenchmarking = "benchmarking"
	StatusDestroying   = "destroying"
	StatusDestroyed    = "destroyed"
	StatusFailed       = "failed"
)

// SetupState is the on-disk record of a provisioned benchmark environment,
// stored at ~/.dfbench/runs/<id>/state.json.
type SetupState struct {
	ID         string         `json:"id"`
	CreatedAt  time.Time      `json:"created_at"`
	UpdatedAt  time.Time      `json:"updated_at"`
	Status     string         `json:"status"`
	Config     SetupConfig    `json:"config"`
	StackName  string         `json:"stack_name,omitempty"`
	AWSAccount string         `json:"aws_account,omitempty"`
	Server     InstanceInfo   `json:"server"`
	Client     InstanceInfo   `json:"client"`
	Replicas   []InstanceInfo `json:"replicas,omitempty"`
	SSH        SSHInfo        `json:"ssh"`
	Engines    []EngineInfo   `json:"engines,omitempty"`
	Benchmarks []BenchmarkRun `json:"benchmarks,omitempty"`
}

// SetupConfig is the subset of setup-time flags we persist so later
// commands don't need them passed again. Per-run benchmark flags aren't
// stored here.
type SetupConfig struct {
	Region           string `json:"region"`
	AvailabilityZone string `json:"availability_zone,omitempty"`
	ServerInstance   string `json:"server_instance"`
	ClientInstance   string `json:"client_instance"`
	ServerArch       string `json:"server_arch"`
	ClientArch       string `json:"client_arch"`
	// UbuntuVersion records the Ubuntu release the instances launched with
	// ("22.04", "24.04", ...). Empty means the historical default.
	UbuntuVersion   string `json:"ubuntu_version,omitempty"`
	SSHUser         string `json:"ssh_user"`
	Replicas        int    `json:"replicas,omitempty"`
	ReplicaInstance string `json:"replica_instance,omitempty"`
	ReplicaArch     string `json:"replica_arch,omitempty"`
	// TuneNetwork records whether net_tune.sh was applied to the server
	// during setup (IRQ/RPS/XPS affinity for high-throughput runs).
	TuneNetwork bool `json:"tune_network,omitempty"`
	// DflyBenchRef records the dragonflydb/dragonfly git ref used to build
	// dfly_bench on the client at setup time. Empty means the historical
	// default (no dfly_bench installed / "main").
	DflyBenchRef string `json:"dfly_bench_ref,omitempty"`
}

type InstanceInfo struct {
	InstanceType string `json:"instance_type"`
	Arch         string `json:"arch"`
	PublicIP     string `json:"public_ip,omitempty"`
	PrivateIP    string `json:"private_ip,omitempty"`
}

type SSHInfo struct {
	PrivateKeyPath    string `json:"private_key_path"`
	PublicKeyPath     string `json:"public_key_path"`
	User              string `json:"user"`
	PublicKeyAuthLine string `json:"public_key_auth_line,omitempty"`
}

type EngineInfo struct {
	Name      string `json:"name"`
	Version   string `json:"version,omitempty"`
	Installed bool   `json:"installed"`
}

// BenchmarkRun records a single `dfbench run` against this setup.
// ResultsPath is relative to the setup directory.
type BenchmarkRun struct {
	ID          string    `json:"id"`
	StartedAt   time.Time `json:"started_at"`
	CompletedAt time.Time `json:"completed_at,omitempty"`
	Status      string    `json:"status"`
	Engines     []string  `json:"engines"`
	Trials      int       `json:"trials"`
	ResultsPath string    `json:"results_path,omitempty"`
}

func stateDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("get home dir: %w", err)
	}
	return filepath.Join(home, ".dfbench", "runs"), nil
}

func StateFilePath(setupID string) (string, error) {
	dir, err := stateDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, setupID, "state.json"), nil
}

// RunDir returns the per-setup directory (~/.dfbench/runs/<id>), creating
// it if needed.
func RunDir(setupID string) (string, error) {
	dir, err := stateDir()
	if err != nil {
		return "", err
	}
	runDir := filepath.Join(dir, setupID)
	if err := os.MkdirAll(runDir, 0o755); err != nil {
		return "", fmt.Errorf("create run dir: %w", err)
	}
	return runDir, nil
}

// BenchmarksDir returns the directory holding per-run benchmark artifacts.
func BenchmarksDir(setupID string) (string, error) {
	runDir, err := RunDir(setupID)
	if err != nil {
		return "", err
	}
	dir := filepath.Join(runDir, "benchmarks")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("create benchmarks dir: %w", err)
	}
	return dir, nil
}

// SSHDir returns ~/.dfbench/runs/<id>/ssh, created with 0700 because it
// holds a private key.
func SSHDir(setupID string) (string, error) {
	runDir, err := RunDir(setupID)
	if err != nil {
		return "", err
	}
	dir := filepath.Join(runDir, "ssh")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("create ssh dir: %w", err)
	}
	return dir, nil
}

func (s *SetupState) Save() error {
	s.UpdatedAt = time.Now().UTC()
	dir, err := stateDir()
	if err != nil {
		return err
	}
	runDir := filepath.Join(dir, s.ID)
	if err := os.MkdirAll(runDir, 0o755); err != nil {
		return fmt.Errorf("create state dir: %w", err)
	}

	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal state: %w", err)
	}

	path := filepath.Join(runDir, "state.json")
	if err := os.WriteFile(path, data, 0o644); err != nil {
		return fmt.Errorf("write state: %w", err)
	}
	return nil
}

// LoadState reads a setup's state.json, migrating the legacy flat shape in
// memory when it sees one. The migrated form is only written back on the
// next Save.
func LoadState(setupID string) (*SetupState, error) {
	path, err := StateFilePath(setupID)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read state file %s: %w", path, err)
	}

	// Try the current shape first.
	var state SetupState
	if err := json.Unmarshal(data, &state); err == nil && (state.Server.PublicIP != "" || state.Status != "" || state.StackName != "" || state.ID != "") {
		if state.ID == "" {
			state.ID = setupID
		}
		return &state, nil
	}

	// Fall back to the legacy shape.
	var legacy legacyRunState
	if err := json.Unmarshal(data, &legacy); err != nil {
		return nil, fmt.Errorf("unmarshal state: %w", err)
	}
	return legacy.toSetupState(), nil
}

// legacyRunState is the flat state.json shape older dfbench versions wrote.
// Kept around so LoadState can still read old setups.
type legacyRunState struct {
	ID              string    `json:"id"`
	Region          string    `json:"region"`
	Status          string    `json:"status"`
	StackName       string    `json:"stack_name,omitempty"`
	SSHKeyPath      string    `json:"ssh_key_path,omitempty"`
	ServerPublicIP  string    `json:"server_public_ip,omitempty"`
	ServerPrivateIP string    `json:"server_private_ip,omitempty"`
	ClientPublicIP  string    `json:"client_public_ip,omitempty"`
	ClientPrivateIP string    `json:"client_private_ip,omitempty"`
	CreatedAt       time.Time `json:"created_at"`
}

func (l *legacyRunState) toSetupState() *SetupState {
	return &SetupState{
		ID:        l.ID,
		CreatedAt: l.CreatedAt,
		Status:    l.Status,
		Config: SetupConfig{
			Region:  l.Region,
			SSHUser: "ubuntu",
		},
		StackName: l.StackName,
		Server: InstanceInfo{
			PublicIP:  l.ServerPublicIP,
			PrivateIP: l.ServerPrivateIP,
		},
		Client: InstanceInfo{
			PublicIP:  l.ClientPublicIP,
			PrivateIP: l.ClientPrivateIP,
		},
		SSH: SSHInfo{
			PrivateKeyPath: l.SSHKeyPath,
			User:           "ubuntu",
		},
	}
}

// SaveTemplateArtifact writes the rendered CloudFormation template next to
// the state file. It runs before any AWS call, so even a failed provision
// leaves an auditable record.
func SaveTemplateArtifact(setupID, templateYAML string) (string, error) {
	dir, err := stateDir()
	if err != nil {
		return "", err
	}
	runDir := filepath.Join(dir, setupID)
	if err := os.MkdirAll(runDir, 0o755); err != nil {
		return "", fmt.Errorf("create state dir: %w", err)
	}
	path := filepath.Join(runDir, "stack.yaml")
	if err := os.WriteFile(path, []byte(templateYAML), 0o644); err != nil {
		return "", fmt.Errorf("write template: %w", err)
	}
	return path, nil
}

func ListRuns() ([]string, error) {
	dir, err := stateDir()
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("read state dir: %w", err)
	}
	var ids []string
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		// Skip dirs without a state.json (dry-run artifacts, interrupted
		// setups).
		statePath := filepath.Join(dir, e.Name(), "state.json")
		if _, err := os.Stat(statePath); err != nil {
			continue
		}
		ids = append(ids, e.Name())
	}
	return ids, nil
}
