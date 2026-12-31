package catalog

import (
	"errors"
	"slices"
	"testing"
)

func TestEachAppIsSafeAndComplete(t *testing.T) {
	apps, err := Apps()
	if err != nil {
		t.Fatal(err)
	}
	for _, app := range apps {
		if err := app.check(); err != nil {
			t.Errorf("%s: %v", app.Name, err)
		}
	}
}

func TestCollection(t *testing.T) {
	apps, err := Apps()
	if err != nil {
		t.Fatal(err)
	}
	if len(apps) != len(collection) {
		t.Fatalf("%d listings for %d apps", len(collection), len(apps))
	}
	for _, app := range apps {
		listing := app.Listing()
		if listing.Category == "" {
			t.Errorf("%s lacks a category", app.Name)
		}
		for _, name := range listing.Companions {
			if name == app.Name || collection[name].Category == "" {
				t.Errorf("%s has an invalid companion %s", app.Name, name)
			}
		}
		app.Catalog = "external"
		if app.Listing().Category != "" {
			t.Fatal("classified a community app")
		}
	}
}

func TestAppThatNeedsItsAddress(t *testing.T) {
	apps, _ := Apps()
	vikunja := apps[slices.IndexFunc(apps, func(app App) bool { return app.Name == "vikunja" })]
	if _, err := vikunja.Draft("tasks", "arch", ""); !errors.Is(err, ErrNoHost) {
		t.Errorf("without an address: %v", err)
	}
	stack, err := vikunja.Draft("tasks", "arch", "tasks.local")
	if err != nil || stack.Workloads[0].Intent.Container.Environment["VIKUNJA_SERVICE_PUBLICURL"].Text != "http://tasks.local/" {
		t.Errorf("with an address: %v, %v", stack, err)
	}
	postgres := apps[slices.IndexFunc(apps, func(app App) bool { return app.Name == "postgres" })]
	if _, err := postgres.Draft("db", "arch", "db.local"); err == nil {
		t.Error("a database got a web page")
	}
}
