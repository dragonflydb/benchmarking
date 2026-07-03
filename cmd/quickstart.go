package cmd

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/dragonflydb/benchmarking/bench"
	"github.com/dragonflydb/benchmarking/infra"
	"github.com/dragonflydb/benchmarking/remote"
)

// newQuickstartCommand builds `dfbench quickstart`: provision, install,
// benchmark, and tear down in one shot.
func newQuickstartCommand() *cobra.Command {
	var cfg RunConfig
	var enginesFlag string

	cmd := &cobra.Command{
		Use:   "quickstart",
		Short: "Provision, benchmark, and tear down in a single command",
		Long: `Monolithic one-shot flow: creates AWS infrastructure, installs the
selected engines, runs memtier_benchmark against each, prints the
comparison table, and destroys the stack.

For iterative work (re-running with different memtier parameters against
the same infrastructure), use 'dfbench setup' followed by one or more
'dfbench run' invocations.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			engines, ok := parseEngines(enginesFlag)
			if !ok {
				return fmt.Errorf("invalid --engines value %q: must be comma-separated list of dragonfly,redis,valkey", enginesFlag)
			}
			cfg.Engines = engines
			if cfg.Trials < 1 {
				return fmt.Errorf("--trials must be >= 1, got %d", cfg.Trials)
			}
			if cfg.WarmupRequests < 0 {
				return fmt.Errorf("--warmup-requests must be >= 0, got %d", cfg.WarmupRequests)
			}
			if !ValidOutput[cfg.Output] {
				return fmt.Errorf("invalid --output %q: must be one of table|json|csv", cfg.Output)
			}
			if !ValidArch[cfg.ServerArch] {
				return fmt.Errorf("invalid --server-arch %q: must be one of x86_64|arm64", cfg.ServerArch)
			}
			if !ValidArch[cfg.ClientArch] {
				return fmt.Errorf("invalid --client-arch %q: must be one of x86_64|arm64", cfg.ClientArch)
			}
			if err := ValidateClusterPlacementCompatible("server", cfg.ServerInstance); err != nil {
				return err
			}
			if err := ValidateClusterPlacementCompatible("client", cfg.ClientInstance); err != nil {
				return err
			}
			if cfg.Replicas < 0 {
				return fmt.Errorf("--replicas must be >= 0, got %d", cfg.Replicas)
			}
			if cfg.Replicas > 0 {
				if cfg.ReplicaInstance == "" {
					cfg.ReplicaInstance = cfg.ServerInstance
				}
				if cfg.ReplicaArch == "" {
					cfg.ReplicaArch = cfg.ServerArch
				}
				if !ValidArch[cfg.ReplicaArch] {
					return fmt.Errorf("invalid --replica-arch %q: must be one of x86_64|arm64", cfg.ReplicaArch)
				}
				if err := ValidateClusterPlacementCompatible("replica", cfg.ReplicaInstance); err != nil {
					return err
				}
			}
			return runQuickstart(cmd.Context(), &cfg)
		},
	}

	f := cmd.Flags()
	f.StringVar(&enginesFlag, "engines", "dragonfly,redis,valkey", "Comma-separated list of engines to benchmark (dragonfly,redis,valkey)")
	f.StringVar(&cfg.ServerInstance, "server-instance", "c6i.2xlarge", "EC2 instance type for the server")
	f.StringVar(&cfg.ClientInstance, "client-instance", "c5.2xlarge", "EC2 instance type for the client")
	f.StringVar(&cfg.Region, "region", "us-east-1", "AWS region")
	f.StringVar(&cfg.AvailabilityZone, "availability-zone", "", "Optional AZ for the benchmark subnet (for example us-east-1b; default lets AWS choose)")
	f.StringVar(&cfg.ServerArch, "server-arch", "x86_64", "Server CPU architecture: x86_64 | arm64 (drives CloudFormation SSM AMI lookup)")
	f.StringVar(&cfg.ClientArch, "client-arch", "x86_64", "Client CPU architecture: x86_64 | arm64 (drives CloudFormation SSM AMI lookup)")
	f.StringVar(&cfg.SSHUser, "ssh-user", "ubuntu", "SSH user for the EC2 instances")
	f.IntVar(&cfg.MemtierThreads, "memtier-threads", 4, "Number of memtier threads")
	f.StringVar(&cfg.MemtierRatio, "memtier-ratio", "1:10", "SET:GET ratio for memtier")
	f.IntVar(&cfg.MemtierDataSize, "memtier-data-size", 256, "Data size in bytes for memtier")
	f.IntVar(&cfg.MemtierPipeline, "memtier-pipeline", 30, "Pipeline depth for memtier")
	f.IntVar(&cfg.MemtierClients, "memtier-clients", 50, "Number of clients per memtier thread")
	f.IntVar(&cfg.MemtierRequests, "memtier-requests", 1000000, "Total requests per engine")
	f.IntVar(&cfg.WarmupRequests, "warmup-requests", 100000, "Requests for the warmup pass (0 disables)")
	f.BoolVar(&cfg.DistinctClientSeed, "distinct-client-seed", false,
		"Give each memtier client a distinct RNG seed. Wider key space -> lower cache-hit rate and slightly lower throughput (~5-15%), but more representative of multi-tenant workloads. May require a larger --warmup-requests to fully populate the dataset. Default off for backward-compatible results.")
	f.IntVar(&cfg.Trials, "trials", 3, "Number of measured trials per engine (>=1)")
	f.StringVar(&cfg.Output, "output", "table", "Stdout format: table|json|csv (results.json is always written)")
	f.BoolVar(&cfg.SkipDestroy, "skip-destroy", false, "Do not tear down infrastructure after benchmarking")
	f.IntVar(&cfg.Replicas, "replicas", 0, "Number of replica EC2 instances to provision (0 disables; registered for symmetry with setup)")
	f.StringVar(&cfg.ReplicaInstance, "replica-instance", "", "EC2 instance type for each replica (defaults to --server-instance)")
	f.StringVar(&cfg.ReplicaArch, "replica-arch", "", "CPU architecture for each replica: x86_64 | arm64 (defaults to --server-arch)")

	return cmd
}

func runQuickstart(ctx context.Context, cfg *RunConfig) error {
	runID := time.Now().Format("20060102-150405")
	startedAt := time.Now()

	logTo := logWriter(cfg.Output)

	fmt.Fprintln(logTo)
	fmt.Fprintln(logTo, "╔══════════════════════════════════════════════════════╗")
	fmt.Fprintln(logTo, "║                  dfbench quickstart                  ║")
	fmt.Fprintln(logTo, "╚══════════════════════════════════════════════════════╝")
	fmt.Fprintln(logTo)
	fmt.Fprintf(logTo, "  Run ID:     %s\n", runID)
	fmt.Fprintf(logTo, "  Engines:    %s\n", strings.Join(cfg.Engines, ", "))
	fmt.Fprintf(logTo, "  Server:     %s\n", cfg.ServerInstance)
	fmt.Fprintf(logTo, "  Client:     %s\n", cfg.ClientInstance)
	fmt.Fprintf(logTo, "  Region:     %s\n", cfg.Region)
	if cfg.AvailabilityZone != "" {
		fmt.Fprintf(logTo, "  AZ:         %s\n", cfg.AvailabilityZone)
	}
	fmt.Fprintf(logTo, "  Trials:     %d (warmup=%d requests)\n", cfg.Trials, cfg.WarmupRequests)
	fmt.Fprintf(logTo, "  Memtier:    threads=%d clients=%d requests=%d ratio=%s data-size=%d pipeline=%d distinct-seed=%t\n",
		cfg.MemtierThreads, cfg.MemtierClients, cfg.MemtierRequests, cfg.MemtierRatio, cfg.MemtierDataSize, cfg.MemtierPipeline, cfg.DistinctClientSeed)
	fmt.Fprintf(logTo, "  Arch:       server=%s client=%s\n", cfg.ServerArch, cfg.ClientArch)
	fmt.Fprintln(logTo)

	if got := DetectArch(cfg.ServerInstance); got != cfg.ServerArch {
		fmt.Fprintf(logTo, "  Warning: --server-instance %s looks like %s but --server-arch=%s\n",
			cfg.ServerInstance, got, cfg.ServerArch)
	}
	if got := DetectArch(cfg.ClientInstance); got != cfg.ClientArch {
		fmt.Fprintf(logTo, "  Warning: --client-instance %s looks like %s but --client-arch=%s\n",
			cfg.ClientInstance, got, cfg.ClientArch)
	}

	state := &infra.SetupState{
		ID:        runID,
		CreatedAt: startedAt,
		Status:    infra.StatusProvisioning,
		Config: infra.SetupConfig{
			Region:           cfg.Region,
			AvailabilityZone: cfg.AvailabilityZone,
			ServerInstance:   cfg.ServerInstance,
			ClientInstance:   cfg.ClientInstance,
			ServerArch:       cfg.ServerArch,
			ClientArch:       cfg.ClientArch,
			SSHUser:          cfg.SSHUser,
			Replicas:         cfg.Replicas,
			ReplicaInstance:  cfg.ReplicaInstance,
			ReplicaArch:      cfg.ReplicaArch,
		},
		Server: infra.InstanceInfo{InstanceType: cfg.ServerInstance, Arch: cfg.ServerArch},
		Client: infra.InstanceInfo{InstanceType: cfg.ClientInstance, Arch: cfg.ClientArch},
		SSH:    infra.SSHInfo{User: cfg.SSHUser},
	}
	if err := state.Save(); err != nil {
		return fmt.Errorf("save initial state: %w", err)
	}

	var benchErr error
	defer func() {
		if benchErr != nil && !cfg.SkipDestroy {
			fmt.Fprintln(logTo, "\n  Benchmark failed, tearing down stack...")
			if err := infra.Destroy(context.Background(), state); err != nil {
				fmt.Fprintf(logTo, "  Warning: teardown error: %v\n", err)
				fmt.Fprintf(logTo, "  Retry with: dfbench destroy --id %s\n", runID)
			}
			state.Status = infra.StatusFailed
			state.Save()
		}
	}()

	fmt.Fprintln(logTo, "[1/5] Generating SSH key pair...")
	sshDir, err := infra.SSHDir(runID)
	if err != nil {
		benchErr = err
		return benchErr
	}
	keyPair, err := remote.GenerateKeyPair(sshDir)
	if err != nil {
		benchErr = fmt.Errorf("generate SSH key: %w", err)
		return benchErr
	}
	state.SSH = infra.SSHInfo{
		PrivateKeyPath: keyPair.PrivateKeyPath,
		PublicKeyPath:  keyPair.PublicKeyPath,
		User:           cfg.SSHUser,
	}
	state.Save()

	pubKey, err := keyPair.ReadPublicKey()
	if err != nil {
		benchErr = fmt.Errorf("read public key: %w", err)
		return benchErr
	}
	state.SSH.PublicKeyAuthLine = pubKey

	fmt.Fprintln(logTo, "[2/5] Provisioning AWS infrastructure via CloudFormation...")
	provResult, err := infra.Provision(ctx, &infra.ProvisionParams{
		Region:           cfg.Region,
		AvailabilityZone: cfg.AvailabilityZone,
		ServerArch:       cfg.ServerArch,
		ClientArch:       cfg.ClientArch,
		ServerInstance:   cfg.ServerInstance,
		ClientInstance:   cfg.ClientInstance,
		SSHPublicKey:     pubKey,
		RunID:            runID,
		Replicas:         cfg.Replicas,
		ReplicaInstance:  cfg.ReplicaInstance,
		ReplicaArch:      cfg.ReplicaArch,
	}, state)
	if err != nil {
		benchErr = fmt.Errorf("provision: %w", err)
		return benchErr
	}
	state.Status = infra.StatusBenchmarking
	state.Save()

	fmt.Fprintln(logTo, "[3/5] Waiting for SSH connectivity...")
	serverSSH := remote.NewSSHClient(keyPair.PrivateKeyPath, provResult.ServerPublicIP, cfg.SSHUser)
	clientSSH := remote.NewSSHClient(keyPair.PrivateKeyPath, provResult.ClientPublicIP, cfg.SSHUser)
	defer serverSSH.Close()
	defer clientSSH.Close()

	fmt.Fprintf(logTo, "    Waiting for server SSH (%s)...\n", provResult.ServerPublicIP)
	if err := serverSSH.WaitForReady(ctx, 3*time.Minute); err != nil {
		benchErr = fmt.Errorf("server SSH: %w", err)
		return benchErr
	}
	fmt.Fprintf(logTo, "    Waiting for client SSH (%s)...\n", provResult.ClientPublicIP)
	if err := clientSSH.WaitForReady(ctx, 3*time.Minute); err != nil {
		benchErr = fmt.Errorf("client SSH: %w", err)
		return benchErr
	}
	fmt.Fprintln(logTo, "    SSH connectivity established.")

	fmt.Fprintln(logTo, "[4/5] Installing memtier_benchmark on client...")
	if err := bench.InstallMemtier(ctx, clientSSH); err != nil {
		benchErr = fmt.Errorf("install memtier: %w", err)
		return benchErr
	}

	runDir, err := infra.RunDir(runID)
	if err != nil {
		benchErr = fmt.Errorf("run dir: %w", err)
		return benchErr
	}
	memtierDir := filepath.Join(runDir, "memtier")
	if err := os.MkdirAll(memtierDir, 0o755); err != nil {
		benchErr = fmt.Errorf("create memtier dir: %w", err)
		return benchErr
	}

	fmt.Fprintf(logTo, "[5/5] Running benchmarks (%d engines x %d trials)...\n", len(cfg.Engines), cfg.Trials)

	aggregates, err := runEnginesLoop(ctx, logTo, cfg, cfg.Engines, provResult.ServerPrivateIP, serverSSH, clientSSH, memtierDir)
	if err != nil {
		benchErr = err
		return benchErr
	}

	runResults := &bench.RunResults{
		RunID:          runID,
		CreatedAt:      startedAt,
		CompletedAt:    time.Now(),
		Status:         "completed",
		Region:         cfg.Region,
		AWSAccount:     provResult.AWSAccount,
		ServerInstance: cfg.ServerInstance,
		ClientInstance: cfg.ClientInstance,
		Memtier: bench.MemtierMetadata{
			Threads:            cfg.MemtierThreads,
			Clients:            cfg.MemtierClients,
			Requests:           cfg.MemtierRequests,
			Ratio:              cfg.MemtierRatio,
			DataSize:           cfg.MemtierDataSize,
			Pipeline:           cfg.MemtierPipeline,
			DistinctClientSeed: cfg.DistinctClientSeed,
		},
		WarmupRequests: cfg.WarmupRequests,
		Trials:         cfg.Trials,
		Engines:        aggregates,
	}

	resultsPath := filepath.Join(runDir, "results.json")
	if f, err := os.Create(resultsPath); err != nil {
		fmt.Fprintf(logTo, "  Warning: open results.json: %v\n", err)
	} else {
		if werr := bench.WriteJSON(f, runResults); werr != nil {
			fmt.Fprintf(logTo, "  Warning: write results.json: %v\n", werr)
		}
		f.Close()
	}

	emitResults(cfg.Output, runResults, aggregates, logTo)
	fmt.Fprintf(logTo, "  Results: %s\n", resultsPath)

	if cfg.SkipDestroy {
		fmt.Fprintf(logTo, "\n  Infrastructure left running (--skip-destroy).\n")
		fmt.Fprintf(logTo, "  To tear down: dfbench destroy --id %s\n\n", runID)
		state.Status = infra.StatusReady
		state.Save()
	} else {
		fmt.Fprintln(logTo, "\n  Tearing down infrastructure...")
		if err := infra.Destroy(ctx, state); err != nil {
			fmt.Fprintf(logTo, "  Warning: cleanup had errors: %v\n", err)
			fmt.Fprintf(logTo, "  You can retry with: dfbench destroy --id %s\n", runID)
		} else {
			fmt.Fprintln(logTo, "  All resources destroyed.")
		}
	}

	return nil
}

// logWriter returns the stream for progress messages. For --output
// json|csv stdout must stay machine-parseable, so logs go to stderr.
func logWriter(output string) *os.File {
	if output == "json" || output == "csv" {
		return os.Stderr
	}
	return os.Stdout
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}
