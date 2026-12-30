package tests

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kodykebab/firekeeper/internal/catalog"
	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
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
