package main

import (
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
)

func secretCommand() *cobra.Command {
	command := &cobra.Command{Use: "secret", Short: "Manage secrets"}
	command.AddCommand(
		&cobra.Command{
			Use: "set NAME", Short: "Save a secret. The value comes from standard input", Args: arguments(1, 1),
			RunE: withClient(func(command *cobra.Command, c *client, given []string) error {
				value, err := readSecret("Value: ")
				if err != nil {
					return err
				}
				response, err := change(command.Context(), c, c.secrets.Set, &pb.SetRequest{Name: given[0], Value: value})
				if err != nil {
					return err
				}
				fmt.Printf("Saved version %d. Running workloads keep the old value until a restart.\n", response.GetVersion())
				return nil
			}),
		},
		&cobra.Command{
			Use: "list", Short: "List secret names and versions", Args: arguments(0, 0),
			RunE: withClient(func(command *cobra.Command, c *client, _ []string) error {
				response, err := read(command.Context(), c.secrets.List, &pb.SecretServiceListRequest{})
				if err != nil {
					return err
				}
				return show(command, response, func() {
					rows := [][]string{{"SECRET", "VERSION", "CHANGED"}}
					for _, secret := range response.GetSecrets() {
						rows = append(rows, []string{secret.GetName(), fmt.Sprint(secret.GetVersion()), localTime(secret.GetUpdatedAt())})
					}
					table(rows...)
				})
			}),
		},
		&cobra.Command{
			Use: "rm NAME", Short: "Delete a secret that no workload uses", Args: arguments(1, 1),
			RunE: withClient(func(command *cobra.Command, c *client, given []string) error {
				_, err := change(command.Context(), c, c.secrets.Remove, &pb.SecretServiceRemoveRequest{Name: given[0]})
				return err
			}),
		},
	)
	return command
}

// readSecret hides the input of a terminal. Input from a pipe loses one final line break.
func readSecret(prompt string) ([]byte, error) {
	if term.IsTerminal(int(os.Stdin.Fd())) {
		fmt.Fprint(os.Stderr, prompt)
		defer fmt.Fprintln(os.Stderr)
		return term.ReadPassword(int(os.Stdin.Fd()))
	}
	content, err := io.ReadAll(io.LimitReader(os.Stdin, 128<<10))
	return []byte(strings.TrimSuffix(string(content), "\n")), err
}
