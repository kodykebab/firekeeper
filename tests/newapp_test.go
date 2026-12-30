package tests

import (
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	"github.com/kodykebab/firekeeper/internal/agent"
	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
)

func TestInspectRepository(t *testing.T) {
	t.Parallel()
	c, hub, _ := newGitHub(t)
	hub.push("b", map[string]string{
		"README.md": "x", ".github/ci.yml": "x", "app/Dockerfile": "FROM x\nEXPOSE 3000\n", "app/package.json": `{"dependencies": {"pg": "8"}}`,
		"app/compose.yaml": "services: {}\n", "site/index.html": "x",
	})
	inspect := func(from device, repository, branch, directory string) (*pb.InspectResponse, error) {
		response, err := from.gitHub().Inspect(t.Context(), connect.NewRequest(&pb.InspectRequest{Repository: repository, Branch: branch, Directory: directory}))
		if err != nil {
			return nil, err
		}
		return response.Msg, nil
	}
	_, err := inspect(c.admin, "owner/shop", "", "")
	wantCode(t, "a private repository without a token", err, connect.CodeInvalidArgument)
	if _, err := c.admin.gitHub().Connect(t.Context(), connect.NewRequest(&pb.GitHubServiceConnectRequest{Token: gitHubToken})); err != nil {
		t.Fatal(err)
	}
	found, err := inspect(c.admin, "owner/shop", "main", "app")
	want := &pb.InspectResponse{
		HasDockerfile: true, Port: 3000, MemoryMib: 512, Needs: []*pb.DatabaseNeed{{Database: pb.Database_DATABASE_POSTGRES, File: "package.json"}},
		Compose: &pb.ComposeFile{Name: "compose.yaml", Content: "services: {}\n"},
	}
	if err != nil || !proto.Equal(found, want) {
		t.Errorf("the app is %v, %v", found, err)
	}
	found, err = inspect(c.admin, "owner/shop", "", "")
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(found.Directories)
	if directories := slices.Compact(found.Directories); found.GetHasDockerfile() || found.GetLanguage() != "" || !slices.Equal(directories, []string{"app", "site"}) {
		t.Errorf("the top of the repository is %v", found)
	}
	for what, wrong := range map[string][3]string{
		"a URL": {"https://github.com/owner/shop"}, "a path in the name": {"owner/.."}, "a path outside": {"owner/shop", "", "../other"},
		"no branch": {"owner/shop", "gone"}, "no directory": {"owner/shop", "", "gone"}, "no repository": {"owner/gone"},
	} {
		_, err := inspect(c.admin, wrong[0], wrong[1], wrong[2])
		wantCode(t, what, err, connect.CodeInvalidArgument)
	}
	_, err = inspect(c.deviceWith(pb.Role_ROLE_OPERATOR), "owner/shop", "", "")
	wantCode(t, "an operator", err, connect.CodePermissionDenied)
	hub.set(func() { hub.down = true })
	_, err = inspect(c.admin, "owner/shop", "", "")
	wantCode(t, "GitHub is down", err, connect.CodeUnavailable)
}

func newDatabase(stack, workload string, database pb.Database) *pb.NewDatabase {
	return &pb.NewDatabase{Stack: stack, Workload: workload, Database: database}
}

// applyWith saves a manifest together with new databases.
func (c *cluster) applyWith(from device, text string, databases ...*pb.NewDatabase) (*pb.StackPlan, *pb.ApplyRequest, error) {
	c.Helper()
	planned, err := from.stacks().Plan(c.Context(), connect.NewRequest(&pb.PlanRequest{Manifest: text, Databases: databases}))
	if err != nil {
		return nil, nil, err
	}
	plan := planned.Msg.GetStacks()[0]
	request := &pb.ApplyRequest{Change: change(), Manifest: text, Databases: databases, Revisions: map[string]uint64{plan.GetStack(): plan.GetRevision()}, Nodes: map[string]string{plan.GetStack(): plan.GetNode()}}
	_, err = from.stacks().Apply(c.Context(), connect.NewRequest(request))
	return plan, request, err
}

func (c *cluster) secretNames() (names []string) {
	c.Helper()
	response, err := c.admin.secrets().List(c.Context(), connect.NewRequest(&pb.SecretServiceListRequest{}))
	if err != nil {
		c.Fatal(err)
	}
	for _, secret := range response.Msg.GetSecrets() {
		names = append(names, secret.GetName()+" "+string(rune('0'+secret.GetVersion())))
	}
	return names
}

func TestNewAppWithDatabases(t *testing.T) {
	t.Parallel()
	c := newCluster(t)
	log := c.captureLog()
	containers := c.addNodeWithVolumes("arch")
	postgres, redis := newDatabase("shop", "web", pb.Database_DATABASE_POSTGRES), newDatabase("shop", "web", pb.Database_DATABASE_REDIS)
	// The manifest names no node, as in the form for a new app.
	manifest := strings.Replace(manifestOf("shop", "arch", "web:1"), "node: arch\n", "", 1)
	if _, err := c.admin.stacks().Plan(t.Context(), connect.NewRequest(&pb.PlanRequest{Manifest: manifest, Databases: []*pb.NewDatabase{postgres}})); err != nil {
		t.Fatal(err)
	}
	if names := c.secretNames(); len(names) > 0 {
		t.Errorf("the plan saved %v", names)
	}
	plan, request, err := c.applyWith(c.admin, manifest, postgres, redis)
	if err != nil || len(plan.GetWorkloads()) != 3 {
		t.Fatalf("the plan is %v, %v", plan, err)
	}
	workloads := map[string]*pb.Workload{}
	running := func(names ...string) func() bool {
		return func() bool {
			response, err := c.admin.stacks().Get(t.Context(), connect.NewRequest(&pb.StackServiceGetRequest{Name: "shop"}))
			if err != nil {
				return false
			}
			for _, workload := range response.Msg.GetStack().GetWorkloads() {
				workloads[workload.GetName()] = workload
			}
			return !slices.ContainsFunc(names, func(name string) bool { return len(containers.Of(workloads[name].GetId())) != 1 })
		}
	}
	c.waitFor("both databases run", running("postgres", "redis"))
	ids := map[string]string{}
	for name, workload := range workloads {
		ids[name] = workload.GetId()
	}
	if len(containers.Of(ids["web"])) > 0 {
		t.Error("the app started before its databases were healthy")
	}
	for _, name := range []string{"postgres", "redis"} {
		containers.Serve(ids[name], func(connection net.Conn) { connection.Close() })
	}
	c.waitFor("the app runs", func() bool { return containers.Environment(ids["web"]) != nil })
	password := containers.Environment(ids["postgres"])["POSTGRES_PASSWORD"]
	environment := containers.Environment(ids["web"])
	if len(password) < 20 || environment["DATABASE_URL"] != "postgresql://app:"+password+"@postgres:5432/app?sslmode=disable" {
		t.Errorf("the app got the address %q", environment["DATABASE_URL"])
	}
	if want := "redis://default:" + containers.Environment(ids["redis"])["REDIS_PASSWORD"] + "@redis:6379/0"; environment["REDIS_URL"] != want {
		t.Errorf("the app got the address %q", environment["REDIS_URL"])
	}

	// A lost reply and a second run change nothing.
	secrets := c.secretNames()
	if _, err := c.admin.stacks().Apply(t.Context(), connect.NewRequest(request)); err != nil {
		t.Fatal(err)
	}
	plan, _, err = c.applyWith(c.admin, manifest, postgres, redis)
	if err != nil || slices.ContainsFunc(plan.GetWorkloads(), func(workload *pb.PlannedWorkload) bool {
		return workload.GetChange() == pb.PlannedChange_PLANNED_CHANGE_CREATE || workload.GetChange() == pb.PlannedChange_PLANNED_CHANGE_UPDATE
	}) {
		t.Errorf("the second run plans %v, %v", plan, err)
	}
	if again := c.secretNames(); !slices.Equal(again, secrets) || len(again) != 4 {
		t.Errorf("the secrets changed from %v to %v", secrets, again)
	}

	// A second app of the stack gets the same database.
	worker := strings.Replace(manifest, "  web:", "  worker:", 1)
	if plan, _, err := c.applyWith(c.admin, worker, newDatabase("shop", "worker", pb.Database_DATABASE_POSTGRES)); err != nil || plan.GetWorkloads()[0].GetChange() != pb.PlannedChange_PLANNED_CHANGE_CREATE {
		t.Fatalf("the plan is %v, %v", plan, err)
	}
	if names := c.secretNames(); len(names) != 5 || !slices.Contains(names, "shop-worker-database-url 1") {
		t.Errorf("the secrets are %v", names)
	}

	filepath.WalkDir(c.configuration.Directory, func(path string, entry fs.DirEntry, err error) error {
		if err == nil && !entry.IsDir() {
			if content, _ := os.ReadFile(path); strings.Contains(string(content), password) {
				t.Errorf("%s contains the password", entry.Name())
			}
		}
		return err
	})
	if strings.Contains(log.String(), password) {
		t.Error("the log contains the password")
	}
}

func TestDatabaseForARunningApp(t *testing.T) {
	t.Parallel()
	c := newBackupCluster(t)
	manifest := strings.Replace(manifestOf("shop", "arch", "web:1"), "memory: 64Mi }", "memory: 64Mi, env: { LEVEL: info } }", 1)
	if _, err := c.apply(c.admin, manifest); err != nil {
		t.Fatal(err)
	}
	export := func() string {
		t.Helper()
		response, err := c.admin.stacks().Export(t.Context(), connect.NewRequest(&pb.ExportRequest{Name: "shop"}))
		if err != nil {
			t.Fatal(err)
		}
		return response.Msg.GetManifest()
	}
	database := newDatabase("shop", "web", pb.Database_DATABASE_POSTGRES)
	database.BackupTarget = "gone"
	_, _, err := c.applyWith(c.admin, export(), database)
	wantCode(t, "a target that does not exist", err, connect.CodeInvalidArgument)
	if names := c.secretNames(); len(names) > 0 {
		t.Errorf("a refused change saved %v", names)
	}
	database.BackupTarget = "disk"
	plan, _, err := c.applyWith(c.admin, export(), database)
	if err != nil || !plan.GetChangesBackup() || plan.GetWorkloads()[0].GetChange() != pb.PlannedChange_PLANNED_CHANGE_UPDATE || !slices.Equal(plan.GetWorkloads()[0].GetAddedVariables(), []string{"DATABASE_URL"}) {
		t.Fatalf("the plan is %v, %v", plan, err)
	}
	after := export()
	for _, part := range []string{"LEVEL: info", "secret: shop-web-database-url", "postgres: healthy", "target: disk", "pg_dump", "postgres-data"} {
		if !strings.Contains(after, part) {
			t.Errorf("the stack has no %q:\n%s", part, after)
		}
	}

	// A stack with backups keeps its target.
	redis := newDatabase("shop", "web", pb.Database_DATABASE_REDIS)
	redis.BackupTarget = "gone"
	if plan, _, err := c.applyWith(c.admin, export(), redis); err != nil || plan.GetChangesBackup() {
		t.Errorf("the plan is %v, %v", plan, err)
	}

	for what, wrong := range map[string]struct {
		manifest string
		database *pb.NewDatabase
	}{
		"a variable of the user":     {strings.Replace(manifestOf("a", "arch", "web:1"), "memory: 64Mi }", "memory: 64Mi, env: { DATABASE_URL: mine } }", 1), newDatabase("a", "web", pb.Database_DATABASE_POSTGRES)},
		"another workload postgres":  {strings.Replace(manifestOf("b", "arch", "web:1"), "  web:", "  postgres: { container: { image: web:1, memory: 64Mi } }\n  web:", 1), newDatabase("b", "web", pb.Database_DATABASE_POSTGRES)},
		"a stack that is not there":  {manifestOf("c", "arch", "web:1"), newDatabase("other", "web", pb.Database_DATABASE_POSTGRES)},
		"an app that is not there":   {manifestOf("c", "arch", "web:1"), newDatabase("c", "other", pb.Database_DATABASE_POSTGRES)},
		"a database without a name":  {manifestOf("c", "arch", "web:1"), newDatabase("c", "web", pb.Database_DATABASE_UNSPECIFIED)},
		"another volume of the name": {strings.Replace(manifestOf("d", "arch", "web:1"), "workloads:\n  web:\n    container: { image: web:1, memory: 64Mi }", "volumes: { postgres-data: {} }\nworkloads:\n  web:\n    container: { image: web:1, memory: 64Mi, mounts: [{ volume: postgres-data, path: /data }] }", 1), newDatabase("d", "web", pb.Database_DATABASE_POSTGRES)},
	} {
		_, _, err := c.applyWith(c.admin, wrong.manifest, wrong.database)
		wantCode(t, what, err, connect.CodeInvalidArgument)
	}
	key := newKey(t)
	id, err := enroll(c.cluster, key, c.invite(pb.Role_ROLE_VIEWER, true))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.admin.identities().Grant(t.Context(), connect.NewRequest(&pb.GrantRequest{Change: change(), DeviceId: id, Grant: &pb.GrantEntry{Role: pb.Role_ROLE_ADMIN, Stack: "shop"}})); err != nil {
		t.Fatal(err)
	}
	_, _, err = c.applyWith(c.device(key), export(), database)
	wantCode(t, "an admin of the stack", err, connect.CodePermissionDenied)
}

func TestNewAppCommand(t *testing.T) {
	t.Parallel()
	c := newCluster(t)
	c.addNode("arch", keepsImages(t.TempDir()), func(options *agent.Options) {
		options.VolumeDirectory = t.TempDir()
		options.Filesystem = func(string) (string, error) { return testFilesystem, nil }
	})
	c.waitForNode("arch", pb.Connectivity_CONNECTIVITY_ONLINE)
	line, source := c.commandLine(pb.Role_ROLE_ADMIN), t.TempDir()
	for name, content := range map[string]string{"Dockerfile": "FROM x\nEXPOSE 3000\n", "package.json": `{"dependencies": {"pg": "8", "ioredis": "5"}}`} {
		if err := os.WriteFile(filepath.Join(source, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	run := func(succeeds bool, wants []string, arguments ...string) {
		t.Helper()
		output, err := line.command(arguments...).CombinedOutput()
		if (err == nil) != succeeds {
			t.Errorf("%q: %v, %s", arguments, err, output)
		}
		for _, want := range wants {
			if !strings.Contains(string(output), want) {
				t.Errorf("%q does not say %q: %s", arguments, want, output)
			}
		}
	}
	run(false, []string{"also needs --memory"}, "deploy", "shop/web", source, "--database", "postgres")
	run(false, []string{`there is no database "mongo"`}, "deploy", "shop/web", source, "--memory", "64Mi", "--database", "mongo")
	run(false, []string{"belong together"}, "deploy", "shop/web", source, "--memory", "64Mi", "--test", "npm test")
	run(false, []string{"need --database"}, "deploy", "shop/web", source, "--memory", "64Mi", "--no-backup")
	// Nothing answers on the port of the app, so only the saved stack matters.
	deploy := []string{"deploy", "shop/web", source, "--memory", "64Mi", "--database", "postgres", "--test-image", "node:26", "--test", "npm ci", "--test", "npm test -- a,b", "--timeout", "1s"}
	run(false, []string{"names the port 3000", "fk database add shop/web redis", "no backup target", "create   postgres"}, deploy...)
	run(true, []string{"already has this image"}, deploy...)
	run(true, []string{"create   redis", "adds the variables REDIS_URL"}, "database", "add", "shop/web", "redis", "--no-backup", "--yes")
	run(true, []string{"Nothing to change"}, "database", "add", "shop/web", "redis", "--no-backup", "--yes")
	exported, err := c.admin.stacks().Export(t.Context(), connect.NewRequest(&pb.ExportRequest{Name: "shop"}))
	if err != nil {
		t.Fatal(err)
	}
	for _, part := range []string{"tcp: 3000", "image: docker.io/library/node:26", "- npm test -- a,b", "databases:\n            - postgres\n", "secret: shop-web-database-url", "secret: shop-web-redis-url", "secret: shop-postgres-password"} {
		if !strings.Contains(exported.Msg.GetManifest(), part) {
			t.Errorf("the stack has no %q:\n%s", part, exported.Msg.GetManifest())
		}
	}
}
