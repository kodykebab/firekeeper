package tests

import (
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
		if output, _ := command.CombinedOutput(); !strings.Contains(string(output), want) || strings.Contains(string(output), "hidden") {
			t.Errorf("%v: want %q in %s", arguments, want, output)
		}
	}
	run(server.URL+"/?key=not-hidden\n", "refused the message: 403", "channel", "set", "webhook", "phone")
	run("not a url\n", "must start with https://", "channel", "set", "webhook", "phone")
	run(server.URL+"/?key=hidden\n", "The first message arrived", "channel", "set", "webhook", "phone")
	run("", strings.TrimPrefix(server.URL, "http://"), "channel", "list")

	c.applyNotes("backup: { target: disk }\n", "    backup: { dump: [exit, \"3\"] }\n")
	c.waitFor("the problem", func() bool { return service.got() == "Firekeeper, The backup of notes failed" })

	service.close(true)
	c.applyNotes("backup: { target: disk }\n", "")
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
	run("", "", "channel", "rm", "phone")
	run("", "not found", "channel", "rm", "phone")
}
