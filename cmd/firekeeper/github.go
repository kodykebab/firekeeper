package main

import (
	"cmp"
	"context"
	"fmt"

	"github.com/spf13/cobra"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
)

func gitHubCommand() *cobra.Command {
	command := &cobra.Command{Use: "github", Short: "Read private repositories on GitHub and show the results of the deploys there"}
	command.AddCommand(gitHubConnectCommand(), gitHubStatusCommand(), gitHubCommitStatusesCommand(), gitHubDisconnectCommand())
	return command
}

func gitHubConnectCommand() *cobra.Command {
	return &cobra.Command{
		Use: "connect", Short: "Save an access token. The token comes from standard input", Args: arguments(0, 0),
		Long: `Save a fine-grained GitHub token from standard input.
Select only your app repositories and grant Contents read access.
Add Pull requests read access for pull request tests or previews.
To wait for workflows or commit statuses, grant read access to Actions
or Commit statuses respectively. Only publishing results on GitHub needs
Commit statuses read and write access.`,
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
					printCommitStatuses(response)
					return
				}
				fmt.Println("Firekeeper has no token. It waits at least 10 minutes between checks of public repositories. For private ones, run: fk github connect")
			})
		}),
	}
}

func gitHubCommitStatusesCommand() *cobra.Command {
	return &cobra.Command{
		Use: "commit-statuses [on|off]", Short: "Show or change whether GitHub shows the result of each deploy next to its commit", Args: arguments(0, 1),
		RunE: withClient(func(command *cobra.Command, c *client, given []string) error {
			if len(given) == 1 {
				if given[0] != "on" && given[0] != "off" {
					return usageError("use on or off")
				}
				if _, err := read(command.Context(), c.github.SetCommitStatuses, &pb.SetCommitStatusesRequest{Enabled: given[0] == "on"}); err != nil {
					return err
				}
			}
			response, err := read(command.Context(), c.github.Get, &pb.GitHubServiceGetRequest{})
			if err != nil {
				return err
			}
			return show(command, response, func() { printCommitStatuses(response) })
		}),
	}
}

func printCommitStatuses(status *pb.GitHubServiceGetResponse) {
	if !status.GetCommitStatuses() {
		fmt.Println("Commit statuses are off.")
		return
	}
	fmt.Println("Commit statuses are on. GitHub shows the result of each deploy next to its commit.")
	for _, problem := range status.GetStatusProblems() {
		fmt.Println("Problem: " + problem)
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
	fmt.Printf("Requested a deploy of the newest commit of %s. See the result with: fk deploys %s\n", response.GetCommit().GetRepository(), name)
	return true, nil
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
	case commit.GetWaitingFor() != "":
		state = "waiting for GitHub: " + commit.GetWaitingFor()
	case commit.GetProblem() != "":
		state = commit.GetProblem()
	case commit.GetId() == "":
		state = "waits for the first build"
	}
	rows := [][]string{{"Repository", commit.GetRepository() + ", " + branch}, {"Commit", orDash(commit.GetId())}, {"State", state}}
	if commit.GetWaitUntil() != nil && !commit.GetBuilding() {
		rows = append(rows, []string{"Wait until", localTime(commit.GetWaitUntil())})
	}
	if commit.GetRetryAt() != nil {
		rows = append(rows, []string{"Next try", localTime(commit.GetRetryAt())})
	}
	facts(rows...)
	fmt.Println()
}
