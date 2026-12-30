package manifest

import (
	"bytes"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"go.yaml.in/yaml/v3"

	"github.com/kodykebab/firekeeper/internal/model"
)

func readExample(t *testing.T) string {
	t.Helper()
	content, err := os.ReadFile("testdata/notes.yaml")
	if err != nil {
		t.Fatal(err)
	}
	return string(content)
}

func schemaError(t *testing.T, text string) error {
	t.Helper()
	schema, err := jsonschema.UnmarshalJSON(bytes.NewReader(Schema))
	if err != nil {
		t.Fatal(err)
	}
	compiler := jsonschema.NewCompiler()
	if err := compiler.AddResource("stack.json", schema); err != nil {
		t.Fatal(err)
	}
	compiled, err := compiler.Compile("stack.json")
	if err != nil {
		t.Fatal(err)
	}
	var document any
	if err := yaml.Unmarshal([]byte(text), &document); err != nil {
		return err
	}
	return compiled.Validate(document)
}

func TestExampleOfTheSpec(t *testing.T) {
	text := readExample(t)
	stacks, err := Parse(strings.NewReader(text))
	if err != nil {
		t.Fatal(err)
	}
	if err := schemaError(t, text); err != nil {
		t.Errorf("the schema rejects the example: %v", err)
	}
	stack := stacks[0]
	database, devbox, web := stack.Workloads[0].Intent, stack.Workloads[1].Intent, stack.Workloads[2].Intent
	if database.Container.MemoryBytes != 512<<20 || database.Container.Environment["POSTGRES_PASSWORD"].Secret != "notes-db-password" {
		t.Errorf("db: %+v", database.Container)
	}
	if time.Duration(devbox.StopTimeout) != 2*time.Minute || devbox.SSH.User != "dev" {
		t.Errorf("devbox: %+v", devbox)
	}
	if web.DependsOn["db"] != model.ConditionHealthy || !web.RestartOnUnhealthy || web.Container.Ports[0].LAN {
		t.Errorf("web: %+v", web)
	}
}

func TestExportGivesTheSameStack(t *testing.T) {
	stacks, err := Parse(strings.NewReader(strings.NewReplacer(
		"      memory: 512Mi\n", "      memory: 512Mi\n      lan: true\n",
		"    health: { tcp: 5432 }\n", "    health: { tcp: 5432 }\n    idle: { freeze_after: 10m }\n    route: { host: notes-db.local, port: 5432 }\n    calls: [{ path: /cleanup, schedule: \"@daily\" }, { path: /report, schedule: \"30 3 * * *\", port: 9000, timeout: 1m }]\n    backup: { dump: [pg_dump, app] }\n",
		"workloads:\n", "workloads:\n  shop:\n    container: { build: { buildpacks: true, env: { BP_NODE_VERSION: \"22\" }, tests: { image: node:26, run: [npm ci, npm test], env: { CI: true }, databases: [db] }, github: mira/shop, branch: main, directory: apps/web, before_deploy: { run: [npm, run, migrate], timeout: 5m }, wait_for: { workflows: [ci.yml], statuses: [lint], timeout: 45m } }, memory: 64Mi }\n  report:\n    container: { image: example/report, memory: 64Mi }\n    depends_on: { db: healthy }\n    task: { schedule: \"30 3 * * 1-5\", timeout: 10m }\n  tools:\n    container: { build: { functions: true }, memory: 64Mi }\n",
		"  devbox:\n", "  lab:\n    vm: { image: debian-13, memory: 1Gi, disk: 8Gi, keys: [\"ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIPnFGdxqDiLJgyxCmtnsiHSRGBV2pN1XX35EYnXaI15J me@laptop\"] }\n    ssh: { user: me }\n  devbox:\n",
		"node: arch\n", "node: arch\nlinks: { shop-db: { workload: shop/postgres, port: 5432 } }\nbackup: { target: nas, at: \"04:30\", exclude: [notes-db], keep: { daily: 2, weekly: 0, monthly: 1 }, freeze_limit: 5m, check: false }\n",
	).Replace(readExample(t))))
	if err != nil {
		t.Fatal(err)
	}
	text, err := Export(stacks[0])
	if err != nil {
		t.Fatal(err)
	}
	again, err := Parse(bytes.NewReader(text))
	if err != nil {
		t.Fatalf("%v\n%s", err, text)
	}
	if idle := stacks[0].Workloads[0].Intent.FreezeAfter; time.Duration(idle) != 10*time.Minute {
		t.Errorf("freeze after %v", time.Duration(idle))
	}
	if route := stacks[0].Workloads[0].Intent.Route; route == nil || *route != (model.Route{Host: "notes-db.local", Port: 5432}) {
		t.Errorf("route %v", route)
	}
	if calls, want := stacks[0].Workloads[0].Intent.Calls, []model.Call{
		{Path: "/cleanup", Port: 5432, Schedule: "@daily", Timeout: model.Duration(5 * time.Minute)}, {Path: "/report", Port: 9000, Schedule: "30 3 * * *", Timeout: model.Duration(time.Minute)},
	}; !reflect.DeepEqual(calls, want) {
		t.Errorf("calls %+v", calls)
	}
	if policy, want := stacks[0].Backup, (&model.BackupPolicy{
		Target: "nas", At: "04:30", Exclude: []string{"notes-db"}, Keep: model.Keep{Daily: 2, Monthly: 1}, FreezeLimit: model.Duration(5 * time.Minute), SkipCheck: true,
		Dumps: map[string][]string{"db": {"pg_dump", "app"}},
	}); !reflect.DeepEqual(policy, want) {
		t.Errorf("backup %+v", policy)
	}
	if stacks[0].Workloads[0].Intent.Isolated() {
		t.Error("lan: true does not count")
	}
	if !reflect.DeepEqual(stacks, again) {
		t.Errorf("the export changed the stack:\n%s", text)
	}
	if err := schemaError(t, string(text)); err != nil {
		t.Errorf("the schema rejects the export: %v", err)
	}
}

// TestRejected changes the example in one place each time. The schema cannot find every error.
func TestRejected(t *testing.T) {
	const onlyParser = true
	for _, test := range []struct {
		name, old, new, message string
		onlyParser              bool
	}{
		{"unknown key", "      memory: 512Mi\n", "      memory: 512Mi\n      privileged: true\n", "line 14: field privileged not found", false},
		{"duplicate key", "node: arch\n", "node: arch\nnode: other\n", "line 5: mapping key \"node\" already defined", false},
		{"size without a unit", "512Mi", "512", "line 13: \"512\" is not a size", false},
		{"no memory", "      memory: 512Mi\n", "", "container.memory is required", false},
		{"bad duration", "120s", "120", "\"120\" is not a duration", false},
		{"two secret keys", "{ secret: notes-db-password }", "{ secret: a, value: b }", "use a text or { secret: NAME }", false},
		{"no node for a directory", "node: arch\n", "", "node is required, because the volume notes-db names a directory", onlyParser},
		{"undeclared volume", "volume: notes-db,", "volume: other,", "volume \"other\" is not declared", onlyParser},
		{"mount outside a volume", "{ volume: notes-db, path:", "{ path:", "set either volume or secret", false},
		{"unknown dependency", "{ db: healthy }", "{ cache: healthy }", "\"cache\" is not in this stack", onlyParser},
		{"link with the name of a workload", "node: arch\n", "node: arch\nlinks: { db: { workload: shop/postgres, port: 5432 } }\n", "a workload of this stack has the same name", onlyParser},
		{"link to the same stack", "node: arch\n", "node: arch\nlinks: { other: { workload: notes/db, port: 5432 } }\n", "without a link", onlyParser},
		{"link without a port", "node: arch\n", "node: arch\nlinks: { other: { workload: shop/db } }\n", "port is required", false},
		{"link without a stack", "node: arch\n", "node: arch\nlinks: { other: { workload: postgres, port: 5432 } }\n", "must be STACK/WORKLOAD", false},
		{"both ways to build", "image: docker.io/library/postgres:17", "build: { dockerfile: a, buildpacks: true }", "only one of dockerfile, buildpacks and functions", onlyParser},
		{"functions and buildpacks", "image: docker.io/library/postgres:17", "build: { functions: true, buildpacks: true }", "only one of", false},
		{"build settings for a Dockerfile", "image: docker.io/library/postgres:17", "build: { env: { A: b } }", "needs buildpacks: true", false},
		{"build setting with a path", "image: docker.io/library/postgres:17", "build: { buildpacks: true, env: { ../A: b } }", "not a valid name", false},
		{"secret in a build", "image: docker.io/library/postgres:17", "build: { buildpacks: true, env: { A: { secret: b } } }", "cannot be a secret", false},
		{"tests without a command", "image: docker.io/library/postgres:17", "build: { tests: { image: node:26, run: [] } }", "at least one command", false},
		{"tests with an empty command", "image: docker.io/library/postgres:17", "build: { tests: { image: node:26, run: [\" \"] } }", "none can be empty", false},
		{"tests with a database twice", "image: docker.io/library/postgres:17", "build: { tests: { image: node:26, run: [npm test], databases: [db, db] } }", "databases", false},
		{"tests without an image", "image: docker.io/library/postgres:17", "build: { tests: { run: [npm test] } }", "build.tests.image", false},
		{"secret in the tests", "image: docker.io/library/postgres:17", "build: { tests: { image: node:26, run: [npm test], env: { A: { secret: b } } } }", "cannot be a secret", false},
		{"repository with a URL", "image: docker.io/library/postgres:17", "build: { github: https://github.com/mira/shop }", "a name such as owner/repository", false},
		{"missing deploy command", "image: docker.io/library/postgres:17", "build: { before_deploy: { run: [] } }", "needs an executable", false},
		{"empty executable", "image: docker.io/library/postgres:17", "build: { before_deploy: { run: [' '] } }", "needs an executable", onlyParser},
		{"bad command timeout", "image: docker.io/library/postgres:17", "build: { before_deploy: { run: [migrate], timeout: 0s } }", "duration", onlyParser},
		{"checks without github", "image: docker.io/library/postgres:17", "build: { wait_for: { workflows: [ci.yml] } }", "needs github", false},
		{"empty checks", "image: docker.io/library/postgres:17", "build: { github: mira/shop, wait_for: { timeout: 5m } }", "at least one", false},
		{"workflow path", "image: docker.io/library/postgres:17", "build: { github: mira/shop, wait_for: { workflows: [../ci.yml] } }", "workflow file", false},
		{"own status", "image: docker.io/library/postgres:17", "build: { github: mira/shop, wait_for: { statuses: [Firekeeper/shop/web] } }", "cannot wait", onlyParser},
		{"duplicate status", "image: docker.io/library/postgres:17", "build: { github: mira/shop, wait_for: { statuses: [lint, Lint] } }", "twice", onlyParser},
		{"zero timeout", "image: docker.io/library/postgres:17", "build: { github: mira/shop, wait_for: { workflows: [ci.yml], timeout: 0s } }", "duration", onlyParser},
		{"branch without a repository", "image: docker.io/library/postgres:17", "build: { branch: main }", "need github", false},
		{"directory outside the repository", "image: docker.io/library/postgres:17", "build: { github: mira/shop, directory: ../a }", "clean path", onlyParser},
		{"branch and pull request", "image: docker.io/library/postgres:17", "build: { github: mira/shop, branch: main, pull_request: 3 }", "either branch or", false},
		{"replacement on a named node", "node: arch\n", "node: arch\nreplace_on_unreachable: true\n", "leave out node", onlyParser},
		{"previews without a repository", "node: arch\n", "node: arch\npreviews: 2\n", "previews need an app with build and github", onlyParser},
		{"healthy without a check", "    health: { tcp: 5432 }\n", "", "db has no health check", onlyParser},
		{"cycle", "    health: { tcp: 5432 }\n", "    health: { tcp: 5432 }\n    depends_on: { web: started }\n", "cycle: db -> web -> db", onlyParser},
		{"container and vm", "    vm:\n", "    container: { image: a, memory: 1Mi }\n    vm:\n", "set either container or vm", false},
		{"restart for a vm", "    stop_timeout: 120s", "    health: { tcp: 22 }\n    on_unhealthy: restart", "needs a container", onlyParser},
		{"public bind", "bind: loopback", "bind: 0.0.0.0", "bind must be loopback or lan", false},
		{"unclean directory", "/srv/firekeeper/notes-db", "/srv/../etc", "clean absolute path", onlyParser},
		{"settings of an existing vm", "    vm:\n", "    vm:\n      memory: 1Gi\n", "an existing VM keeps its own settings", false},
		{"new vm without a user", "    stop_timeout: 120s", "  lab:\n    vm: { image: debian-13, memory: 1Gi, disk: 8Gi, keys: [\"ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIPnFGdxqDiLJgyxCmtnsiHSRGBV2pN1XX35EYnXaI15J me@laptop\"] }", "needs ssh.user", onlyParser},
		{"new vm with a wrong key", "    stop_timeout: 120s", "  lab:\n    vm: { image: debian-13, memory: 1Gi, disk: 8Gi, keys: [secret] }\n    ssh: { user: me }", "public SSH keys", onlyParser},
		{"new vm from an unknown image", "    stop_timeout: 120s", "  lab:\n    vm: { image: debian, memory: 1Gi, disk: 8Gi, keys: [\"ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIPnFGdxqDiLJgyxCmtnsiHSRGBV2pN1XX35EYnXaI15J me@laptop\"] }\n    ssh: { user: me }", "must be a URL, or one of", onlyParser},
		{"new vm without tls", "    stop_timeout: 120s", "  lab:\n    vm: { image: \"http://nas.local/a.qcow2\", memory: 1Gi, disk: 8Gi, keys: [\"ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIPnFGdxqDiLJgyxCmtnsiHSRGBV2pN1XX35EYnXaI15J me@laptop\"] }\n    ssh: { user: me }", "needs vm.sha256", onlyParser},
		{"idle vm", "    stop_timeout: 120s", "    idle: { freeze_after: 10m }", "idle needs a container", onlyParser},
		{"idle with a port", "    on_unhealthy: restart", "    idle: { freeze_after: 10m }", "idle does not work with container.ports", onlyParser},
		{"idle for a moment", "    health: { tcp: 5432 }\n", "    health: { tcp: 5432 }\n    idle: { freeze_after: 1s }\n", "must be at least 10s", onlyParser},
		{"idle without a time", "    health: { tcp: 5432 }\n", "    health: { tcp: 5432 }\n    idle: {}\n", "must be at least 10s", false},
		{"route without a dot", "    stop_timeout: 120s", "    route: { host: notes, port: 80 }", "route.host must be a name with a dot", false},
		{"route with an address", "    stop_timeout: 120s", "    route: { host: 192.168.1.20, port: 80 }", "route.host must be a name with a dot", false},
		{"route with two parts", "    stop_timeout: 120s", "    route: { host: a.notes.local, port: 80 }", "only one part before .local", onlyParser},
		{"route without a port", "    stop_timeout: 120s", "    route: { host: notes.local }", "route.port is required", false},
		{"backup without a target", "node: arch\n", "node: arch\nbackup: { at: \"04:30\" }\n", "backup.target", false},
		{"backup at a wrong time", "node: arch\n", "node: arch\nbackup: { target: nas, at: \"4:30\" }\n", "is not a time such as 03:00", false},
		{"backup without an unknown volume", "node: arch\n", "node: arch\nbackup: { target: nas, exclude: [other] }\n", "not a declared volume", onlyParser},
		{"dump without a target", "    health: { tcp: 5432 }\n", "    health: { tcp: 5432 }\n    backup: { dump: [pg_dump] }\n", "the stack needs `backup` with a target", onlyParser},
		{"empty dump", "    health: { tcp: 5432 }\n", "    health: { tcp: 5432 }\n    backup: { dump: [] }\n", "backup", false},
		{"task that is a vm", "    stop_timeout: 120s", "    task: {}", "a task is a container", onlyParser},
		{"task with a check", "    health: { tcp: 5432 }\n", "    health: { tcp: 5432 }\n    task: {}\n", "a task is a container without", onlyParser},
		{"task with an interval", "    health: { tcp: 5432 }\n", "    task: { schedule: \"@every 5m\" }\n", "cron expression with five fields", onlyParser},
		{"task on a day that never comes", "    health: { tcp: 5432 }\n", "    task: { schedule: \"0 3 30 2 *\" }\n", "a day that does not exist", onlyParser},
		{"task as a dependency", "    health: { tcp: 5432 }\n", "    task: { schedule: \"@daily\" }\n", "db is a task", onlyParser},
		{"call without a port", "    health: { tcp: 5432 }\n", "    health: { tcp: 5432 }\n    calls: [{ path: /a, schedule: \"@daily\" }]\n", "needs a port, because the workload has no route", onlyParser},
		{"call without a schedule", "    health: { tcp: 5432 }\n", "    health: { tcp: 5432 }\n    calls: [{ path: /a, port: 80 }]\n", "needs a schedule", false},
		{"call with a query", "    health: { tcp: 5432 }\n", "    health: { tcp: 5432 }\n    calls: [{ path: \"/a?key=1\", port: 80, schedule: \"@daily\" }]\n", "have no query", false},
		{"call to another host", "    health: { tcp: 5432 }\n", "    health: { tcp: 5432 }\n    calls: [{ path: //other/a, port: 80, schedule: \"@daily\" }]\n", "start with one /", onlyParser},
		{"call with an interval", "    health: { tcp: 5432 }\n", "    health: { tcp: 5432 }\n    calls: [{ path: /a, port: 80, schedule: \"@every 5m\" }]\n", "cron expression with five fields", onlyParser},
		{"same call twice", "    health: { tcp: 5432 }\n", "    health: { tcp: 5432 }\n    calls: [{ path: /a, port: 80, schedule: \"@daily\" }, { path: /a, port: 81, schedule: \"@daily\" }]\n", "is listed twice", onlyParser},
		{"task with a call", "    health: { tcp: 5432 }\n", "    task: {}\n    calls: [{ path: /a, port: 80, schedule: \"@daily\" }]\n", "a task is a container without", onlyParser},
		{"wrong version", "firekeeper/v1", "firekeeper/v2", "apiVersion must be", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			text := strings.Replace(readExample(t), test.old, test.new, 1)
			if text == readExample(t) {
				t.Fatal("the test did not change the example")
			}
			_, err := Parse(strings.NewReader(text))
			if err == nil || !strings.Contains(err.Error(), test.message) {
				t.Errorf("got %v, want %q", err, test.message)
			}
			if !test.onlyParser && schemaError(t, text) == nil {
				t.Error("the schema accepts it")
			}
		})
	}
}

func TestImageNamesAreComplete(t *testing.T) {
	text := strings.Replace(readExample(t), "docker.io/library/postgres:17", "postgres", 1)
	stacks, err := Parse(strings.NewReader(text))
	if err != nil {
		t.Fatal(err)
	}
	if image := stacks[0].Workloads[0].Intent.Container.Image; image != "docker.io/library/postgres:latest" {
		t.Errorf("got %s", image)
	}
}

func FuzzParse(f *testing.F) {
	content, err := os.ReadFile("testdata/notes.yaml")
	if err != nil {
		f.Fatal(err)
	}
	f.Add(content)
	f.Fuzz(func(t *testing.T, content []byte) {
		stacks, err := Parse(bytes.NewReader(content))
		if err != nil {
			return
		}
		for _, stack := range stacks {
			if _, err := Export(stack); err != nil {
				t.Fatal(err)
			}
		}
	})
}

func TestReplacementNeedsNoData(t *testing.T) {
	const web = "apiVersion: firekeeper/v1\nkind: Stack\nname: web\nreplace_on_unreachable: true\n"
	const container = "workloads:\n  web:\n    container: { image: web, memory: 64Mi"
	for text, problem := range map[string]string{
		container + " }\n": "",
		"volumes: { data: {} }\n" + container + ", mounts: [{ volume: data, path: /data }] }\n":                                                                                                                     "no volumes",
		"workloads:\n  web:\n    vm: { image: debian-13, memory: 1Gi, disk: 8Gi, keys: [\"ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIPnFGdxqDiLJgyxCmtnsiHSRGBV2pN1XX35EYnXaI15J me@laptop\"] }\n    ssh: { user: me }\n": "cannot run twice",
	} {
		stacks, err := Parse(strings.NewReader(web + text))
		if problem != "" {
			if err == nil || !strings.Contains(err.Error(), problem) {
				t.Errorf("%s: %v", text, err)
			}
			continue
		}
		if err != nil || !stacks[0].ReplaceOnUnreachable {
			t.Fatalf("%v, %v", stacks, err)
		}
		if exported, err := Export(stacks[0]); err != nil || !strings.Contains(string(exported), "replace_on_unreachable: true") {
			t.Errorf("export: %v\n%s", err, exported)
		}
	}
}

func TestPreviewsNeedOneRepository(t *testing.T) {
	const shop = "apiVersion: firekeeper/v1\nkind: Stack\nname: shop\npreviews: 3\nworkloads:\n  web:\n    container: { build: { github: mira/shop }, memory: 64Mi }\n  other:\n    "
	for _, test := range []struct{ workload, problem string }{
		{"container: { build: { github: mira/shop, directory: jobs }, memory: 64Mi }", ""},
		{"container: { image: redis, memory: 64Mi }", ""},
		{"container: { build: {}, memory: 64Mi }", "the same github"},
		{"container: { build: { github: mira/api }, memory: 64Mi }", "the same github"},
		{"container: { build: { github: mira/shop, pull_request: 4 }, memory: 64Mi }", "the same github"},
		{"vm: { image: debian-13, memory: 1Gi, disk: 8Gi, keys: [\"ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIPnFGdxqDiLJgyxCmtnsiHSRGBV2pN1XX35EYnXaI15J me@laptop\"] }\n    ssh: { user: me }", "cannot run twice"},
	} {
		stacks, err := Parse(strings.NewReader(shop + test.workload + "\n"))
		if test.problem != "" {
			if err == nil || !strings.Contains(err.Error(), test.problem) {
				t.Errorf("%s: %v", test.workload, err)
			}
			continue
		}
		if err != nil {
			t.Errorf("%s: %v", test.workload, err)
			continue
		}
		exported, err := Export(stacks[0])
		if err != nil || !strings.Contains(string(exported), "previews: 3") {
			t.Errorf("export: %v\n%s", err, exported)
		}
	}
}
