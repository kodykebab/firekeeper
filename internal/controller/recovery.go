package controller

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"connectrpc.com/connect"
	"github.com/google/uuid"

	"github.com/kodykebab/firekeeper/internal/controller/store"
	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/model"
	"github.com/kodykebab/firekeeper/internal/tunnel"
	"github.com/kodykebab/firekeeper/internal/wire"
)

const (
	savedIntentsTimeout = 10 * time.Second
	releaseTimeout      = 10 * time.Second
	announceInterval    = 30 * time.Second
)

// announceMove tells the agents of a restored controller where it listens now, until it agrees
// with each of them.
func (c *Controller) announceMove(ctx context.Context) {
	for ctx.Err() == nil {
		var nodes []store.Node
		err := c.store.Read(ctx, func(tx *store.Tx) (err error) {
			nodes, err = tx.Nodes()
			return err
		})
		if err != nil {
			c.log.Error("cannot read the nodes", "error", err)
		}
		nodes = slices.DeleteFunc(nodes, func(node store.Node) bool { return node.Epoch >= c.epoch })
		if err == nil && len(nodes) == 0 {
			return
		}
		move := tunnel.Move{Epoch: c.epoch, Addresses: c.addresses()}
		for _, node := range nodes {
			if !node.Approved || c.fleet.node(node.ID).online() {
				continue
			}
			if err := tunnel.Announce(ctx, c.key, tunnel.Node{Key: node.Key, Addresses: node.Information.Addresses, Dial: c.dial}, move); err != nil && ctx.Err() == nil {
				c.log.Warn("cannot tell a node that the controller moved", "node", node.Name, "error", err)
			}
		}
		select {
		case <-ctx.Done():
		case <-time.After(announceInterval):
		}
	}
}

// difference is one workload on which a restored controller and an agent disagree.
type difference struct {
	id         string
	controller *store.Workload      // nil when only the agent knows the workload
	agent      *model.EncodedIntent // nil when only the controller knows it
}

// differences compares the histories. Only a restore can make the controller forget that a
// workload is gone, so a workload that the agent does not know counts only then.
func differences(controller []store.Workload, agent []model.EncodedIntent, restored bool) []difference {
	known := map[string]*store.Workload{}
	for index := range controller {
		known[controller[index].Intent.WorkloadID] = &controller[index]
	}
	var result []difference
	for index := range agent {
		theirs := &agent[index]
		mine := known[theirs.WorkloadID]
		delete(known, theirs.WorkloadID)
		if mine == nil || theirs.Generation > mine.Intent.Generation || theirs.Generation == mine.Intent.Generation && theirs.Hash != mine.Hash {
			result = append(result, difference{theirs.WorkloadID, mine, theirs})
		}
	}
	for id, mine := range known {
		if restored {
			result = append(result, difference{id: id, controller: mine})
		}
	}
	return result
}

// historyOf returns what the controller knows about a node. An old copy that the agent no longer has is no difference.
func historyOf(tx *store.Tx, nodeID string, agent []model.EncodedIntent) ([]store.Workload, error) {
	workloads, err := tx.NodeWorkloads(nodeID)
	if err != nil {
		return nil, err
	}
	copies, err := tx.OldCopies(nodeID)
	for _, removal := range copies {
		if slices.ContainsFunc(agent, func(theirs model.EncodedIntent) bool { return theirs.WorkloadID == removal.Intent.WorkloadID }) {
			workloads = append(workloads, removal)
		}
	}
	return workloads, err
}

// agree checks the history of an agent that connects for the first time after a restore. It
// returns false when a user must resolve the differences.
func (s agentService) agree(ctx context.Context, node store.Node, register *pb.Register) (bool, error) {
	if node.Epoch == s.epoch {
		return true, nil
	}
	var saved []model.EncodedIntent
	for _, workload := range register.GetWorkloads() {
		saved = append(saved, model.EncodedIntent{WorkloadID: workload.GetWorkloadId(), Generation: workload.GetGeneration(), Hash: workload.GetHash()})
	}
	agreed := false
	err := s.store.Write(ctx, actorController, func(tx *store.Tx) error {
		workloads, err := historyOf(tx, node.ID, saved)
		if err != nil {
			return err
		}
		if found := differences(workloads, saved, true); len(found) > 0 {
			return tx.AddEvent(store.Event{Kind: "node.recovery_hold", Severity: store.SeverityWarning, Node: node.Name,
				Message: fmt.Sprintf("the controller and the agent disagree about %d workloads", len(found))})
		}
		agreed = true
		return tx.AgreeWithNode(node.ID)
	})
	return agreed, err
}

// Recover lists the differences, or saves the version that the user chose for each of them.
func (s nodeService) Recover(ctx context.Context, request *connect.Request[pb.RecoverRequest]) (*connect.Response[pb.RecoverResponse], error) {
	response := &pb.RecoverResponse{}
	var node store.Node
	if err := s.store.Read(ctx, func(tx *store.Tx) (err error) {
		node, err = tx.Node(request.Msg.GetId())
		return err
	}); err != nil {
		return nil, err
	}
	saved, err := s.savedIntents(ctx, node)
	if err != nil {
		return nil, err
	}
	recovery := recovery{
		node: node, restored: node.Epoch < s.epoch, response: response,
		agent: wire.ToIntents(saved.GetWorkloads()), secretVersions: saved.GetSecretVersions(),
	}
	if len(request.Msg.GetWinners()) == 0 {
		return connect.NewResponse(response), s.store.Read(ctx, recovery.compare)
	}
	err = s.change(ctx, request.Msg, response, func(tx *store.Tx) ([]string, error) {
		if err := recovery.compare(tx); err != nil {
			return nil, err
		}
		return []string{node.ID}, recovery.resolve(tx, request.Msg.GetWinners())
	})
	if err != nil {
		return nil, err
	}
	s.waitForRelease(ctx, node.ID)
	return connect.NewResponse(response), nil
}

// waitForRelease waits until the agent reports that its hold is over. The decision is saved, so
// a slow agent is no error.
func (c *Controller) waitForRelease(ctx context.Context, nodeID string) {
	ctx, cancel := context.WithTimeout(ctx, releaseTimeout)
	defer cancel()
	for {
		changed := c.fleet.changed()
		if !slices.Contains(c.fleet.node(nodeID).reasons, string(model.ReasonRecoveryHold)) {
			return
		}
		select {
		case <-changed:
		case <-ctx.Done():
			return
		}
	}
}

// savedIntents asks the agent for its intents and waits for the answer.
func (c *Controller) savedIntents(ctx context.Context, node store.Node) (*pb.SavedIntents, error) {
	id := uuid.NewString()
	err := c.fleet.send(node.ID, &pb.SessionResponse{Message: &pb.SessionResponse_SendSavedIntents{SendSavedIntents: &pb.SendSavedIntents{RequestId: id}}})
	if err != nil {
		return nil, connect.NewError(connect.CodeFailedPrecondition, err)
	}
	ctx, cancel := context.WithTimeout(ctx, savedIntentsTimeout)
	defer cancel()
	for {
		changed := c.fleet.changed()
		if saved := c.fleet.savedIntents(node.ID, id); saved != nil {
			return saved, nil
		}
		select {
		case <-changed:
		case <-ctx.Done():
			return nil, connect.NewError(connect.CodeUnavailable, errors.New("the agent did not send its intents"))
		}
	}
}

// recovery ends the recovery hold of one node.
type recovery struct {
	node           store.Node
	restored       bool
	agent          []model.EncodedIntent
	secretVersions map[string]uint64
	secrets        []store.Secret
	found          []difference
	response       *pb.RecoverResponse
}

func (r *recovery) compare(tx *store.Tx) error {
	workloads, err := historyOf(tx, r.node.ID, r.agent)
	if err != nil {
		return err
	}
	if r.secrets, err = tx.Secrets(); err != nil {
		return err
	}
	r.found = differences(workloads, r.agent, r.restored)
	// Workloads that lose their row come first, because another one can take over the name.
	slices.SortFunc(r.found, func(a, b difference) int {
		if (a.agent == nil) != (b.agent == nil) {
			return map[bool]int{true: -1, false: 1}[a.agent == nil]
		}
		return strings.Compare(a.id, b.id)
	})
	r.response.Differences, r.response.OutdatedSecrets = nil, nil
	for _, difference := range r.found {
		view, err := difference.view()
		if err != nil {
			return err
		}
		r.response.Differences = append(r.response.Differences, view)
	}
	for _, secret := range r.secrets {
		if secret.Version < r.secretVersions[secret.Name] {
			r.response.OutdatedSecrets = append(r.response.OutdatedSecrets, secret.Name)
		}
	}
	return nil
}

func (r *recovery) resolve(tx *store.Tx, winners map[string]pb.Winner) error {
	if len(winners) != len(r.found) {
		return invalid("choose a version for each of the %d differences", len(r.found))
	}
	for _, difference := range r.found {
		if err := r.keep(tx, difference, winners[difference.id]); err != nil {
			return err
		}
	}
	for _, name := range r.response.GetOutdatedSecrets() {
		if err := tx.RaiseSecretVersion(name, r.secretVersions[name]); err != nil {
			return err
		}
	}
	if err := tx.AgreeWithNode(r.node.ID); err != nil {
		return err
	}
	return tx.AddEvent(store.Event{Kind: "node.recovered", Node: r.node.Name, Message: fmt.Sprintf("a person chose the version of %d workloads", len(r.found))})
}

func (r *recovery) keep(tx *store.Tx, difference difference, winner pb.Winner) error {
	switch {
	case winner == pb.Winner_WINNER_AGENT && difference.agent == nil:
		return tx.ForgetWorkload(difference.controller.Intent)
	case winner == pb.Winner_WINNER_AGENT:
		if err := r.checkSecrets(*difference.agent); err != nil {
			return err
		}
		return tx.AdoptIntent(r.node.ID, *difference.agent)
	case winner == pb.Winner_WINNER_CONTROLLER:
		intent, err := difference.controllerVersion()
		if err != nil {
			return err
		}
		elsewhere, err := r.runsElsewhere(tx, intent)
		if err != nil {
			return err
		}
		if elsewhere {
			return tx.SaveOldCopy(r.node.ID, intent)
		}
		return tx.AdoptIntent(r.node.ID, intent)
	}
	return invalid("choose a version for workload %s", difference.id)
}

// checkSecrets refuses an intent whose secret is lost, because the next message to the agent
// would delete its copy too.
func (r *recovery) checkSecrets(encoded model.EncodedIntent) error {
	intent, err := encoded.Decode()
	if err != nil || intent.Desired == model.DesiredRemoved {
		return err
	}
	for _, name := range intent.SecretNames() {
		if !slices.ContainsFunc(r.secrets, func(secret store.Secret) bool { return secret.Name == name }) {
			return invalid("%s/%s needs the secret %s, which is newer than the snapshot. Run `fk secret set %s` first", intent.Stack, intent.Name, name, name)
		}
	}
	return nil
}

// controllerVersion returns the version of the controller above every known generation. A
// workload that the controller does not know becomes a removal.
func (d difference) controllerVersion() (model.EncodedIntent, error) {
	var intent model.Intent
	if d.controller != nil {
		intent = d.controller.Intent
	} else {
		var err error
		if intent, err = d.agent.Decode(); err != nil {
			return model.EncodedIntent{}, err
		}
		intent.Desired = model.DesiredRemoved
	}
	if d.agent != nil {
		intent.Generation = max(intent.Generation, d.agent.Generation)
	}
	intent.NextGeneration()
	intent.ForceStop = false // an old forced stop must not run again
	return model.NewEncodedIntent(intent)
}

func (d difference) view() (*pb.Difference, error) {
	view := &pb.Difference{WorkloadId: d.id}
	var theirs model.Intent
	if d.agent != nil {
		var err error
		if theirs, err = d.agent.Decode(); err != nil {
			return nil, err
		}
		view.Stack, view.Workload, view.AgentGeneration = theirs.Stack, theirs.Name, theirs.Generation
	}
	if d.controller == nil {
		return view, nil
	}
	mine := d.controller.Intent
	view.Stack, view.Workload, view.ControllerGeneration = mine.Stack, mine.Name, mine.Generation
	if d.agent == nil {
		return view, nil
	}
	var err error
	view.Fields, err = theirs.ChangedFields(mine)
	return view, err
}

// runsElsewhere reports whether the stack of the workload belongs to another node. This node must then delete its copy.
func (r *recovery) runsElsewhere(tx *store.Tx, removal model.EncodedIntent) (bool, error) {
	intent, err := removal.Decode()
	if err != nil {
		return false, err
	}
	stack, err := tx.Stack(intent.Stack)
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	return stack.NodeID != r.node.ID, err
}
