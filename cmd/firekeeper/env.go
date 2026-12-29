package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
)

// maximumDotEnv is far above any real file.
const maximumDotEnv = 256 << 10

func envCommand() *cobra.Command {
	command := &cobra.Command{Use: "env", Short: "Show and change the environment variables of a workload"}
	command.AddCommand(envListCommand(), envSetCommand(), envRemoveCommand(), envImportCommand())
	return command
}

func envListCommand() *cobra.Command {
	return &cobra.Command{
		Use: "list STACK/WORKLOAD", Short: "List the variables. A secret shows its name instead of its value", Args: arguments(1, 1),
		RunE: withClient(func(command *cobra.Command, c *client, given []string) error {
			workload, err := c.findOne(command.Context(), given[0])
			if err != nil {
				return err
			}
			response, err := read(command.Context(), c.workloads.ListVariables, &pb.ListVariablesRequest{WorkloadId: workload.GetId()})
			if err != nil {
				return err
			}
			return show(command, response, func() {
				rows := [][]string{{"VARIABLE", "VALUE"}}
				for _, variable := range response.GetVariables() {
					value := variable.GetValue()
					if variable.GetSecret() != "" {
						value = "secret " + variable.GetSecret()
						if users := variable.GetSecretUsers(); len(users) > 0 {
							value += ", also in " + strings.Join(users, " and ")
						}
					}
					rows = append(rows, []string{variable.GetName(), strings.ReplaceAll(value, "\n", `\n`)})
				}
				table(rows...)
			})
		}),
	}
}

func envSetCommand() *cobra.Command {
	var waiting waitOptions
	command := &cobra.Command{
		Use: "set STACK/WORKLOAD NAME=VALUE...", Short: "Set variables and restart the workload once",
		Long:    "Set variables and restart the workload once. A NAME without a value becomes a secret. The command asks for its value, or reads it from standard input.",
		Example: "  fk env set shop/web LOG_LEVEL=debug REGION=eu\n  fk env set shop/web STRIPE_KEY", Args: arguments(2, 64),
		RunE: withClient(func(command *cobra.Command, c *client, given []string) error {
			var changes []*pb.VariableChange
			for _, argument := range given[1:] {
				name, value, isPlain := strings.Cut(argument, "=")
				change := &pb.VariableChange{Name: name, To: &pb.VariableChange_Value{Value: value}}
				if !isPlain {
					secret, err := readSecret(command.Context(), "Value of "+name+": ")
					if err != nil {
						return err
					}
					change.To = &pb.VariableChange_SecretValue{SecretValue: secret}
				}
				changes = append(changes, change)
			}
			return c.setVariables(command.Context(), given[0], changes, waiting)
		}),
	}
	waiting.register(command)
	return command
}

func envRemoveCommand() *cobra.Command {
	var waiting waitOptions
	command := &cobra.Command{
		Use: "rm STACK/WORKLOAD NAME...", Short: "Remove variables and restart the workload once. A secret stays saved", Args: arguments(2, 64),
		RunE: withClient(func(command *cobra.Command, c *client, given []string) error {
			workload, err := c.findOne(command.Context(), given[0])
			if err != nil {
				return err
			}
			present, err := read(command.Context(), c.workloads.ListVariables, &pb.ListVariablesRequest{WorkloadId: workload.GetId()})
			if err != nil {
				return err
			}
			var changes []*pb.VariableChange
			for _, name := range given[1:] {
				if !slices.ContainsFunc(present.GetVariables(), func(variable *pb.Variable) bool { return variable.GetName() == name }) {
					return usageError("%s has no variable %s", given[0], name)
				}
				changes = append(changes, &pb.VariableChange{Name: name, To: &pb.VariableChange_Remove{Remove: true}})
			}
			return c.setVariables(command.Context(), given[0], changes, waiting)
		}),
	}
	waiting.register(command)
	return command
}

func envImportCommand() *cobra.Command {
	var waiting waitOptions
	var plain []string
	var yes bool
	command := &cobra.Command{
		Use: "import STACK/WORKLOAD FILE", Short: "Set all variables of an .env file and restart the workload once",
		Long:    "Set all variables of an .env file and restart the workload once. What looks like a password or a token becomes a secret. Other variables stay as they are.",
		Example: "  fk env import shop/web .env --plain PUBLIC_API_KEY", Args: arguments(2, 2),
		RunE: withClient(func(command *cobra.Command, c *client, given []string) error {
			content, err := readDotEnv(given[1])
			if err != nil {
				return err
			}
			draft, err := read(command.Context(), c.workloads.DraftVariables, &pb.DraftVariablesRequest{DotEnv: content})
			if err != nil {
				return err
			}
			changes, err := importedVariables(draft, plain)
			if err != nil {
				return err
			}
			if err := confirm(command.Context(), fmt.Sprintf("Set %d variables of %s and restart it?", len(changes), given[0]), yes); err != nil {
				return err
			}
			return c.setVariables(command.Context(), given[0], changes, waiting)
		}),
	}
	command.Flags().StringSliceVar(&plain, "plain", nil, "a variable that is no secret, although it looks like one")
	command.Flags().BoolVar(&yes, "yes", false, "do not ask")
	waiting.register(command)
	return command
}

func readDotEnv(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	content, err := io.ReadAll(io.LimitReader(file, maximumDotEnv+1))
	if err == nil && len(content) > maximumDotEnv {
		err = usageError("%s is larger than %d KiB", path, maximumDotEnv>>10)
	}
	return string(content), err
}

// importedVariables prints what the import sets. It never prints a secret.
func importedVariables(draft *pb.DraftVariablesResponse, plain []string) (changes []*pb.VariableChange, err error) {
	for _, name := range plain {
		if !slices.ContainsFunc(draft.GetVariables(), func(variable *pb.DraftVariable) bool { return variable.GetName() == name }) {
			return nil, usageError("the file has no variable %s", name)
		}
	}
	rows := [][]string{{"VARIABLE", "VALUE"}}
	for _, variable := range draft.GetVariables() {
		change := &pb.VariableChange{Name: variable.GetName(), To: &pb.VariableChange_Value{Value: variable.GetValue()}}
		value := strings.ReplaceAll(variable.GetValue(), "\n", `\n`)
		if variable.GetIsSecret() && !slices.Contains(plain, variable.GetName()) {
			change.To, value = &pb.VariableChange_SecretValue{SecretValue: []byte(variable.GetValue())}, "(secret)"
		}
		changes, rows = append(changes, change), append(rows, []string{variable.GetName(), value})
	}
	if len(changes) == 0 {
		return nil, usageError("the file has no variables")
	}
	table(rows...)
	for _, warning := range draft.GetWarnings() {
		fmt.Fprintln(os.Stderr, "warning:", warning)
	}
	return changes, nil
}

func (c *client) setVariables(ctx context.Context, name string, changes []*pb.VariableChange, waiting waitOptions) error {
	workload, err := c.findOne(ctx, name)
	if err != nil {
		return err
	}
	response, err := change(ctx, c, c.workloads.SetVariables, &pb.SetVariablesRequest{Target: targets([]*pb.Workload{workload})[0], Changes: changes})
	if err != nil {
		return err
	}
	if len(response.GetJobIds()) == 0 {
		fmt.Println("The workload already has these variables.")
		return nil
	}
	return c.finish(ctx, response.GetJobIds(), waiting)
}
