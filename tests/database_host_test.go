package tests

import (
	"context"
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/kodykebab/firekeeper/internal/catalog"
	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/model"
	"github.com/kodykebab/firekeeper/internal/runtime"
)

func catalogImage(t *testing.T, name string) string {
	t.Helper()
	apps, err := catalog.Apps()
	if err != nil {
		t.Fatal(err)
	}
	app := apps[slices.IndexFunc(apps, func(app catalog.App) bool { return app.Name == name })]
	draft, err := app.Draft("draft", "arch", "")
	if err != nil {
		t.Fatal(err)
	}
	return draft.Workloads[0].Intent.Container.Image
}

// TestHostDatabase connects real clients with the addresses in their variables.
func TestHostDatabase(t *testing.T) {
	h := newHost(t)
	manifest := "apiVersion: firekeeper/v1\nkind: Stack\nname: " + h.name + "\nnode: arch\nworkloads:\n" +
		"  web: { container: { image: " + catalogImage(t, "postgres") + `, memory: 64Mi, init: true, command: [sh, -c, 'psql "$DATABASE_URL" -tAc "select 6*7" && sleep 1000'] } }` + "\n" +
		"  worker: { container: { image: " + catalogImage(t, "redis") + `, memory: 64Mi, init: true, command: [sh, -c, 'valkey-cli --no-auth-warning -u "$REDIS_URL" ping && sleep 1000'] } }` + "\n"
	plan, _, err := h.applyWith(h.admin, manifest, newDatabase(h.name, "web", pb.Database_DATABASE_POSTGRES), newDatabase(h.name, "worker", pb.Database_DATABASE_REDIS))
	if err != nil || len(plan.GetWorkloads()) != 4 {
		t.Fatalf("the plan is %v, %v", plan, err)
	}
	for name, answer := range map[string]string{"web": "42\n", "worker": "PONG\n"} {
		var output strings.Builder
		h.waitUntil(name+" got an answer from its database", time.Now().Add(3*time.Minute), func() bool {
			output.Reset()
			for _, workload := range h.stack(h.name).GetWorkloads() {
				if instance, found := h.byWorkload()[workload.GetId()]; found && workload.GetName() == name {
					h.runtime.Logs(t.Context(), instance.RuntimeID, false, 100, &output, &output)
				}
			}
			return strings.HasSuffix(output.String(), answer)
		})
		if t.Failed() {
			t.Logf("%s: %s", name, output.String())
		}
		if output.String() != answer {
			t.Errorf("%s needed more than one try: %s", name, output.String())
		}
	}
}

// TestHostTestDatabases creates the same table in each run, so a run that finds data of another one fails.
func TestHostTestDatabases(t *testing.T) {
	h := newHost(t)
	manifest := "apiVersion: firekeeper/v1\nkind: Stack\nname: " + h.name + "\nnode: arch\nworkloads:\n" +
		"  web: { container: { memory: 32Mi, init: true, build: { tests: { image: " + catalogImage(t, "postgres") + ", databases: [postgres, redis], run: [\n" +
		`    'psql "$DATABASE_URL" -v ON_ERROR_STOP=1 -tAc "create table once (id int)" -c "select 6*7"', 'nc -w 3 -z redis 6379', 'echo "$REDIS_URL" | grep -q "@redis:6379/0"'` + "] } } } }\n"
	if _, _, err := h.applyWith(h.admin, manifest, newDatabase(h.name, "web", pb.Database_DATABASE_POSTGRES), newDatabase(h.name, "web", pb.Database_DATABASE_REDIS)); err != nil {
		t.Fatal(err)
	}
	workloads := h.stack(h.name).GetWorkloads()
	id := workloads[slices.IndexFunc(workloads, func(workload *pb.Workload) bool { return workload.GetName() == "web" })].GetId()
	for _, text := range []string{"one", "two"} {
		start := time.Now()
		result, log, err := h.deploy(t.Context(), h.admin, id, "", webSource(t, text, serveWeb))
		if err != nil || !strings.Contains(log, "CREATE TABLE\n42\n") {
			t.Fatalf("%v\n%s", err, log)
		}
		t.Logf("tested and built in %s", time.Since(start).Round(time.Millisecond))
		if state := h.finished(result.GetJobIds()[0], 3*time.Minute); state != pb.JobState_JOB_STATE_SUCCEEDED {
			t.Fatalf("the deploy is %s", state)
		}
		h.wantAnswer(id, text)
	}
}

// TestHostMigration runs pull tests and two updates against a disposable PostgreSQL app.
func TestHostMigration(t *testing.T) {
	socket := runtimeSocket(t)
	t.Parallel()
	c, hub := gitHubCluster(t)
	h := newHostIn(c, socket, "")
	h.connectGitHub()
	if err := h.setCommitStatuses(true); err != nil {
		t.Fatal(err)
	}
	postgres := catalogImage(t, "postgres")
	push := func(head, sql, command string) {
		hub.push(head, map[string]string{
			"app/Dockerfile":  "FROM " + postgres + "\nCOPY migrate.sql /migrate.sql\nCOPY serve /serve\nCMD " + command + "\n",
			"app/serve":       "read request; printf 'HTTP/1.0 200 OK\\r\\nContent-Length: 1\\r\\n\\r\\n" + head + "'\n",
			"app/migrate.sql": sql,
		})
	}
	const serve = `["nc","-lk","-p","80","-e","sh","/serve"]`
	push("a", "create table migrations (version int); insert into migrations values (1);", serve)
	hub.results("a", "queued", "")
	hub.propose(1, "open", "owner/shop", "d")
	hub.propose(2, "open", "fork/shop", "e")
	manifest := "apiVersion: firekeeper/v1\nkind: Stack\nname: " + h.name + "\nnode: arch\nworkloads:\n" + withChecks(`  web:
    container:
      memory: 128Mi
      init: true
      build: {github: owner/shop, branch: main, directory: app,
        tests: {image: `+postgres+`, databases: [postgres], run: ['psql "$DATABASE_URL" -v ON_ERROR_STOP=1 -c "create table migrations (version int)"']},
        before_deploy: {run: [sh, -ec, 'psql "$DATABASE_URL" -v ON_ERROR_STOP=1 -f /migrate.sql']}}
    health: {http: {port: 80, path: /}, interval: 1s}
`, "10m")
	if _, _, err := h.applyWith(h.admin, manifest, newDatabase(h.name, "web", pb.Database_DATABASE_POSTGRES)); err != nil {
		t.Fatal(err)
	}
	var id, database string
	for _, workload := range h.stack(h.name).GetWorkloads() {
		switch workload.GetName() {
		case "web":
			id = workload.GetId()
		case "postgres":
			database = workload.GetId()
		}
	}
	h.waitUntil("only the same-repository pull request passes", time.Now().Add(3*time.Minute), func() bool {
		tests := h.pullTests(id)
		return len(tests) == 1 && tests[0].GetCommit().GetPullRequest() == 1 && tests[0].GetState() == pb.DeployState_DEPLOY_STATE_SUCCEEDED
	})
	if len(h.history(h.admin, id)) != 0 || len(hub.sent("e")) != 0 {
		t.Fatal("built before the check passed or tested the fork")
	}
	hub.results("a", "completed", "success")
	h.waitUntil("the first version", time.Now().Add(3*time.Minute), func() bool {
		if !h.settled(2) {
			return false
		}
		body, err := h.get(t.Context(), id)
		return err == nil && body == "a"
	})
	old := h.byWorkload()[id].RuntimeID
	versions := func() string {
		var output strings.Builder
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		code, err := h.runtime.Exec(ctx, h.byWorkload()[database].RuntimeID, runtime.ExecRequest{
			Command: []string{"psql", "-U", "app", "-Atc", "select version from migrations order by version"},
			Input:   strings.NewReader(""), Output: &output, ErrorOutput: io.Discard,
		})
		if err != nil || code != 0 {
			t.Fatalf("read migrations: exit %d, %v", code, err)
		}
		return output.String()
	}
	// The agent loses the command between its database write and its reply.
	push("b", "insert into migrations values (2); select pg_sleep(10);", serve)
	hub.results("b", "completed", "success")
	h.waitUntil("the second migration", time.Now().Add(3*time.Minute), func() bool {
		return versions() == "1\n2\n"
	})
	h.kill()
	h.start()
	h.waitForNode("arch", pb.Connectivity_CONNECTIVITY_ONLINE)
	h.waitLonger("the uncertain result", func() bool {
		items := h.history(h.admin, id)
		return len(items) == 2 && items[0].GetBeforeDeploy() == "unknown" && len(h.instances()) == 2
	})
	h.wantAnswer(id, "a")
	// A fresh request is safe here because the next migration only appends version 3.
	push("c", "insert into migrations values (3);", `["sh","-c","exit 3"]`)
	hub.results("c", "completed", "success")
	if _, err := h.admin.deploys().BuildCommit(t.Context(), connect.NewRequest(&pb.BuildCommitRequest{Change: change(), WorkloadId: id})); err != nil {
		t.Fatal(err)
	}
	h.waitUntil("the failed rollout", time.Now().Add(3*time.Minute), func() bool {
		return slices.Contains(hub.sent("c"), "failure The new version does not run")
	})
	h.wantAnswer(id, "a")
	items := h.history(h.admin, id)
	if len(items) != 3 || items[0].GetBeforeDeploy() != "succeeded" {
		t.Errorf("unexpected deployment history: %v", items)
	}
	// The runtime can list the stopped replacement after the serving container.
	var running []string
	for _, instance := range h.instances() {
		if instance.WorkloadID == id && instance.State == model.ObservedRunning {
			running = append(running, instance.RuntimeID)
		}
	}
	if !slices.Equal(running, []string{old}) {
		t.Errorf("running containers: %v, want only %s", running, old)
	}
	if got := versions(); got != "1\n2\n3\n" {
		t.Errorf("unexpected migrations: %q", got)
	}
}
