// Package catalog holds the apps that a user can install without writing a manifest. It does no I/O.
package catalog

import (
	"bytes"
	"embed"
	"errors"
	"fmt"
	"path"
	"strings"
	"sync"

	"go.yaml.in/yaml/v3"

	"github.com/kodykebab/firekeeper/internal/manifest"
	"github.com/kodykebab/firekeeper/internal/model"
)

//go:embed apps/*.yaml
var files embed.FS

// hostMark stands for the address of the app in an environment value.
const hostMark = "${host}"

// App is one entry of the catalog.
type App struct {
	Name string `yaml:"-"`
	// Catalog is empty for the catalog of Firekeeper. Nobody checked the apps of another one.
	Catalog     string `yaml:"-"`
	Title       string `yaml:"title"`
	Description string `yaml:"description"`
	Homepage    string `yaml:"homepage"`
	Version     string `yaml:"version"`
	// Page is what a browser opens. A database has none.
	Page *Page `yaml:"page"`
	// Notes say what the user must know after the installation.
	Notes string `yaml:"notes"`
	// Stack has the keys volumes and workloads of a manifest. The name of a secret gets the name of the stack.
	Stack map[string]any `yaml:"stack"`
}

// Page is the web page of an app.
type Page struct {
	Workload string `yaml:"workload"`
	Port     uint16 `yaml:"port"`
}

// Apps returns all entries, sorted by name.
var Apps = sync.OnceValues(func() ([]App, error) {
	entries, err := files.ReadDir("apps")
	if err != nil {
		return nil, err
	}
	var apps []App
	for _, entry := range entries {
		content, err := files.ReadFile("apps/" + entry.Name())
		if err != nil {
			return nil, err
		}
		app, err := parse(strings.TrimSuffix(entry.Name(), path.Ext(entry.Name())), content)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", entry.Name(), err)
		}
		apps = append(apps, app)
	}
	return apps, nil
})

func parse(name string, content []byte) (App, error) {
	app := App{Name: name}
	decoder := yaml.NewDecoder(bytes.NewReader(content))
	decoder.KnownFields(true)
	return app, decoder.Decode(&app)
}

// ID is the name of an app among all catalogs.
func (a App) ID() string { return path.Join(a.Catalog, a.Name) }

// ErrNoHost means that the app must know its address.
var ErrNoHost = errors.New("this app needs an address for the browser, such as notes.local")

// Draft returns the app as a stack. The host can be empty for an app without a page, or for one that needs no address.
func (a App) Draft(stack, node, host string) (manifest.Stack, error) {
	document := map[string]any{"apiVersion": manifest.APIVersion, "kind": manifest.Kind, "name": stack, "node": node}
	for key, value := range a.Stack {
		document[key] = value
	}
	// A target makes the parser read the dumps. The caller replaces it.
	document["backup"] = map[string]any{"target": "none"}
	text, err := yaml.Marshal(document)
	if err != nil {
		return manifest.Stack{}, err
	}
	stacks, err := manifest.Parse(bytes.NewReader(text))
	if err != nil {
		return manifest.Stack{}, err
	}
	for index := range stacks[0].Workloads {
		if err := a.adapt(&stacks[0].Workloads[index].Intent, stack, host); err != nil {
			return manifest.Stack{}, err
		}
	}
	return stacks[0], nil
}

func (a App) adapt(intent *model.Intent, stack, host string) error {
	if intent.Container == nil || intent.TakesOver() || intent.Container.Build != nil {
		return fmt.Errorf("%s must be a container with an image", intent.Name)
	}
	if intent.Route != nil {
		return errors.New("an app has a page instead of a route")
	}
	intent.Container.Isolate = true
	for name, value := range intent.Container.Environment {
		if value.Secret != "" {
			value.Secret = stack + "-" + value.Secret
		}
		if strings.Contains(value.Text, hostMark) && host == "" {
			return ErrNoHost
		}
		value.Text = strings.ReplaceAll(value.Text, hostMark, host)
		intent.Container.Environment[name] = value
	}
	for index, mount := range intent.Container.Mounts {
		if mount.Secret != "" {
			intent.Container.Mounts[index].Secret = stack + "-" + mount.Secret
		}
	}
	if host == "" {
		return nil
	}
	if a.Page == nil {
		return errors.New("this app has no web page, so it needs no address")
	}
	if intent.Name == a.Page.Workload {
		intent.Route = &model.Route{Host: host, Port: a.Page.Port}
		if problem := intent.Route.Problem(); problem != "" {
			return errors.New(problem)
		}
	}
	return nil
}
