package main

import (
	"fmt"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
)

func nodeRecoverCommand() *cobra.Command {
	var keep []string
	command := &cobra.Command{
		Use: "recover NODE", Short: "Choose between the versions of the agent and of a restored controller", Args: arguments(1, 1),
		RunE: withClient(func(command *cobra.Command, c *client, given []string) error {
			found, err := read(command.Context(), c.nodes.Recover, &pb.RecoverRequest{Id: given[0]})
			if err != nil {
				return err
			}
			if len(keep) == 0 {
				return show(command, found, func() { printDifferences(given[0], found) })
			}
			winners, err := chooseWinners(found.GetDifferences(), keep)
			if err != nil {
				return err
			}
			response, err := change(command.Context(), c, c.nodes.Recover, &pb.RecoverRequest{Id: given[0], Winners: winners})
			if err != nil {
				return err
			}
			return show(command, response, func() {
				fmt.Println("The node continues with the chosen versions.")
				printOutdatedSecrets(response)
			})
		}),
	}
	command.Flags().StringArrayVar(&keep, "keep", nil, "agent or controller for all workloads, or STACK/WORKLOAD=agent for one. Can repeat")
	return command
}

func printDifferences(node string, found *pb.RecoverResponse) {
	if len(found.GetDifferences()) == 0 {
		fmt.Println("The controller and the agent agree about", node+".")
		return
	}
	rows := [][]string{{"WORKLOAD", "AGENT", "CONTROLLER", "DIFFERENT", "WITH AGENT", "WITH CONTROLLER"}}
	for _, difference := range found.GetDifferences() {
		withAgent, withController := "no change on the host", "gets the older configuration"
		if difference.GetControllerGeneration() == 0 {
			withController = "container is REMOVED"
		}
		if difference.GetAgentGeneration() == 0 {
			withAgent, withController = "stays removed", "is created again"
		}
		rows = append(rows, []string{
			difference.GetStack() + "/" + difference.GetWorkload(), generation(difference.GetAgentGeneration()), generation(difference.GetControllerGeneration()),
			strings.Join(difference.GetFields(), ", "), withAgent, withController,
		})
	}
	table(rows...)
	printOutdatedSecrets(found)
	fmt.Printf("\nChoose with: fk node recover %s --keep agent\nor for one workload: --keep agent --keep STACK/WORKLOAD=controller\n", node)
}

func generation(number uint64) string {
	if number == 0 {
		return "not known"
	}
	return fmt.Sprint("generation ", number)
}

func printOutdatedSecrets(response *pb.RecoverResponse) {
	for _, name := range response.GetOutdatedSecrets() {
		fmt.Printf("The secret %s has an older value in the controller. Set it again: fk secret set %s\n", name, name)
	}
}

func chooseWinners(differences []*pb.Difference, keep []string) (map[string]pb.Winner, error) {
	names := map[string]pb.Winner{"agent": pb.Winner_WINNER_AGENT, "controller": pb.Winner_WINNER_CONTROLLER}
	chosen := map[string]pb.Winner{}
	for _, choice := range keep {
		workload, side, forOne := strings.Cut(choice, "=")
		if !forOne {
			workload, side = "", choice
		}
		if names[side] == 0 {
			return nil, usageError("--keep %s: choose agent or controller", choice)
		}
		chosen[workload] = names[side]
	}
	for name := range chosen {
		if name != "" && !slices.ContainsFunc(differences, func(difference *pb.Difference) bool {
			return difference.GetStack()+"/"+difference.GetWorkload() == name
		}) {
			return nil, usageError("--keep names %s, which has no difference", name)
		}
	}
	winners := map[string]pb.Winner{}
	for _, difference := range differences {
		name := difference.GetStack() + "/" + difference.GetWorkload()
		winner := chosen[name]
		if winner == 0 {
			winner = chosen[""]
		}
		if winner == 0 {
			return nil, usageError("choose a version for %s", name)
		}
		winners[difference.GetWorkloadId()] = winner
	}
	return winners, nil
}
