package tests

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/descope/virtualwebauthn"
	"golang.org/x/net/websocket"

	"github.com/kodykebab/firekeeper/internal/controller/store"
	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	pbconnect "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1/firekeeperv1connect"
	"github.com/kodykebab/firekeeper/internal/transport"
	"github.com/kodykebab/firekeeper/web"
)

const tailnetHost = "firekeeper.example.ts.net"

// fakeTailnet serves the web UI on this computer. The package tailnet has the test with a real network.
type fakeTailnet struct {
	mutex sync.Mutex
	on    bool
	// address is where the web UI listens, and api is where the API listens.
	address, api string
	// machine is behind each connection to the API.
	machine store.Machine
}

func (f *fakeTailnet) Run(ctx context.Context, browser, api http.Handler, apiSecurity *tls.Config) {
	apiServer := transport.NewServer(api, apiSecurity)
	listener, err := transport.Listen(ctx, f.api)
	if err != nil {
		panic(err)
	}
	go apiServer.ServeTLS(listener, "", "")
	defer apiServer.Close()
	server := httptest.NewUnstartedServer(browser)
	server.EnableHTTP2 = true
	server.StartTLS()
	f.mutex.Lock()
	f.address = server.Listener.Addr().String()
	f.mutex.Unlock()
	<-ctx.Done()
	server.CloseClientConnections()
	server.Close()
}

func (f *fakeTailnet) set(on bool) error {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	f.on = on
	return nil
}

func (f *fakeTailnet) Connect() error                   { return f.set(true) }
func (f *fakeTailnet) Disconnect(context.Context) error { return f.set(false) }

func (f *fakeTailnet) Status(context.Context) (*pb.Tailnet, error) {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	if !f.on {
		return &pb.Tailnet{State: pb.TailnetState_TAILNET_STATE_OFF}, nil
	}
	return &pb.Tailnet{State: pb.TailnetState_TAILNET_STATE_ONLINE, Host: tailnetHost, ApiAddresses: []string{f.api}}, nil
}

func (f *fakeTailnet) Machine(context.Context, string) (store.Machine, error) {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	if f.machine.ID == "" {
		return f.machine, errors.New("no such machine")
	}
	return f.machine, nil
}

func (f *fakeTailnet) moveTo(machine store.Machine) {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	f.machine = machine
}

func (f *fakeTailnet) Dial(ctx context.Context, network, address string) (net.Conn, error) {
	return (&net.Dialer{}).DialContext(ctx, network, address)
}

func (f *fakeTailnet) dial(context.Context, string, string) (net.Conn, error) {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	return net.Dial("tcp", f.address)
}

// phone is a browser with a passkey.
type phone struct {
	*cluster
	http   *http.Client
	origin string
	host   string
	// site is where the passkey thinks that it is.
	site       string
	device     virtualwebauthn.Authenticator
	credential virtualwebauthn.Credential
}

func (c *cluster) phone() *phone {
	c.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		c.Fatal(err)
	}
	p := &phone{cluster: c, origin: "https://" + tailnetHost, site: "https://" + tailnetHost, host: tailnetHost, credential: virtualwebauthn.NewCredential(virtualwebauthn.KeyTypeEC2)}
	transport := &http.Transport{DialContext: c.tailnet.dial, TLSClientConfig: &tls.Config{InsecureSkipVerify: true, ServerName: tailnetHost}, ForceAttemptHTTP2: true}
	p.http = &http.Client{Jar: jar, Transport: roundTrip(func(request *http.Request) (*http.Response, error) {
		request = request.Clone(request.Context())
		request.Header.Set("Origin", p.origin)
		request.Host = p.host
		return transport.RoundTrip(request)
	})}
	c.Cleanup(transport.CloseIdleConnections)
	return p
}

type roundTrip func(*http.Request) (*http.Response, error)

func (r roundTrip) RoundTrip(request *http.Request) (*http.Response, error) { return r(request) }

func (p *phone) post(step string, body any) (int, string) {
	p.Helper()
	content, err := json.Marshal(body)
	if err != nil {
		p.Fatal(err)
	}
	response, err := p.http.Post("https://"+tailnetHost+"/passkey/"+step, "application/json", bytes.NewReader(content))
	if err != nil {
		p.Fatal(err)
	}
	defer response.Body.Close()
	text, err := io.ReadAll(response.Body)
	if err != nil {
		p.Fatal(err)
	}
	return response.StatusCode, string(text)
}

func (p *phone) party() virtualwebauthn.RelyingParty {
	return virtualwebauthn.RelyingParty{ID: tailnetHost, Name: "Firekeeper", Origin: p.site}
}

type passkeyStep struct {
	Ceremony string
	Options  json.RawMessage
}

// join makes the passkey of the phone with an invitation.
func (p *phone) join(secret string) (int, string) {
	p.Helper()
	code, text := p.post("new-options", map[string]string{"secret": secret, "name": "phone"})
	if code != http.StatusOK {
		return code, text
	}
	var step passkeyStep
	if err := json.Unmarshal([]byte(text), &step); err != nil {
		p.Fatal(err)
	}
	options, err := virtualwebauthn.ParseAttestationOptions(string(step.Options))
	if err != nil {
		p.Fatal(err)
	}
	handle, err := base64.RawURLEncoding.DecodeString(options.UserID)
	if err != nil {
		handle = []byte(options.UserID)
	}
	p.device = virtualwebauthn.NewAuthenticatorWithOptions(virtualwebauthn.AuthenticatorOptions{UserHandle: handle})
	credential := virtualwebauthn.CreateAttestationResponse(p.party(), p.device, p.credential, *options)
	return p.post("new", map[string]any{"ceremony": step.Ceremony, "credential": json.RawMessage(credential)})
}

func (p *phone) signInAnswer() map[string]any {
	p.Helper()
	code, text := p.post("sign-in-options", struct{}{})
	var step passkeyStep
	if err := json.Unmarshal([]byte(text), &step); err != nil || code != http.StatusOK {
		p.Fatalf("%d %s", code, text)
	}
	options, err := virtualwebauthn.ParseAssertionOptions(string(step.Options))
	if err != nil {
		p.Fatal(err)
	}
	p.credential.Counter++
	credential := virtualwebauthn.CreateAssertionResponse(p.party(), p.device, p.credential, *options)
	return map[string]any{"ceremony": step.Ceremony, "credential": json.RawMessage(credential)}
}

func (p *phone) signIn() (int, string) {
	p.Helper()
	return p.post("sign-in", p.signInAnswer())
}

func (p *phone) whoAmI() error {
	_, err := pbconnect.NewIdentityServiceClient(p.http, "https://"+tailnetHost).WhoAmI(p.Context(), connect.NewRequest(&pb.WhoAmIRequest{}))
	return err
}

func (p *phone) terminal(workloadID string) (*websocket.Conn, error) {
	p.Helper()
	configuration, err := websocket.NewConfig("wss://"+tailnetHost+web.TerminalPath+workloadID, p.origin)
	if err != nil {
		p.Fatal(err)
	}
	configuration.Protocol = []string{web.TerminalProtocol, "none"}
	for _, cookie := range p.http.Jar.Cookies(&url.URL{Scheme: "https", Host: tailnetHost, Path: "/"}) {
		configuration.Header.Add("Cookie", cookie.String())
	}
	plain, err := p.tailnet.dial(p.Context(), "", "")
	if err != nil {
		p.Fatal(err)
	}
	return websocket.NewClient(configuration, tls.Client(plain, &tls.Config{InsecureSkipVerify: true, ServerName: tailnetHost, NextProtos: []string{"http/1.1"}}))
}

// inviteBrowser returns the secret in the link of a new invitation.
func (c *cluster) inviteBrowser(role pb.Role, withoutApproval bool) string {
	c.Helper()
	response, err := c.admin.identities().InviteDevice(c.Context(), connect.NewRequest(&pb.InviteDeviceRequest{Change: change(), Role: role, WithoutApproval: withoutApproval}))
	if err != nil {
		c.Fatal(err)
	}
	secret, ok := strings.CutPrefix(response.Msg.GetLink(), "https://"+tailnetHost+"/join#")
	if !ok {
		c.Fatalf("the link %q", response.Msg.GetLink())
	}
	return secret
}

func (c *cluster) connectTailnet() {
	c.Helper()
	response, err := pbconnect.NewTailnetServiceClient(c.admin.http, "https://controller.firekeeper").Connect(c.Context(), connect.NewRequest(&pb.ConnectRequest{}))
	if err != nil || response.Msg.GetTailnet().GetHost() != tailnetHost {
		c.Fatalf("%v, %v", response, err)
	}
}

func TestPasskey(t *testing.T) {
	t.Parallel()
	c := newCluster(t)
	if response, err := c.admin.identities().InviteDevice(t.Context(), connect.NewRequest(&pb.InviteDeviceRequest{Change: change(), Role: pb.Role_ROLE_VIEWER})); err != nil || response.Msg.GetLink() != "" {
		t.Fatalf("an invitation without a tailnet: %v, %v", response, err)
	}
	c.connectTailnet()
	p := c.phone()
	wantCode(t, "a stranger", p.whoAmI(), connect.CodeUnauthenticated)
	if code, _ := p.join("AAAAAAAAAAAAAAAAAAAAAA"); code != http.StatusForbidden {
		t.Errorf("a guessed invitation: %d", code)
	}

	secret := c.inviteBrowser(pb.Role_ROLE_VIEWER, false)
	code, text := p.join(secret)
	var joined struct {
		Approved    bool
		Fingerprint string
	}
	if err := json.Unmarshal([]byte(text), &joined); err != nil || code != http.StatusOK || joined.Approved {
		t.Fatalf("join: %d %s", code, text)
	}
	wantCode(t, "before the approval", p.whoAmI(), connect.CodePermissionDenied)
	if code, _ := c.phone().join(secret); code != http.StatusForbidden {
		t.Errorf("a used invitation: %d", code)
	}

	var id string
	devices, err := c.admin.identities().List(t.Context(), connect.NewRequest(&pb.IdentityServiceListRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	for _, device := range devices.Msg.GetDevices() {
		if device.GetFingerprint() == joined.Fingerprint {
			id = device.GetId()
		}
	}
	if _, err := c.admin.identities().Approve(t.Context(), connect.NewRequest(&pb.IdentityServiceApproveRequest{Change: change(), Id: id, Fingerprint: joined.Fingerprint})); err != nil {
		t.Fatal(err)
	}
	if err := p.whoAmI(); err != nil {
		t.Errorf("after the approval: %v", err)
	}
	_, err = pbconnect.NewIdentityServiceClient(p.http, "https://"+tailnetHost).List(t.Context(), connect.NewRequest(&pb.IdentityServiceListRequest{}))
	wantCode(t, "an admin call of a viewer", err, connect.CodePermissionDenied)

	if code, _ := p.post("sign-out", struct{}{}); code != http.StatusOK {
		t.Errorf("sign out: %d", code)
	}
	wantCode(t, "after the sign-out", p.whoAmI(), connect.CodeUnauthenticated)
	answer := p.signInAnswer()
	if code, text := p.post("sign-in", answer); code != http.StatusOK {
		t.Fatalf("sign in: %d %s", code, text)
	}
	if err := p.whoAmI(); err != nil {
		t.Error(err)
	}
	if code, _ := c.phone().post("sign-in", answer); code != http.StatusForbidden {
		t.Errorf("a repeated answer: %d", code)
	}

	// A restart ends the session, and the passkey stays.
	c.stop()
	c.startController()
	c.waitFor("the end of the session", func() bool { return connect.CodeOf(p.whoAmI()) == connect.CodeUnauthenticated })
	if code, text := p.signIn(); code != http.StatusOK {
		t.Fatalf("sign in after a restart: %d %s", code, text)
	}
	if err := p.whoAmI(); err != nil {
		t.Error(err)
	}

	if _, err := c.admin.identities().Revoke(t.Context(), connect.NewRequest(&pb.RevokeRequest{Change: change(), Id: id})); err != nil {
		t.Fatal(err)
	}
	wantCode(t, "a lost phone", p.whoAmI(), connect.CodeUnauthenticated)
	if code, _ := p.signIn(); code != http.StatusForbidden {
		t.Errorf("a lost phone signs in: %d", code)
	}
}

func TestPasskeyOfAnotherWebsite(t *testing.T) {
	t.Parallel()
	c := newCluster(t)
	c.connectTailnet()
	p := c.phone()
	if code, text := p.join(c.inviteBrowser(pb.Role_ROLE_ADMIN, true)); code != http.StatusOK {
		t.Fatalf("%d %s", code, text)
	}
	p.origin = "https://evil.example"
	if err := p.whoAmI(); err == nil {
		t.Error("another website used the session")
	}
	if code, _ := p.post("sign-in-options", struct{}{}); code != http.StatusForbidden {
		t.Errorf("another website starts a sign-in: %d", code)
	}
	if _, err := p.terminal("w1"); err == nil {
		t.Error("another website opened a terminal")
	}
	p.origin, p.host = "https://"+tailnetHost, "evil.example"
	if err := p.whoAmI(); err == nil {
		t.Error("the controller answers under another name")
	}
	p.host = tailnetHost

	p.site = "https://evil.example"
	if code, _ := p.signIn(); code != http.StatusForbidden {
		t.Errorf("a passkey answer for another website: %d", code)
	}
	p.site = p.origin
	p.credential.Counter = 5
	if code, text := p.signIn(); code != http.StatusOK {
		t.Errorf("sign in: %d %s", code, text)
	}
	p.credential.Counter = 2
	if code, _ := p.signIn(); code != http.StatusForbidden {
		t.Errorf("a copied passkey: %d", code)
	}
}

func TestTerminalOfAPhone(t *testing.T) {
	t.Parallel()
	c := newShellCluster(t)
	c.connectTailnet()
	arch, _ := c.addNode("arch")
	id := c.running("notes").GetId()
	p := c.phone()
	if _, err := p.terminal(id); err == nil {
		t.Error("a stranger opened a terminal")
	}
	if code, text := p.join(c.inviteBrowser(pb.Role_ROLE_ADMIN, true)); code != http.StatusOK {
		t.Fatalf("%d %s", code, text)
	}
	terminal, err := p.terminal(id)
	if err != nil {
		t.Fatal(err)
	}
	c.waitFor("the event", func() bool {
		return strings.Contains(c.eventText("workload.shell"), "a shell in the container was opened")
	})

	// The terminal ends with the role.
	devices, err := c.admin.identities().List(t.Context(), connect.NewRequest(&pb.IdentityServiceListRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	for _, device := range devices.Msg.GetDevices() {
		if device.GetName() == "phone" {
			if _, err := c.admin.identities().Revoke(t.Context(), connect.NewRequest(&pb.RevokeRequest{Change: change(), Id: device.GetId()})); err != nil {
				t.Fatal(err)
			}
		}
	}
	terminal.SetReadDeadline(time.Now().Add(30 * time.Second))
	var end web.TerminalEnd
	for end.Error == "" {
		var message []byte
		if err := websocket.Message.Receive(terminal, &message); err != nil {
			t.Fatalf("the terminal of a lost phone stays open: %v", err)
		}
		json.Unmarshal(message, &end)
	}
	c.waitFor("the end of the shell", func() bool { return arch.Hangups() == 1 })
}
