package takeover

import (
	"strings"
	"testing"

	"github.com/moby/moby/api/types/container"
)

func TestProblem(t *testing.T) {
	for label, want := range map[string]string{
		"io.firekeeper.authority":       "Firekeeper created",
		"PODMAN_SYSTEMD_UNIT":           "systemd service",
		"com.docker.swarm.service.name": "cluster",
		"io.kubernetes.pod.name":        "cluster",
		"com.docker.compose.project":    "",
	} {
		details := container.InspectResponse{Config: &container.Config{Labels: map[string]string{label: "unit"}}, HostConfig: &container.HostConfig{}}
		if problem := Problem(details); (want == "") != (problem == "") || !strings.Contains(problem, want) {
			t.Errorf("%s: %q", label, problem)
		}
	}
	temporary := container.InspectResponse{Config: &container.Config{}, HostConfig: &container.HostConfig{AutoRemove: true}}
	if Problem(temporary) == "" {
		t.Error("a container that the runtime deletes has no problem")
	}
}

func TestComposeRejectsRawLabels(t *testing.T) {
	for _, label := range []string{"com.docker.compose.project", "com.docker.compose.service", "com.docker.compose.depends_on"} {
		labels := map[string]string{"com.docker.compose.project": "shop", "com.docker.compose.service": "web", label: "secret=value"}
		project, service, depends, valid := Compose(labels)
		if valid || strings.Contains(project, "secret") || service != "" || len(depends) > 0 {
			t.Fatalf("accepted invalid %s", label)
		}
	}
}
