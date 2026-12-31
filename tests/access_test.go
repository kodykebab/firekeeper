package tests

import (
	"bytes"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"

	"github.com/kodykebab/firekeeper/internal/agent"
	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	pbconnect "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1/firekeeperv1connect"
	"github.com/kodykebab/firekeeper/internal/identity"
	"github.com/kodykebab/firekeeper/internal/remote"
)

func (c *cluster) invite(role pb.Role, withoutApproval bool) identity.Token {
	c.Helper()
	response, err := c.admin.identities().InviteDevice(c.Context(), connect.NewRequest(&pb.InviteDeviceRequest{Change: change(), Role: role, WithoutApproval: withoutApproval}))
	if err != nil {
		c.Fatal(err)
	}
	token, err := identity.ParseToken(response.Msg.GetToken())
	if err != nil {
		c.Fatal(err)
	}
	return token
}

func enroll(c *cluster, key identity.Key, token identity.Token) (id string, err error) {
	_, err = remote.Enroll(c.Context(), key, token, func(client *http.Client) error {
		response, err := pbconnect.NewIdentityServiceClient(client, remote.URL).EnrollDevice(c.Context(), connect.NewRequest(&pb.EnrollDeviceRequest{Secret: token.Secret, Name: "phone"}))
		if err == nil {
			id = response.Msg.GetDeviceId()
		}
		return err
	})
	return id, err
}

func (c *cluster) deviceWith(role pb.Role) device {
	c.Helper()
	key := newKey(c.T)
	if _, err := enroll(c, key, c.invite(role, true)); err != nil {
		c.Fatal(err)
	}
	return c.device(key)
}

// call sends an empty request, or raw bytes, to any unary procedure.
func (d device) call(t *testing.T, procedure string, body []byte) (int, string) {
	t.Helper()
	request, err := http.NewRequestWithContext(t.Context(), http.MethodPost, remote.URL+procedure, bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Content-Type", "application/proto")
	response, err := d.http.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	var text bytes.Buffer
	text.ReadFrom(response.Body)
	return response.StatusCode, text.String()
}

func TestEveryProcedureNeedsARight(t *testing.T) {
	c := newCluster(t)
	stranger, viewer, operator := c.device(newKey(t)), c.deviceWith(pb.Role_ROLE_VIEWER), c.deviceWith(pb.Role_ROLE_OPERATOR)
	forViewer := map[string]bool{
		"IdentityService/WhoAmI": true, "NodeService/Get": true, "NodeService/List": true, "StackService/Plan": true, "StackService/Get": true,
		"StackService/List": true, "StackService/Export": true, "StackService/DraftImport": true, "WorkloadService/Get": true, "WorkloadService/List": true, "WorkloadService/ListVariables": true, "WorkloadService/DraftVariables": true, "JobService/Get": true,
		"JobService/List": true, "JobService/GetRequest": true, "EventService/List": true, "DiscoveryService/List": true, "MetricsService/Query": true, "MetricsService/ListIdle": true, "MetricsService/ListInsights": true, "MetricsService/ListTopology": true, "MetricsService/ListStorage": true, "MetricsService/ListResources": true, "DeployService/List": true,
		"BackupService/ListBackups": true, "CatalogService/List": true, "CatalogService/ListUpdates": true,
	}
	forOperator := map[string]bool{
		"WorkloadService/Start": true, "WorkloadService/Stop": true, "WorkloadService/Restart": true, "WorkloadService/Run": true, "WorkloadService/Retry": true,
		"WorkloadService/KeepAwake": true, "AccessService/CreateTicket": true, "DeployService/Rollback": true, "DeployService/BuildCommit": true, "DeployService/StopDeploy": true, "BackupService/StartBackup": true, "BackupService/CheckBackup": true, "NodeService/WakeHost": true,
	}
	denied := func(status int, text string) bool {
		return status == http.StatusUnauthorized || status == http.StatusForbidden || status == http.StatusNotFound && !strings.Contains(text, "not_found")
	}
	count := 0
	protoregistry.GlobalFiles.RangeFilesByPackage("firekeeper.v1", func(file protoreflect.FileDescriptor) bool {
		for index := range file.Services().Len() {
			service := file.Services().Get(index)
			for index := range service.Methods().Len() {
				method := service.Methods().Get(index)
				if method.IsStreamingClient() || method.IsStreamingServer() {
					continue
				}
				count++
				name := string(service.Name()) + "/" + string(method.Name())
				procedure := "/firekeeper.v1." + name
				if status, text := stranger.call(t, procedure, nil); !denied(status, text) {
					t.Errorf("%s for a stranger: %d %s", name, status, text)
				}
				if strings.HasPrefix(name, "AgentService/") || name == "IdentityService/EnrollDevice" {
					continue // these check an invitation or a node key
				}
				if status, text := viewer.call(t, procedure, nil); !denied(status, text) != forViewer[name] && status != http.StatusNotFound {
					t.Errorf("%s for a viewer: %d %s", name, status, text)
				}
				if status, text := operator.call(t, procedure, nil); !denied(status, text) != (forViewer[name] || forOperator[name]) && status != http.StatusNotFound {
					t.Errorf("%s for an operator: %d %s", name, status, text)
				}
			}
		}
		return true
	})
	if count < 30 {
		t.Errorf("only %d procedures were tested", count)
	}
}

func TestOnlyAdminsFilterChannels(t *testing.T) {
	c := newCluster(t)
	request := &pb.FilterChannelRequest{Change: change(), Name: "phone", Filter: &pb.ChannelFilter{ErrorsOnly: true}}
	_, err := c.deviceWith(pb.Role_ROLE_OPERATOR).channels().FilterChannel(t.Context(), connect.NewRequest(request))
	wantCode(t, "filter a channel", err, connect.CodePermissionDenied)
}

func TestScopedRoles(t *testing.T) {
	c := newCluster(t)
	c.addNode("arch")
	for _, name := range []string{"notes", "photos"} {
		if _, err := c.apply(c.admin, manifestOf(name, "arch", "web:1")); err != nil {
			t.Fatal(err)
		}
	}
	key := newKey(t)
	id, err := enroll(c, key, c.invite(pb.Role_ROLE_VIEWER, true))
	if err != nil {
		t.Fatal(err)
	}
	identities, scoped := c.admin.identities(), c.device(key)
	if _, err := identities.Grant(t.Context(), connect.NewRequest(&pb.GrantRequest{Change: change(), DeviceId: id, Grant: &pb.GrantEntry{Role: pb.Role_ROLE_ADMIN, Stack: "notes"}})); err != nil {
		t.Fatal(err)
	}
	if _, err := identities.RevokeGrant(t.Context(), connect.NewRequest(&pb.RevokeGrantRequest{Change: change(), DeviceId: id, Grant: &pb.GrantEntry{Role: pb.Role_ROLE_VIEWER}})); err != nil {
		t.Fatal(err)
	}
	stacks, err := scoped.stacks().List(t.Context(), connect.NewRequest(&pb.StackServiceListRequest{}))
	if err != nil || len(stacks.Msg.GetStacks()) != 1 || stacks.Msg.GetStacks()[0].GetName() != "notes" {
		t.Errorf("list: %v, %v", stacks, err)
	}
	if _, err := c.apply(scoped, manifestOf("notes", "arch", "web:2")); err != nil {
		t.Errorf("its own stack: %v", err)
	}
	_, err = c.apply(scoped, manifestOf("photos", "arch", "web:2"))
	wantCode(t, "another stack", err, connect.CodePermissionDenied)
	_, err = c.apply(scoped, manifestOf("new", "arch", "web:2"))
	wantCode(t, "a new stack", err, connect.CodePermissionDenied)
	for _, stack := range []string{"photos", "missing"} {
		_, err = scoped.stacks().Get(t.Context(), connect.NewRequest(&pb.StackServiceGetRequest{Name: stack}))
		wantCode(t, "read "+stack, err, connect.CodePermissionDenied)
	}
	photos := c.workload("photos")
	target := []*pb.Target{{WorkloadId: photos.GetId(), ExpectedGeneration: photos.GetGeneration()}}
	_, err = scoped.workloads().Stop(t.Context(), connect.NewRequest(&pb.StopRequest{Change: change(), Targets: target}))
	wantCode(t, "stop another stack", err, connect.CodePermissionDenied)
	_, err = identities.RevokeGrant(t.Context(), connect.NewRequest(&pb.RevokeGrantRequest{Change: change(), DeviceId: c.adminID(), Grant: &pb.GrantEntry{Role: pb.Role_ROLE_ADMIN}}))
	wantCode(t, "remove the last admin", err, connect.CodeInvalidArgument)
}

func (c *cluster) adminID() string {
	response, err := c.admin.identities().WhoAmI(c.Context(), connect.NewRequest(&pb.WhoAmIRequest{}))
	if err != nil {
		c.Fatal(err)
	}
	return response.Msg.GetDevice().GetId()
}

func TestIdentities(t *testing.T) {
	c := newCluster(t)
	token := c.invite(pb.Role_ROLE_ADMIN, false)
	key := newKey(t)
	id, err := enroll(c, key, token)
	if err != nil {
		t.Fatal(err)
	}
	pending := c.device(key)
	_, err = pending.nodes().List(t.Context(), connect.NewRequest(&pb.NodeServiceListRequest{}))
	wantCode(t, "a device before its approval", err, connect.CodePermissionDenied)
	_, err = enroll(c, newKey(t), token)
	wantCode(t, "a used token", err, connect.CodeUnauthenticated)

	identities := c.admin.identities()
	_, err = identities.Approve(t.Context(), connect.NewRequest(&pb.IdentityServiceApproveRequest{Change: change(), Id: id, Fingerprint: "wrong"}))
	wantCode(t, "a wrong fingerprint", err, connect.CodeInvalidArgument)
	if _, err := identities.Approve(t.Context(), connect.NewRequest(&pb.IdentityServiceApproveRequest{Change: change(), Id: id, Fingerprint: key.Public().Fingerprint()})); err != nil {
		t.Fatal(err)
	}
	if _, err := pending.nodes().List(t.Context(), connect.NewRequest(&pb.NodeServiceListRequest{})); err != nil {
		t.Errorf("an approved device: %v", err)
	}
	if _, err := identities.Revoke(t.Context(), connect.NewRequest(&pb.RevokeRequest{Change: change(), Id: id})); err != nil {
		t.Fatal(err)
	}
	_, err = pending.nodes().List(t.Context(), connect.NewRequest(&pb.NodeServiceListRequest{}))
	wantCode(t, "a revoked device", err, connect.CodeUnauthenticated)

	// A controller with another key is refused before the secret leaves this device.
	other := newCluster(t)
	token.Addresses = other.configuration.Listen
	if _, err := enroll(c, newKey(t), token); err == nil {
		t.Error("the device sent the secret to another controller")
	}
	node := c.invite(pb.Role_ROLE_VIEWER, true)
	text, err := node.Encode()
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = agent.Enroll(t.Context(), filepath.Join(t.TempDir(), "agent"), text, "host")
	wantCode(t, "a device token for a node", err, connect.CodeUnauthenticated)
}

func TestHostileMessages(t *testing.T) {
	c := newCluster(t)
	c.addNode("arch")
	const plan, apply = "/firekeeper.v1.StackService/Plan", "/firekeeper.v1.StackService/Apply"
	encode := func(message proto.Message) []byte {
		content, err := proto.Marshal(message)
		if err != nil {
			t.Fatal(err)
		}
		return content
	}
	for name, test := range map[string]struct {
		procedure string
		body      []byte
	}{
		"garbage":            {plan, []byte{0xff, 0xff, 0xff, 0x01}},
		"2 MiB":              {plan, make([]byte, 2<<20)},
		"large manifest":     {plan, encode(&pb.PlanRequest{Manifest: strings.Repeat("#", 300<<10)})},
		"no manifest":        {plan, nil},
		"yaml bomb":          {plan, encode(&pb.PlanRequest{Manifest: "a: &a [x,x,x,x,x,x,x,x,x]\nb: &b [*a,*a,*a,*a,*a,*a,*a,*a,*a]\nc: &c [*b,*b,*b,*b,*b,*b,*b,*b]\nd: [*c,*c,*c,*c,*c,*c,*c,*c]\n"})},
		"no request ID":      {apply, encode(&pb.ApplyRequest{Manifest: manifestOf("a", "arch", "web")})},
		"unknown procedure":  {"/firekeeper.v1.StackService/Destroy", nil},
		"forged agent":       {"/firekeeper.v1.AgentService/Session", encode(&pb.SessionRequest{})},
		"forced stop of two": {"/firekeeper.v1.WorkloadService/Stop", encode(&pb.StopRequest{Change: change(), Force: true, Targets: []*pb.Target{{}, {}}})},
	} {
		if status, text := c.admin.call(t, test.procedure, test.body); status < 400 || status >= 500 {
			t.Errorf("%s: %d %s", name, status, text)
		}
	}
	c.waitForNode("arch", pb.Connectivity_CONNECTIVITY_ONLINE)
}

func TestResourcesRespectNodeScope(t *testing.T) {
	t.Parallel()
	c := newCluster(t)
	for _, name := range []string{"base", "spare"} {
		c.addNode(name)
		c.waitForNode(name, pb.Connectivity_CONNECTIVITY_ONLINE)
	}
	if _, err := c.apply(c.admin, anywhere("notes", "64Mi", "")); err != nil {
		t.Fatal(err)
	}
	key := newKey(t)
	id, err := enroll(c, key, c.invite(pb.Role_ROLE_VIEWER, true))
	if err != nil {
		t.Fatal(err)
	}
	actor := c.device(key)
	if _, err := c.admin.identities().Grant(t.Context(), connect.NewRequest(&pb.GrantRequest{Change: change(), DeviceId: id, Grant: &pb.GrantEntry{Role: pb.Role_ROLE_VIEWER, Node: "base"}})); err != nil {
		t.Fatal(err)
	}
	if _, err := c.admin.identities().RevokeGrant(t.Context(), connect.NewRequest(&pb.RevokeGrantRequest{Change: change(), DeviceId: id, Grant: &pb.GrantEntry{Role: pb.Role_ROLE_VIEWER}})); err != nil {
		t.Fatal(err)
	}
	storage, err := actor.metrics().ListStorage(t.Context(), connect.NewRequest(&pb.ListStorageRequest{}))
	if err != nil || len(storage.Msg.Nodes) != 1 || storage.Msg.Nodes[0].Node != "base" {
		t.Fatalf("scoped storage: %v %v", storage, err)
	}
	rows, err := actor.metrics().ListResources(t.Context(), connect.NewRequest(&pb.ListResourcesRequest{IncludePower: true}))
	if err != nil || len(rows.Msg.GetNodes()) != 1 || rows.Msg.GetNodes()[0].GetNode() != "base" || rows.Msg.GetNodes()[0].GetPower() == nil {
		t.Fatalf("scoped resources: %v %v", rows, err)
	}
	_, err = actor.metrics().ListResources(t.Context(), connect.NewRequest(&pb.ListResourcesRequest{Stack: "notes"}))
	wantCode(t, "a viewer comparing move destinations", err, connect.CodePermissionDenied)
}
