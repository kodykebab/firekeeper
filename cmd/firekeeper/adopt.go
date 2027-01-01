package main

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
)

func adoptCommand() *cobra.Command {
	var stack string
	var draft, yes, project bool
	var waiting waitOptions
	command := &cobra.Command{
		Use: "adopt ID...", Short: "Manage discovered containers as they are, without a new container", Args: arguments(1, 64),
		Long: "Manage discovered containers as they are, without a new container.\n\n" +
			"`fk discover` lists the IDs. Firekeeper then starts, stops and restarts these containers, and switches off their restart policy. " +
			"`fk rm` gives them back and leaves them as they are.",
		RunE: withClient(func(command *cobra.Command, c *client, given []string) error {
			request := &pb.DraftTakeoverRequest{Ids: given, Stack: stack}
			if project && len(given) != 1 {
				return usageError("choose one discovered container to identify the project")
			}
			if len(given) == 1 {
				inventory, err := read(command.Context(), c.discovery.List, &pb.DiscoveryServiceListRequest{})
				if err != nil {
					return err
				}
				members, version, err := adoptionSelection(inventory.GetWorkloads(), given[0], project)
				if err != nil {
					return err
				}
				request.Ids, request.TakeoverVersion = nil, version
				for _, member := range members {
					request.Ids = append(request.Ids, member.GetId())
					if !draft {
						fmt.Printf("%s on %s (%s) · %s · %s\n", member.GetName(), member.GetNode(), member.GetRuntime(), member.GetImage(), discoveredState(member))
						if len(member.GetDependsOn()) > 0 {
							fmt.Println("  needs", strings.Join(member.GetDependsOn(), ", "))
						}
					}
				}
				if !draft {
					fmt.Println("Manage in place without copying data or scheduling downtime. Other containers stay unmanaged.")
				}
			}
			response, err := read(command.Context(), c.discovery.DraftTakeover, request)
			if err != nil {
				return err
			}
			if draft {
				fmt.Print(response.GetManifest())
				return nil
			}
			if err := c.apply(command.Context(), response.GetManifest(), false, yes, waiting, request.TakeoverVersion); err != nil {
				return err
			}
			fmt.Println("Check fk status and the app before conversion. Review storage and backups with fk convert STACK --manifest.")
			return nil
		}),
	}
	command.Flags().BoolVar(&project, "project", false, "review and adopt the whole Compose project of one discovered ID")
	command.Flags().StringVar(&stack, "stack", "", "name of a new or an existing stack (default: the compose project or the name of the container)")
	command.Flags().BoolVar(&draft, "manifest", false, "print the manifest and change nothing")
	command.Flags().BoolVarP(&yes, "yes", "y", false, "do not ask")
	waiting.register(command)
	return command
}

func adoptionSelection(workloads []*pb.Discovered, id string, project bool) ([]*pb.Discovered, string, error) {
	for _, selected := range workloads {
		if selected.GetId() != id {
			continue
		}
		if selected.GetTakeoverProblem() != "" {
			return nil, "", usageError("%s: %s", selected.GetName(), selected.GetTakeoverProblem())
		}
		if selected.GetTakeoverVersion() == "" {
			return nil, "", usageError("upgrade the controller to review this container")
		}
		if !selected.GetCanAdminister() {
			return nil, "", usageError("an administrator of %s must take over this container", selected.GetNode())
		}
		if !project {
			return []*pb.Discovered{selected}, selected.GetTakeoverVersion(), nil
		}
		if selected.GetProjectProblem() != "" {
			return nil, "", usageError("%s: %s", selected.GetComposeProject(), selected.GetProjectProblem())
		}
		version := selected.GetProjectVersion()
		if version == "" {
			return nil, "", usageError("%s has no Compose project", selected.GetName())
		}
		var members []*pb.Discovered
		for _, member := range workloads {
			if member.GetProjectVersion() == version {
				members = append(members, member)
			}
		}
		return members, version, nil
	}
	return nil, "", usageError("no discovered workload has the ID %s", id)
}
