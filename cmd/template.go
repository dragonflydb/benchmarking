package cmd

import (
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"github.com/dragonflydb/benchmarking/infra"
)

// newTemplateCommand builds `dfbench template`, which renders the
// CloudFormation template for a given set of flags without calling AWS.
func newTemplateCommand() *cobra.Command {
	var (
		out              string
		runID            string
		serverArch       string
		clientArch       string
		availabilityZone string
		serverInstance   string
		clientInstance   string
		pubKeyPath       string
		replicas         int
		replicaInstance  string
		replicaArch      string
	)

	cmd := &cobra.Command{
		Use:   "template",
		Short: "Render the CloudFormation template without applying it",
		Long: `Generate the CloudFormation YAML that 'dfbench run' would apply, so you
(or your security team) can review or validate it before any AWS call is
made.

Writes to --out if given, else stdout.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			// A placeholder key keeps the template well-formed without
			// embedding real key material in an audit artifact.
			pubKey := "ssh-rsa AAAAB3NzaC1yc2EAAAADAQABAAABAQDdfbenchPreviewKeyPlaceholder dfbench-preview"
			if pubKeyPath != "" {
				data, err := os.ReadFile(pubKeyPath)
				if err != nil {
					return fmt.Errorf("read public key: %w", err)
				}
				pubKey = string(data)
			}

			if !ValidArch[serverArch] {
				return fmt.Errorf("invalid --server-arch %q: must be one of x86_64|arm64", serverArch)
			}
			if !ValidArch[clientArch] {
				return fmt.Errorf("invalid --client-arch %q: must be one of x86_64|arm64", clientArch)
			}
			if replicas < 0 {
				return fmt.Errorf("--replicas must be >= 0, got %d", replicas)
			}
			if replicas > 0 {
				if replicaInstance == "" {
					replicaInstance = serverInstance
				}
				if replicaArch == "" {
					replicaArch = serverArch
				}
				if !ValidArch[replicaArch] {
					return fmt.Errorf("invalid --replica-arch %q: must be one of x86_64|arm64", replicaArch)
				}
			}

			yaml, err := infra.RenderTemplate(infra.TemplateParams{
				RunID:            runID,
				ServerInstance:   serverInstance,
				ClientInstance:   clientInstance,
				ServerArch:       serverArch,
				ClientArch:       clientArch,
				AvailabilityZone: availabilityZone,
				SSHPublicKey:     pubKey,
				Replicas:         replicas,
				ReplicaInstance:  replicaInstance,
				ReplicaArch:      replicaArch,
			})
			if err != nil {
				return err
			}

			if out == "" {
				fmt.Print(yaml)
				return nil
			}
			if err := os.WriteFile(out, []byte(yaml), 0o644); err != nil {
				return fmt.Errorf("write %s: %w", out, err)
			}
			fmt.Fprintf(os.Stderr, "Wrote %s\n", out)
			return nil
		},
	}

	f := cmd.Flags()
	f.StringVar(&out, "out", "", "Write the template to this file (default: stdout)")
	f.StringVar(&runID, "run-id", "preview", "Run ID embedded in resource names (default: preview)")
	f.StringVar(&serverArch, "server-arch", "x86_64", "Server CPU architecture: x86_64 | arm64")
	f.StringVar(&clientArch, "client-arch", "x86_64", "Client CPU architecture: x86_64 | arm64")
	f.StringVar(&availabilityZone, "availability-zone", "", "Optional AZ for the benchmark subnet (for example us-east-1b; default lets AWS choose)")
	f.StringVar(&serverInstance, "server-instance", "c6i.2xlarge", "EC2 instance type for the server")
	f.StringVar(&clientInstance, "client-instance", "c5.2xlarge", "EC2 instance type for the client")
	f.StringVar(&pubKeyPath, "public-key", "", "Path to an SSH public key file (default: placeholder key)")
	f.IntVar(&replicas, "replicas", 0, "Number of replica EC2 instances to include in the rendered template (0 disables)")
	f.StringVar(&replicaInstance, "replica-instance", "", "EC2 instance type for each replica (defaults to --server-instance)")
	f.StringVar(&replicaArch, "replica-arch", "", "CPU architecture for each replica: x86_64 | arm64 (defaults to --server-arch)")

	return cmd
}
