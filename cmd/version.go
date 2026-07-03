package cmd

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/dragonflydb/benchmarking/internal/build"
)

func newVersionCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "Print the dfbench version",
		Run: func(cmd *cobra.Command, args []string) {
			fmt.Printf("dfbench %s\n", build.Version)
		},
	}
}
