package container

import (
	"net/netip"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	dockerspec "github.com/moby/docker-image-spec/specs-go/v1"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/mount"
	"github.com/moby/moby/api/types/network"

	"github.com/kodykebab/firekeeper/internal/model"
)

func readerOf(change func(*container.InspectResponse)) settingsReader {
	details := container.InspectResponse{
		ID: strings.Repeat("a", 64), Name: "/shop-web-1", Config: &container.Config{Labels: map[string]string{}}, HostConfig: &container.HostConfig{},
	}
	change(&details)
	return settingsReader{details: details, image: &dockerspec.DockerOCIImageConfig{}}
}

func TestReadProgram(t *testing.T) {
	reader := readerOf(func(details *container.InspectResponse) {
		details.Config.Entrypoint, details.Config.Cmd = []string{"/start"}, []string{"serve", "--fast"}
		details.Config.Env = []string{"PATH=/bin", "TZ=UTC", "LEVEL=info", "EMPTY="}
		details.Config.User, details.Config.WorkingDir = "1000", "/srv"
	})
	reader.image.Entrypoint, reader.image.Cmd, reader.image.WorkingDir = []string{"/start"}, []string{"serve"}, "/srv/"
	reader.image.Env = []string{"PATH=/bin", "LEVEL=warn"}
	reader.readProgram()
	want := model.Container{Arguments: []string{"serve", "--fast"}, User: "1000", Environment: map[string]model.Value{"TZ": {Text: "UTC"}, "LEVEL": {Text: "info"}, "EMPTY": {}}}
	if !reflect.DeepEqual(reader.result.Container, want) || len(reader.result.Problems) > 0 {
		t.Errorf("read %+v, want %+v", reader.result, want)
	}

	reader = readerOf(func(details *container.InspectResponse) {
		details.Config.Entrypoint, details.Config.WorkingDir = []string{"/other"}, "/elsewhere"
	})
	reader.image.Entrypoint, reader.image.Cmd = []string{"/start"}, []string{"serve"}
	reader.readProgram()
	if got := reader.result.Container; !slices.Equal(got.Command, []string{"/other"}) || got.Arguments != nil || len(reader.result.Problems) != 1 {
		t.Errorf("read %+v", reader.result)
	}
}

func TestReadPorts(t *testing.T) {
	web, dns := network.MustParsePort("80/tcp"), network.MustParsePort("53/udp")
	reader := readerOf(func(details *container.InspectResponse) {
		details.HostConfig.PortBindings = network.PortMap{
			web: {{HostIP: netip.MustParseAddr("127.0.0.1"), HostPort: "8080"}},
			dns: {{HostIP: netip.MustParseAddr("0.0.0.0"), HostPort: "53"}, {HostIP: netip.MustParseAddr("::"), HostPort: "53"}},
		}
	})
	reader.readPorts()
	want := []model.Port{{Container: 53, Host: 53, Protocol: "udp", LAN: true}, {Container: 80, Host: 8080, Protocol: "tcp"}}
	if !slices.Equal(reader.result.Container.Ports, want) {
		t.Errorf("read %+v", reader.result.Container.Ports)
	}
}

func TestReadNames(t *testing.T) {
	for name, want := range map[string][]string{"/shop-web-1": {"web"}, "/shop_web_2": {"web"}, "/frontend": {"web", "frontend"}} {
		reader := readerOf(func(details *container.InspectResponse) {
			details.Name = name
			details.Config.Labels = map[string]string{"com.docker.compose.project": "shop", "com.docker.compose.service": "web", "com.docker.compose.depends_on": "db:service_healthy:false,cache:service_started:true"}
		})
		reader.readNames()
		needs := map[string]model.Condition{"db": model.ConditionHealthy, "cache": model.ConditionStarted}
		if !slices.Equal(reader.result.Names, want) || !reflect.DeepEqual(reader.result.DependsOn, needs) {
			t.Errorf("%s: read %v and %v", name, reader.result.Names, reader.result.DependsOn)
		}
	}
}

// TestRefusedSettings has one setting each that no container of Firekeeper can have.
func TestRefusedSettings(t *testing.T) {
	for name, change := range map[string]func(*container.InspectResponse){
		"host network":  func(details *container.InspectResponse) { details.HostConfig.NetworkMode = "host" },
		"other network": func(details *container.InspectResponse) { details.HostConfig.NetworkMode = "container:vpn" },
		"privileged":    func(details *container.InspectResponse) { details.HostConfig.Privileged = true },
		"capability":    func(details *container.InspectResponse) { details.HostConfig.CapAdd = []string{"CHOWN", "NET_ADMIN"} },
		"device": func(details *container.InspectResponse) {
			details.HostConfig.Devices = []container.DeviceMapping{{PathOnHost: "/dev/dri"}}
		},
		"processes": func(details *container.InspectResponse) { details.HostConfig.PidMode = "host" },
		"socket": func(details *container.InspectResponse) {
			details.Mounts = []container.MountPoint{{Type: mount.TypeBind, Source: "/var/run/docker.sock", Destination: "/var/run/docker.sock"}}
		},
		"the whole host": func(details *container.InspectResponse) {
			details.Mounts = []container.MountPoint{{Type: mount.TypeBind, Source: "/", Destination: "/host"}}
		},
		"missing directory": func(details *container.InspectResponse) {
			details.Mounts = []container.MountPoint{{Type: mount.TypeBind, Source: "/does/not/exist", Destination: "/data"}}
		},
	} {
		reader := readerOf(change)
		reader.checkRights()
		reader.readMounts()
		if len(reader.result.Problems) != 1 {
			t.Errorf("%s: the problems are %q", name, reader.result.Problems)
		}
	}
	reader := readerOf(func(details *container.InspectResponse) {
		details.HostConfig.CapAdd = []string{"CAP_CHOWN", "CAP_KILL"}
	})
	if reader.checkRights(); len(reader.result.Problems) > 0 {
		t.Errorf("the normal rights of Podman are a problem: %q", reader.result.Problems)
	}
}

func TestLostFiles(t *testing.T) {
	var changes []container.FilesystemChange
	for _, path := range []string{"/etc", "/etc/app", "/etc/app.conf", "/etc/app/key", "/etc/hosts", "/data", "/data/file", "/srv", "/srv/films", "/tmp/x", "/var", "/var/lib", "/var/lib/app", "/var/lib/app/db"} {
		changes = append(changes, container.FilesystemChange{Path: path, Kind: container.ChangeModify})
	}
	changes = append(changes, container.FilesystemChange{Path: "/usr/old", Kind: container.ChangeDelete})
	got := lostFiles(changes, []model.OldMount{{Path: "/data"}, {Path: "/srv/films"}})
	if want := []string{"/etc/app/key", "/etc/app.conf", "/var/lib/app/db"}; !slices.Equal(got, want) {
		t.Errorf("the lost files are %q, want %q", got, want)
	}
}

func TestWritableFileCannotBecomeASecret(t *testing.T) {
	file := filepath.Join(t.TempDir(), "config")
	if err := os.WriteFile(file, []byte("private"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, write := range []bool{true, false} {
		reader := readerOf(func(details *container.InspectResponse) {
			details.Mounts = []container.MountPoint{{Source: file, Destination: "/config", Type: mount.TypeBind, RW: write}}
		})
		reader.readMounts()
		if write {
			if len(reader.result.Mounts) != 0 || len(reader.result.Problems) != 1 {
				t.Error("converted a writable file")
			}
		} else if len(reader.result.Problems) != 0 || len(reader.result.Mounts) != 1 || !reader.result.Mounts[0].ReadOnly {
			t.Error("refused a read-only file")
		}
	}
}
