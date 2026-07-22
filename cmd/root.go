package cmd

import (
	"github.com/spf13/cobra"
)

func newRootCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "dfbench",
		Short: "Benchmark Dragonfly, Redis, and Valkey on real cloud infrastructure",
		Long: `dfbench provisions AWS infrastructure, runs memtier_benchmark against
Dragonfly, Redis, and Valkey, and prints a side-by-side performance comparison.

Infrastructure is provisioned via AWS CloudFormation. The template dfbench
generates can be inspected up-front with 'dfbench template', and every
resource is visible under CloudFormation -> Stacks in the AWS console.
Teardown is a single DeleteStack call.`,
		SilenceUsage:  true,
		SilenceErrors: true,
	}

	cmd.AddCommand(
		newSetupCommand(),
		newRunCommand(),
		newRunCommandsCommand(),
		newRunCommandsDflyCommand(),
		newRunReplicationCommand(),
		newCompareCommand(),
		newQuickstartCommand(),
		newInfoCommand(),
		newListCommand(),
		newSSHCommand(),
		newDestroyCommand(),
		newTemplateCommand(),
		newVersionCommand(),
	)

	return cmd
}

func Execute() error {
	return newRootCommand().Execute()
}
