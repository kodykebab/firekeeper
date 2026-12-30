package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"connectrpc.com/connect"
	"github.com/spf13/cobra"
	"go.yaml.in/yaml/v3"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/manifest"
	"github.com/kodykebab/firekeeper/internal/source"
)

// functionsPort is where functions answer without --port.
const functionsPort = 8080

// newApp describes an app that has no manifest yet.
type newApp struct {
	memory, node, host string
	port               uint16
	// buildpacks replace a missing Dockerfile.
	buildpacks bool
	// functions means that each file answers at an address of its own.
	functions bool
	// repository is on GitHub. It is empty for a source on this computer.
	repository, branch, directory string
	workflows, statuses           []string
	gitHubTimeout                 string
	beforeDeploy, commandTimeout  string
	commandArgs                   []string
	testImage                     string
	tests                         []string
	databases                     databaseOptions
}

func (a *newApp) register(command *cobra.Command) {
	command.Flags().StringVar(&a.memory, "memory", "", "create the app, with this memory limit, such as 256Mi")
	command.Flags().StringVar(&a.node, "node", "", "node that runs the new app (default: Firekeeper chooses one, and an existing stack keeps its node)")
	command.Flags().Uint16Var(&a.port, "port", 0, "port of the new app, for its health check")
	command.Flags().StringVar(&a.host, "host", "", "address of the new app for the browser, such as shop.local")
	command.Flags().StringVar(&a.repository, "github", "", "repository of the new app, such as owner/name. Firekeeper deploys each new commit")
	command.Flags().StringVar(&a.branch, "branch", "", "branch of the repository (default: its default branch)")
	command.Flags().StringVar(&a.directory, "directory", "", "directory of the app in the repository")
	command.Flags().BoolVar(&a.buildpacks, "buildpacks", false, "build the repository without a Dockerfile, also when it has one")
	command.Flags().BoolVar(&a.functions, "functions", false, "run each JavaScript or TypeScript file of the directory as a function")
	command.Flags().StringArrayVar(&a.workflows, "wait-workflow", nil, "GitHub workflow file that must pass, such as ci.yml. Repeat for more workflows")
	command.Flags().StringArrayVar(&a.statuses, "wait-status", nil, "GitHub commit status that must pass. Repeat for more statuses")
	command.Flags().StringVar(&a.gitHubTimeout, "github-timeout", "", "how long to wait for the GitHub results (default 1h)")
	command.Flags().StringVar(&a.beforeDeploy, "before-deploy", "", "executable to run in the new image before switching versions")
	command.Flags().StringArrayVar(&a.commandArgs, "before-deploy-arg", nil, "argument of the pre-deploy command. Repeat for more arguments")
	command.Flags().StringVar(&a.commandTimeout, "before-deploy-timeout", "", "time limit of the pre-deploy command (default 10m)")
	command.Flags().StringVar(&a.testImage, "test-image", "", "image that runs the tests of the new app, such as node:26")
	command.Flags().StringArrayVar(&a.tests, "test", nil, "command that must succeed before each build, such as \"npm test\". Repeat it for more commands")
	command.Flags().StringSliceVar(&a.databases.names, "database", nil, "create a database for the app: postgres or redis. The tests of the app get an empty copy")
	a.databases.registerBackup(command)
}

func (a *newApp) check(name string) error {
	stack, workload, _ := strings.Cut(name, "/")
	switch {
	case a.memory == "":
		return usageError("--node, --port, --host, --github, --test and --database describe a new app, which also needs --memory")
	case stack == "" || workload == "":
		return usageError("a new app needs a name such as STACK/WORKLOAD")
	case a.host != "" && a.port == 0:
		return usageError("--host also needs --port")
	case a.functions && a.buildpacks:
		return usageError("set either --functions or --buildpacks")
	case (a.testImage == "") != (len(a.tests) == 0):
		return usageError("--test and --test-image belong together")
	case a.beforeDeploy == "" && (len(a.commandArgs) > 0 || a.commandTimeout != ""):
		return usageError("--before-deploy-arg and --before-deploy-timeout need --before-deploy")
	case a.gitHubTimeout != "" && len(a.workflows)+len(a.statuses) == 0:
		return usageError("--github-timeout needs --wait-workflow or --wait-status")
	case a.repository == "" && len(a.workflows)+len(a.statuses) > 0:
		return usageError("--wait-workflow and --wait-status need --github")
	case a.repository == "" && (a.branch != "" || a.directory != "" || a.buildpacks):
		return usageError("--branch, --directory and --buildpacks need --github")
	}
	return a.databases.check()
}

// inspect fills in what the user left out.
func (a *newApp) inspect(ctx context.Context, c *client, name, directory string) error {
	found := &pb.InspectResponse{}
	if a.repository == "" {
		local, err := inspectDirectory(directory)
		if err != nil {
			return err
		}
		found = local
	} else {
		var err error
		if found, err = read(ctx, c.github.Inspect, &pb.InspectRequest{Repository: a.repository, Branch: a.branch, Directory: a.directory}); err != nil {
			return err
		}
		if len(found.GetDirectories()) > 0 && !a.buildpacks && !a.functions {
			return usageError("there is nothing to build here. Choose the directory of the app with --directory: %s", strings.Join(found.GetDirectories(), ", "))
		}
	}
	if found.GetFunctions() && !a.buildpacks && !a.functions {
		a.functions = true
		fmt.Println("There is no Dockerfile, so each JavaScript or TypeScript file becomes a function.")
	}
	if a.functions && a.port == 0 {
		a.port = functionsPort
	}
	if !found.GetHasDockerfile() && !a.buildpacks && !a.functions {
		a.buildpacks = true
		fmt.Println("There is no Dockerfile, so buildpacks find out how to build the app.")
	}
	if !a.buildpacks && !a.functions && a.port == 0 && found.GetPort() != 0 {
		a.port = uint16(found.GetPort())
		fmt.Printf("The Dockerfile names the port %d. The new version counts as healthy when this port answers.\n", a.port)
	}
	for _, need := range found.GetNeeds() {
		if database := databaseName(need.GetDatabase()); !slices.Contains(a.databases.names, database) {
			fmt.Printf("%s has a client for %s. To create this database, run: fk database add %s %s\n", need.GetFile(), databaseTitles[need.GetDatabase()], name, database)
		}
	}
	return nil
}

func inspectDirectory(directory string) (*pb.InspectResponse, error) {
	entries, err := os.ReadDir(directory)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, entry := range entries {
		if !entry.IsDir() {
			names = append(names, entry.Name())
		}
	}
	found, err := source.Inspect(names, func(name string) ([]byte, error) { return os.ReadFile(filepath.Join(directory, name)) })
	if err != nil {
		return nil, err
	}
	response := &pb.InspectResponse{HasDockerfile: found.Dockerfile, Functions: found.Functions, Port: uint32(found.Port)}
	for _, need := range found.Needs {
		response.Needs = append(response.Needs, &pb.DatabaseNeed{Database: databaseNamed(string(need.Database)), File: need.File})
	}
	return response, nil
}

func (a *newApp) workload() map[string]any {
	build := map[string]any{}
	if a.buildpacks {
		build["buildpacks"] = true
	}
	if a.functions {
		build["functions"] = true
	}
	for name, value := range map[string]string{"github": a.repository, "branch": a.branch, "directory": a.directory} {
		if value != "" {
			build[name] = value
		}
	}
	if a.beforeDeploy != "" {
		command := map[string]any{"run": append([]string{a.beforeDeploy}, a.commandArgs...)}
		if a.commandTimeout != "" {
			command["timeout"] = a.commandTimeout
		}
		build["before_deploy"] = command
	}
	if len(a.workflows)+len(a.statuses) > 0 {
		checks := map[string]any{}
		if len(a.workflows) > 0 {
			checks["workflows"] = a.workflows
		}
		if len(a.statuses) > 0 {
			checks["statuses"] = a.statuses
		}
		if a.gitHubTimeout != "" {
			checks["timeout"] = a.gitHubTimeout
		}
		build["wait_for"] = checks
	}
	if len(a.tests) > 0 {
		tests := map[string]any{"image": a.testImage, "run": a.tests}
		var databases []string // their workloads have the same names
		for _, name := range a.databases.names {
			databases = append(databases, databaseName(databaseNamed(name)))
		}
		if len(databases) > 0 {
			tests["databases"] = databases
		}
		build["tests"] = tests
	}
	container := map[string]any{"build": build, "memory": a.memory}
	if (a.buildpacks || a.functions) && a.port != 0 {
		container["env"] = map[string]any{"PORT": strconv.Itoa(int(a.port))} // most of these apps listen there
	}
	workload := map[string]any{"container": container}
	if a.port != 0 {
		workload["health"] = map[string]any{"tcp": a.port}
	}
	if a.functions {
		workload["idle"] = map[string]any{"freeze_after": "5m", "stop_after": "1h"}
	}
	if a.host != "" {
		workload["route"] = map[string]any{"host": a.host, "port": a.port}
	}
	return workload
}

// create applies the manifest of the app. A second run finds the app with the same settings and changes nothing.
func (a *newApp) create(ctx context.Context, c *client, name, directory string) error {
	stack, workload, _ := strings.Cut(name, "/")
	if err := a.inspect(ctx, c, name, directory); err != nil {
		return err
	}
	databases, err := a.databases.forApp(ctx, c, stack, workload)
	if err != nil {
		return err
	}
	text, err := a.manifest(ctx, c, stack, workload)
	if err != nil {
		return err
	}
	plan, err := read(ctx, c.stacks.Plan, &pb.PlanRequest{Manifest: text, Databases: databases})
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
	_, err = c.save(ctx, plan, text, false, databases...)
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
