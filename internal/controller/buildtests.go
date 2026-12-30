package controller

import (
	"bytes"
	"context"
	"crypto/rand"
	"maps"
	"net/url"
	"slices"

	"github.com/kodykebab/firekeeper/internal/controller/store"
	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/manifest"
	"github.com/kodykebab/firekeeper/internal/model"
	"github.com/kodykebab/firekeeper/internal/wire"
)

// testDatabase returns a workload that can run a second time with empty volumes.
func testDatabase(stack string, wanted []manifest.Workload, saved []store.Workload, name string) (model.Intent, error) {
	database := presentWorkload(wanted, saved, name)
	switch {
	case database == nil:
		return model.Intent{}, invalid("the tests need the database %s, and the stack %s has no such workload", name, stack)
	case database.Container == nil || database.TakesOver() || database.Container.Build != nil || database.Task != nil:
		return model.Intent{}, invalid("the tests cannot use %s/%s as a database. It needs a container of Firekeeper with an image, and it cannot be a task", stack, name)
	}
	return *database, nil
}

// newPassword replaces a secret of a database for one run of the tests.
type newPassword struct{ old, new []byte }

// buildTests returns nil for an app without tests. The databases get new secrets, because the tests can be code of a
// pull request.
func (c *Controller) buildTests(ctx context.Context, intent model.Intent) (tests *pb.BuildTests, err error) {
	wanted := intent.Container.Build.Tests
	if wanted == nil {
		return nil, nil
	}
	tests = &pb.BuildTests{Image: wanted.Image, Commands: wanted.Commands, Environment: map[string]string{}}
	err = c.store.Read(ctx, func(tx *store.Tx) error {
		saved, err := tx.Workloads(intent.Stack)
		if err != nil {
			return err
		}
		passwords := map[string]newPassword{}
		var databases []model.EncodedIntent
		addresses := map[string][]newPassword{} // by the name of the database
		for _, name := range wanted.Databases {
			database, err := testDatabase(intent.Stack, nil, saved, name)
			if err != nil {
				return err
			}
			for _, secret := range database.SecretNames() {
				if _, known := passwords[secret]; !known {
					old, err := c.secretValue(tx, secret)
					if err != nil {
						return err
					}
					passwords[secret] = newPassword{old: old, new: []byte(rand.Text())}
				}
				addresses[name] = append(addresses[name], passwords[secret])
			}
			encoded, err := model.NewEncodedIntent(database)
			if err != nil {
				return err
			}
			databases = append(databases, encoded)
		}
		tests.Databases = wire.FromIntents(databases)
		for _, name := range slices.Sorted(maps.Keys(passwords)) {
			tests.Secrets = append(tests.Secrets, &pb.SecretValue{Name: name, Value: passwords[name].new})
		}
		return c.addTestAddresses(tx, tests.Environment, *intent.Container, passwords, addresses)
	})
	maps.Copy(tests.Environment, wanted.Environment)
	return tests, err
}

// addTestAddresses gives the tests each variable of the app that is a password of a database or its address, with the new
// password. The tests never see another secret of the app.
func (c *Controller) addTestAddresses(tx *store.Tx, environment map[string]string, app model.Container, passwords map[string]newPassword, addresses map[string][]newPassword) error {
	if len(passwords) == 0 {
		return nil
	}
	for name, value := range app.Environment {
		if value.Secret == "" {
			continue
		}
		if password, found := passwords[value.Secret]; found {
			environment[name] = string(password.new)
			continue
		}
		content, err := c.secretValue(tx, value.Secret)
		if err != nil {
			return err
		}
		if address := testAddress(string(content), addresses); address != "" {
			environment[name] = address
		}
	}
	return nil
}

// testAddress returns an empty text for a value that is not the address of one of the databases.
func testAddress(value string, databases map[string][]newPassword) string {
	address, err := url.Parse(value)
	if err != nil || address.User == nil {
		return ""
	}
	present, _ := address.User.Password()
	for _, password := range databases[address.Hostname()] {
		if present != "" && bytes.Equal([]byte(present), password.old) {
			address.User = url.UserPassword(address.User.Username(), string(password.new))
			return address.String()
		}
	}
	return ""
}
