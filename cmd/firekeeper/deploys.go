package main

import (
	"cmp"
	"context"
	"fmt"
	"os"
	"slices"
	"strings"

	"connectrpc.com/connect"
	"github.com/spf13/cobra"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
)

func deploysCommand() *cobra.Command {
	var log, stop bool
	var id string
	command := &cobra.Command{
		Use: "deploys [STACK/WORKLOAD]", Short: "Show the builds of an app, their logs and the images for a rollback",
		Long:    "Show the builds of an app, their logs and the images for a rollback. Without STACK/WORKLOAD, it shows the newest builds of all apps.",
		Example: "  fk deploys shop/web\n  fk deploys shop/web --log\n  fk deploys shop/web --log --id 5F3QKX2M\n  fk deploys shop/web --stop", Args: arguments(0, 1),
		RunE: withClient(func(command *cobra.Command, c *client, given []string) error {
			if len(given) == 0 && (log || stop) {
				return usageError("name the app as STACK/WORKLOAD")
			}
			if id != "" && !log || log && stop {
				return usageError("set either --log with an optional --id, or --stop")
			}
			request := &pb.DeployServiceListRequest{}
			if len(given) == 1 {
				workload, err := c.findOne(command.Context(), given[0])
				if err != nil {
					return err
				}
				request.WorkloadId = workload.GetId()
			}
			response, err := read(command.Context(), c.deploys.List, request)
			if err != nil {
				return err
			}
			switch {
			case log:
				return c.printDeployLog(command.Context(), response.GetDeploys(), id)
			case stop:
				return c.stopDeploy(command.Context(), response.GetDeploys())
			}
			return show(command, response, func() { printDeploys(response, len(given) == 0) })
		}),
	}
	command.Flags().BoolVar(&log, "log", false, "show the log of the newest build, and follow it while the build runs")
	command.Flags().StringVar(&id, "id", "", "show the log of this build from the list")
	command.Flags().BoolVar(&stop, "stop", false, "stop the build that runs. The app keeps its present version")
	return command
}

func printDeploys(response *pb.DeployServiceListResponse, ofAllApps bool) {
	if response.GetCommit() != nil {
		showCommit(response.GetCommit())
	}
	header := []string{"ID", "STARTED", "STATE", "BY", "ABOUT", "IMAGE"}
	if ofAllApps {
		header = slices.Insert(header, 1, "APP")
	}
	rows := [][]string{header}
	for _, deploy := range response.GetDeploys() {
		state := mark(deployTones[deploy.GetState()], word(deploy.GetState(), "DEPLOY_STATE_"))
		if deploy.GetCurrent() {
			state = mark(good, "current")
		}
		about, _, _ := strings.Cut(cmp.Or(deploy.GetProblem(), deploy.GetCommit().GetTitle()), "\n")
		row := []string{shortDeploy(deploy), localTime(deploy.GetAt()), state, deploy.GetActor(), orDash(about), orDash(deploy.GetImage())}
		if ofAllApps {
			row = slices.Insert(row, 1, deploy.GetStack()+"/"+deploy.GetWorkload())
		}
		rows = append(rows, row)
	}
	table(rows...)
}

// shortDeploy is enough of the ID to select one build of an app.
func shortDeploy(deploy *pb.Deploy) string { return deploy.GetId()[:min(8, len(deploy.GetId()))] }

func (c *client) printDeployLog(ctx context.Context, deploys []*pb.Deploy, id string) error {
	index := slices.IndexFunc(deploys, func(deploy *pb.Deploy) bool {
		return strings.HasPrefix(strings.ToLower(deploy.GetId()), strings.ToLower(id))
	})
	if index < 0 {
		return usageError("there is no such build. `fk deploys STACK/WORKLOAD` lists them")
	}
	stream, err := c.deploys.StreamDeployLog(ctx, connect.NewRequest(&pb.StreamDeployLogRequest{DeployId: deploys[index].GetId()}))
	if err != nil {
		return err
	}
	defer stream.Close()
	empty := true
	for stream.Receive() {
		empty = false
		if _, err := os.Stdout.Write(stream.Msg().GetLog()); err != nil {
			return err
		}
	}
	if empty && stream.Err() == nil {
		fmt.Fprintln(os.Stderr, "This build has no saved log.")
	}
	return stream.Err()
}

func (c *client) stopDeploy(ctx context.Context, deploys []*pb.Deploy) error {
	index := slices.IndexFunc(deploys, func(deploy *pb.Deploy) bool { return deploy.GetState() == pb.DeployState_DEPLOY_STATE_RUNNING })
	if index < 0 {
		return usageError("no build runs for this app")
	}
	_, err := read(ctx, c.deploys.StopDeploy, &pb.StopDeployRequest{DeployId: deploys[index].GetId()})
	if err == nil {
		fmt.Println("Stopped the build. The app keeps its present version.")
	}
	return err
}
