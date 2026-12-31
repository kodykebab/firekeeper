package catalog

import (
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/kodykebab/firekeeper/internal/model"
)

func intentWith(name, image string) model.Intent {
	return model.Intent{Name: name, Container: &model.Container{Image: image}}
}

func TestRegistryUpdate(t *testing.T) {
	for _, name := range []string{"postgres", "mariadb", "mysql"} {
		if _, ok := RegistryUpdate(intentWith("db", name+":8"), "docker.io/library/"+name+":9"+digest, ""); ok {
			t.Fatal("offered database major", name)
		}
	}
	i := intentWith("web", "nginx:1.20")
	for _, image := range []string{"docker.io/library/nginx:2.0", "docker.io/library/web:2.0" + digest, "docker.io/library/nginx:1.19" + digest} {
		if _, ok := RegistryUpdate(i, image, ""); ok {
			t.Fatal(image)
		}
	}
	u, ok := RegistryUpdate(i, "docker.io/library/nginx:2.0"+digest, "")
	if !ok || !u.Major || len(u.Rights) != 0 || len(u.Access) != 0 {
		t.Fatal(u)
	}
}

func TestUpdates(t *testing.T) {
	tests := map[string]struct {
		intents []model.Intent
		want    string // the workloads that change
		major   bool
	}{
		"older":               {[]model.Intent{intentWith("vaultwarden", "docker.io/vaultwarden/server:1.37.5-alpine"+digest)}, "vaultwarden", false},
		"older without a pin": {[]model.Intent{intentWith("vaultwarden", "vaultwarden/server:1.9.0")}, "vaultwarden", false},
		"newer":               {[]model.Intent{intentWith("vaultwarden", "vaultwarden/server:1.99.0")}, "", false},
		"another image":       {[]model.Intent{intentWith("vaultwarden", "example/server:1.0.0")}, "", false},
		"no version":          {[]model.Intent{intentWith("vaultwarden", "vaultwarden/server:latest")}, "", false},
		"another name":        {[]model.Intent{intentWith("web", "vaultwarden/server:1.37.5")}, "", false},
		"major":               {[]model.Intent{intentWith("grafana", "grafana/grafana:12.1.0")}, "grafana", true},
		"old database":        {[]model.Intent{intentWith("postgres", "postgres:17.2-alpine")}, "", false},
		"patch of a database": {[]model.Intent{intentWith("postgres", "postgres:18.1-alpine")}, "postgres", false},
		"half an app":         {[]model.Intent{intentWith("miniflux", "miniflux/miniflux:2.3.0")}, "", false},
		"app with a database": {[]model.Intent{intentWith("miniflux", "miniflux/miniflux:2.3.0"), intentWith("miniflux-db", "postgres:18.1-alpine")}, "miniflux miniflux-db", false},
		"only the app":        {[]model.Intent{intentWith("miniflux", "miniflux/miniflux:2.3.0"), intentWith("miniflux-db", "postgres:16.1-alpine")}, "miniflux", false},
	}
	apps, err := Apps()
	if err != nil {
		t.Fatal(err)
	}
	for name, test := range tests {
		updates := Updates(apps, test.intents)
		if test.want == "" {
			if len(updates) > 0 {
				t.Errorf("%s: %+v", name, updates)
			}
			continue
		}
		if len(updates) != 1 {
			t.Errorf("%s: %d updates", name, len(updates))
			continue
		}
		if got := strings.Join(slices.Sorted(maps.Keys(updates[0].Images)), " "); got != test.want || updates[0].Major != test.major {
			t.Errorf("%s: changes %s, major %v", name, got, updates[0].Major)
		}
	}
}

func TestNewInstallationHasNoUpdate(t *testing.T) {
	apps, _ := Apps()
	for _, app := range apps {
		host := ""
		if app.Page != nil {
			host = "app.local"
		}
		stack, err := app.Draft("mine", "arch", host)
		if err != nil {
			t.Fatal(err)
		}
		var intents []model.Intent
		for _, workload := range stack.Workloads {
			intents = append(intents, workload.Intent)
		}
		if update, found := app.UpdateFor(intents); !found || len(update.Images) > 0 {
			t.Errorf("%s: %v", app.Name, update.Images)
		}
	}
}
