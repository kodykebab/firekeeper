package tests

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kodykebab/firekeeper/internal/catalog"
	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
)

// TestHostDatabase connects real clients with the addresses in their variables.
func TestHostDatabase(t *testing.T) {
	h := newHost(t)
	image := func(name string) string {
		apps, err := catalog.Apps()
		if err != nil {
			t.Fatal(err)
		}
		app := apps[slices.IndexFunc(apps, func(app catalog.App) bool { return app.Name == name })]
		draft, err := app.Draft(h.name, "arch", "")
		if err != nil {
			t.Fatal(err)
		}
		return draft.Workloads[0].Intent.Container.Image
	}
	manifest := "apiVersion: firekeeper/v1\nkind: Stack\nname: " + h.name + "\nnode: arch\nworkloads:\n" +
		"  web: { container: { image: " + image("postgres") + `, memory: 64Mi, init: true, command: [sh, -c, 'psql "$DATABASE_URL" -tAc "select 6*7" && sleep 1000'] } }` + "\n" +
		"  worker: { container: { image: " + image("redis") + `, memory: 64Mi, init: true, command: [sh, -c, 'valkey-cli --no-auth-warning -u "$REDIS_URL" ping && sleep 1000'] } }` + "\n"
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
