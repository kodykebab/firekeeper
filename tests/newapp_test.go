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

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
)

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
