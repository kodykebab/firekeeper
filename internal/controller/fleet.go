package controller

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"slices"
	"sync"
	"time"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/model"
)

// The time between heartbeats, and the ages at which a node or an observation is no longer current.
const (
	heartbeatInterval = 10 * time.Second
	onlineAge         = 30 * time.Second
	unreachableAge    = 60 * time.Second
	freshAge          = 45 * time.Second
)

// confirmTimeout leaves the caller time to get the reply.
const confirmTimeout = 10 * time.Second

var (
	errSecondAgent  = errors.New("another agent with the same key is connected")
	errNotConnected = errors.New("the node is not connected")
	errSleeping     = errors.New("the host of the node sleeps. Wake it with `fk node wake`")
)

// fleet is what the controller knows from the live sessions. A restart forgets it.
type fleet struct {
	mutex sync.Mutex
	nodes map[string]*liveNode
	// logs holds the open log streams by their random ID.
	logs map[string]*logStream
	// running holds the builds by their random ID.
	running map[string]*build
	// test is the wake test that runs now, or nil.
	test *wakeTest
	// bell closes when anything changes. A new channel then takes its place.
	bell chan struct{}
}

type liveNode struct {
	session       *session // nil without an open session
	lastHeartbeat time.Time
	reasons       []string
	observations  map[string]observation
	// sleepAnnounced is zero again after the next heartbeat, and when the host does not wake up.
	sleepAnnounced time.Time
	// wakingSince is when the host got the first packet. It is zero while nobody wakes the host.
	wakingSince time.Time
	// sleepObstacles are what the agent named in its last report.
	sleepObstacles []string
	// savedIntents is the last answer to SendSavedIntents.
	savedIntents *pb.SavedIntents
	snapshotAt   time.Time
}

// wakeTest is a test that suspends one host and wakes it.
type wakeTest struct {
	nodeID string
	// problem is why the host does not sleep.
	problem string
}

// observation is the last known state of a workload.
type observation struct {
	status model.WorkloadStatus
	// at is the earliest time when the agent can have taken the sample, by the clock of the controller.
	at time.Time
	// current means that the last report of the node still contained a sample.
	current bool
}

// session is one open stream of an agent.
type session struct {
	nodeID    string
	processID string
	// intentChanged asks the stream to send the intent again.
	intentChanged chan struct{}
	outgoing      chan *pb.SessionResponse
	// replaced closes when a newer session of the same agent takes over.
	replaced chan struct{}
	// ended closes when the stream of this session is over.
	ended      chan struct{}
	challenges []challenge
	openedAt   time.Time
	// reported means that the agent sent its inventory at least once.
	reported bool
}

type challenge struct {
	value  []byte
	sentAt time.Time
}

func newFleet() *fleet {
	return &fleet{nodes: map[string]*liveNode{}, logs: map[string]*logStream{}, running: map[string]*build{}, bell: make(chan struct{})}
}

// changed returns a channel that closes at the next change.
func (f *fleet) changed() <-chan struct{} {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	return f.bell
}

func (f *fleet) ring() {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	f.ringLocked()
}

func (f *fleet) ringLocked() {
	close(f.bell)
	f.bell = make(chan struct{})
}

// open registers a session. It replaces an older session of the same process, or one that is silent.
func (f *fleet) open(nodeID, processID string) (*session, error) {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	node := f.nodes[nodeID]
	if node == nil {
		node = &liveNode{observations: map[string]observation{}}
		f.nodes[nodeID] = node
	}
	if old := node.session; old != nil {
		if old.processID != processID && time.Since(node.lastHeartbeat) < onlineAge {
			return nil, errSecondAgent
		}
		close(old.replaced)
	}
	node.session = &session{
		nodeID: nodeID, processID: processID, intentChanged: make(chan struct{}, 1),
		outgoing: make(chan *pb.SessionResponse, 8), replaced: make(chan struct{}), ended: make(chan struct{}),
		openedAt: time.Now(),
	}
	node.lastHeartbeat, node.reasons, node.sleepAnnounced, node.wakingSince, node.sleepObstacles = time.Now(), nil, time.Time{}, time.Time{}, nil
	f.forgetSamples(node)
	f.ringLocked()
	return node.session, nil
}

// close ends the session, unless a newer one replaced it.
func (f *fleet) close(ended *session) {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	close(ended.ended)
	if node := f.nodes[ended.nodeID]; node != nil && node.session == ended {
		node.session = nil
		f.forgetSamples(node)
		f.ringLocked()
	}
}

func (f *fleet) forgetSamples(node *liveNode) {
	for id, seen := range node.observations {
		seen.current = false
		node.observations[id] = seen
	}
}

// challenge returns a new random value for the session.
func (f *fleet) challenge(to *session) []byte {
	value := make([]byte, 16)
	rand.Read(value)
	f.mutex.Lock()
	defer f.mutex.Unlock()
	to.challenges = append(to.challenges, challenge{value, time.Now()})
	if extra := len(to.challenges) - 10; extra > 0 {
		to.challenges = slices.Delete(to.challenges, 0, extra)
	}
	return value
}

// report takes a report of a session. It returns the samples that are fresh.
func (f *fleet) report(from *session, value []byte, sampleAge time.Duration, statuses []model.WorkloadStatus, reasons, sleepObstacles []string) []model.WorkloadStatus {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	node := f.nodes[from.nodeID]
	if node == nil || node.session != from {
		return nil // R13
	}
	node.lastHeartbeat, node.reasons, node.sleepAnnounced, node.sleepObstacles = time.Now(), reasons, time.Time{}, sleepObstacles
	from.reported = true
	f.forgetSamples(node)
	defer f.ringLocked()
	at, valid := from.sampledAt(value, sampleAge)
	if !valid || time.Since(at) >= freshAge {
		return nil
	}
	var fresh []model.WorkloadStatus
	for _, status := range statuses {
		if status.ObservedGeneration == 0 || status.State == model.ObservedUnknown {
			continue
		}
		node.observations[status.WorkloadID] = observation{status: status, at: at, current: true}
		fresh = append(fresh, status)
	}
	return fresh
}

func (f *fleet) keepSavedIntents(from *session, intents *pb.SavedIntents) {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	if node := f.nodes[from.nodeID]; node != nil && node.session == from {
		node.savedIntents = intents
		f.ringLocked()
	}
}

func (f *fleet) savedIntents(nodeID, requestID string) *pb.SavedIntents {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	if node := f.nodes[nodeID]; node != nil && node.savedIntents.GetRequestId() == requestID {
		return node.savedIntents
	}
	return nil
}

func (f *fleet) setSnapshot(from *session, at time.Time) {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	if node := f.nodes[from.nodeID]; node != nil && node.session == from {
		node.snapshotAt = at
	}
}

// sampledAt returns the earliest time of a sample that answers a challenge. It is not valid for
// a session that was replaced.
func (f *fleet) sampledAt(from *session, value []byte, age time.Duration) (at time.Time, valid bool) {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	if node := f.nodes[from.nodeID]; node == nil || node.session != from {
		return time.Time{}, false // R13
	}
	return from.sampledAt(value, age)
}

func (s *session) sampledAt(value []byte, age time.Duration) (at time.Time, valid bool) {
	index := slices.IndexFunc(s.challenges, func(sent challenge) bool { return bytes.Equal(sent.value, value) })
	if index < 0 || age < 0 {
		return time.Time{}, false
	}
	return s.challenges[index].sentAt.Add(-age), true
}

// isCurrent reports whether the session is open and not replaced.
func (f *fleet) isCurrent(session *session) bool {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	return session != nil && f.nodes[session.nodeID] != nil && f.nodes[session.nodeID].session == session
}

func (f *fleet) announceSleep(from *session) {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	node := f.nodes[from.nodeID]
	if node == nil || node.session != from {
		return
	}
	node.sleepAnnounced = time.Now()
	f.forgetSamples(node)
	f.ringLocked()
}

// recallSleep restores the announcement of a host after a restart of the controller.
func (f *fleet) recallSleep(nodeID string, at time.Time) {
	f.nodes[nodeID] = &liveNode{observations: map[string]observation{}, sleepAnnounced: at}
}

// startWaking makes the loop wakeHosts send packets to a node without a session.
func (f *fleet) startWaking(nodeID string) {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	node := f.nodes[nodeID]
	if node == nil {
		node = &liveNode{observations: map[string]observation{}}
		f.nodes[nodeID] = node
	}
	if node.wakingSince.IsZero() {
		node.wakingSince = time.Now()
		f.ringLocked()
	}
}

// giveUpWaking makes a host that did not wake up count as lost.
func (f *fleet) giveUpWaking(nodeID string) {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	if node := f.nodes[nodeID]; node != nil {
		node.wakingSince, node.sleepAnnounced = time.Time{}, time.Time{}
		if node.session != nil {
			close(node.session.replaced)
			node.session = nil
		}
		f.ringLocked()
	}
}

// startTest reports false when another test runs.
func (f *fleet) startTest(nodeID string) bool {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	if f.test != nil {
		return false
	}
	f.test = &wakeTest{nodeID: nodeID}
	return true
}

func (f *fleet) endTest() {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	f.test = nil
	f.ringLocked()
}

func (f *fleet) tests(nodeID string) bool {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	return f.test != nil && f.test.nodeID == nodeID
}

// suspendFailed keeps the reason of a host that does not sleep for a test.
func (f *fleet) suspendFailed(from *session, problem string) {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	if f.test != nil && f.test.nodeID == from.nodeID {
		f.test.problem = problem
		f.ringLocked()
	}
}

func (f *fleet) suspendProblem() string {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	if f.test == nil {
		return ""
	}
	return f.test.problem
}

// intentChanged tells the session of a node to send the new intent.
func (f *fleet) intentChanged(nodeID string) {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	if node := f.nodes[nodeID]; node != nil && node.session != nil {
		select {
		case node.session.intentChanged <- struct{}{}:
		default:
		}
	}
	f.ringLocked()
}

// allIntentsChanged tells every session to send its intent, because the nodes must learn about one of them.
func (f *fleet) allIntentsChanged() {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	for _, node := range f.nodes {
		if node.session != nil {
			select {
			case node.session.intentChanged <- struct{}{}:
			default:
			}
		}
	}
}

// disconnect ends the session of a node that lost its rights.
func (f *fleet) disconnect(nodeID string) {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	if node := f.nodes[nodeID]; node != nil && node.session != nil {
		close(node.session.replaced)
		delete(f.nodes, nodeID)
		f.ringLocked()
	}
}

// send queues a message for the agent of a node.
func (f *fleet) send(nodeID string, message *pb.SessionResponse) error {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	node := f.nodes[nodeID]
	if node != nil && !node.sleepAnnounced.IsZero() {
		return errSleeping
	}
	if node == nil || node.session == nil {
		return errNotConnected
	}
	select {
	case node.session.outgoing <- message:
		return nil
	default:
		return errors.New("the agent does not take more messages")
	}
}

// request sends a message and waits until a report of the agent confirms it.
func (f *fleet) request(ctx context.Context, nodeID string, message *pb.SessionResponse, confirmed func() bool) error {
	if err := f.send(nodeID, message); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, confirmTimeout)
	defer cancel()
	for {
		changed := f.changed()
		if confirmed() {
			return nil
		}
		select {
		case <-changed:
		case <-ctx.Done():
			return errors.New("the agent did not confirm the change")
		}
	}
}

// nodeState is the live part of the view of a node.
type nodeState struct {
	connectivity pb.Connectivity
	reasons      []string
	heartbeatAge time.Duration
	heard        bool
	// connectedFor is the age of the open session, or zero.
	connectedFor   time.Duration
	sleepAnnounced time.Time
	wakingSince    time.Time
	sleepObstacles []string
	snapshotAt     time.Time
}

func (s nodeState) online() bool { return s.connectivity == pb.Connectivity_CONNECTIVITY_ONLINE }

func (s nodeState) sleeping() bool { return s.connectivity == pb.Connectivity_CONNECTIVITY_SLEEPING }

func (f *fleet) node(nodeID string) nodeState {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	node := f.nodes[nodeID]
	if node == nil {
		return nodeState{connectivity: pb.Connectivity_CONNECTIVITY_UNKNOWN}
	}
	state := nodeState{
		reasons: slices.Clone(node.reasons), heard: !node.lastHeartbeat.IsZero(), sleepAnnounced: node.sleepAnnounced,
		wakingSince: node.wakingSince, sleepObstacles: slices.Clone(node.sleepObstacles), snapshotAt: node.snapshotAt,
	}
	if state.heard {
		state.heartbeatAge = time.Since(node.lastHeartbeat)
	}
	if node.session != nil {
		state.connectedFor = time.Since(node.session.openedAt)
	}
	switch {
	case !state.sleepAnnounced.IsZero():
		state.connectivity = pb.Connectivity_CONNECTIVITY_SLEEPING
	case !state.heard:
		state.connectivity = pb.Connectivity_CONNECTIVITY_UNKNOWN
	case state.heartbeatAge > unreachableAge:
		state.connectivity = pb.Connectivity_CONNECTIVITY_UNREACHABLE
	case node.session == nil || state.heartbeatAge >= onlineAge:
		state.connectivity = pb.Connectivity_CONNECTIVITY_STALE
	case !node.session.reported:
		state.connectivity = pb.Connectivity_CONNECTIVITY_RECOVERING
	default:
		state.connectivity = pb.Connectivity_CONNECTIVITY_ONLINE
	}
	return state
}

// observed returns the last known state since the controller started.
func (f *fleet) observed(nodeID, workloadID string) (last observation, fresh, found bool) {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	node := f.nodes[nodeID]
	if node == nil {
		return observation{}, false, false
	}
	last, found = node.observations[workloadID]
	fresh = found && last.current && node.session != nil && node.sleepAnnounced.IsZero() && time.Since(last.at) < freshAge
	return last, fresh, found
}

// silent returns for each known node whether it is unreachable. A host that announced sleep is not.
func (f *fleet) silent() map[string]bool {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	result := map[string]bool{}
	for id, node := range f.nodes {
		result[id] = time.Since(node.lastHeartbeat) > unreachableAge && node.sleepAnnounced.IsZero()
	}
	return result
}
