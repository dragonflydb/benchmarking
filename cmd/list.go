package cmd

import (
	"fmt"
	"os"
	"sort"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/dragonflydb/benchmarking/infra"
)

// newListCommand builds `dfbench list`.
func newListCommand() *cobra.Command {
	var (
		showAll  bool
		showJSON bool
	)

	cmd := &cobra.Command{
		Use:   "list",
		Short: "List known dfbench setups",
		Long: `Enumerates every setup with local state under ~/.dfbench/runs/. By
default destroyed setups are hidden; pass --all to include them.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			ids, err := infra.ListRuns()
			if err != nil {
				return err
			}
			type row struct {
				id, status, region, server, client string
				createdAt                          time.Time
			}
			var rows []row
			for _, id := range ids {
				s, err := infra.LoadState(id)
				if err != nil {
					// Keep unreadable entries visible so the user knows
					// there is something to clean up.
					rows = append(rows, row{id: id, status: "unreadable"})
					continue
				}
				if !showAll && s.Status == infra.StatusDestroyed {
					continue
				}
				rows = append(rows, row{
					id:        s.ID,
					status:    s.Status,
					region:    s.Config.Region,
					server:    fmt.Sprintf("%s %s", orNA(s.Server.InstanceType), orNA(s.Server.Arch)),
					client:    fmt.Sprintf("%s %s", orNA(s.Client.InstanceType), orNA(s.Client.Arch)),
					createdAt: s.CreatedAt,
				})
			}
			sort.Slice(rows, func(i, j int) bool {
				return rows[i].createdAt.After(rows[j].createdAt)
			})

			if len(rows) == 0 {
				fmt.Fprintln(os.Stdout, "No setups found. Create one with: dfbench setup")
				return nil
			}

			tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
			fmt.Fprintln(tw, "ID\tSTATUS\tREGION\tSERVER\tCLIENT\tAGE")
			for _, r := range rows {
				age := "-"
				if !r.createdAt.IsZero() {
					age = humanizeDuration(time.Since(r.createdAt))
				}
				fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n",
					r.id, orNA(r.status), orNA(r.region), r.server, r.client, age)
			}
			tw.Flush()
			return nil
		},
	}

	f := cmd.Flags()
	f.BoolVar(&showAll, "all", false, "Also show destroyed setups (hidden by default)")
	f.BoolVar(&showJSON, "json", false, "Reserved: JSON output (not yet implemented)")
	return cmd
}
