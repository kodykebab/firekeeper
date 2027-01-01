package takeover

import (
	"cmp"
	"regexp"
	"strings"

	"github.com/kodykebab/firekeeper/internal/model"
)

var identifier = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,127}$`)

// Compose reads only project, service and dependency names from Docker or Podman labels.
func Compose(labels map[string]string) (project, service string, dependencies map[string]model.Condition, valid bool) {
	project = cmp.Or(labels["com.docker.compose.project"], labels["io.podman.compose.project"])
	service = labels["com.docker.compose.service"]
	if project != "" && !identifier.MatchString(project) {
		return "", "", nil, false
	}
	if service != "" && !identifier.MatchString(service) {
		return project, "", nil, false
	}
	raw := labels["com.docker.compose.depends_on"]
	if raw == "" {
		return project, service, nil, true
	}
	dependencies = map[string]model.Condition{}
	// Compose writes "db:service_healthy:false,cache:service_started:true".
	for entry := range strings.SplitSeq(raw, ",") {
		name, rest, _ := strings.Cut(entry, ":")
		condition, restart, _ := strings.Cut(rest, ":")
		if !identifier.MatchString(name) || len(dependencies) >= 64 || restart != "" && restart != "true" && restart != "false" {
			return project, "", nil, false
		}
		switch condition {
		case "service_healthy":
			dependencies[name] = model.ConditionHealthy
		case "service_started":
			dependencies[name] = model.ConditionStarted
		default:
			return project, "", nil, false
		}
	}
	return project, service, dependencies, true
}
