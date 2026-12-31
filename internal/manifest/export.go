package manifest

import (
	"bytes"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/kodykebab/firekeeper/internal/model"
)

// Export writes a stack as a manifest. Secrets stay references, so the text holds no secret value.
func Export(stack Stack) ([]byte, error) {
	file := document{Placement: stack.Placement, APIVersion: APIVersion, Kind: Kind, Name: stack.Name, Node: stack.Node, Previews: stack.Previews, Replace: stack.ReplaceOnUnreachable, Workloads: map[string]workload{}}
	for _, entry := range stack.Volumes {
		if file.Volumes == nil {
			file.Volumes = map[string]volume{}
		}
		if entry.Managed {
			file.Volumes[entry.Name] = volume{}
			continue
		}
		file.Volumes[entry.Name] = volume{Directory: entry.Directory, Filesystem: entry.FilesystemUUID, Existing: entry.Existing}
	}
	for _, entry := range stack.Workloads {
		file.Workloads[entry.Intent.Name] = exportWorkload(entry)
	}
	file.exportBackup(stack.Backup)
	for _, entry := range stack.Links {
		if file.Links == nil {
			file.Links = map[string]link{}
		}
		file.Links[entry.Name] = link{Workload: entry.Stack + "/" + entry.Workload, Port: entry.Port}
	}
	var output bytes.Buffer
	encoder := yaml.NewEncoder(&output)
	encoder.SetIndent(2)
	if err := encoder.Encode(file); err != nil {
		return nil, err
	}
	return output.Bytes(), encoder.Close()
}

func exportWorkload(entry Workload) workload {
	intent := entry.Intent
	result := workload{StopTimeout: duration(intent.StopTimeout), Health: exportHealth(intent.Health)}
	if entry.StateSet {
		result.State = "running"
		if intent.Desired == model.DesiredStopped {
			result.State = "stopped"
		}
	}
	if intent.RestartOnUnhealthy {
		result.OnUnhealthy = "restart"
	}
	if intent.FreezeAfter != 0 {
		result.Idle = &idle{FreezeAfter: duration(intent.FreezeAfter), StopAfter: duration(intent.StopAfter)}
	}
	if intent.Route != nil {
		exported := route(*intent.Route)
		result.Route = &exported
	}
	if intent.Task != nil {
		result.Task = &task{Schedule: intent.Task.Schedule, Timeout: duration(intent.Task.Timeout)}
	}
	for _, entry := range intent.Calls {
		exported := call{Path: entry.Path, Schedule: entry.Schedule, Port: entry.Port, Timeout: duration(entry.Timeout)}
		if intent.Route != nil && intent.Route.Port == entry.Port {
			exported.Port = 0
		}
		result.Calls = append(result.Calls, exported)
	}
	if intent.SSH != nil {
		result.SSH = &ssh{User: intent.SSH.User, Port: intent.SSH.Port}
	}
	for name, condition := range intent.DependsOn {
		if result.DependsOn == nil {
			result.DependsOn = map[string]string{}
		}
		result.DependsOn[name] = string(condition)
	}
	if intent.IsVM() {
		result.VM = &vm{Domain: intent.VM.DomainUUID}
		if created := intent.VM.New; created != nil {
			result.VM = &vm{
				Image: created.Image, SHA256: created.SHA256, Memory: size(created.MemoryBytes), CPUs: created.CPUs,
				Disk: size(created.DiskBytes), Network: created.Network, Keys: created.Keys,
			}
		}
		return result
	}
	result.Container = exportContainer(*intent.Container)
	return result
}

func exportContainer(source model.Container) *container {
	result := &container{
		Image: source.Image, Command: source.Command, Arguments: source.Arguments, User: source.User,
		Memory: size(source.MemoryBytes), CPUs: source.CPUs, Init: source.Init,
	}
	if source.LAN || source.Isolate {
		result.LAN = &source.LAN
	}
	if source.Existing != nil {
		result.Existing = &existing{ID: source.Existing.ID, Restart: source.Existing.RestartPolicy}
	}
	if source.Build != nil {
		result.Image, result.Build = "", &build{Dockerfile: source.Build.Dockerfile, Buildpacks: source.Build.Buildpacks}
		if hasFunctions(*source.Build) {
			result.Build.Dockerfile, result.Build.Functions = "", true
		}
		result.Build.Env = exportBuildVariables(source.Build.Environment)
		if command := source.Build.BeforeDeploy; command != nil {
			result.Build.BeforeDeploy = &deployCommand{Run: command.Run, Timeout: duration(command.Timeout)}
		}
		if checks := source.Build.WaitFor; checks != nil {
			result.Build.WaitFor = &gitHubChecks{Workflows: checks.Workflows, Statuses: checks.Statuses, Timeout: duration(checks.Timeout)}
		}
		if wanted := source.Build.Tests; wanted != nil {
			result.Build.Tests = &tests{Image: wanted.Image, Run: wanted.Commands, Env: exportBuildVariables(wanted.Environment), Databases: wanted.Databases}
		}
		if repository := source.Build.GitHub; repository != nil {
			result.Build.GitHub, result.Build.Branch, result.Build.PullRequest, result.Build.Directory = repository.Name, repository.Branch, repository.PullRequest, repository.Directory
		}
	}
	for name, entry := range source.Environment {
		if result.Env == nil {
			result.Env = map[string]value{}
		}
		result.Env[name] = value(entry)
	}
	for _, entry := range source.Mounts {
		result.Mounts = append(result.Mounts, mount{Volume: entry.Volume, Secret: entry.Secret, Path: entry.Path, ReadOnly: entry.ReadOnly})
	}
	for _, entry := range source.Ports {
		bind := "loopback"
		if entry.LAN {
			bind = "lan"
		}
		result.Ports = append(result.Ports, port{Container: entry.Container, Host: entry.Host, Bind: bind, Protocol: entry.Protocol})
	}
	return result
}

func exportHealth(check *model.HealthCheck) *health {
	if check == nil {
		return nil
	}
	result := &health{Interval: duration(time.Duration(check.Interval)), Timeout: duration(check.Timeout), Failures: check.Failures}
	switch check.Kind {
	case model.HealthTCP:
		result.TCP = check.Port
	case model.HealthHTTP:
		result.HTTP = &healthHTTP{Port: check.Port, Path: check.Path}
	case model.HealthRuntime:
		result.Runtime = true
	}
	return result
}

func exportBuildVariables(variables map[string]string) map[string]value {
	result := map[string]value{}
	for name, text := range variables {
		result[name] = value{Text: text}
	}
	return result
}
