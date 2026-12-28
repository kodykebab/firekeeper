package tests

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"connectrpc.com/connect"

	"github.com/kodykebab/firekeeper/internal/agent"
	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1/firekeeperv1connect"
	"github.com/kodykebab/firekeeper/internal/remote"
)

const cloudflareKey = "canary-api-key"

func (d device) cloudflare() firekeeperv1connect.CloudflareServiceClient {
	return firekeeperv1connect.NewCloudflareServiceClient(d.http, remote.URL)
}

type fakeTunnel struct {
	ID        string  `json:"id"`
	Name      string  `json:"name"`
	DeletedAt *string `json:"deleted_at"`
	Status    string  `json:"status"`
	origin    string
}

type fakeRecord struct {
	ID      string `json:"id"`
	Type    string `json:"type"`
	Name    string `json:"name"`
	Content string `json:"content"`
	Proxied bool   `json:"proxied"`
}

// fakeCloudflare has one account with the domain example.com, and example.org that the key cannot change. It ignores all filters of a list.
type fakeCloudflare struct {
	mutex   sync.Mutex
	key     string
	broken  string // calls whose path contains this text fail
	number  int
	tunnels []*fakeTunnel
	records []*fakeRecord
}

func newFakeCloudflare(t *testing.T) (*fakeCloudflare, string) {
	f := &fakeCloudflare{key: cloudflareKey}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /zones", func(writer http.ResponseWriter, request *http.Request) {
		account := map[string]string{"id": "home"}
		list(writer, request, []any{
			map[string]any{"id": "closed", "name": "example.org", "account": account}, map[string]any{"id": "zone", "name": "example.com", "account": account},
		})
	})
	mux.HandleFunc("/zones/closed/", func(writer http.ResponseWriter, _ *http.Request) { refuse(writer, http.StatusForbidden, "not allowed") })
	mux.HandleFunc("GET /accounts/home/cfd_tunnel", func(writer http.ResponseWriter, request *http.Request) { list(writer, request, f.tunnels) })
	mux.HandleFunc("POST /accounts/home/cfd_tunnel", func(writer http.ResponseWriter, request *http.Request) {
		f.number++
		tunnel := &fakeTunnel{ID: fmt.Sprint("tunnel-", f.number), Status: "healthy"}
		json.NewDecoder(request.Body).Decode(tunnel)
		f.tunnels = append(f.tunnels, tunnel)
		answer(writer, tunnel)
	})
	mux.HandleFunc("PUT /accounts/home/cfd_tunnel/{id}/configurations", func(writer http.ResponseWriter, request *http.Request) {
		var body struct {
			Config struct{ Ingress []struct{ Service string } }
		}
		json.NewDecoder(request.Body).Decode(&body)
		f.tunnel(request.PathValue("id")).origin = body.Config.Ingress[0].Service
		answer(writer, nil)
	})
	mux.HandleFunc("GET /accounts/home/cfd_tunnel/{id}/token", func(writer http.ResponseWriter, request *http.Request) {
		answer(writer, "token of "+request.PathValue("id"))
	})
	mux.HandleFunc("GET /accounts/home/cfd_tunnel/{id}", func(writer http.ResponseWriter, request *http.Request) {
		answer(writer, f.tunnel(request.PathValue("id")))
	})
	mux.HandleFunc("DELETE /accounts/home/cfd_tunnel/{id}", func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Query().Get("cascade") != "true" {
			refuse(writer, http.StatusBadRequest, "the tunnel has active connections")
			return
		}
		now := "2026-12-28T10:00:00Z"
		f.tunnel(request.PathValue("id")).DeletedAt = &now
		answer(writer, nil)
	})
	mux.HandleFunc("GET /zones/zone/dns_records", func(writer http.ResponseWriter, request *http.Request) { list(writer, request, f.records) })
	mux.HandleFunc("POST /zones/zone/dns_records", func(writer http.ResponseWriter, request *http.Request) {
		record := &fakeRecord{}
		json.NewDecoder(request.Body).Decode(record)
		for _, other := range f.records {
			if other.Name == record.Name {
				refuse(writer, http.StatusBadRequest, "A record with that host already exists.")
				return
			}
		}
		f.add(record)
		answer(writer, record)
	})
	mux.HandleFunc("DELETE /zones/zone/dns_records/{id}", func(writer http.ResponseWriter, request *http.Request) {
		for index, record := range f.records {
			if record.ID == request.PathValue("id") {
				f.records = append(f.records[:index:index], f.records[index+1:]...)
				answer(writer, nil)
				return
			}
		}
		refuse(writer, http.StatusNotFound, "the record does not exist")
	})
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		f.mutex.Lock()
		defer f.mutex.Unlock()
		switch {
		case request.Header.Get("Authorization") != "Bearer "+f.key:
			refuse(writer, http.StatusForbidden, "Invalid API Token")
		case f.broken != "" && strings.Contains(request.URL.Path, f.broken):
			refuse(writer, http.StatusInternalServerError, "try again")
		default:
			mux.ServeHTTP(writer, request)
		}
	}))
	t.Cleanup(server.Close)
	return f, server.URL
}

func list[T any](writer http.ResponseWriter, request *http.Request, entries []T) {
	page, _ := strconv.Atoi(request.URL.Query().Get("page"))
	size, _ := strconv.Atoi(request.URL.Query().Get("per_page"))
	start := min((page-1)*size, len(entries))
	answer(writer, entries[start:min(start+size, len(entries))])
}

func answer(writer http.ResponseWriter, result any) {
	json.NewEncoder(writer).Encode(map[string]any{"success": true, "errors": []any{}, "result": result})
}

func refuse(writer http.ResponseWriter, status int, text string) {
	writer.WriteHeader(status)
	json.NewEncoder(writer).Encode(map[string]any{"success": false, "errors": []any{map[string]string{"message": text}}})
}

func (f *fakeCloudflare) tunnel(id string) *fakeTunnel {
	for _, tunnel := range f.tunnels {
		if tunnel.ID == id {
			return tunnel
		}
	}
	return &fakeTunnel{}
}

func (f *fakeCloudflare) add(record *fakeRecord) {
	f.number++
	record.ID = fmt.Sprint("record-", f.number)
	f.records = append(f.records, record)
}

func (f *fakeCloudflare) set(change func()) {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	change()
}

// content returns where a name leads, or nothing.
func (f *fakeCloudflare) content(name string) string {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	for _, record := range f.records {
		if record.Name == name {
			return record.Content
		}
	}
	return ""
}

// visitTunnel asks the router as cloudflared does.
func visitTunnel(t *testing.T, socket, host string) (status int, body string) {
	t.Helper()
	client := http.Client{Transport: &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", socket)
	}}}
	request, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://"+host, nil)
	if err != nil {
		t.Fatal(err)
	}
	response, err := client.Do(request)
	if err != nil {
		return 0, err.Error()
	}
	defer response.Body.Close()
	content, _ := io.ReadAll(response.Body)
	return response.StatusCode, string(content)
}

// TestCloudflare gives an app a public name and takes everything back, while the user has other records in the domain.
func TestCloudflare(t *testing.T) {
	account, url := newFakeCloudflare(t)
	var log bytes.Buffer
	c := newCluster(t)
	c.cloudflareURL = url
	c.captureLog(slog.New(slog.NewTextHandler(&lockedWriter{writer: &log}, &slog.HandlerOptions{Level: slog.LevelDebug})))
	authority, err := c.admin.identities().WhoAmI(t.Context(), connect.NewRequest(&pb.WhoAmIRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	gone := "2026-01-01T00:00:00Z"
	account.set(func() {
		account.tunnels = append(account.tunnels, &fakeTunnel{ID: "tunnel-gone", Name: "firekeeper-" + authority.Msg.GetAuthorityId(), DeletedAt: &gone})
		account.add(&fakeRecord{Type: "A", Name: "www.example.com", Content: "203.0.113.7"})
		for number := range 60 {
			account.add(&fakeRecord{Type: "CNAME", Name: fmt.Sprintf("mine-%d.example.com", number), Content: "other.cfargotunnel.com"})
		}
	})

	directory, err := os.MkdirTemp("", "fk") // the path of a socket must be short
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(directory) })
	home, socket, tokenFile := freeAddress(t), filepath.Join(directory, "public.sock"), ""
	arch, _ := c.addNode("arch", runsRouter(home), func(options *agent.Options) {
		options.PublicSocket = socket
		tokenFile = filepath.Join(options.Directory, "tunnel-token")
	})
	c.waitForNode("arch", pb.Connectivity_CONNECTIVITY_ONLINE)
	public := func(stack, host string) string {
		return strings.Replace(routeManifest(stack, "arch", stack+".local"), "port: 8080 }", "port: 8080, public_host: "+host+" }", 1)
	}
	ids := map[string]string{}
	for stack, manifest := range map[string]string{
		"notes": public("notes", "notes.example.com"), "shop": public("shop", "www.example.com"), "photos": routeManifest("photos", "arch", "photos.local"),
	} {
		if _, err := c.apply(c.admin, manifest); err != nil {
			t.Fatal(err)
		}
		c.waitForSummary(stack, pb.Summary_SUMMARY_RUNNING)
		ids[stack] = c.workload(stack).GetId()
		arch.Serve(ids[stack], answerHTTP(ids[stack]))
	}
	if problem := c.workload("notes").GetPublicProblem(); !strings.Contains(problem, "fk cloudflare connect") {
		t.Errorf("the problem without a connection is %q", problem)
	}
	_, err = c.apply(c.admin, public("wiki", "notes.example.com"))
	wantCode(t, "a second workload with the public host", err, connect.CodeInvalidArgument)

	connectWith := func(key string) error {
		_, err := c.admin.cloudflare().Connect(t.Context(), connect.NewRequest(&pb.CloudflareServiceConnectRequest{ApiKey: key}))
		return err
	}
	wantCode(t, "a wrong key", connectWith("canary-wrong-key"), connect.CodeInvalidArgument)
	// The tunnel exists, but the controller could not save it.
	account.set(func() { account.broken = "/token" })
	wantCode(t, "a failure of Cloudflare", connectWith(cloudflareKey), connect.CodeUnavailable)
	account.set(func() { account.broken = "" })
	if err := connectWith(cloudflareKey); err != nil {
		t.Fatal(err)
	}
	account.set(func() {
		if len(account.tunnels) != 2 || account.tunnels[1].origin != "unix:/run/firekeeper-agent/public.sock" {
			t.Errorf("%d tunnels, the second one is %+v", len(account.tunnels), account.tunnels[1])
		}
	})
	tunnelName := account.tunnels[1].ID + ".cfargotunnel.com"

	c.waitFor("the app has its address", func() bool { return c.workload("notes").GetPublicUrl() == "https://notes.example.com" })
	if content := account.content("notes.example.com"); content != tunnelName {
		t.Errorf("the name leads to %q", content)
	}
	if problem := c.workload("shop").GetPublicProblem(); !strings.Contains(problem, "already exists") || account.content("www.example.com") != "203.0.113.7" {
		t.Errorf("the name of the user leads to %q, and the problem is %q", account.content("www.example.com"), problem)
	}
	c.waitFor("the token is on the router node", func() bool {
		token, _ := os.ReadFile(tokenFile)
		return string(token) == "token of "+account.tunnels[1].ID
	})
	if information, err := os.Stat(tokenFile); err != nil || information.Mode().Perm() != 0o600 {
		t.Errorf("the mode of the token is %v, %v", information.Mode(), err)
	}
	wantAnswer := func() {
		t.Helper()
		if status, body := visitTunnel(t, socket, "notes.example.com"); status != http.StatusOK || body != ids["notes"] {
			t.Errorf("the public name answers %d %q", status, body)
		}
		for _, host := range []string{"photos.local", "notes.local", "example.com"} {
			if status, _ := visitTunnel(t, socket, host); status != http.StatusNotFound {
				t.Errorf("a stranger gets %d for %s", status, host)
			}
		}
	}
	wantAnswer()
	c.stop()
	wantAnswer()
	c.startController()
	c.waitForNode("arch", pb.Connectivity_CONNECTIVITY_ONLINE)

	if _, err := c.apply(c.admin, routeManifest("notes", "arch", "notes.local")); err != nil {
		t.Fatal(err)
	}
	c.waitFor("the name is gone", func() bool {
		status, _ := visitTunnel(t, socket, "notes.example.com")
		return status == http.StatusNotFound && account.content("notes.example.com") == ""
	})
	if _, err := c.apply(c.admin, public("notes", "notes.example.com")); err != nil {
		t.Fatal(err)
	}
	c.waitFor("the name is back", func() bool { return account.content("notes.example.com") == tunnelName })

	disconnect := func() {
		t.Helper()
		if _, err := c.admin.cloudflare().Disconnect(t.Context(), connect.NewRequest(&pb.CloudflareServiceDisconnectRequest{})); err != nil {
			t.Fatal(err)
		}
	}
	status := func() *pb.Cloudflare {
		response, err := c.admin.cloudflare().Get(t.Context(), connect.NewRequest(&pb.CloudflareServiceGetRequest{}))
		if err != nil {
			t.Fatal(err)
		}
		return response.Msg.GetCloudflare()
	}
	account.set(func() { account.broken = "/cfd_tunnel" })
	disconnect()
	c.waitFor("the token is gone", func() bool { _, err := os.Stat(tokenFile); return os.IsNotExist(err) })
	c.waitFor("the user sees the problem", func() bool { return status().GetLeaving() && status().GetProblem() != "" })
	c.stop()
	account.set(func() { account.broken = "" })
	c.startController()
	c.waitFor("the tunnel is gone", func() bool { return status() != nil && !status().GetConnected() })
	account.set(func() {
		// The domain that the key cannot change must not stop the disconnect.
		if account.tunnels[1].DeletedAt == nil || len(account.records) != 61 {
			t.Errorf("the account keeps the tunnel %+v and %d records", account.tunnels[1], len(account.records))
		}
	})

	if err := connectWith(cloudflareKey); err != nil {
		t.Fatal(err)
	}
	account.set(func() { account.key = "another key" })
	disconnect()
	c.waitFor("the refused key is gone", func() bool { return !status().GetConnected() })
	if text := c.eventText("cloudflare.disconnected"); !strings.Contains(text, "Delete the tunnel") {
		t.Errorf("the event says %q", text)
	}
	c.stop()
	if strings.Contains(log.String(), "canary") || strings.Contains(log.String(), "token of") {
		t.Error("the log contains the API key or the token")
	}
}
