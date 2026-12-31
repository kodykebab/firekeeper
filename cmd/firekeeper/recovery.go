package main

import (
	"fmt"
	"strings"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/spf13/cobra"
)

func recoveryCommand() *cobra.Command {
	command := &cobra.Command{
		Use: "recovery", Short: "Review recovery points, drill results and controller snapshots", Args: arguments(0, 0),
		RunE: withClient(func(command *cobra.Command, c *client, _ []string) error {
			report, err := read(command.Context(), c.backups.ListBackups, &pb.ListBackupsRequest{Recovery: true})
			if err != nil {
				return err
			}
			if len(report.Stacks) > 0 && report.Stacks[0].Protection == nil {
				return fmt.Errorf("upgrade the controller to view recovery evidence")
			}
			return show(command, report, func() {
				if s := report.Snapshot; s != nil {
					fmt.Println("Controller:", s.Assessment, localTime(s.Newest))
				}
				rows := [][]string{{"STACK", "NODE", "WORKLOADS", "POINTS", "LAST BACKUP", "EVIDENCE", "RETENTION"}}
				for _, stack := range report.Stacks {
					p := stack.GetProtection()
					last := "-"
					if len(stack.Backups) > 0 {
						last = localTime(stack.Backups[0].At)
					}
					rows = append(rows, []string{stack.Stack, orDash(stack.Node), orDash(strings.Join(p.GetWorkloads(), ", ")), fmt.Sprint(len(stack.Backups)), last, p.GetAssessment(), orDash(p.GetRetention())})
				}
				table(rows...)
				fmt.Println("Inspect points with fk backup show STACK. Run an isolated drill with fk backup check STACK.")
			})
		}),
	}
	return command
}
