package model

import (
	"errors"
	"reflect"
	"regexp"
)

// RestartNever is the restart policy of each container that Firekeeper manages.
const RestartNever = "no"

var (
	containerIDPattern   = regexp.MustCompile(`^[0-9a-f]{64}$`)
	restartPolicyPattern = regexp.MustCompile(`^(no|always|unless-stopped|on-failure(:[1-9][0-9]{0,8})?)$`)
)

// ExistingContainer is a container that another tool created. Firekeeper starts and stops it, but never creates or deletes it.
type ExistingContainer struct {
	ID string `json:"id"`
	// RestartPolicy is the setting from before the takeover. The agent puts it back at the end.
	RestartPolicy string `json:"restart_policy"`
}

func (e ExistingContainer) problem() error {
	switch {
	case !containerIDPattern.MatchString(e.ID):
		return errors.New("existing.id must be the full ID of a container")
	case !restartPolicyPattern.MatchString(e.RestartPolicy):
		return errors.New("existing.restart must be the present restart policy: no, always, unless-stopped or on-failure")
	}
	return nil
}

// Problem returns why the configuration is not valid for an existing container.
func (c Container) Problem() error {
	if c.Existing == nil {
		return nil
	}
	if !reflect.DeepEqual(c, Container{Existing: c.Existing, LAN: c.LAN}) {
		return errors.New("an existing container keeps its own settings. Only existing and lan are possible")
	}
	return c.Existing.problem()
}

// TakesOver reports whether the workload is an existing container.
func (i Intent) TakesOver() bool { return i.Container != nil && i.Container.Existing != nil }

// RestartPolicy returns what the runtime of an existing container should have. Two programs that restart it would fight.
func (i Intent) RestartPolicy() string {
	if i.Desired == DesiredRemoved {
		return i.Container.Existing.RestartPolicy
	}
	return RestartNever
}
