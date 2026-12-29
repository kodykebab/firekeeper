package tests

import (
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"connectrpc.com/connect"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
)

func plainVariable(name, value string) *pb.VariableChange {
	return &pb.VariableChange{Name: name, To: &pb.VariableChange_Value{Value: value}}
}

func secretVariable(name, value string) *pb.VariableChange {
	return &pb.VariableChange{Name: name, To: &pb.VariableChange_SecretValue{SecretValue: []byte(value)}}
}

func removedVariable(name string) *pb.VariableChange {
	return &pb.VariableChange{Name: name, To: &pb.VariableChange_Remove{Remove: true}}
}

func (c *cluster) setVariables(from device, stack string, changes ...*pb.VariableChange) (*pb.SetVariablesRequest, []string, error) {
	c.Helper()
	request := &pb.SetVariablesRequest{Change: change(), Target: target(c.workload(stack)), Changes: changes}
	response, err := from.workloads().SetVariables(c.Context(), connect.NewRequest(request))
	if err != nil {
		return request, nil, err
	}
	return request, response.Msg.GetJobIds(), nil
}

func (c *cluster) variables(id string) *pb.ListVariablesResponse {
	c.Helper()
	response, err := c.admin.workloads().ListVariables(c.Context(), connect.NewRequest(&pb.ListVariablesRequest{WorkloadId: id}))
	if err != nil {
		c.Fatal(err)
	}
	return response.Msg
}

func TestVariables(t *testing.T) {
	c := newCluster(t)
	log := c.captureLog()
	containers, _ := c.addNode("arch")
	manifest := strings.Replace(manifestOf("notes", "arch", "web:1"), "memory: 64Mi }", "memory: 64Mi, env: { LEVEL: info, OLD: x } }", 1)
	if _, err := c.apply(c.admin, manifest); err != nil {
		t.Fatal(err)
	}
	c.waitForSummary("notes", pb.Summary_SUMMARY_RUNNING)
	id := c.workload("notes").GetId()
	has := func(name, value string) {
		t.Helper()
		c.waitFor("only one container with "+name+"="+value, func() bool {
			return len(containers.Of(id)) == 1 && containers.Environment(id)[name] == value
		})
	}
	has("OLD", "x")

	// All changes arrive in one new container.
	generation := c.workload("notes").GetGeneration()
	request, jobs, err := c.setVariables(c.admin, "notes", plainVariable("LEVEL", "debug"), secretVariable("DB_PASSWORD", "canary-1"), removedVariable("OLD"))
	if err != nil || len(jobs) != 1 {
		t.Fatalf("jobs %v, %v", jobs, err)
	}
	has("LEVEL", "debug")
	if environment := containers.Environment(id); environment["DB_PASSWORD"] != "canary-1" || environment["OLD"] != "" {
		t.Errorf("the container got %v", environment)
	}
	// A repeat after a lost reply changes nothing, also not the version of the secret.
	if again, err := c.admin.workloads().SetVariables(t.Context(), connect.NewRequest(request)); err != nil || !slices.Equal(again.Msg.GetJobIds(), jobs) || c.workload("notes").GetGeneration() != generation+1 {
		t.Errorf("the repeat gave %v, %v", again, err)
	}
	if _, jobs, err := c.setVariables(c.admin, "notes", plainVariable("LEVEL", "debug")); err != nil || len(jobs) > 0 {
		t.Errorf("the same value again gave %v, %v", jobs, err)
	}

	// A new value of a secret keeps its name and restarts the workload.
	if _, _, err := c.setVariables(c.admin, "notes", secretVariable("DB_PASSWORD", "canary-2")); err != nil {
		t.Fatal(err)
	}
	has("DB_PASSWORD", "canary-2")
	listed := c.variables(id)
	if names := listed.GetVariables(); len(names) != 2 || names[0].GetSecret() != "notes-web-db-password" || names[0].GetValue() != "" || names[1].GetValue() != "debug" || listed.GetLocked() != "" {
		t.Errorf("the variables are %v", listed)
	}
	other := strings.Replace(manifestOf("other", "arch", "web:1"), "memory: 64Mi }", "memory: 64Mi, env: { KEY: { secret: notes-web-db-password } } }", 1)
	if _, err := c.apply(c.admin, other); err != nil {
		t.Fatal(err)
	}
	if users := c.variables(id).GetVariables()[0].GetSecretUsers(); !slices.Equal(users, []string{"other/web"}) {
		t.Errorf("the secret is also in %v", users)
	}

	// The manifest wins, and its plan names what gets lost.
	plan, err := c.plan(c.admin, manifest)
	if err != nil {
		t.Fatal(err)
	}
	if web := plan.GetWorkloads()[0]; !slices.Equal(web.GetAddedVariables(), []string{"OLD"}) || !slices.Equal(web.GetChangedVariables(), []string{"LEVEL"}) || !slices.Equal(web.GetRemovedVariables(), []string{"DB_PASSWORD"}) {
		t.Errorf("the plan is %v", web)
	}

	for what, change := range map[string]*pb.VariableChange{
		"no name": plainVariable("", "x"), "a name with =": plainVariable("A=B", "x"), "an empty secret": secretVariable("A", ""),
		"no value": {Name: "A"}, "a zero byte": plainVariable("A", "\x00"), "a large value": plainVariable("A", strings.Repeat("x", 65<<10)),
	} {
		_, _, err := c.setVariables(c.admin, "notes", change)
		wantCode(t, what, err, connect.CodeInvalidArgument)
	}
	filepath.WalkDir(c.configuration.Directory, func(path string, entry fs.DirEntry, err error) error {
		if err == nil && !entry.IsDir() {
			if content, _ := os.ReadFile(path); strings.Contains(string(content), "canary") {
				t.Errorf("%s contains a secret", entry.Name())
			}
		}
		return err
	})
	if strings.Contains(log.String(), "canary") {
		t.Error("the log contains a secret")
	}
}

// TestVariablesOfAStackAdmin checks that only an admin of the cluster can save secrets, as with `fk secret set`.
func TestVariablesOfAStackAdmin(t *testing.T) {
	c := newCluster(t)
	c.addNode("arch")
	if _, err := c.apply(c.admin, manifestOf("notes", "arch", "web:1")); err != nil {
		t.Fatal(err)
	}
	key := newKey(t)
	id, err := enroll(c, key, c.invite(pb.Role_ROLE_VIEWER, true))
	if err != nil {
		t.Fatal(err)
	}
	owner := c.device(key)
	_, _, err = c.setVariables(owner, "notes", plainVariable("LEVEL", "debug"))
	wantCode(t, "a viewer", err, connect.CodePermissionDenied)
	if _, err := c.admin.identities().Grant(t.Context(), connect.NewRequest(&pb.GrantRequest{Change: change(), DeviceId: id, Grant: &pb.GrantEntry{Role: pb.Role_ROLE_ADMIN, Stack: "notes"}})); err != nil {
		t.Fatal(err)
	}
	if _, _, err := c.setVariables(owner, "notes", plainVariable("LEVEL", "debug")); err != nil {
		t.Errorf("a plain variable: %v", err)
	}
	_, _, err = c.setVariables(owner, "notes", plainVariable("LEVEL", "info"), secretVariable("TOKEN", "x"))
	wantCode(t, "a secret", err, connect.CodePermissionDenied)
	if left := c.variables(c.workload("notes").GetId()).GetVariables(); len(left) != 1 || left[0].GetValue() != "debug" {
		t.Errorf("a refused change left %v", left)
	}
}

func TestVariablesCommand(t *testing.T) {
	c := newCluster(t)
	containers, _ := c.addNode("arch")
	if _, err := c.apply(c.admin, manifestOf("notes", "arch", "web:1")); err != nil {
		t.Fatal(err)
	}
	id := c.running("notes").GetId()
	line := c.commandLine(pb.Role_ROLE_ADMIN)
	run := func(input string, arguments ...string) string {
		t.Helper()
		command := line.command(arguments...)
		command.Stdin = strings.NewReader(input)
		output, err := command.CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %v, %s", arguments, err, output)
		}
		return string(output)
	}
	file := filepath.Join(t.TempDir(), ".env")
	if err := os.WriteFile(file, []byte("# app\nexport LEVEL=debug\nAPI_TOKEN='a$b'\nPUBLIC_API_KEY=pk_1\nURL=http://$HOST_NAME/\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	output := run("", "env", "import", "notes/web", file, "--plain", "PUBLIC_API_KEY", "--yes", "--wait")
	if strings.Contains(output, "a$b") || !strings.Contains(output, "pk_1") || !strings.Contains(output, "so they are empty: $HOST_NAME") {
		t.Errorf("the import says %s", output)
	}
	if environment := containers.Environment(id); environment["LEVEL"] != "debug" || environment["API_TOKEN"] != "a$b" || environment["URL"] != "http:///" {
		t.Errorf("the container got %v", environment)
	}
	run("s3cret\n", "env", "set", "notes/web", "LEVEL=a=b", "OTHER", "--wait")
	run("", "env", "rm", "notes/web", "URL", "--wait")
	if environment := containers.Environment(id); environment["LEVEL"] != "a=b" || environment["OTHER"] != "s3cret" || environment["URL"] != "" {
		t.Errorf("the container got %v", environment)
	}
	if output = run("", "env", "list", "notes/web"); !strings.Contains(output, "secret notes-web-other") || strings.Contains(output, "s3cret") {
		t.Errorf("the list says %s", output)
	}
}
