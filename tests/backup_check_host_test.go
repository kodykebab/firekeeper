package tests

import (
	"math/rand/v2"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/transport"
)

// TestHostBackupCheck uses an app that knows from its data that it is a copy. It ends when it reaches too little or too
// much.
func TestHostBackupCheck(t *testing.T) {
	h := newHost(t)
	address, err := transport.LANAddress()
	if err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp", net.JoinHostPort(address, "0"))
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	self := strings.Replace(listener.Addr().String(), ":", " ", 1)

	volumes, data := h.volume()
	h.setBackupTarget()
	script := `trap 'exit 0' TERM; if [ -e /data/ran ]; then
wget -T 5 -qO- http://db/hostname > /dev/null || exit 3
nc -w 3 -z 1.1.1.1 443 && exit 4
nc -w 3 -z ` + self + ` && exit 5
grep -q first /data/ran || exit 6
echo copy >> /data/ran
else echo first > /data/ran; fi
while :; do sleep 0.1; done`
	workloads := shell("db", "sleep 1; httpd -f -p 80 -h /etc", ", init: true") + "    health: { tcp: 80, interval: 1s }\n" +
		shell("web", script, ", mounts: [{ volume: data, path: /data }]") + "    depends_on: { db: healthy }\n"
	h.applyWorkloads(volumes, workloads)
	h.waitFor("the app has data", func() bool { _, err := os.Stat(filepath.Join(data, "ran")); return err == nil })
	h.applyWorkloads("backup: { target: disk }\n"+volumes, workloads)
	h.waitForBackup()
	h.waitLonger("the check after the first backup", func() bool { return h.backupState().GetCheck() != nil })
	if check := h.backupState().GetCheck(); check.GetError() != "" {
		t.Fatal(check.GetError())
	}

	before := h.instances()
	for round := range 4 {
		id := h.startCheck()
		time.Sleep(time.Duration(rand.IntN(8000)) * time.Millisecond)
		h.kill()
		h.start()
		if problem := h.requestEnd(id); problem != "" {
			t.Errorf("round %d: %s", round, problem)
		}
		if _, err := os.Stat(filepath.Join(h.volumes, ".check")); !os.IsNotExist(err) {
			t.Errorf("round %d: the files of the check are left over: %v", round, err)
		}
	}
	after := h.instances()
	if len(after) != len(before) || after[0].StartedAt != before[0].StartedAt || after[1].StartedAt != before[1].StartedAt {
		t.Errorf("the app did not stay as it was: %v, then %v", before, after)
	}
	if content, err := os.ReadFile(filepath.Join(data, "ran")); err != nil || string(content) != "first\n" {
		t.Errorf("a copy wrote to the volume of the app: %q, %v", content, err)
	}
}

func (h *host) startCheck() (id string) {
	h.Helper()
	request, err := h.admin.backups().CheckBackup(h.Context(), connect.NewRequest(&pb.CheckBackupRequest{Change: change(), Stack: h.name}))
	if err != nil {
		h.Fatal(err)
	}
	return request.Msg.GetRequestId()
}
