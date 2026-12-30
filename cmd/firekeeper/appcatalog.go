package main

import (
	"fmt"
	"slices"

	"github.com/spf13/cobra"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
)

func appCatalogCommand() *cobra.Command {
	command := &cobra.Command{Use: "catalog", Short: "Manage catalogs that other people keep"}
	command.AddCommand(catalogListCommand(), catalogSetCommand(), catalogRefreshCommand(), catalogRemoveCommand())
	return command
}

func catalogListCommand() *cobra.Command {
	return &cobra.Command{
		Use: "list", Short: "List the catalogs that you added", Args: arguments(0, 0),
		RunE: withClient(func(command *cobra.Command, c *client, _ []string) error {
			response, err := read(command.Context(), c.catalog.ListCatalogs, &pb.ListCatalogsRequest{})
			if err != nil {
				return err
			}
			return show(command, response, func() {
				rows := [][]string{{"CATALOG", "APPS", "LAST DOWNLOAD", "STATE", "URL"}}
				for _, catalog := range response.GetCatalogs() {
					state := mark(good, "ok")
					if catalog.GetProblem() != "" {
						state = mark(bad, "FAILED: "+catalog.GetProblem())
					}
					rows = append(rows, []string{catalog.GetName(), fmt.Sprint(catalog.GetApps()), localTime(catalog.GetTriedAt()), state, catalog.GetUrl()})
				}
				table(rows...)
			})
		}),
	}
}

func catalogSetCommand() *cobra.Command {
	return &cobra.Command{
		Use: "set NAME URL", Short: "Add a catalog or replace it", Args: arguments(2, 2),
		Long: "Add the apps of a .tar.gz archive with files apps/NAME.yaml, such as the archive of a Git repository.\n\n" +
			"Nobody checks these apps. They can reach the internet, but not the files of the node. An app that needs your local network or an open port asks you first.",
		RunE: withClient(func(command *cobra.Command, c *client, given []string) error {
			_, err := change(command.Context(), c, c.catalog.SetCatalog, &pb.SetCatalogRequest{Name: given[0], Url: given[1]})
			return err
		}),
	}
}

func catalogRefreshCommand() *cobra.Command {
	return &cobra.Command{
		Use: "refresh NAME", Short: "Download a catalog now instead of once a day", Args: arguments(1, 1),
		RunE: withClient(func(command *cobra.Command, c *client, given []string) error {
			response, err := read(command.Context(), c.catalog.ListCatalogs, &pb.ListCatalogsRequest{})
			if err != nil {
				return err
			}
			index := slices.IndexFunc(response.GetCatalogs(), func(catalog *pb.Catalog) bool { return catalog.GetName() == given[0] })
			if index < 0 {
				return usageError("there is no catalog %s", given[0])
			}
			_, err = change(command.Context(), c, c.catalog.SetCatalog, &pb.SetCatalogRequest{Name: given[0], Url: response.GetCatalogs()[index].GetUrl()})
			return err
		}),
	}
}

func catalogRemoveCommand() *cobra.Command {
	return &cobra.Command{
		Use: "rm NAME", Short: "Forget a catalog and keep its installed apps", Args: arguments(1, 1),
		RunE: withClient(func(command *cobra.Command, c *client, given []string) error {
			_, err := change(command.Context(), c, c.catalog.RemoveCatalog, &pb.RemoveCatalogRequest{Name: given[0]})
			return err
		}),
	}
}
