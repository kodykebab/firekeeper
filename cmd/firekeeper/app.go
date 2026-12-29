package main

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
)

func appCommand() *cobra.Command {
	command := &cobra.Command{Use: "app", Short: "Install and update apps and databases from the catalog"}
	command.AddCommand(appListCommand(), appInstallCommand(), appUpdatesCommand(), appUpdateCommand(), appCatalogCommand())
	return command
}

func appListCommand() *cobra.Command {
	return &cobra.Command{
		Use: "list", Short: "List the apps of the catalog", Args: arguments(0, 0),
		RunE: withClient(func(command *cobra.Command, c *client, _ []string) error {
			response, err := read(command.Context(), c.catalog.List, &pb.CatalogServiceListRequest{})
			if err != nil {
				return err
			}
			return show(command, response, func() {
				rows := [][]string{{"APP", "VERSION", "MEMORY", "DESCRIPTION"}}
				for _, app := range response.GetApps() {
					rows = append(rows, []string{app.GetName(), app.GetVersion(), fmt.Sprintf("%d MiB", app.GetMemoryBytes()>>20), app.GetDescription()})
				}
				table(rows...)
			})
		}),
	}
}

func appInstallCommand() *cobra.Command {
	request := &pb.CatalogServiceDraftRequest{}
	var draft, yes, agreed bool
	var waiting waitOptions
	command := &cobra.Command{
		Use: "install APP", Short: "Install an app of the catalog", Args: arguments(1, 1),
		Long: "Install an app of the catalog.\n\nFirekeeper makes the passwords, saves them as secrets and prints them once. " +
			"A database usually goes into the stack of the app that uses it, with --stack.",
		RunE: withClient(func(command *cobra.Command, c *client, given []string) error {
			request.App = given[0]
			response, err := read(command.Context(), c.catalog.Draft, request)
			if err != nil {
				return err
			}
			if draft {
				for _, name := range response.GetMissingSecrets() {
					fmt.Printf("# This needs the secret %s. Save it with: fk secret set %s\n", name, name)
				}
				for _, right := range response.GetRights() {
					fmt.Printf("# %s\n", right)
				}
				fmt.Print(response.GetManifest())
				return nil
			}
			if catalog, _, other := strings.Cut(request.App, "/"); other {
				fmt.Fprintf(os.Stderr, "Nobody checked this app of the catalog %s. Install it only if you trust the author.\n", catalog)
			}
			if names := response.GetExistingSecrets(); len(names) > 0 {
				fmt.Fprintf(os.Stderr, "It can read secrets that exist already: %s\n", strings.Join(names, ", "))
			}
			if err := agree(command.Context(), response.GetRights(), agreed, yes); err != nil {
				return err
			}
			return c.install(command.Context(), response, yes, waiting)
		}),
	}
	flags := command.Flags()
	flags.StringVar(&request.Stack, "stack", "", "name of a new or an existing stack (default: the name of the app)")
	flags.StringVar(&request.Node, "node", "", "node that runs the app (default: Firekeeper chooses one, and an existing stack keeps its node)")
	flags.StringVar(&request.Host, "host", "", "address of the app for the browser, such as notes.local")
	flags.StringVar(&request.BackupTarget, "backup", "", "back up the stack to this target every night")
	flags.BoolVar(&draft, "manifest", false, "print the manifest and change nothing")
	flags.BoolVarP(&yes, "yes", "y", false, "do not ask")
	flags.BoolVar(&agreed, "agree-rights", false, agreeUsage)
	waiting.register(command)
	return command
}

const agreeUsage = "agree to the access that the app asks for beyond other apps"

// agree asks for each right. The flag --yes does not include them, because a script could then open the local network unnoticed.
func agree(ctx context.Context, rights []string, agreed, yes bool) error {
	if len(rights) > 0 && !agreed && (yes || !hasTerminal()) {
		return usageError("the app asks for more access: %s. Add --agree-rights to agree", strings.Join(rights, "; "))
	}
	for _, right := range rights {
		fmt.Fprintf(os.Stderr, "More access: %s\n", right)
		if err := confirm(ctx, "Do you agree?", agreed); err != nil {
			return err
		}
	}
	return nil
}

// install saves the new secrets before the stack that needs them. It deletes them again when no stack uses them.
func (c *client) install(ctx context.Context, draft *pb.CatalogServiceDraftResponse, yes bool, waiting waitOptions) error {
	made := map[string]string{}
	for _, name := range draft.GetMissingSecrets() {
		made[name] = rand.Text()
		if _, err := change(ctx, c, c.secrets.Set, &pb.SetRequest{Name: name, Value: []byte(made[name])}); err != nil {
			return errors.Join(err, c.forget(ctx, made))
		}
	}
	err := c.apply(ctx, draft.GetManifest(), false, yes, waiting)
	// After an unknown result, the controller may use the secrets, so the user must see them.
	if code := exitCode(err); err != nil && code != exitUnfinished && code != exitUnknown {
		return errors.Join(err, c.forget(ctx, made))
	}
	for _, name := range draft.GetMissingSecrets() {
		fmt.Printf("%s: %s\n", name, made[name])
	}
	if len(made) > 0 {
		fmt.Println("Keep these passwords now. Firekeeper does not show them again.")
	}
	if draft.GetNotes() != "" {
		fmt.Println(draft.GetNotes())
	}
	return err
}

// forget deletes new secrets. The controller keeps one that a stack uses, such as after a lost reply.
func (c *client) forget(ctx context.Context, made map[string]string) error {
	ctx = context.WithoutCancel(ctx) // also after Ctrl-C
	var problems []error
	for name := range made {
		_, err := change(ctx, c, c.secrets.Remove, &pb.SecretServiceRemoveRequest{Name: name})
		problems = append(problems, err)
	}
	return errors.Join(problems...)
}
