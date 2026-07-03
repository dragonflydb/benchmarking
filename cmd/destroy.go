package cmd

import (
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"github.com/dragonflydb/benchmarking/infra"
)

// newDestroyCommand builds `dfbench destroy`. --run-id is a legacy
// alias for --id.
func newDestroyCommand() *cobra.Command {
	var (
		id, runID string
		yes       bool
	)

	cmd := &cobra.Command{
		Use:   "destroy",
		Short: "Tear down a setup and all its AWS resources",
		Long: `Loads the state file for a setup and deletes every AWS resource it
tracked. The CloudFormation stack handles dependency ordering so this is
a single DeleteStack plus cleanup of the local SSH key files.

Accepts --id (new) or --run-id (legacy); either resolves to the same
directory under ~/.dfbench/runs/.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			setupID := id
			if setupID == "" {
				setupID = runID
			}
			if setupID == "" {
				return fmt.Errorf("--id is required (or legacy alias --run-id)")
			}
			return destroyRun(cmd.Context(), setupID, yes)
		},
	}

	f := cmd.Flags()
	f.StringVar(&id, "id", "", "Setup ID to destroy (required)")
	f.StringVar(&runID, "run-id", "", "Legacy alias for --id")
	f.BoolVar(&yes, "yes", false, "Skip the interactive confirmation prompt")

	return cmd
}

func destroyRun(ctx context.Context, id string, yes bool) error {
	fmt.Printf("Loading state for setup %s...\n", id)

	state, err := infra.LoadState(id)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("setup %q not found (run 'dfbench list' to see available setups)", id)
		}
		return fmt.Errorf("load state: %w", err)
	}

	fmt.Printf("  Region: %s\n", state.Config.Region)
	fmt.Printf("  Status: %s\n", state.Status)
	fmt.Printf("  Stack:  %s\n", state.StackName)
	if state.Server.PublicIP != "" {
		fmt.Printf("  Server: %s (%s)\n", state.Server.PublicIP, state.Server.InstanceType)
	}
	if state.Client.PublicIP != "" {
		fmt.Printf("  Client: %s (%s)\n", state.Client.PublicIP, state.Client.InstanceType)
	}

	if state.Status == infra.StatusDestroyed {
		fmt.Println("  Already destroyed.")
		return nil
	}

	runDir, err := infra.RunDir(id)
	if err != nil {
		return err
	}
	lock, err := infra.AcquireLock(runDir)
	if err != nil {
		return err
	}
	defer lock.Release()

	if !promptConfirm(os.Stdout, os.Stdin, "\nDelete this setup? [y/N]: ", yes) {
		fmt.Println("  Aborted.")
		return nil
	}

	state.Status = infra.StatusDestroying
	state.Save()

	fmt.Println("\nDestroying resources...")
	if err := infra.Destroy(ctx, state); err != nil {
		return fmt.Errorf("destroy: %w", err)
	}

	fmt.Println("\nAll resources destroyed.")
	return nil
}
