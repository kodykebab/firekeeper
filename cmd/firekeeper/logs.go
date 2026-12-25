package main

import (
	"os"

	"connectrpc.com/connect"
	"github.com/spf13/cobra"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
)

func logsCommand() *cobra.Command {
	var follow bool
	var tail int32
	command := &cobra.Command{
		Use: "logs STACK/WORKLOAD|ID", Short: "Print the output of a container. An ID means an observed one", Args: arguments(1, 1),
		RunE: withClient(func(command *cobra.Command, c *client, given []string) error {
			id, err := c.logSource(command.Context(), given[0])
			if err != nil {
				return err
			}
			stream, err := c.workloads.StreamLogs(command.Context(), connect.NewRequest(&pb.StreamLogsRequest{WorkloadId: id, Follow: follow, Tail: tail}))
			if err != nil {
				return err
			}
			defer stream.Close()
			for stream.Receive() {
				output := os.Stdout
				if stream.Msg().GetStderr() {
					output = os.Stderr
				}
				if _, err := output.Write(stream.Msg().GetData()); err != nil {
					return err
				}
			}
			if command.Context().Err() != nil {
				return nil
			}
			return stream.Err()
		}),
	}
	command.Flags().BoolVarP(&follow, "follow", "f", false, "wait for new output")
	command.Flags().Int32VarP(&tail, "tail", "n", 200, "number of past lines, at most 10000")
	return command
}
