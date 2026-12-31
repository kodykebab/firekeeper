package manifest

import (
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/kodykebab/firekeeper/internal/model"
)

const (
	maximumPreviews = 10
	// maximumPreviewedName leaves room for "-pr-" and the number.
	maximumPreviewedName = 22
)

func (s Stack) checkPreviews() error {
	if s.Previews == 0 {
		return nil
	}
	if s.Previews < 0 || s.Previews > maximumPreviews {
		return fmt.Errorf("previews must be a number from 1 to %d", maximumPreviews)
	}
	if len(s.Name) > maximumPreviewedName {
		return fmt.Errorf("previews: the name of the stack can have %d characters, because each preview adds the number of its pull request", maximumPreviewedName)
	}
	repository := s.Repository()
	if repository == nil {
		return errors.New("previews need an app with build and github")
	}
	for _, workload := range s.Workloads {
		intent := workload.Intent
		if intent.IsVM() || intent.TakesOver() {
			return fmt.Errorf("previews: %s cannot run twice", intent.Name)
		}
		build := intent.Container.Build
		if build != nil && (build.GitHub == nil || build.GitHub.Name != repository.Name || build.GitHub.Branch != repository.Branch || build.GitHub.PullRequest != 0) {
			return errors.New("previews: each app with build needs the same github and branch")
		}
	}
	return nil
}

// Repository returns the source of the first app on GitHub, or nil.
func (s Stack) Repository() *model.Repository {
	for _, workload := range s.Workloads {
		if container := workload.Intent.Container; container != nil && container.Build != nil && container.Build.GitHub != nil {
			return container.Build.GitHub
		}
	}
	return nil
}

// Preview returns a copy of the stack for a pull request. It has empty volumes of its own. It cannot reach the data, the
// secrets and the links of the stack, it needs no port of the node, it is not public, and nothing in it starts at set times.
func (s Stack) Preview(name string, pullRequest int) Stack {
	preview := Stack{Name: name, Node: s.Node, Placement: s.Placement}
	preview.Placement.Location, preview.Placement.Storage = "", ""
	for _, workload := range s.Workloads {
		intent := workload.Intent
		if intent.Task != nil {
			continue
		}
		container := *intent.Container
		if container.Build != nil {
			container.Build = &model.Build{Dockerfile: container.Build.Dockerfile, Buildpacks: container.Build.Buildpacks, Environment: container.Build.Environment, Tests: container.Build.Tests, WaitFor: container.Build.WaitFor, BeforeDeploy: container.Build.BeforeDeploy, GitHub: &model.Repository{
				Name: container.Build.GitHub.Name, Directory: container.Build.GitHub.Directory, PullRequest: pullRequest,
			}}
		}
		container.Ports, container.LAN = nil, false
		container.Isolate = true
		container.Environment = maps.Clone(container.Environment)
		for name, value := range container.Environment {
			if value.Secret != "" {
				container.Environment[name] = model.Value{Secret: PreviewSecret(value.Secret)}
			}
		}
		container.Mounts, intent.Volumes = slices.Clone(container.Mounts), nil
		for index, mount := range container.Mounts {
			if mount.Secret != "" {
				container.Mounts[index].Secret = PreviewSecret(mount.Secret)
				continue
			}
			volume := model.Volume{Name: mount.Volume, Managed: true}
			if !slices.Contains(intent.Volumes, volume) {
				intent.Volumes = append(intent.Volumes, volume)
			}
			if !slices.Contains(preview.Volumes, volume) {
				preview.Volumes = append(preview.Volumes, volume)
			}
		}
		intent.Container = &container
		if intent.Route != nil {
			intent.Route = &model.Route{Host: fmt.Sprintf("pr-%d-%s", pullRequest, intent.Route.Host), Port: intent.Route.Port}
		}
		intent.DependsOn = maps.Clone(intent.DependsOn)
		maps.DeleteFunc(intent.DependsOn, func(name string, _ model.Condition) bool { return s.isTask(name) })
		intent.Desired, intent.Calls = model.DesiredRunning, nil
		preview.Workloads = append(preview.Workloads, Workload{Intent: intent})
	}
	return preview
}

// PreviewSecret returns the secret that a preview gets instead. The code of a pull request must not see the real one.
func PreviewSecret(name string) string { return "preview-" + name }

func (s Stack) isTask(name string) bool {
	return slices.ContainsFunc(s.Workloads, func(workload Workload) bool { return workload.Intent.Name == name && workload.Intent.Task != nil })
}
