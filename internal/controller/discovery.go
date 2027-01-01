package controller

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	"connectrpc.com/connect"

	"github.com/kodykebab/firekeeper/internal/controller/store"
	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/model"
	"github.com/kodykebab/firekeeper/internal/wire"
)

const (
	// discoveryAge leaves room for one scan interval, one challenge interval and a slow scan.
	discoveryAge      = 75 * time.Second
	maximumDiscovered = 256
)

// discoveries holds the last inventory of each node. A restart forgets it.
type discoveries struct {
	mutex sync.Mutex
	nodes map[string]discovery
}

type discovery struct {
	directories          []*pb.DirectoryUsage
	truncatedDirectories bool
	devices              []*pb.StorageDevice
	mounts               []*pb.MountedFilesystem
	workloads            []model.Discovered
	failed               []string
	at                   time.Time
	session              *session
}

func (d *discoveries) put(nodeID string, found discovery) {
	d.mutex.Lock()
	defer d.mutex.Unlock()
	if d.nodes == nil {
		d.nodes = map[string]discovery{}
	}
	d.nodes[nodeID] = found
}

func (d *discoveries) of(nodeID string) discovery {
	d.mutex.Lock()
	defer d.mutex.Unlock()
	return d.nodes[nodeID]
}

// observedID is the public ID of a discovered workload. It stays when another tool creates the
// workload again.
func observedID(nodeID string, workload model.Discovered) string {
	hash := sha256.Sum256([]byte(nodeID + "\x00" + workload.Key))
	return hex.EncodeToString(hash[:6])
}

// inventory takes the list of workloads that Firekeeper does not manage.
func (s *agentSession) inventory(ctx context.Context, message *pb.Inventory) error {
	if len(message.GetDirectories()) > 128 || len(message.GetDevices()) > 64 || len(message.GetMounts()) > 16 || len(message.GetWorkloads()) > maximumDiscovered || len(message.GetFailedRuntimes()) > maximumDiscovered {
		return connect.NewError(connect.CodeInvalidArgument, errors.New("the inventory is too long"))
	}
	at, valid := s.fleet.sampledAt(s.live, message.GetChallenge(), message.GetSampleAge().AsDuration())
	if !valid || time.Since(at) >= discoveryAge {
		return nil
	}
	found := discovery{directories: message.GetDirectories(), truncatedDirectories: message.GetTruncatedDirectories(), devices: message.GetDevices(), mounts: message.GetMounts(), failed: message.GetFailedRuntimes(), at: at, session: s.live}
	for _, workload := range message.GetWorkloads() {
		found.workloads = append(found.workloads, wire.ToDiscovered(workload))
	}
	s.discoveries.put(s.node.ID, found)
	defer s.fleet.ring()
	return s.saveObserved(ctx, found)
}

// saveObserved saves the changes of the observed workloads and records an event for each new state.
func (s *agentSession) saveObserved(ctx context.Context, found discovery) error {
	return s.store.Write(ctx, actorController, func(tx *store.Tx) error {
		known, err := tx.Observed(s.node.ID)
		if err != nil {
			return err
		}
		for _, observed := range known {
			before := observed.Workload
			now, current := found.find(before)
			if !current || reflect.DeepEqual(now, before) && found.at.Sub(observed.SeenAt) < saveInterval {
				continue
			}
			observed.Workload, observed.SeenAt = now, found.at
			if err := tx.SaveObserved(observed); err != nil {
				return err
			}
			if text := transition(before, now); text != "" {
				severity := store.SeverityInfo
				if now.State == model.ObservedCrashed {
					severity = store.SeverityWarning
				}
				if err := tx.AddEvent(store.Event{Kind: "observed.changed", Severity: severity, Node: s.node.Name, Workload: now.Name, Message: text}); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

// find returns the present state of a workload. It is not current when its runtime did not answer.
func (d discovery) find(known model.Discovered) (now model.Discovered, current bool) {
	index := slices.IndexFunc(d.workloads, func(workload model.Discovered) bool { return workload.Key == known.Key })
	if index >= 0 {
		return d.workloads[index], true
	}
	if slices.Contains(d.failed, known.Runtime) {
		return known, false
	}
	known.State, known.RawState, known.StartedAt = model.ObservedMissing, "", time.Time{}
	return known, true
}

func transition(before, now model.Discovered) string {
	switch {
	case before.State != now.State:
		return "the state changed from " + string(before.State) + " to " + string(now.State)
	case now.State == model.ObservedRunning && !now.StartedAt.Equal(before.StartedAt):
		return "the workload started again"
	}
	return ""
}

func (c *Controller) inventoryOf(id string) (discovery, bool) {
	found, live := c.discoveries.of(id), c.fleet.node(id)
	return found, time.Since(found.at) < discoveryAge && live.online() && live.sleepAnnounced.IsZero() && c.fleet.isCurrent(found.session)
}

// discoveredView returns the discovered workloads of a node, and the observed ones that the
// last inventory does not contain.
func (found discovery) discoveredView(tx *store.Tx, node store.Node, fresh, admin bool) ([]*pb.Discovered, error) {
	saved, err := tx.Observed(node.ID)
	if err != nil {
		return nil, err
	}
	var views []*pb.Discovered
	add := func(workload model.Discovered, at time.Time, observed, fresh bool) {
		view := wire.FromDiscovered(workload)
		view.Id, view.Node, view.Observed, view.Fresh, view.Age = observedID(node.ID, workload), node.Name, observed, fresh, wire.AgeOf(at)
		view.CanAdminister = admin
		switch {
		case workload.Kind == model.DiscoveredVM:
			view.TakeoverProblem = "use the VM UUID in a manifest"
		case slices.Contains(found.failed, workload.Runtime):
			view.Fresh = false
			view.TakeoverProblem = "the runtime did not answer. Refresh after it reconnects"
		case !fresh:
			view.TakeoverProblem = "the inventory is stale. Wait for a fresh scan"
		case workload.State == model.ObservedMissing:
			view.TakeoverProblem = "the container is missing"
		case workload.RuntimeID == "":
			view.TakeoverProblem = "upgrade the agent to report container IDs"
		case workload.Runtime == "":
			view.TakeoverProblem = "the agent did not report the runtime"
		case workload.TakeoverProblem == "" && workload.State != model.ObservedRunning && workload.State != model.ObservedStopped && workload.State != model.ObservedCreated:
			view.TakeoverProblem = "wait for a running or stopped container"
		}
		views = append(views, view)
	}
	isObserved := map[string]bool{}
	for _, observed := range saved {
		isObserved[observed.Workload.Key] = true
	}
	for _, workload := range found.workloads {
		add(workload, found.at, isObserved[workload.Key], fresh)
		delete(isObserved, workload.Key)
	}
	for _, observed := range saved {
		if isObserved[observed.Workload.Key] {
			workload, current := found.find(observed.Workload)
			if !fresh {
				workload = observed.Workload
			}
			add(workload, observed.SeenAt, true, fresh && current)
		}
	}
	slices.SortStableFunc(views, func(a, b *pb.Discovered) int { return strings.Compare(a.GetName(), b.GetName()) })
	reviewTakeovers(views, len(found.workloads) >= maximumDiscovered)
	return views, nil
}

// findObserved returns the observed workload with the ID, and its node.
func (c *Controller) findObserved(ctx context.Context, tx *store.Tx, id string, role store.Role) (store.Observed, store.Node, error) {
	nodes, err := tx.Nodes()
	if err != nil {
		return store.Observed{}, store.Node{}, err
	}
	for _, node := range nodes {
		known, err := tx.Observed(node.ID)
		if err != nil {
			return store.Observed{}, store.Node{}, err
		}
		for _, observed := range known {
			if observed.ID == id {
				return observed, node, callerOf(ctx).require(role, node.ID, "")
			}
		}
	}
	return store.Observed{}, store.Node{}, store.ErrNotFound
}
