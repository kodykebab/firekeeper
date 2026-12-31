package tests

import (
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	pbconnect "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1/firekeeperv1connect"
	"github.com/kodykebab/firekeeper/internal/model"
	"github.com/kodykebab/firekeeper/internal/remote"
)

func (d device) channels() pbconnect.ChannelServiceClient {
	return pbconnect.NewChannelServiceClient(d.http, remote.URL)
}

// inbox is a service that takes messages.
type inbox struct {
	mutex  sync.Mutex
	closed bool
	titles []string
}

func (i *inbox) ServeHTTP(writer http.ResponseWriter, request *http.Request) {
	i.mutex.Lock()
	defer i.mutex.Unlock()
	body, _ := io.ReadAll(request.Body)
	var message model.Message
	if i.closed || request.URL.Query().Get("key") != "hidden" || json.Unmarshal(body, &message) != nil {
		writer.WriteHeader(http.StatusForbidden)
		return
	}
	i.titles = append(i.titles, message.Title)
}

func (i *inbox) close(closed bool) {
	i.mutex.Lock()
	defer i.mutex.Unlock()
	i.closed = closed
}

func (i *inbox) got() string {
	i.mutex.Lock()
	defer i.mutex.Unlock()
	return strings.Join(i.titles, ", ")
}

func TestUpdateMessages(t *testing.T) {
	t.Parallel()
	c := imageCluster(t)
	c.stop()
	c.configuration.MessageDelay = 800 * time.Millisecond
	c.startController()
	c.waitForNode("arch", pb.Connectivity_CONNECTIVITY_ONLINE)
	line := c.commandLine(pb.Role_ROLE_ADMIN)
	setup := func(name string, flags ...string) *inbox {
		box := &inbox{}
		server := httptest.NewServer(box)
		t.Cleanup(server.Close)
		cmd := line.command(append([]string{"channel", "set", "webhook", name, "--category", "updates"}, flags...)...)
		cmd.Stdin = strings.NewReader(server.URL + "/?key=hidden\n")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatal(err, string(out))
		}
		return box
	}
	shop := setup("shop", "--stack", "shop")
	other := setup("elsewhere", "--stack", "other")
	failures := setup("failed", "--errors-only")
	for range 2 {
		_, err := c.admin.catalog().CheckImage(t.Context(), connect.NewRequest(&pb.CheckImageRequest{Change: change(), Stack: "shop", Workload: "web", Current: registryFixture}))
		if err != nil {
			t.Fatal(err)
		}
	}
	c.waitFor("an update notification", func() bool { return strings.Contains(shop.got(), "Update available for shop") })
	c.stop()
	c.startController()
	c.waitForNode("arch", pb.Connectivity_CONNECTIVITY_ONLINE)
	if out, err := line.command("app", "update", "shop", "@web", "--yes").CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
	c.waitLonger("the update result", func() bool { return strings.Contains(shop.got(), "Update complete for shop") })
	if strings.Count(shop.got(), "Update available") != 1 || strings.Contains(other.got(), "for shop") || strings.Contains(failures.got(), "for shop") {
		t.Fatal(shop.got(), other.got(), failures.got())
	}
}

// TestMessages follows a failing backup, a service that is away, and a restart of the controller.
func TestMessages(t *testing.T) {
	c := newBackupCluster(t)
	c.stop()
	c.configuration.MessageDelay = 800 * time.Millisecond
	c.startController()
	service := &inbox{}
	server := httptest.NewServer(service)
	defer server.Close()
	line := c.commandLine(pb.Role_ROLE_ADMIN)
	run := func(input, want string, arguments ...string) {
		t.Helper()
		command := line.command(arguments...)
		command.Stdin = strings.NewReader(input)
		if output, err := command.CombinedOutput(); want == "" && err != nil || !strings.Contains(string(output), want) || strings.Contains(string(output), "hidden") {
			t.Errorf("%v: want %q in %s", arguments, want, output)
		}
	}
	run(server.URL+"/?key=not-hidden\n", "refused the message: 403", "channel", "set", "webhook", "phone")
	run("not a url\n", "must start with https://", "channel", "set", "webhook", "phone")
	run(server.URL+"/?key=hidden\n", "The first message arrived", "channel", "set", "webhook", "phone", "--category", "tasks", "--stack", "notes")
	run("", "tasks / stacks notes", "channel", "list")
	run("", strings.TrimPrefix(server.URL, "http://"), "channel", "list")
	run("", "choose nodes", "channel", "filter", "phone", "--category", "invalid")
	run("", "a stack name", "channel", "filter", "phone", "--stack", "NotValid")
	run("", "storage forecasts are warnings", "channel", "filter", "phone", "--category", "storage", "--errors-only")
	run("", "no stack", "channel", "filter", "phone", "--stack", "notes", "--category", "storage")
	run("", "", "channel", "filter", "phone", "--stack", "notes", "--category", "backups", "--errors-only")
	run("", "errors only / backups / stacks notes", "channel", "list")

	c.applyNotes("backup: { target: disk }\n", "    backup: { dump: [exit, \"3\"] }\n")
	c.waitFor("the problem", func() bool { return service.got() == "Firekeeper, The backup of notes failed" })

	other := &inbox{}
	destination := httptest.NewServer(other)
	defer destination.Close()
	run(destination.URL+"/?key=hidden\n", "pending messages", "channel", "set", "webhook", "phone")
	run("", "", "channel", "filter", "phone", "--category", "deployments")
	run("", "deployments", "channel", "list")
	service.close(true)
	c.applyNotes("backup: { target: disk }\n", "")
	c.waitForBackups(1)
	c.waitFor("a failed delivery", func() bool { return c.eventText("channel.failed") != "" })
	response, err := c.admin.channels().ListChannels(t.Context(), connect.NewRequest(&pb.ListChannelsRequest{}))
	if err != nil || len(response.Msg.GetChannels()) != 1 || !strings.Contains(response.Msg.GetChannels()[0].GetProblem(), "403") {
		t.Errorf("the channel: %v, %v", response, err)
	}
	if text := c.eventText("channel.failed") + c.eventText("channel.set"); strings.Contains(text, "hidden") {
		t.Errorf("an event shows the URL: %s", text)
	}
	c.stop()
	service.close(false)
	c.startController()
	c.waitFor("the solution", func() bool {
		return service.got() == "Firekeeper, The backup of notes failed, The backup of notes works again"
	})
	time.Sleep(time.Second)
	if got := service.got(); strings.Count(got, ",") != 2 {
		t.Errorf("too many messages: %s", got)
	}
	if got := other.got(); got != "Firekeeper" {
		t.Fatalf("replacement got a private message: %s", got)
	}
	run("", "", "channel", "filter", "phone", "--all")
	run("", "all", "channel", "list")
	run("", "", "channel", "rm", "phone")
	run("", "not found", "channel", "rm", "phone")
}

// TestBrokenChannelDelaysNoOther gives one channel more old messages than a pass can send.
func TestBrokenChannelDelaysNoOther(t *testing.T) {
	c := newCluster(t)
	c.stop()
	c.configuration.MessageDelay = 400 * time.Millisecond
	c.startController()
	broken, working := &inbox{}, &inbox{}
	for name, service := range map[string]*inbox{"broken": broken, "working": working} {
		server := httptest.NewServer(service)
		defer server.Close()
		_, err := c.admin.channels().SetChannel(t.Context(), connect.NewRequest(&pb.SetChannelRequest{
			Change: change(), Name: name, Kind: pb.ChannelKind_CHANNEL_KIND_WEBHOOK, Url: server.URL + "/?key=hidden",
		}))
		if err != nil {
			t.Fatal(err)
		}
	}
	broken.close(true)
	c.stop()
	c.changeDatabase("firekeeper.db", func(database *sql.DB) error {
		for range 30 {
			if _, err := database.Exec(`INSERT INTO messages (channel, content, created_at) VALUES ('broken', '{"title":"old"}', 1)`); err != nil {
				return err
			}
		}
		_, err := database.Exec(`INSERT INTO messages (channel, content, created_at) VALUES ('working', '{"title":"new"}', 2)`)
		return err
	})
	c.startController()
	c.waitFor("the message of the channel that works", func() bool { return strings.HasSuffix(working.got(), "new") })
}
