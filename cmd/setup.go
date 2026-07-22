package cmd

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"golang.org/x/sync/errgroup"

	"github.com/dragonflydb/benchmarking/bench"
	"github.com/dragonflydb/benchmarking/bench/tuning"
	"github.com/dragonflydb/benchmarking/engine"
	"github.com/dragonflydb/benchmarking/infra"
	"github.com/dragonflydb/benchmarking/pricing"
	"github.com/dragonflydb/benchmarking/remote"
)

// defaultSetupEngines are installed when --engines is omitted.
var defaultSetupEngines = []string{"dragonfly", "redis", "valkey"}

// SetupFlags holds the flags for `dfbench setup`.
type SetupFlags struct {
	ID               string
	Region           string
	AvailabilityZone string
	ServerInstance   string
	ClientInstance   string
	ServerArch       string
	ClientArch       string
	UbuntuVersion    string
	SSHUser          string
	Engines          []string
	Yes              bool
	DryRun           bool
	TuneNetwork      bool

	// Optional replication topology. Replicas == 0 leaves the single-node
	// flow unchanged.
	Replicas        int
	ReplicaInstance string
	ReplicaArch     string

	// DflyBenchRef is the dragonflydb/dragonfly git ref used to build
	// dfly_bench on the client (installed alongside memtier).
	DflyBenchRef string
}

func newSetupCommand() *cobra.Command {
	var (
		flags       SetupFlags
		enginesFlag string
	)

	cmd := &cobra.Command{
		Use:   "setup",
		Short: "Provision a stateful benchmark environment on AWS",
		Long: `Renders the CloudFormation template, prints a plain-English summary of
the AWS resources that will be created (plus a per-hour cost estimate),
and, once you approve, creates the stack, installs memtier on the client,
and pre-installs every selected engine on the server.

The environment is persisted under ~/.dfbench/runs/<id>/ and can be reused
by repeated 'dfbench run --id <id>' invocations until you run
'dfbench destroy --id <id>'.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			engines, ok := parseEngines(enginesFlag)
			if !ok {
				return fmt.Errorf("invalid --engines value %q: must be comma-separated list of dragonfly,redis,valkey", enginesFlag)
			}
			flags.Engines = engines
			if !ValidArch[flags.ServerArch] {
				return fmt.Errorf("invalid --server-arch %q: must be one of x86_64|arm64", flags.ServerArch)
			}
			if !ValidArch[flags.ClientArch] {
				return fmt.Errorf("invalid --client-arch %q: must be one of x86_64|arm64", flags.ClientArch)
			}
			if !ValidUbuntuVersion[flags.UbuntuVersion] {
				return fmt.Errorf("invalid --ubuntu-version %q: must be one of 20.04|22.04|24.04", flags.UbuntuVersion)
			}
			if err := ValidateClusterPlacementCompatible("server", flags.ServerInstance); err != nil {
				return err
			}
			if err := ValidateClusterPlacementCompatible("client", flags.ClientInstance); err != nil {
				return err
			}
			if flags.Replicas < 0 {
				return fmt.Errorf("--replicas must be >= 0, got %d", flags.Replicas)
			}
			// Replicas mirror the server unless overridden.
			if flags.Replicas > 0 {
				if flags.ReplicaInstance == "" {
					flags.ReplicaInstance = flags.ServerInstance
				}
				if flags.ReplicaArch == "" {
					flags.ReplicaArch = flags.ServerArch
				}
				if !ValidArch[flags.ReplicaArch] {
					return fmt.Errorf("invalid --replica-arch %q: must be one of x86_64|arm64", flags.ReplicaArch)
				}
				if err := ValidateClusterPlacementCompatible("replica", flags.ReplicaInstance); err != nil {
					return err
				}
			}
			if flags.ID == "" {
				flags.ID = time.Now().Format("20060102-150405")
			}
			return runSetup(cmd.Context(), &flags)
		},
	}

	f := cmd.Flags()
	f.StringVar(&flags.ID, "id", "", "Setup ID (defaults to a timestamp). Used as the directory name under ~/.dfbench/runs/ and as the CloudFormation stack suffix.")
	f.StringVar(&enginesFlag, "engines", strings.Join(defaultSetupEngines, ","), "Engines to pre-install on the server (subset of dragonfly,redis,valkey)")
	f.StringVar(&flags.ServerInstance, "server-instance", "c6i.2xlarge", "EC2 instance type for the server")
	f.StringVar(&flags.ClientInstance, "client-instance", "c5.2xlarge", "EC2 instance type for the client")
	f.StringVar(&flags.Region, "region", "us-east-1", "AWS region")
	f.StringVar(&flags.AvailabilityZone, "availability-zone", "", "Optional AZ for the benchmark subnet (for example us-east-1b; default lets AWS choose)")
	f.StringVar(&flags.ServerArch, "server-arch", "x86_64", "Server CPU architecture: x86_64 | arm64")
	f.StringVar(&flags.ClientArch, "client-arch", "x86_64", "Client CPU architecture: x86_64 | arm64")
	f.StringVar(&flags.UbuntuVersion, "ubuntu-version", "22.04",
		"Ubuntu release for all instances: 20.04 | 22.04 | 24.04. Use 24.04 for Dragonfly builds that need a newer glibc (e.g. GLIBC_2.38).")
	f.StringVar(&flags.SSHUser, "ssh-user", "ubuntu", "SSH user for the EC2 instances")
	f.BoolVar(&flags.Yes, "yes", false, "Skip the interactive approval prompt")
	f.BoolVar(&flags.DryRun, "dry-run", false, "Render template + print plan, then exit without provisioning")
	f.BoolVar(&flags.TuneNetwork, "tune-network", false,
		"Apply net_tune.sh to the server after install: pin NIC IRQs and RPS/XPS to the top CPUs so the low CPUs are free for Dragonfly shards. "+
			"Recommended for high-throughput runs on many-vCPU instances (e.g. c7g.8xlarge); needs a physical NIC (ENA) and root.")
	f.IntVar(&flags.Replicas, "replicas", 0, "Number of replica EC2 instances to provision for dfbench run-replication (0 disables)")
	f.StringVar(&flags.ReplicaInstance, "replica-instance", "", "EC2 instance type for each replica (defaults to --server-instance)")
	f.StringVar(&flags.ReplicaArch, "replica-arch", "", "CPU architecture for each replica: x86_64 | arm64 (defaults to --server-arch)")
	f.StringVar(&flags.DflyBenchRef, "dfly-bench-ref", "main",
		"Git ref (branch/tag/sha) of dragonflydb/dragonfly used when building dfly_bench on the client, installed alongside memtier for 'dfbench run-commands-dfly'")

	return cmd
}

func runSetup(ctx context.Context, flags *SetupFlags) error {
	out := os.Stdout

	// Don't reuse a setup ID unless the previous one was destroyed.
	if existing, err := infra.LoadState(flags.ID); err == nil {
		if existing.Status != infra.StatusDestroyed && existing.Status != "" {
			return fmt.Errorf("setup %q already exists with status %q; destroy it first or pick a different --id", flags.ID, existing.Status)
		}
	}

	runDir, err := infra.RunDir(flags.ID)
	if err != nil {
		return fmt.Errorf("create run dir: %w", err)
	}

	lock, err := infra.AcquireLock(runDir)
	if err != nil {
		return err
	}
	defer lock.Release()

	fmt.Fprintln(out)
	fmt.Fprintln(out, "╔══════════════════════════════════════════════════════╗")
	fmt.Fprintln(out, "║                  dfbench setup                       ║")
	fmt.Fprintln(out, "╚══════════════════════════════════════════════════════╝")
	fmt.Fprintln(out)
	fmt.Fprintf(out, "  Setup ID:   %s\n", flags.ID)
	fmt.Fprintf(out, "  Region:     %s\n", flags.Region)
	fmt.Fprintf(out, "  Server:     %s (%s)\n", flags.ServerInstance, flags.ServerArch)
	fmt.Fprintf(out, "  Client:     %s (%s)\n", flags.ClientInstance, flags.ClientArch)
	fmt.Fprintf(out, "  OS:         Ubuntu %s\n", flags.UbuntuVersion)
	if flags.AvailabilityZone != "" {
		fmt.Fprintf(out, "  AZ:         %s\n", flags.AvailabilityZone)
	}
	if flags.Replicas > 0 {
		fmt.Fprintf(out, "  Replicas:   %d x %s (%s)\n", flags.Replicas, flags.ReplicaInstance, flags.ReplicaArch)
	}
	fmt.Fprintf(out, "  Engines:    %s\n", strings.Join(flags.Engines, ", "))
	fmt.Fprintln(out)

	// Warn (but don't fail) on instance-family/arch mismatches.
	if got := DetectArch(flags.ServerInstance); got != flags.ServerArch {
		fmt.Fprintf(out, "  Warning: --server-instance %s looks like %s but --server-arch=%s\n",
			flags.ServerInstance, got, flags.ServerArch)
	}
	if got := DetectArch(flags.ClientInstance); got != flags.ClientArch {
		fmt.Fprintf(out, "  Warning: --client-instance %s looks like %s but --client-arch=%s\n",
			flags.ClientInstance, got, flags.ClientArch)
	}
	if flags.Replicas > 0 {
		if got := DetectArch(flags.ReplicaInstance); got != flags.ReplicaArch {
			fmt.Fprintf(out, "  Warning: --replica-instance %s looks like %s but --replica-arch=%s\n",
				flags.ReplicaInstance, got, flags.ReplicaArch)
		}
	}

	stackName := fmt.Sprintf("dfbench-%s", flags.ID)

	// Step numbering is dynamic: --tune-network adds a final tuning step.
	totalSteps := 6
	if flags.TuneNetwork {
		totalSteps = 7
	}

	fmt.Fprintf(out, "[1/%d] Generating SSH key pair...\n", totalSteps)
	sshDir, err := infra.SSHDir(flags.ID)
	if err != nil {
		return err
	}
	keyPair, err := remote.GenerateKeyPair(sshDir)
	if err != nil {
		return fmt.Errorf("generate SSH key: %w", err)
	}
	pubKey, err := keyPair.ReadPublicKey()
	if err != nil {
		return fmt.Errorf("read public key: %w", err)
	}

	// Render and save the template before prompting for approval, so the
	// artifact is on disk even if the user bails out.
	fmt.Fprintf(out, "[2/%d] Rendering CloudFormation template...\n", totalSteps)
	templateYAML, err := infra.RenderTemplate(infra.TemplateParams{
		RunID:            flags.ID,
		ServerInstance:   flags.ServerInstance,
		ClientInstance:   flags.ClientInstance,
		ServerArch:       flags.ServerArch,
		ClientArch:       flags.ClientArch,
		AvailabilityZone: flags.AvailabilityZone,
		SSHPublicKey:     pubKey,
		UbuntuVersion:    flags.UbuntuVersion,
		Replicas:         flags.Replicas,
		ReplicaInstance:  flags.ReplicaInstance,
		ReplicaArch:      flags.ReplicaArch,
	})
	if err != nil {
		return fmt.Errorf("render template: %w", err)
	}
	templatePath, err := infra.SaveTemplateArtifact(flags.ID, templateYAML)
	if err != nil {
		return fmt.Errorf("save template: %w", err)
	}
	fmt.Fprintf(out, "      Template: %s\n", templatePath)

	printResourcePlan(out, flags, stackName, templatePath)

	if flags.DryRun {
		fmt.Fprintln(out)
		fmt.Fprintln(out, "  --dry-run: no AWS resources were created.")
		return nil
	}

	msg := "\n  Proceed with stack creation? [y/N]: "
	if !promptConfirm(out, os.Stdin, msg, flags.Yes) {
		fmt.Fprintln(out, "  Aborted.")
		return nil
	}

	// Persist state before provisioning so `dfbench destroy` can still
	// find the setup if we crash partway through.
	state := &infra.SetupState{
		ID:        flags.ID,
		CreatedAt: time.Now().UTC(),
		Status:    infra.StatusProvisioning,
		Config: infra.SetupConfig{
			Region:           flags.Region,
			AvailabilityZone: flags.AvailabilityZone,
			ServerInstance:   flags.ServerInstance,
			ClientInstance:   flags.ClientInstance,
			ServerArch:       flags.ServerArch,
			ClientArch:       flags.ClientArch,
			UbuntuVersion:    flags.UbuntuVersion,
			SSHUser:          flags.SSHUser,
			Replicas:         flags.Replicas,
			ReplicaInstance:  flags.ReplicaInstance,
			ReplicaArch:      flags.ReplicaArch,
			TuneNetwork:      flags.TuneNetwork,
			DflyBenchRef:     flags.DflyBenchRef,
		},
		StackName: stackName,
		Server: infra.InstanceInfo{
			InstanceType: flags.ServerInstance,
			Arch:         flags.ServerArch,
		},
		Client: infra.InstanceInfo{
			InstanceType: flags.ClientInstance,
			Arch:         flags.ClientArch,
		},
		SSH: infra.SSHInfo{
			PrivateKeyPath:    keyPair.PrivateKeyPath,
			PublicKeyPath:     keyPair.PublicKeyPath,
			User:              flags.SSHUser,
			PublicKeyAuthLine: pubKey,
		},
	}
	if err := state.Save(); err != nil {
		return fmt.Errorf("save initial state: %w", err)
	}

	// Mark failures, but don't auto-destroy the way quickstart does;
	// teardown is always explicit in stateful mode.
	markFailed := func(err error) error {
		state.Status = infra.StatusFailed
		state.Save()
		return err
	}

	fmt.Fprintf(out, "[3/%d] Provisioning AWS infrastructure via CloudFormation...\n", totalSteps)
	provResult, err := infra.Provision(ctx, &infra.ProvisionParams{
		Region:           flags.Region,
		AvailabilityZone: flags.AvailabilityZone,
		ServerArch:       flags.ServerArch,
		ClientArch:       flags.ClientArch,
		ServerInstance:   flags.ServerInstance,
		ClientInstance:   flags.ClientInstance,
		SSHPublicKey:     pubKey,
		RunID:            flags.ID,
		UbuntuVersion:    flags.UbuntuVersion,
		Replicas:         flags.Replicas,
		ReplicaInstance:  flags.ReplicaInstance,
		ReplicaArch:      flags.ReplicaArch,
	}, state)
	if err != nil {
		return markFailed(fmt.Errorf("provision: %w", err))
	}

	fmt.Fprintf(out, "[4/%d] Waiting for SSH connectivity...\n", totalSteps)
	serverSSH := remote.NewSSHClient(keyPair.PrivateKeyPath, provResult.ServerPublicIP, flags.SSHUser)
	clientSSH := remote.NewSSHClient(keyPair.PrivateKeyPath, provResult.ClientPublicIP, flags.SSHUser)
	defer serverSSH.Close()
	defer clientSSH.Close()

	// Replica SSH clients are shared by the wait and install phases.
	replicaSSHs := make([]*remote.SSHClient, 0, len(provResult.Replicas))
	for _, r := range provResult.Replicas {
		rs := remote.NewSSHClient(keyPair.PrivateKeyPath, r.PublicIP, flags.SSHUser)
		replicaSSHs = append(replicaSSHs, rs)
		defer rs.Close()
	}

	fmt.Fprintf(out, "      Waiting for server SSH (%s)...\n", provResult.ServerPublicIP)
	if err := serverSSH.WaitForReady(ctx, 3*time.Minute); err != nil {
		return markFailed(fmt.Errorf("server SSH: %w", err))
	}
	fmt.Fprintf(out, "      Waiting for client SSH (%s)...\n", provResult.ClientPublicIP)
	if err := clientSSH.WaitForReady(ctx, 3*time.Minute); err != nil {
		return markFailed(fmt.Errorf("client SSH: %w", err))
	}
	for i, rs := range replicaSSHs {
		fmt.Fprintf(out, "      Waiting for replica-%d SSH (%s)...\n", i, provResult.Replicas[i].PublicIP)
		if err := rs.WaitForReady(ctx, 3*time.Minute); err != nil {
			return markFailed(fmt.Errorf("replica-%d SSH: %w", i, err))
		}
	}
	fmt.Fprintln(out, "      SSH connectivity established.")

	state.Status = infra.StatusInstalling
	state.Save()

	fmt.Fprintf(out, "[5/%d] Installing memtier_benchmark on client...\n", totalSteps)
	if err := bench.InstallMemtier(ctx, clientSSH); err != nil {
		return markFailed(fmt.Errorf("install memtier: %w", err))
	}
	fmt.Fprintf(out, "      -> Installing dfly_bench on client (ref=%s)...\n", flags.DflyBenchRef)
	if err := bench.InstallDflyBench(ctx, clientSSH, flags.DflyBenchRef); err != nil {
		return markFailed(fmt.Errorf("install dfly_bench: %w", err))
	}

	fmt.Fprintf(out, "[6/%d] Pre-installing engines on server: %s\n", totalSteps, strings.Join(flags.Engines, ", "))
	for _, name := range flags.Engines {
		fmt.Fprintf(out, "      -> Installing %s...\n", name)
		eng, err := engine.New(name)
		if err != nil {
			return markFailed(err)
		}
		if err := eng.Install(ctx, serverSSH); err != nil {
			return markFailed(fmt.Errorf("install %s: %w", name, err))
		}
		state.Engines = append(state.Engines, infra.EngineInfo{
			Name:      name,
			Version:   eng.Version(),
			Installed: true,
		})
		state.Save()
	}

	// Pre-install Dragonfly on the replicas so run-replication doesn't pay
	// a download cost per case. Run the installs concurrently, up to 4.
	if len(replicaSSHs) > 0 {
		fmt.Fprintf(out, "      -> Installing dragonfly on %d replica(s)...\n", len(replicaSSHs))
		g, gctx := errgroup.WithContext(ctx)
		g.SetLimit(4)
		for i, rs := range replicaSSHs {
			i, rs := i, rs
			g.Go(func() error {
				d := &engine.Dragonfly{}
				if err := d.Install(gctx, rs); err != nil {
					return fmt.Errorf("install dragonfly on replica-%d: %w", i, err)
				}
				return nil
			})
		}
		if err := g.Wait(); err != nil {
			return markFailed(err)
		}
	}

	// Optional server network tuning. Non-fatal: an odd NIC or missing
	// ethtool support shouldn't sink an otherwise usable setup.
	if flags.TuneNetwork {
		fmt.Fprintf(out, "[7/%d] Tuning server network (net_tune.sh: IRQ/RPS/XPS affinity)...\n", totalSteps)
		if err := tuning.TuneServerNetwork(ctx, serverSSH); err != nil {
			fmt.Fprintf(out, "      Warning: network tuning failed (continuing): %v\n", err)
		}
	}

	state.Status = infra.StatusReady
	if err := state.Save(); err != nil {
		return fmt.Errorf("save final state: %w", err)
	}

	printSetupReady(out, state)
	return nil
}

// printResourcePlan prints the pre-approval summary of AWS resources
// and estimated cost.
func printResourcePlan(w io.Writer, flags *SetupFlags, stackName, templatePath string) {
	serverPrice, serverKnown := pricing.PerHour(flags.ServerInstance, flags.Region)
	clientPrice, clientKnown := pricing.PerHour(flags.ClientInstance, flags.Region)
	replicaPrice, replicaKnown := 0.0, true
	if flags.Replicas > 0 {
		replicaPrice, replicaKnown = pricing.PerHour(flags.ReplicaInstance, flags.Region)
	}

	fmt.Fprintln(w)
	if flags.AvailabilityZone != "" {
		fmt.Fprintf(w, "  The following AWS resources will be created in %s (%s):\n", flags.Region, flags.AvailabilityZone)
	} else {
		fmt.Fprintf(w, "  The following AWS resources will be created in %s (AZ selected by AWS):\n", flags.Region)
	}
	fmt.Fprintln(w)
	fmt.Fprintln(w, "    VPC (10.0.0.0/16), Internet Gateway, Route Table, public Subnet")
	fmt.Fprintln(w, "    Security Group (SSH 22 from 0.0.0.0/0, RESP 6379 inside VPC)")
	fmt.Fprintln(w, "    Cluster Placement Group (same-rack networking)")
	fmt.Fprintln(w, "    SSH Key Pair (RSA 4096-bit; private key stays local)")
	fmt.Fprintf(w, "    EC2 Instance (server): %s %s   %s\n", flags.ServerInstance, flags.ServerArch, formatPrice(serverPrice, serverKnown))
	fmt.Fprintf(w, "    EC2 Instance (client): %s %s   %s\n", flags.ClientInstance, flags.ClientArch, formatPrice(clientPrice, clientKnown))
	for i := 0; i < flags.Replicas; i++ {
		fmt.Fprintf(w, "    EC2 Instance (replica-%d): %s %s   %s\n", i, flags.ReplicaInstance, flags.ReplicaArch, formatPrice(replicaPrice, replicaKnown))
	}
	fmt.Fprintln(w)
	if serverKnown && clientKnown && replicaKnown {
		total := serverPrice + clientPrice + float64(flags.Replicas)*replicaPrice
		fmt.Fprintf(w, "  Estimated cost while running: $%.2f/hr (~$%.2f for a 30-minute session)\n",
			total, total*0.5)
	} else {
		fmt.Fprintln(w, "  Estimated cost while running: unknown (instance type not in dfbench price table)")
	}
	fmt.Fprintf(w, "  Stack:    %s\n", stackName)
	fmt.Fprintf(w, "  Template: %s\n", templatePath)
	fmt.Fprintf(w, "  Full YAML: cat %s\n", templatePath)
}

func formatPrice(price float64, known bool) string {
	if !known {
		return "(price unknown)"
	}
	return fmt.Sprintf("~$%.3f/hr", price)
}

// printSetupReady prints SSH commands and next steps after a successful
// setup.
func printSetupReady(w io.Writer, s *infra.SetupState) {
	fmt.Fprintln(w)
	fmt.Fprintln(w, "══════════════════════════════════════════════════════════════════")
	fmt.Fprintf(w, "  Setup %q is ready.\n", s.ID)
	fmt.Fprintln(w, "══════════════════════════════════════════════════════════════════")
	fmt.Fprintln(w)
	fmt.Fprintf(w, "  Server: %s (private %s)\n", s.Server.PublicIP, s.Server.PrivateIP)
	fmt.Fprintf(w, "  Client: %s\n", s.Client.PublicIP)
	for i, r := range s.Replicas {
		fmt.Fprintf(w, "  Replica-%d: %s (private %s)\n", i, r.PublicIP, r.PrivateIP)
	}
	fmt.Fprintln(w)
	fmt.Fprintln(w, "  SSH:")
	fmt.Fprintf(w, "    Key:    %s (0600, local-only)\n", s.SSH.PrivateKeyPath)
	fmt.Fprintf(w, "    Server: ssh -i %s %s@%s\n", s.SSH.PrivateKeyPath, s.SSH.User, s.Server.PublicIP)
	fmt.Fprintf(w, "    Client: ssh -i %s %s@%s\n", s.SSH.PrivateKeyPath, s.SSH.User, s.Client.PublicIP)
	for i, r := range s.Replicas {
		fmt.Fprintf(w, "    Replica-%d: ssh -i %s %s@%s\n", i, s.SSH.PrivateKeyPath, s.SSH.User, r.PublicIP)
	}
	fmt.Fprintln(w)
	fmt.Fprintln(w, "  Next steps:")
	fmt.Fprintf(w, "    dfbench run     --id %s --engines %s\n", s.ID, engineNames(s.Engines))
	if len(s.Replicas) > 0 {
		fmt.Fprintf(w, "    dfbench run-replication --id %s\n", s.ID)
	}
	fmt.Fprintf(w, "    dfbench info    --id %s\n", s.ID)
	fmt.Fprintf(w, "    dfbench ssh     --id %s --target server\n", s.ID)
	fmt.Fprintf(w, "    dfbench destroy --id %s\n", s.ID)
	fmt.Fprintln(w)
}

func engineNames(engines []infra.EngineInfo) string {
	names := make([]string, 0, len(engines))
	for _, e := range engines {
		names = append(names, e.Name)
	}
	if len(names) == 0 {
		return "dragonfly,redis,valkey"
	}
	return strings.Join(names, ",")
}
