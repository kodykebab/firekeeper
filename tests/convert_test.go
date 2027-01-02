package tests

import (
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/model"
)

const oldPassword = "hidden-password"

var oldImage = "docker.io/library/postgres@sha256:" + strings.Repeat("5", 64)

// convertible is a cluster with the stack shop, whose workload db is a container of compose.
type convertible struct {
	*backupCluster
	id string
}

func newConvertible(t *testing.T) *convertible {
	_, observed := newForeignRuntime(t)
	c := &convertible{backupCluster: newBackupCluster(t, observed)}
	c.arch.containers.AddVolume("shop_data", c.data)
	c.arch.containers.AddExisting(model.Instance{RuntimeID: foreignID, WorkloadID: "db", State: model.ObservedRunning, RestartPolicy: "always", ImageDigest: "postgres:17", StartedAt: time.Now()})
	c.arch.containers.ServeHTTP("db", 200)
	c.describe(nil)
	c.waitFor("the container is found", func() bool { return c.discovered() != nil })
	text, err := c.draftTakeover(c.admin, "", c.discovered().GetId())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.apply(c.admin, strings.Replace(text, "  db:\n", "  db:\n    health: { tcp: 80, interval: 1s }\n", 1)); err != nil {
		t.Fatal(err)
	}
	c.waitForSummary("shop", pb.Summary_SUMMARY_RUNNING)
	c.id = c.workload("shop").GetId()
	return c
}

// describe sets what the runtime knows about the container.
func (c *convertible) describe(change func(*model.ContainerSettings)) {
	settings := model.ContainerSettings{
		ID: foreignID, Project: "shop", Names: []string{"db"},
		Container: model.Container{Image: oldImage, Environment: map[string]model.Value{"POSTGRES_PASSWORD": {Text: oldPassword}, "TZ": {Text: "UTC"}}},
		Mounts: []model.OldMount{
			{Path: "/etc/app.conf", ReadOnly: true, File: []byte("hidden-file")}, {Path: "/var/lib/data", Volume: model.Volume{Existing: "shop_data"}},
		},
	}
	if change != nil {
		change(&settings)
	}
	c.arch.containers.SetSettings(settings)
}

func (c *convertible) plan(manifest string) (*pb.PlanConversionResponse, error) {
	response, err := c.admin.stacks().PlanConversion(c.Context(), connect.NewRequest(&pb.PlanConversionRequest{Stack: "shop", Manifest: manifest}))
	if err != nil {
		return nil, err
	}
	return response.Msg, nil
}

func (c *convertible) convert() *pb.StartConversionRequest {
	c.Helper()
	plan, err := c.plan("")
	if err != nil || len(plan.GetProblems()) > 0 {
		c.Fatal(plan, err)
	}
	request := &pb.StartConversionRequest{Change: change(), Stack: "shop", Manifest: plan.GetManifest(), Revision: plan.GetRevision()}
	if _, err := c.admin.stacks().StartConversion(c.Context(), connect.NewRequest(request)); err != nil {
		c.Fatal(err)
	}
	return request
}

func (c *convertible) undo() error {
	_, err := c.admin.stacks().UndoConversion(c.Context(), connect.NewRequest(&pb.UndoConversionRequest{Change: change(), Stack: "shop", Revision: c.stack("shop").GetRevision()}))
	return err
}

// states returns the state of the old container, and of the new ones.
func (c *convertible) states() (old model.ObservedState, current []model.ObservedState) {
	for _, instance := range c.arch.containers.Of(c.id) {
		current = append(current, instance.State)
	}
	return c.arch.containers.Of("db")[0].State, current
}

// waitForConversion also checks that two containers never use the data at the same time.
func (c *convertible) waitForConversion(want pb.ConversionState) *pb.Conversion {
	c.Helper()
	var conversion *pb.Conversion
	c.waitLonger("the conversion is "+want.String(), func() bool {
		if old, current := c.states(); old == model.ObservedRunning && slices.Contains(current, model.ObservedRunning) {
			c.Fatal("the old and the new container run together")
		}
		conversion = c.stack("shop").GetConversion()
		return conversion.GetState() == want
	})
	return conversion
}

func (c *convertible) wantOldOne() {
	c.Helper()
	c.waitForSummary("shop", pb.Summary_SUMMARY_RUNNING)
	if old, current := c.states(); old != model.ObservedRunning || len(current) > 0 {
		c.Errorf("the old container is %s, and the new ones are %v", old, current)
	}
	if !c.workload("shop").GetExisting() || len(c.stack("shop").GetVolumes()) > 0 {
		c.Errorf("the stack is %v", c.stack("shop"))
	}
	c.wantFile(c.data+"/note", "first")
}

// TestConvert puts a container of Firekeeper in the place of the existing one, over a restart of the controller and a lost
// reply. Then it goes back and does it again.
func TestConvert(t *testing.T) {
	t.Parallel()
	c := newConvertible(t)
	c.arch.containers.ServeHTTP(c.id, 200)
	plan, err := c.plan("")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"image: " + oldImage, "existing: shop_data", "secret: shop-db-postgres-password", "secret: shop-db-app-conf", "TZ: UTC", "target: disk"} {
		if !strings.Contains(plan.GetManifest(), want) {
			t.Errorf("the manifest has no %q:\n%s", want, plan.GetManifest())
		}
	}
	if text, _ := protojson.Marshal(plan); strings.Contains(string(text), "hidden") {
		t.Errorf("the plan shows a secret: %s", text)
	}
	if !slices.Equal(plan.GetNewSecrets(), []string{"shop-db-app-conf", "shop-db-postgres-password"}) || !slices.Equal(plan.GetBackedUp(), []string{"data"}) {
		t.Errorf("the plan is %v", plan)
	}

	c.arch.containers.SetIgnoreStop("db")
	request := c.convert()
	c.waitForConversion(pb.ConversionState_CONVERSION_STATE_STOPPING)
	_, err = c.apply(c.admin, plan.GetManifest())
	wantCode(t, "an apply during the conversion", err, connect.CodeFailedPrecondition)
	wantCode(t, "a move during the conversion", c.moveShop("nas"), connect.CodeFailedPrecondition)
	c.stop()
	c.startController()
	if _, err := c.admin.stacks().StartConversion(t.Context(), connect.NewRequest(request)); err != nil {
		t.Errorf("the same request again: %v", err)
	}
	c.waitLonger("the old container ends", func() bool {
		c.arch.containers.Crash("db")
		return c.stack("shop").GetConversion().GetState() != pb.ConversionState_CONVERSION_STATE_STOPPING
	})
	c.waitForConversion(pb.ConversionState_CONVERSION_STATE_SUCCEEDED)
	c.waitForSummary("shop", pb.Summary_SUMMARY_RUNNING)
	if environment := c.arch.containers.Environment(c.id); environment["POSTGRES_PASSWORD"] != oldPassword || environment["TZ"] != "UTC" {
		t.Error("the new container has other settings")
	}
	c.waitLonger("the old container can come back", func() bool { return c.stack("shop").GetConversion().GetCanUndo() })
	if names := c.stack("shop").GetConversion().GetOldContainers(); !slices.Equal(names, []string{"shop-db-1"}) {
		t.Errorf("the old containers are %v", names)
	}
	if backups := c.shopBackups(); len(backups) != 1 || !slices.Equal(backups[0].GetVolumes(), []string{"data"}) {
		t.Errorf("the backups are %v", backups)
	}
	if text, err := c.draftTakeover(c.admin, "other", c.discovered().GetId()); err != nil {
		t.Error(err)
	} else {
		_, err = c.apply(c.admin, text)
		wantCode(t, "a second stack with the old container", err, connect.CodeInvalidArgument)
	}
	// The stack is a normal one now.
	exported, err := c.admin.stacks().Export(t.Context(), connect.NewRequest(&pb.ExportRequest{Name: "shop"}))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.apply(c.admin, strings.Replace(exported.Msg.GetManifest(), "TZ: UTC", "TZ: CET", 1)); err != nil {
		t.Fatal(err)
	}
	c.waitFor("the change arrives", func() bool { return c.arch.containers.Environment(c.id)["TZ"] == "CET" })

	if err := c.undo(); err != nil {
		t.Fatal(err)
	}
	c.waitForConversion(pb.ConversionState_CONVERSION_STATE_UNDONE)
	c.wantOldOne()
	if again, err := c.plan(""); err != nil || len(again.GetNewSecrets()) > 0 || again.GetManifest() != plan.GetManifest() {
		t.Errorf("the second plan is %v, %v", again, err)
	}
	c.checkRules()
}

func (c *convertible) moveShop(node string) error {
	_, err := c.admin.stacks().StartMove(c.Context(), connect.NewRequest(&pb.StartMoveRequest{Change: change(), Stack: "shop", Node: node, Revision: c.stack("shop").GetRevision()}))
	return err
}

func (c *convertible) shopBackups() []*pb.Backup {
	c.Helper()
	response, err := c.admin.backups().ListBackups(c.Context(), connect.NewRequest(&pb.ListBackupsRequest{}))
	if err != nil {
		c.Fatal(err)
	}
	for _, stack := range response.Msg.GetStacks() {
		if stack.GetStack() == "shop" {
			return stack.GetBackups()
		}
	}
	return nil
}

// TestConvertReturns lets the new container crash.
func TestConvertReturns(t *testing.T) {
	t.Parallel()
	c := newConvertible(t)
	c.convert()
	c.waitLonger("the conversion gives up", func() bool {
		c.arch.containers.Crash(c.id)
		return c.stack("shop").GetConversion().GetState() == pb.ConversionState_CONVERSION_STATE_FAILED
	})
	if problem := c.stack("shop").GetConversion().GetError(); !strings.Contains(problem, "CRASH_LOOP") || !strings.Contains(problem, "old containers run again") {
		t.Errorf("the conversion says %q", problem)
	}
	c.wantOldOne()
	wantCode(t, "a return without a new container", c.undo(), connect.CodeInvalidArgument)
	c.checkRules()
}

// TestConvertWithoutBackup loses the target of the backups before the change.
func TestConvertWithoutBackup(t *testing.T) {
	t.Parallel()
	c := newConvertible(t)
	started := c.arch.containers.Of("db")[0].StartedAt
	c.nas.stop()
	c.convert()
	if conversion := c.waitForConversion(pb.ConversionState_CONVERSION_STATE_FAILED); !strings.Contains(conversion.GetError(), "backup failed, so nothing changed") {
		t.Errorf("the conversion says %q", conversion.GetError())
	}
	c.wantOldOne()
	if now := c.arch.containers.Of("db")[0].StartedAt; !now.Equal(started) {
		t.Error("the old container stopped although there is no backup")
	}
}

func TestConvertRefusals(t *testing.T) {
	t.Parallel()
	c := newConvertible(t)
	_, err := c.deviceWith(pb.Role_ROLE_OPERATOR).stacks().PlanConversion(t.Context(), connect.NewRequest(&pb.PlanConversionRequest{Stack: "shop"}))
	wantCode(t, "a conversion by an operator", err, connect.CodePermissionDenied)
	plan, err := c.plan("")
	if err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{
		"another image":    strings.Replace(plan.GetManifest(), strings.Repeat("5", 64), strings.Repeat("6", 64), 1),
		"another workload": strings.Replace(plan.GetManifest(), "workloads:\n", "workloads:\n  web: { container: { image: web:1, memory: 64Mi } }\n", 1),
		"another stack":    strings.Replace(plan.GetManifest(), "name: shop\n", "name: other\n", 1),
		"no backup":        withoutPart(plan.GetManifest(), "backup:"),
	} {
		_, err := c.plan(text)
		wantCode(t, name, err, connect.CodeInvalidArgument)
	}
	edited := strings.Replace(plan.GetManifest(), "memory: 512Mi", "memory: 256Mi", 1)
	if response, err := c.plan(edited); err != nil || response.GetManifest() != edited {
		t.Errorf("a smaller limit: %v, %v", response, err)
	}
	c.describe(func(settings *model.ContainerSettings) { settings.Problems = []string{"it is privileged"} })
	if plan, err := c.plan(""); err != nil || !slices.Equal(plan.GetProblems(), []string{"db: it is privileged"}) || plan.GetManifest() != "" {
		t.Errorf("the plan of a privileged container is %v, %v", plan, err)
	}
	_, err = c.admin.stacks().StartConversion(t.Context(), connect.NewRequest(&pb.StartConversionRequest{Change: change(), Stack: "shop", Manifest: plan.GetManifest(), Revision: plan.GetRevision()}))
	wantCode(t, "the start with a privileged container", err, connect.CodeInvalidArgument)
	c.wantOldOne()
}

// withoutPart removes a key at the top of a manifest with everything below it.
func withoutPart(manifest, key string) string {
	var kept []string
	inside := false
	for line := range strings.Lines(manifest) {
		if !strings.HasPrefix(line, " ") {
			inside = strings.HasPrefix(line, key)
		}
		if !inside {
			kept = append(kept, line)
		}
	}
	return strings.Join(kept, "")
}

func TestConversionStorageReview(t *testing.T) {
	t.Parallel()
	c := newConvertible(t)
	plan, err := c.plan("")
	if err != nil || plan.GetBackupTarget() != "disk" || plan.BackupSourceBytes != nil || plan.GetFreezeLimit().AsDuration() <= 0 || plan.GetStartTimeout().AsDuration() <= 0 {
		t.Fatalf("review of a runtime volume: %v %v", plan, err)
	}
	c.describe(func(settings *model.ContainerSettings) {
		settings.Mounts[1].Volume = model.Volume{Directory: c.data}
		settings.Mounts = append(settings.Mounts, model.OldMount{Path: "/mirror", Volume: model.Volume{Directory: c.data}})
	})
	plan, err = c.plan("")
	if err != nil || len(plan.GetBackedUp()) != 1 || plan.BackupSourceBytes == nil || plan.GetBackupSourceBytes() <= 0 {
		t.Fatalf("review of a shared directory: %v %v", plan, err)
	}
	c.describe(func(settings *model.ContainerSettings) { settings.Mounts[1].Volume.Existing = "missing" })
	unavailable, err := c.plan("")
	if err != nil || unavailable.GetManifest() != "" || !strings.Contains(strings.Join(unavailable.GetProblems(), " "), "missing") {
		t.Fatalf("missing volume: %v %v", unavailable, err)
	}
	_, err = c.admin.stacks().StartConversion(c.Context(), connect.NewRequest(&pb.StartConversionRequest{Change: change(), Stack: "shop", Manifest: plan.Manifest, Revision: plan.Revision}))
	wantCode(t, "a volume disappeared before start", err, connect.CodeInvalidArgument)
	c.wantOldOne()
}

// A running container without a health check must still be fresh at the end of the startup window.
func TestConversionWaitsForFreshStart(t *testing.T) {
	t.Parallel()
	c := newConvertible(t)
	exported, err := c.admin.stacks().Export(t.Context(), connect.NewRequest(&pb.ExportRequest{Name: "shop"}))
	if err != nil {
		t.Fatal(err)
	}
	var text strings.Builder
	skip := false
	for line := range strings.Lines(exported.Msg.Manifest) {
		if !strings.HasPrefix(line, "      ") {
			skip = strings.HasPrefix(line, "    health:")
		}
		if !skip {
			text.WriteString(line)
		}
	}
	if _, err := c.apply(c.admin, text.String()); err != nil {
		t.Fatal(err)
	}
	c.waitForSummary("shop", pb.Summary_SUMMARY_RUNNING)
	plan, err := c.plan("")
	if err != nil || !slices.Equal(plan.GetUncheckedWorkloads(), []string{"db"}) {
		t.Fatalf("no health check: %v %v", plan, err)
	}
	c.convert()
	c.waitForConversion(pb.ConversionState_CONVERSION_STATE_STARTING)
	c.waitForSummary("shop", pb.Summary_SUMMARY_RUNNING)
	c.arch.stop()
	c.waitFor("the sample becomes stale", func() bool { return !c.workload("shop").GetFresh() })
	select {
	case <-time.After(23 * time.Second):
	case <-t.Context().Done():
		t.Fatal(t.Context().Err())
	}
	if state := c.stack("shop").GetConversion().GetState(); state != pb.ConversionState_CONVERSION_STATE_STARTING {
		t.Fatalf("disconnected agent confirmed conversion: %s", state)
	}
	c.start(c.arch)
	c.waitForConversion(pb.ConversionState_CONVERSION_STATE_SUCCEEDED)
}

func TestConversionKeepsWritableMounts(t *testing.T) {
	t.Parallel()
	c := newConvertible(t)
	c.arch.containers.AddVolume("other_data", t.TempDir())
	draft := func() *pb.PlanConversionResponse {
		t.Helper()
		plan, err := c.plan("")
		if err != nil || plan.GetManifest() == "" {
			t.Fatal(plan, err)
		}
		return plan
	}
	reject := func(reason string, plan *pb.PlanConversionResponse, text string) {
		t.Helper()
		_, err := c.plan(text)
		wantCode(t, reason+" at plan", err, connect.CodeInvalidArgument)
		if err == nil || !strings.Contains(err.Error(), "writable mount") {
			t.Fatalf("%s: %v", reason, err)
		}
		_, err = c.admin.stacks().StartConversion(c.Context(), connect.NewRequest(&pb.StartConversionRequest{Change: change(), Stack: "shop", Manifest: text, Revision: plan.Revision}))
		wantCode(t, reason+" at start", err, connect.CodeInvalidArgument)
		if err == nil || !strings.Contains(err.Error(), "writable mount") {
			t.Fatalf("%s: %v", reason, err)
		}
		if c.stack("shop").GetRevision() != plan.Revision || c.stack("shop").GetConversion() != nil {
			t.Fatalf("%s saved a change", reason)
		}
	}
	plan := draft()
	text := plan.Manifest
	reject("redirected runtime volume", plan, strings.Replace(text, "existing: shop_data", "existing: other_data", 1))
	reject("removed mount", plan, strings.Replace(text, "        - volume: data\n          path: /var/lib/data\n", "", 1))
	reject("different path", plan, strings.Replace(text, "path: /var/lib/data", "path: /different", 1))
	reject("made read only", plan, strings.Replace(text, "path: /var/lib/data", "path: /var/lib/data\n          read_only: true", 1))
	reject("new writable mount", plan, strings.Replace(text, "mounts:\n", "mounts:\n        - {volume: data, path: /extra}\n", 1))
	renamed := strings.NewReplacer("\n  data:\n", "\n  files:\n", "volume: data\n", "volume: files\n").Replace(text)
	if result, err := c.plan(renamed); err != nil || !slices.Equal(result.GetBackedUp(), []string{"files"}) {
		t.Fatalf("logical rename: %v %v", result, err)
	}
	excluded := strings.Replace(text, "backup:\n", "backup:\n  exclude: [data]\n", 1)
	if result, err := c.plan(excluded); err != nil || len(result.GetBackedUp()) != 0 || !strings.Contains(strings.Join(result.GetWarnings(), " "), "no backup") {
		t.Fatalf("explicit exclusion: %v %v", result, err)
	}
	c.describe(func(settings *model.ContainerSettings) { settings.Mounts[1].Volume.Existing = "other_data" })
	reject("stale draft", plan, text)
	c.describe(func(settings *model.ContainerSettings) { settings.Mounts[1].Volume = model.Volume{Directory: c.data} })
	bind := draft()
	reject("redirected directory", bind, strings.Replace(bind.Manifest, c.data, t.TempDir(), 1))
	reject("different filesystem", bind, strings.Replace(bind.Manifest, testFilesystem, "dd4f0ca1-986b-4dae-afc7-14937302fd00", 1))
	c.wantOldOne()
}
