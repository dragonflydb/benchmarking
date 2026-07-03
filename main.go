// Command dfbench provisions EC2 instances and benchmarks Redis-compatible
// engines with memtier.
package main

import (
	"fmt"
	"os"

	"github.com/dragonflydb/benchmarking/cmd"
)

func main() {
	if err := cmd.Execute(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
