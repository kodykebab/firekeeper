package main

import (
	"cmp"
	"context"
	"fmt"
	"os"

	"github.com/spf13/cobra"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
)

func gitHubCommand() *cobra.Command {
	command := &cobra.Command{Use: "github", Short: "Read private repositories on GitHub"}
	command.AddCommand(gitHubConnectCommand(), gitHubStatusCommand(), gitHubDisconnectCommand())
	return command
}

func gitHubConnectCommand() *cobra.Command {
	return &cobra.Command{
		Use: "connect", Short: "Save an access token. The token comes from standard input", Args: arguments(0, 0),
		RunE: withClient(func(command *cobra.Command, c *client, _ []string) error {
			token, err := readSecret(command.Context(), "Access token: ")
			if err != nil {
				return err
			}
			if _, err := read(command.Context(), c.github.Connect, &pb.GitHubServiceConnectRequest{Token: string(token)}); err != nil {
				return err
			}
			fmt.Println("GitHub accepts the token. Firekeeper now looks for new commits every minute.")
			return nil
		}),
	}
}

func gitHubStatusCommand() *cobra.Command {
	return &cobra.Command{
		Use: "status", Short: "Show whether there is a token", Args: arguments(0, 0),
		RunE: withClient(func(command *cobra.Command, c *client, _ []string) error {
			response, err := read(command.Context(), c.github.Get, &pb.GitHubServiceGetRequest{})
			if err != nil {
				return err
			}
			return show(command, response, func() {
				if response.GetConnected() {
					fmt.Println("Firekeeper has a token and looks for new commits every minute.")
					return
				}
				fmt.Println("Firekeeper has no token. It reads public repositories every 10 minutes. For private ones, run: fk github connect")
			})
		}),
	}
}

func gitHubDisconnectCommand() *cobra.Command {
	return &cobra.Command{
		Use: "disconnect", Short: "Forget the access token", Args: arguments(0, 0),
		RunE: withClient(func(command *cobra.Command, c *client, _ []string) error {
			_, err := read(command.Context(), c.github.Disconnect, &pb.GitHubServiceDisconnectRequest{})
			if err == nil {
				fmt.Println("Firekeeper has no token any more. Apps from private repositories keep their present version. You can delete the token on GitHub.")
			}
			return err
		}),
	}
}

// buildCommit deploys the newest commit of an app that has a repository. Built is false for another app.
func (c *client) buildCommit(ctx context.Context, name, workloadID string) (built bool, err error) {
	response, err := read(ctx, c.deploys.List, &pb.DeployServiceListRequest{WorkloadId: workloadID})
	if err != nil || response.GetCommit() == nil {
		return false, err
	}
	if _, err := change(ctx, c, c.deploys.BuildCommit, &pb.BuildCommitRequest{WorkloadId: workloadID}); err != nil {
		return true, err
	}
	fmt.Printf("Firekeeper builds the newest commit of %s. See the result with: fk deploys %s\n", response.GetCommit().GetRepository(), name)
	return true, nil
}

func (c *client) showCommitLog(ctx context.Context, workloadID string) error {
	response, err := read(ctx, c.deploys.GetCommitLog, &pb.GetCommitLogRequest{WorkloadId: workloadID})
	if err != nil {
		return err
	}
	_, err = os.Stdout.Write(response.GetLog())
	return err
}

func showCommit(commit *pb.Commit) {
	branch := cmp.Or(commit.GetBranch(), "the default branch")
	if commit.GetPullRequest() != 0 {
		branch = fmt.Sprintf("pull request #%d", commit.GetPullRequest())
	}
	state := "deployed"
	switch {
	case commit.GetBuilding():
		state = "Firekeeper builds the newest commit now"
	case commit.GetProblem() != "":
		state = commit.GetProblem()
	case commit.GetId() == "":
		state = "waits for the first build"
	}
	rows := [][]string{{"Repository", commit.GetRepository() + ", " + branch}, {"Commit", orDash(commit.GetId())}, {"State", state}}
	if commit.GetRetryAt() != nil {
		rows = append(rows, []string{"Next try", localTime(commit.GetRetryAt())})
	}
	table(rows...)
	fmt.Println()
}
