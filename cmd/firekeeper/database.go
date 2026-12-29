package main

import (
	"context"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
)

var databaseTitles = map[pb.Database]string{pb.Database_DATABASE_POSTGRES: "PostgreSQL", pb.Database_DATABASE_REDIS: "Redis"}

const databasePrefix = "DATABASE_"

func databaseName(database pb.Database) string { return word(database, databasePrefix) }

func databaseNamed(name string) pb.Database {
	return pb.Database(pb.Database_value[databasePrefix+strings.ToUpper(name)])
}

// databaseOptions describe the new databases of one app.
type databaseOptions struct {
	names    []string
	target   string
	noBackup bool
}

func (o *databaseOptions) registerBackup(command *cobra.Command) {
	command.Flags().StringVar(&o.target, "backup", "", "target for a backup of the new database every night (default: the first target, and a stack with backups keeps its own)")
	command.Flags().BoolVar(&o.noBackup, "no-backup", false, "create the database without backups")
}

func (o *databaseOptions) check() error {
	for _, name := range o.names {
		if databaseTitles[databaseNamed(name)] == "" {
			return usageError("there is no database %q. Choose postgres or redis. `fk app list` has others", name)
		}
	}
	switch {
	case len(o.names) == 0 && (o.target != "" || o.noBackup):
		return usageError("--backup and --no-backup need --database")
	case o.target != "" && o.noBackup:
		return usageError("set either --backup or --no-backup")
	}
	return nil
}

// forApp chooses the backup target.
func (o *databaseOptions) forApp(ctx context.Context, c *client, stack, workload string) (databases []*pb.NewDatabase, err error) {
	if len(o.names) == 0 {
		return nil, nil
	}
	target := o.target
	if target == "" && !o.noBackup {
		response, err := read(ctx, c.backups.ListBackupTargets, &pb.ListBackupTargetsRequest{})
		if err != nil {
			return nil, err
		}
		if targets := response.GetTargets(); len(targets) > 0 {
			target = targets[0].GetName()
		} else {
			fmt.Println("There is no backup target, so nothing backs up the new database. Add one with `fk backup target set`.")
		}
	}
	for _, name := range o.names {
		databases = append(databases, &pb.NewDatabase{Stack: stack, Workload: workload, Database: databaseNamed(name), BackupTarget: target})
	}
	return databases, nil
}

func databaseCommand() *cobra.Command {
	command := &cobra.Command{Use: "database", Short: "Give an app a database"}
	command.AddCommand(databaseAddCommand())
	return command
}

func databaseAddCommand() *cobra.Command {
	var options databaseOptions
	var yes bool
	var waiting waitOptions
	command := &cobra.Command{
		Use: "add STACK/WORKLOAD postgres|redis", Short: "Create a database next to an app and restart the app once",
		Long: "Create a database next to an app and restart the app once. The app gets the address with the password in DATABASE_URL for postgres, or in REDIS_URL for redis. " +
			"A second app of the same stack gets the same database.",
		Example: "  fk database add shop/web postgres --backup nas", Args: arguments(2, 2),
		RunE: withClient(func(command *cobra.Command, c *client, given []string) error {
			options.names = given[1:]
			if err := options.check(); err != nil {
				return err
			}
			ctx := command.Context()
			app, err := c.findOne(ctx, given[0])
			if err != nil {
				return err
			}
			databases, err := options.forApp(ctx, c, app.GetStack(), app.GetName())
			if err != nil {
				return err
			}
			saved, err := read(ctx, c.stacks.Export, &pb.ExportRequest{Name: app.GetStack()})
			if err != nil {
				return err
			}
			plan, err := read(ctx, c.stacks.Plan, &pb.PlanRequest{Manifest: saved.GetManifest(), Databases: databases})
			if err != nil {
				return err
			}
			if printPlan(plan) {
				if err := confirm(ctx, "Create the database and restart "+given[0]+"?", yes); err != nil {
					return err
				}
			}
			jobs, err := c.save(ctx, plan, saved.GetManifest(), false, databases...)
			if err != nil {
				return err
			}
			return c.finish(ctx, jobs, waiting)
		}),
	}
	options.registerBackup(command)
	command.Flags().BoolVarP(&yes, "yes", "y", false, "do not ask")
	waiting.register(command)
	return command
}
