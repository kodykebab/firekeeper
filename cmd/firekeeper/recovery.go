package main

import (
	"fmt"
	"slices"
	"strings"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/spf13/cobra"
)

func recoveryCommand() *cobra.Command {
	var lost string
	var guide bool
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
			if guide {
				if report.Guide == "" {
					return fmt.Errorf("a recovery guide needs a cluster admin and a current controller")
				}
				_, err = fmt.Print(report.Guide)
				return err
			}
			if lost != "" {
				var host *pb.RecoveryHost
				for _, h := range report.Hosts {
					if h.Node == lost {
						host = h
					}
				}
				if host == nil {
					return fmt.Errorf("choose an approved host as a cluster admin on a current controller")
				}
				report.Stacks = slices.DeleteFunc(report.Stacks, func(s *pb.StackBackups) bool { return s.Node != lost })
			}
			return show(command, report, func() {
				if s := report.Snapshot; s != nil {
					fmt.Println("Controller:", s.Assessment, localTime(s.Newest))
				}
				if lost != "" {
					fmt.Println("Simulation only. Keep the lost host off. Verify surviving points before declaring loss.")
					for _, h := range report.Hosts {
						if h.Node == lost {
							for _, role := range h.Roles {
								fmt.Println("Review:", role)
							}
						} else if h.Ready {
							fmt.Println("Possible destination:", h.Node)
						}
					}
					fmt.Println("Check target access and space. Extract into an empty directory with fk backup restore STACK ID --node DESTINATION --directory PATH --wait")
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
	command.Flags().StringVar(&lost, "lost", "", "Plan for the loss of this node without changing it")
	command.Flags().BoolVar(&guide, "guide", false, "Print a private disaster recovery guide without credentials")
	command.MarkFlagsMutuallyExclusive("lost", "guide")
	return command
}
