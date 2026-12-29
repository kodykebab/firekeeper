package controller

import (
	"bytes"
	"context"
	"crypto/rand"
	"fmt"
	"maps"
	"net/url"
	"slices"

	"github.com/kodykebab/firekeeper/internal/catalog"
	"github.com/kodykebab/firekeeper/internal/compose"
	"github.com/kodykebab/firekeeper/internal/controller/store"
	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/manifest"
	"github.com/kodykebab/firekeeper/internal/model"
)

// databaseKind says how a workload reaches a database of the catalog.
type databaseKind struct {
	// app is the name in the catalog, and also the one of the workload.
	app string
	// password is the variable of the database that names its secret.
	password string
	// variable gets the address.
	variable string
	address  url.URL
	user     string
}

var databaseKinds = map[pb.Database]databaseKind{
	pb.Database_DATABASE_POSTGRES: {
		app: "postgres", password: "POSTGRES_PASSWORD", variable: "DATABASE_URL", user: "app",
		address: url.URL{Scheme: "postgresql", Host: "postgres:5432", Path: "/app", RawQuery: "sslmode=disable"},
	},
	pb.Database_DATABASE_REDIS: {
		// Some clients send an empty user name, which Valkey refuses.
		app: "redis", password: "REDIS_PASSWORD", variable: "REDIS_URL", user: "default",
		address: url.URL{Scheme: "redis", Host: "redis:6379", Path: "/0"},
	},
}

// addDatabases changes the stacks and saves the new secrets in the same transaction, so an app never starts with a part.
// A second run finds everything and changes nothing.
func (c *Controller) addDatabases(ctx context.Context, tx *store.Tx, stacks []manifest.Stack, wanted []*pb.NewDatabase) error {
	if len(wanted) == 0 {
		return nil
	}
	if err := callerOf(ctx).require(store.RoleAdmin, "", ""); err != nil {
		return err
	}
	for _, database := range wanted {
		kind, known := databaseKinds[database.GetDatabase()]
		if !known {
			return invalid("the request names no known database")
		}
		index := slices.IndexFunc(stacks, func(stack manifest.Stack) bool { return stack.Name == database.GetStack() })
		if index < 0 {
			return invalid("the manifest has no stack %q for the database", database.GetStack())
		}
		if err := c.addDatabase(tx, &stacks[index], database, kind); err != nil {
			return err
		}
	}
	return nil
}

func (c *Controller) addDatabase(tx *store.Tx, stack *manifest.Stack, wanted *pb.NewDatabase, kind databaseKind) error {
	index := slices.IndexFunc(stack.Workloads, func(workload manifest.Workload) bool { return workload.Intent.Name == wanted.GetWorkload() })
	if index < 0 {
		return invalid("the manifest has no workload %s/%s for the database", stack.Name, wanted.GetWorkload())
	}
	if intent := stack.Workloads[index].Intent; intent.Container == nil || intent.TakesOver() {
		return invalid("%s/%s needs a container of Firekeeper to get a database", stack.Name, intent.Name)
	}
	if parent, err := previewParent(tx, stack.Name); err != nil {
		return err
	} else if parent != "" {
		return invalid("%s is a preview of %s. Add the database there", stack.Name, parent)
	}
	saved, err := tx.Workloads(stack.Name)
	if err != nil {
		return err
	}
	password, err := c.placeDatabase(tx, stack, saved, wanted.GetBackupTarget(), kind)
	if err != nil {
		return err
	}
	address := kind.address
	address.User = url.UserPassword(kind.user, string(password))
	return c.connectDatabase(tx, &stack.Workloads[index].Intent, saved, kind, []byte(address.String()))
}

// placeDatabase returns the password of the database, which can run already.
func (c *Controller) placeDatabase(tx *store.Tx, stack *manifest.Stack, saved []store.Workload, target string, kind databaseKind) ([]byte, error) {
	apps, err := catalog.Apps()
	if err != nil {
		return nil, err
	}
	app := apps[slices.IndexFunc(apps, func(app catalog.App) bool { return app.Name == kind.app })]
	draft, err := app.Draft(stack.Name, stack.Node, "")
	if err != nil {
		return nil, err
	}
	reference := draft.Workloads[0].Intent.Container.Environment[kind.password].Secret
	switch present := presentWorkload(stack.Workloads, saved, kind.app); {
	case present == nil:
		for _, volume := range draft.Volumes {
			if err := addFreeVolume(stack, saved, volume); err != nil {
				return nil, err
			}
		}
		stack.Workloads = append(stack.Workloads, draft.Workloads...)
	case present.Container == nil || present.Container.Environment[kind.password].Secret != reference:
		return nil, invalid("the stack %s has another workload with the name %s", stack.Name, kind.app)
	}
	if stack.Backup != nil {
		target = "" // the stack keeps its own one
	}
	stack.Backup = withDumps(stack.Backup, *draft.Backup, target)
	password, err := c.secretValue(tx, reference)
	if err != nil || password != nil {
		return password, err
	}
	password = []byte(rand.Text())
	_, _, err = c.saveSecret(tx, reference, password)
	return password, err
}

// addFreeVolume keeps the volume of a database that was removed earlier, so the new one finds its data.
func addFreeVolume(stack *manifest.Stack, saved []store.Workload, volume model.Volume) error {
	uses := func(intent model.Intent) bool {
		return intent.Desired != model.DesiredRemoved && slices.ContainsFunc(intent.Volumes, func(other model.Volume) bool { return other.Name == volume.Name })
	}
	index := slices.IndexFunc(stack.Volumes, func(other model.Volume) bool { return other.Name == volume.Name })
	switch {
	case slices.ContainsFunc(saved, func(workload store.Workload) bool { return uses(workload.Intent) }),
		slices.ContainsFunc(stack.Workloads, func(workload manifest.Workload) bool { return uses(workload.Intent) }),
		index >= 0 && !stack.Volumes[index].Managed:
		return invalid("the stack %s has another volume with the name %s", stack.Name, volume.Name)
	case index < 0:
		stack.Volumes = append(stack.Volumes, volume)
	}
	return nil
}

// presentWorkload looks in the manifest first and then for a workload that the manifest leaves out.
func presentWorkload(wanted []manifest.Workload, saved []store.Workload, name string) *model.Intent {
	for _, workload := range wanted {
		if workload.Intent.Name == name {
			return &workload.Intent
		}
	}
	for _, workload := range saved {
		if workload.Intent.Name == name && workload.Intent.Desired != model.DesiredRemoved {
			return &workload.Intent
		}
	}
	return nil
}

// connectDatabase saves the address as a secret variable of the app.
func (c *Controller) connectDatabase(tx *store.Tx, intent *model.Intent, saved []store.Workload, kind databaseKind, address []byte) error {
	container := *intent.Container
	container.Environment = maps.Clone(container.Environment)
	if container.Environment == nil {
		container.Environment = map[string]model.Value{}
	}
	present, isSet := container.Environment[kind.variable]
	if !isSet {
		// The manifest of a second run does not know the variable.
		if old := presentWorkload(nil, saved, intent.Name); old != nil && old.Container != nil {
			present = old.Container.Environment[kind.variable]
		}
	}
	reference, err := c.addressSecret(tx, *intent, present.Secret, kind, address)
	if err != nil {
		return err
	}
	if isSet && present.Secret != reference {
		return invalid("%s/%s has the variable %s already. Remove it first", intent.Stack, intent.Name, kind.variable)
	}
	container.Environment[kind.variable] = model.Value{Secret: reference}
	intent.Container = &container
	intent.DependsOn = maps.Clone(intent.DependsOn)
	if intent.DependsOn == nil {
		intent.DependsOn = map[string]model.Condition{}
	}
	intent.DependsOn[kind.app] = model.ConditionHealthy
	return nil
}

// addressSecret returns the secret that holds the address. It never replaces the value of another one.
func (c *Controller) addressSecret(tx *store.Tx, intent model.Intent, present string, kind databaseKind, address []byte) (string, error) {
	for _, name := range []string{present, compose.SecretName(intent.Stack, intent.Name, kind.variable)} {
		if value, err := c.secretValue(tx, name); err != nil {
			return "", err
		} else if bytes.Equal(value, address) {
			return name, nil
		}
	}
	name, err := freeSecret(tx, intent, kind.variable)
	if err != nil {
		return "", err
	}
	_, _, err = c.saveSecret(tx, name, address)
	return name, err
}

// secretValue returns nil for a secret that does not exist.
func (c *Controller) secretValue(tx *store.Tx, name string) ([]byte, error) {
	secrets, err := tx.Secrets()
	if err != nil {
		return nil, err
	}
	index := slices.IndexFunc(secrets, func(secret store.Secret) bool { return secret.Name == name })
	if index < 0 {
		return nil, nil
	}
	value, err := c.secrets.open(name, secrets[index].Encrypted)
	if err != nil {
		return nil, fmt.Errorf("open the secret %s: %w", name, err)
	}
	return value, nil
}
