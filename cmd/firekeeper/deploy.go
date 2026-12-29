package main

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/spf13/cobra"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/source"
)

// archivePart stays far below the largest message.
const archivePart = 256 << 10

func deployCommand() *cobra.Command {
	var node string
	var app newApp
	var timeout time.Duration
	command := &cobra.Command{
		Use: "deploy STACK/WORKLOAD [DIRECTORY]", Short: "Build an app from its source and run it",
		Long: "Build an app from its source and run it. Without DIRECTORY, an app with a repository on GitHub gets its newest commit. Another app gets the present directory.",
		Example: "  fk deploy shop/web\n  fk deploy shop/web --node homelab --memory 256Mi --port 8080 --host shop.local\n" +
			"  fk deploy shop/web --github owner/shop --memory 256Mi --port 8080", Args: arguments(1, 2),
		RunE: withClient(func(command *cobra.Command, c *client, given []string) error {
			directory := "."
			if len(given) == 2 {
				directory = given[1]
			}
			if information, err := os.Stat(directory); err != nil || !information.IsDir() {
				return usageError("%s is not a directory", directory)
			}
			if app.repository != "" && len(given) == 2 {
				return usageError("set either DIRECTORY or --github")
			}
			if app != (newApp{}) {
				if err := app.check(given[0], directory); err != nil {
					return err
				}
				if err := app.create(command.Context(), c, given[0]); err != nil {
					return err
				}
			}
			workload, err := c.findOne(command.Context(), given[0])
			if err != nil {
				return err
			}
			if len(given) == 1 {
				if built, err := c.buildCommit(command.Context(), given[0], workload.GetId()); built || err != nil {
					return err
				}
			}
			result, err := c.deploy(command.Context(), workload.GetId(), node, directory)
			if err != nil {
				return err
			}
			if len(result.GetJobIds()) == 0 {
				fmt.Println("The workload already has this image.")
				return nil
			}
			return c.finish(command.Context(), result.GetJobIds(), waitOptions{wait: true, timeout: timeout})
		}),
	}
	command.Flags().StringVar(&node, "on", "", "node that builds. The default is the one with the most free memory")
	app.register(command)
	command.Flags().DurationVar(&timeout, "timeout", 5*time.Minute, "longest wait for the new version")
	return command
}

// deploy sends the source and prints the log. Until the result arrives, the workload does not change.
func (c *client) deploy(ctx context.Context, workloadID, node, directory string) (*pb.DeployResult, error) {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	stream := c.deploys.Deploy(ctx)
	start := &pb.DeployStart{Change: &pb.Change{RequestId: uuid.NewString()}, WorkloadId: workloadID, BuildNode: node}
	// The reply explains a failed send.
	stream.Send(&pb.DeployRequest{Start: start})
	first, err := stream.Receive()
	if err != nil {
		return nil, err
	}
	fmt.Println("Building on", first.GetAccepted().GetNode())
	for _, warning := range first.GetAccepted().GetWarnings() {
		fmt.Println("warning:", warning)
	}
	go func() {
		if err := sendSource(stream, directory, first.GetAccepted().GetDockerfile()); err != nil {
			cancel(err)
		}
	}()
	var result *pb.DeployResult
	ended := make(chan error, 1)
	go func() {
		var err error
		result, err = followDeploy(stream)
		ended <- err
	}()
	// Receive does not see the end of the context while the request is open.
	select {
	case err := <-ended:
		return result, err
	case <-ctx.Done():
		return nil, context.Cause(ctx)
	}
}

func followDeploy(stream *deployStream) (*pb.DeployResult, error) {
	for {
		response, err := stream.Receive()
		if err != nil {
			return nil, err
		}
		if response.GetResult() != nil {
			return response.GetResult(), nil
		}
		if _, err := os.Stdout.Write(response.GetLog()); err != nil {
			return nil, err
		}
	}
}

type deployStream = connect.BidiStreamForClient[pb.DeployRequest, pb.DeployResponse]

// sendSource returns only the errors of this computer. The other side reports its own.
func sendSource(stream *deployStream, directory, dockerfile string) error {
	if _, err := os.Stat(filepath.Join(directory, filepath.FromSlash(dockerfile))); err != nil {
		return usageError("%w. An app without a Dockerfile needs `build: { buildpacks: true }` in its manifest", err)
	}
	sender := &sourceSender{stream: stream}
	parts := bufio.NewWriterSize(sender, archivePart)
	err := source.Pack(parts, directory, dockerfile)
	if err == nil {
		err = parts.Flush()
	}
	if sender.failed {
		return nil
	}
	if err != nil {
		return fmt.Errorf("cannot read the source: %w", err)
	}
	stream.CloseRequest()
	return nil
}

type sourceSender struct {
	stream *deployStream
	failed bool
}

func (s *sourceSender) Write(data []byte) (int, error) {
	for start := 0; start < len(data); start += archivePart {
		if err := s.stream.Send(&pb.DeployRequest{Archive: data[start:min(start+archivePart, len(data))]}); err != nil {
			s.failed = true
			return start, io.ErrClosedPipe
		}
	}
	return len(data), nil
}

func rollbackCommand() *cobra.Command {
	var image string
	var waiting waitOptions
	command := &cobra.Command{
		Use: "rollback STACK/WORKLOAD", Short: "Go back to the image that was deployed before", Args: arguments(1, 1),
		RunE: withClient(func(command *cobra.Command, c *client, given []string) error {
			workload, err := c.findOne(command.Context(), given[0])
			if err != nil {
				return err
			}
			deploys, err := read(command.Context(), c.deploys.List, &pb.DeployServiceListRequest{WorkloadId: workload.GetId()})
			if err != nil {
				return err
			}
			if warning := deploys.GetSwitchWarning(); warning != "" {
				fmt.Fprintln(os.Stderr, "warning:", warning)
			}
			response, err := change(command.Context(), c, c.deploys.Rollback, &pb.RollbackRequest{Target: targets([]*pb.Workload{workload})[0], Image: image})
			if err != nil {
				return err
			}
			fmt.Println("Image:", response.GetImage())
			return c.finish(command.Context(), response.GetJobIds(), waiting)
		}),
	}
	command.Flags().StringVar(&image, "to", "", "image from `fk deploys`. The default is the one before the current one")
	waiting.register(command)
	return command
}

func deploysCommand() *cobra.Command {
	var log bool
	command := &cobra.Command{
		Use: "deploys STACK/WORKLOAD", Short: "Show the state of the repository and the images for a rollback", Args: arguments(1, 1),
		RunE: withClient(func(command *cobra.Command, c *client, given []string) error {
			workload, err := c.findOne(command.Context(), given[0])
			if err != nil {
				return err
			}
			if log {
				return c.showCommitLog(command.Context(), workload.GetId())
			}
			response, err := read(command.Context(), c.deploys.List, &pb.DeployServiceListRequest{WorkloadId: workload.GetId()})
			if err != nil {
				return err
			}
			return show(command, response, func() {
				if response.GetCommit() != nil {
					showCommit(response.GetCommit())
				}
				rows := [][]string{{"DEPLOYED", "BY", "CURRENT", "IMAGE"}}
				for _, deploy := range response.GetDeploys() {
					current := "-"
					if deploy.GetCurrent() {
						current = "yes"
					}
					rows = append(rows, []string{localTime(deploy.GetAt()), deploy.GetActor(), current, deploy.GetImage()})
				}
				table(rows...)
			})
		}),
	}
	command.Flags().BoolVar(&log, "log", false, "show the end of the log of the last build from GitHub")
	return command
}
