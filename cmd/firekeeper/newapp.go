package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"connectrpc.com/connect"
	"github.com/spf13/cobra"
	"go.yaml.in/yaml/v3"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/manifest"
)

// newApp describes an app that has no manifest yet.
type newApp struct {
	memory, node, host string
	port               uint16
	// buildpacks replace a missing Dockerfile.
	buildpacks bool
	// repository is on GitHub. It is empty for a source on this computer.
	repository, branch, directory string
}

func (a *newApp) register(command *cobra.Command) {
	command.Flags().StringVar(&a.memory, "memory", "", "create the app, with this memory limit, such as 256Mi")
	command.Flags().StringVar(&a.node, "node", "", "node that runs the new app (default: Firekeeper chooses one, and an existing stack keeps its node)")
	command.Flags().Uint16Var(&a.port, "port", 0, "port of the new app, for its health check")
	command.Flags().StringVar(&a.host, "host", "", "address of the new app for the browser, such as shop.local")
	command.Flags().StringVar(&a.repository, "github", "", "repository of the new app, such as owner/name. Firekeeper deploys each new commit")
	command.Flags().StringVar(&a.branch, "branch", "", "branch of the repository (default: its default branch)")
	command.Flags().StringVar(&a.directory, "directory", "", "directory of the app in the repository")
	command.Flags().BoolVar(&a.buildpacks, "buildpacks", false, "build the repository without a Dockerfile")
}

func (a *newApp) check(name, directory string) error {
	stack, workload, _ := strings.Cut(name, "/")
	switch {
	case a.memory == "":
		return usageError("--node, --port, --host and --github describe a new app, which also needs --memory")
	case stack == "" || workload == "":
		return usageError("a new app needs a name such as STACK/WORKLOAD")
	case a.host != "" && a.port == 0:
		return usageError("--host also needs --port")
	case a.repository == "" && (a.branch != "" || a.directory != "" || a.buildpacks):
		return usageError("--branch, --directory and --buildpacks need --github")
	case a.repository != "":
		return nil
	}
	_, err := os.Stat(filepath.Join(directory, "Dockerfile"))
	if a.buildpacks = errors.Is(err, fs.ErrNotExist); a.buildpacks {
		fmt.Println("There is no Dockerfile, so buildpacks find out how to build the app.")
		return nil
	}
	return err
}

func (a *newApp) workload() map[string]any {
	build := map[string]any{}
	if a.buildpacks {
		build["buildpacks"] = true
	}
	for name, value := range map[string]string{"github": a.repository, "branch": a.branch, "directory": a.directory} {
		if value != "" {
			build[name] = value
		}
	}
	container := map[string]any{"build": build, "memory": a.memory}
	if a.buildpacks && a.port != 0 {
		container["env"] = map[string]any{"PORT": strconv.Itoa(int(a.port))} // most of these apps listen there
	}
	workload := map[string]any{"container": container}
	if a.port != 0 {
		workload["health"] = map[string]any{"tcp": a.port}
	}
	if a.host != "" {
		workload["route"] = map[string]any{"host": a.host, "port": a.port}
	}
	return workload
}

// create applies the manifest of the app. A second run finds the app with the same settings and changes nothing.
func (a *newApp) create(ctx context.Context, c *client, name string) error {
	stack, workload, _ := strings.Cut(name, "/")
	text, err := a.manifest(ctx, c, stack, workload)
	if err != nil {
		return err
	}
	plan, err := read(ctx, c.stacks.Plan, &pb.PlanRequest{Manifest: text})
	if err != nil {
		return err
	}
	for _, planned := range plan.GetStacks()[0].GetWorkloads() {
		if planned.GetName() != workload {
			continue
		}
		switch planned.GetChange() {
		case pb.PlannedChange_PLANNED_CHANGE_NONE:
			return nil
		case pb.PlannedChange_PLANNED_CHANGE_UPDATE:
			return usageError("%s exists with other settings (%s). Deploy it without the flags of a new app, or change it with `fk apply`",
				name, strings.Join(planned.GetFields(), ", "))
		}
	}
	printPlan(plan)
	_, err = c.save(ctx, plan, text, false)
	return err
}

// manifest names only the new app, so the other workloads of the stack stay as they are.
func (a *newApp) manifest(ctx context.Context, c *client, stack, workload string) (string, error) {
	document := map[string]any{"apiVersion": manifest.APIVersion, "kind": manifest.Kind, "name": stack}
	saved, err := read(ctx, c.stacks.Export, &pb.ExportRequest{Name: stack})
	switch connect.CodeOf(err) {
	case connect.CodeNotFound, connect.CodePermissionDenied: // an admin of one node may not learn which stacks exist
	default:
		if err != nil {
			return "", err
		}
		if err := yaml.Unmarshal([]byte(saved.GetManifest()), &document); err != nil {
			return "", fmt.Errorf("read the stack %s: %w", stack, err)
		}
	}
	if a.node != "" {
		document["node"] = a.node
	}
	document["workloads"] = map[string]any{workload: a.workload()}
	text, err := json.Marshal(document) // JSON is also YAML
	return string(text), err
}
