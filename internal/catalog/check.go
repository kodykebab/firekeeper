package catalog

import (
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/kodykebab/firekeeper/internal/manifest"
	"github.com/kodykebab/firekeeper/internal/model"
)

const (
	maximumLineBytes  = 200
	maximumNotesBytes = 4 << 10
	longestStackName  = 32
)

var pinned = regexp.MustCompile(`^[a-z0-9.-]+(:[0-9]+)?/[a-z0-9./_-]+:[A-Za-z0-9._-]+@sha256:[0-9a-f]{64}$`)

// check holds an app to what each app may do. The rules protect the host, the network and the other stacks of a user who
// installs an app of an unknown author.
func (a App) check() error {
	for name, text := range map[string]string{"title": a.Title, "description": a.Description, "version": a.Version, "homepage": a.Homepage} {
		if text == "" || len(text) > maximumLineBytes || strings.ContainsFunc(text, isControl) {
			return fmt.Errorf("%s must be one line with 1 to %d bytes", name, maximumLineBytes)
		}
	}
	if !strings.HasPrefix(a.Homepage, "https://") {
		return errors.New("homepage must start with https://")
	}
	if len(a.Notes) > maximumNotesBytes || strings.ContainsFunc(strings.ReplaceAll(a.Notes, "\n", ""), isControl) {
		return fmt.Errorf("notes must be a text with up to %d bytes", maximumNotesBytes)
	}
	for key := range a.Stack {
		if key != "volumes" && key != "workloads" {
			return fmt.Errorf("stack can have the keys volumes and workloads, and not %s", key)
		}
	}
	host := ""
	if a.Page != nil {
		host = "app.local"
	}
	stack, err := a.Draft(strings.Repeat("s", longestStackName), "any", host)
	if err != nil {
		return err
	}
	hasPage := false
	for _, workload := range stack.Workloads {
		if err := a.checkWorkload(workload.Intent); err != nil {
			return fmt.Errorf("%s: %w", workload.Intent.Name, err)
		}
		hasPage = hasPage || workload.Intent.Route != nil
	}
	if a.Page != nil && !hasPage {
		return errors.New("the page belongs to no workload")
	}
	return a.checkVolumes(stack)
}

func isControl(letter rune) bool { return letter < ' ' || letter >= 0x7f && letter < 0xa0 }

func (a App) checkWorkload(intent model.Intent) error {
	container := intent.Container
	switch {
	case !a.owns(intent.Name):
		return fmt.Errorf("the name must be %s or start with %s-", a.Name, a.Name)
	case !pinned.MatchString(container.Image):
		return errors.New("the image needs its server, a tag and a digest, such as docker.io/library/redis:8.2@sha256:...")
	case container.LAN || len(container.Ports) > 0 || intent.SSH != nil:
		return errors.New("an app cannot have lan, ports or ssh")
	case intent.Health == nil && intent.Task == nil:
		return errors.New("a health check is missing")
	}
	for _, name := range intent.SecretNames() {
		if len(name) > 63 {
			return errors.New("the name of a secret is too long")
		}
	}
	return nil
}

func (a App) checkVolumes(stack manifest.Stack) error {
	for _, volume := range stack.Volumes {
		if !volume.Managed {
			return fmt.Errorf("the volume %s names a directory, and Firekeeper must choose it", volume.Name)
		}
		if !a.owns(volume.Name) {
			return fmt.Errorf("the name of the volume %s must start with %s-", volume.Name, a.Name)
		}
	}
	return nil
}

// owns keeps two apps in one stack apart.
func (a App) owns(name string) bool { return name == a.Name || strings.HasPrefix(name, a.Name+"-") }
