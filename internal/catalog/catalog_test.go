package catalog

import (
	"errors"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/kodykebab/firekeeper/internal/manifest"
	"github.com/kodykebab/firekeeper/internal/model"
)

var pinned = regexp.MustCompile(`^[a-z0-9.-]+/[a-z0-9./_-]+:[A-Za-z0-9._-]+@sha256:[0-9a-f]{64}$`)

func TestEachAppIsSafeAndComplete(t *testing.T) {
	apps, err := Apps()
	if err != nil {
		t.Fatal(err)
	}
	for _, app := range apps {
		t.Run(app.Name, func(t *testing.T) {
			host := "app.local"
			if app.Page == nil {
				host = ""
			}
			if app.Title == "" || app.Description == "" || app.Version == "" || !strings.HasPrefix(app.Homepage, "https://") {
				t.Error("the entry is not complete")
			}
			stack, err := app.Draft("mine", "arch", host)
			if err != nil {
				t.Fatal(err)
			}
			for _, workload := range stack.Workloads {
				checkWorkload(t, app, stack, workload.Intent)
			}
			if app.Page != nil && !slices.ContainsFunc(stack.Workloads, func(workload manifest.Workload) bool { return workload.Intent.Route != nil }) {
				t.Error("the page belongs to no workload")
			}
			for _, volume := range stack.Volumes {
				if !volume.Managed {
					t.Errorf("the volume %s names a directory", volume.Name)
				}
			}
			if _, err := app.Draft(strings.Repeat("s", 32), "arch", host); err != nil {
				t.Errorf("a stack with a long name: %v", err)
			}
		})
	}
}

func checkWorkload(t *testing.T, app App, stack manifest.Stack, intent model.Intent) {
	container := intent.Container
	switch {
	case container == nil:
		t.Fatalf("%s is not a container", intent.Name)
	case !pinned.MatchString(container.Image):
		t.Errorf("%s: the image %s has no fixed content", intent.Name, container.Image)
	case !intent.Isolated() || len(container.Ports) > 0 || intent.Route != nil && intent.Route.IsPublic():
		t.Errorf("%s asks for more than an app may have", intent.Name)
	case intent.Health == nil:
		t.Errorf("%s has no health check", intent.Name)
	}
	if intent.Name != app.Name && !strings.HasPrefix(intent.Name, app.Name+"-") {
		t.Errorf("%s can have the name of a workload of another app", intent.Name)
	}
	for _, volume := range stack.Volumes {
		if !strings.HasPrefix(volume.Name, app.Name+"-") {
			t.Errorf("the volume %s can have the name of a volume of another app", volume.Name)
		}
	}
	for _, name := range intent.SecretNames() {
		if !strings.HasPrefix(name, stack.Name+"-") || len(name) > 63 {
			t.Errorf("the secret %s does not belong to the stack", name)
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
