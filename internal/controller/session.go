package controller

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	"github.com/kodykebab/firekeeper/internal/controller/store"
	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	pbconnect "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1/firekeeperv1connect"
	"github.com/kodykebab/firekeeper/internal/model"
	"github.com/kodykebab/firekeeper/internal/wire"
)

const (
	// protocolVersion goes up when an old agent cannot work with a new controller.
	protocolVersion = 1
	intentInterval  = 30 * time.Second
	// maximumIntent leaves room for the rest of a message.
	maximumIntent = 900 << 10
)

type agentService struct {
	pbconnect.UnimplementedAgentServiceHandler
	*Controller
}

// Enroll uses up an invitation. The key of the caller becomes the key of the node.
func (s agentService) Enroll(ctx context.Context, request *connect.Request[pb.EnrollRequest]) (*connect.Response[pb.EnrollResponse], error) {
	var node store.Node
	err := s.store.Write(ctx, actorController, func(tx *store.Tx) (err error) {
		node, err = tx.EnrollNode(request.Msg.GetSecret(), request.Msg.GetHostname(), peerKey(ctx))
		if err != nil {
			return err
		}
		return tx.AddEvent(store.Event{Kind: "node.enrolled", Node: node.Name, Message: "the node used an invitation, fingerprint " + node.Key.Fingerprint()})
	})
	if err != nil {
		return nil, err
	}
	authority, err := s.store.Authority(ctx)
	if err != nil {
		return nil, err
	}
	s.fleet.ring()
	return connect.NewResponse(&pb.EnrollResponse{NodeId: node.ID, Authority: wire.FromAuthority(authority), Approved: node.Approved}), nil
}

// approvedNode returns the node that the TLS key belongs to.
func (s agentService) approvedNode(ctx context.Context) (node store.Node, err error) {
	err = s.store.Read(ctx, func(tx *store.Tx) error {
		node, err = tx.NodeByKey(peerKey(ctx))
		return err
	})
	switch {
	case errors.Is(err, store.ErrNotFound):
		return node, connect.NewError(connect.CodeUnauthenticated, errUnknown)
	case err == nil && !node.Approved:
		return node, connect.NewError(connect.CodePermissionDenied, errPending)
	case err != nil:
		return node, err
	}
	return node, s.checkMachine(ctx, node)
}

type agentStream = connect.BidiStream[pb.SessionRequest, pb.SessionResponse]

// Session serves one agent until the stream breaks, stays silent or is replaced.
func (s agentService) Session(ctx context.Context, stream *agentStream) error {
	node, err := s.approvedNode(ctx)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	received, failed := receive(ctx, stream)
	var register *pb.Register
	select {
	case first := <-received:
		if register = first.GetRegister(); register == nil {
			return connect.NewError(connect.CodeInvalidArgument, errors.New("the first message must be Register"))
		}
	case err := <-failed:
		return err
	case <-time.After(onlineAge):
		return connect.NewError(connect.CodeDeadlineExceeded, errors.New("no registration"))
	}
	authority, err := s.accept(ctx, node, register)
	if err != nil {
		return err
	}
	agreed, err := s.agree(ctx, node, register)
	if err != nil {
		return err
	}
	live, err := s.fleet.open(node.ID, register.GetProcessId())
	if err != nil {
		s.nodeEvent(ctx, node.ID, store.Event{Kind: "node.refused", Severity: store.SeverityError, Message: err.Error()})
		return connect.NewError(connect.CodeAlreadyExists, err)
	}
	defer s.fleet.close(live)
	s.nodeEvent(ctx, node.ID, store.Event{Kind: "node.connected", Message: "the agent opened a session"})
	if err := stream.Send(&pb.SessionResponse{Message: &pb.SessionResponse_Accepted{Accepted: &pb.Accepted{Authority: wire.FromAuthority(authority), RecoveryHold: !agreed}}}); err != nil {
		return err
	}
	return (&agentSession{agentService: s, node: node, live: live, stream: stream}).run(ctx, received, failed)
}

func (s agentService) accept(ctx context.Context, node store.Node, register *pb.Register) (model.Authority, error) {
	authority, err := s.store.Authority(ctx)
	if err != nil {
		return authority, err
	}
	theirs := wire.ToAuthority(register.GetAuthority())
	var refusal error
	switch {
	case register.GetProtocolVersion() != protocolVersion:
		refusal = fmt.Errorf("the agent speaks protocol %d and the controller %d", register.GetProtocolVersion(), protocolVersion)
	case theirs.ID != authority.ID:
		refusal = errors.New("the agent belongs to another authority")
	case theirs.Epoch > authority.Epoch:
		refusal = fmt.Errorf("a restored controller with epoch %d replaced this one", theirs.Epoch)
	}
	if refusal != nil {
		return authority, connect.NewError(connect.CodeFailedPrecondition, refusal)
	}
	information := store.NodeInformation{
		Addresses: register.GetAddresses(), AgentVersion: register.GetAgentVersion(),
		OperatingSystem: register.GetOperatingSystem(), MemoryBytes: register.GetMemoryBytes(),
		Architecture: register.GetArchitecture(), KeepsImages: register.GetKeepsImages(), RouterAddress: register.GetRouterAddress(),
		PublicAddresses: register.GetPublicAddresses(), NetworkCard: wire.ToNetworkCard(register.GetNetworkCard()),
		VolumeDirectory: register.GetVolumeDirectory(), VolumeFilesystem: register.GetVolumeFilesystem(), CreatesVMs: register.GetCreatesVms(), SupportsOpenTests: register.GetSupportsOpenTests(), SupportsBeforeDeploy: register.GetSupportsBeforeDeploy(),
	}
	// The same Linux boot can have several addresses, including loopback only.
	if register.BootId != "" {
		if id, err := os.ReadFile("/proc/sys/kernel/random/boot_id"); err == nil {
			information.HasController = strings.TrimSpace(string(id)) == register.BootId
		}
	}
	if len(register.Locations) > 17 {
		return authority, connect.NewError(connect.CodeInvalidArgument, errors.New("too many storage locations"))
	}
	for _, loc := range register.Locations {
		if information.Locations == nil {
			information.Locations = map[string]model.StorageLocation{}
		}
		information.Locations[loc.Name] = model.StorageLocation{Directory: loc.Directory, Filesystem: loc.Filesystem, Class: loc.StorageClass, Mount: loc.Mount}
	}
	err = s.store.Write(ctx, actorController, func(tx *store.Tx) error { return tx.SaveNodeInformation(node.ID, information) })
	old := node.Information
	if old.AgentVersion == "" || old.KeepsImages != information.KeepsImages || old.RouterAddress != information.RouterAddress || !old.NetworkCard.Equal(information.NetworkCard) ||
		!slices.Equal(old.Addresses, information.Addresses) {
		s.fleet.allIntentsChanged()
	}
	return authority, err
}

func receive(ctx context.Context, stream *agentStream) (<-chan *pb.SessionRequest, <-chan error) {
	received, failed := make(chan *pb.SessionRequest), make(chan error, 1)
	go func() {
		for {
			message, err := stream.Receive()
			if err != nil {
				failed <- err
				return
			}
			select {
			case received <- message:
			case <-ctx.Done():
				return
			}
		}
	}()
	return received, failed
}

// agentSession is the state of one stream after its registration.
type agentSession struct {
	agentService
	node      store.Node
	live      *session
	stream    *agentStream
	sent      uint64
	confirmed uint64
	refusal   string
	// offered is the last snapshot that the agent heard of, and offeredAt is when.
	offered, offeredAt time.Time
	saved              map[string]savedStatus
	// policy is the last one that the agent got.
	policy *pb.SleepPolicy
}

func (s *agentSession) run(ctx context.Context, received <-chan *pb.SessionRequest, failed <-chan error) error {
	s.saved, s.policy = map[string]savedStatus{}, &pb.SleepPolicy{}
	if err := s.sendIntent(ctx); err != nil {
		return err
	}
	if err := s.sendChallenge(); err != nil {
		return err
	}
	challenge := time.NewTicker(heartbeatInterval)
	defer challenge.Stop()
	repeat := time.NewTicker(intentInterval)
	defer repeat.Stop()
	silence := time.NewTimer(onlineAge)
	defer silence.Stop()
	for {
		var err error
		select {
		case message := <-received:
			silence.Reset(onlineAge)
			err = s.handle(ctx, message)
		case <-challenge.C:
			err = errors.Join(s.sendSleepPolicy(ctx), s.sendChallenge())
		case <-s.live.intentChanged:
			err = errors.Join(s.sendIntent(ctx), s.sendSleepPolicy(ctx))
		case <-repeat.C:
			if s.confirmed != s.sent {
				err = s.sendIntent(ctx)
			}
		case message := <-s.live.outgoing:
			err = s.stream.Send(message)
		case <-s.live.replaced:
			return connect.NewError(connect.CodeAborted, errors.New("a newer session replaced this one"))
		case <-silence.C:
			return connect.NewError(connect.CodeDeadlineExceeded, errors.New("no heartbeat"))
		case err = <-failed:
		case <-ctx.Done():
			return ctx.Err()
		}
		if err != nil {
			return err
		}
	}
}

func (s *agentSession) sendChallenge() error {
	value := s.fleet.challenge(s.live)
	return s.stream.Send(&pb.SessionResponse{Message: &pb.SessionResponse_Challenge{Challenge: &pb.Challenge{Value: value}}})
}

func (s *agentSession) sendIntent(ctx context.Context) error {
	var intent model.NodeIntent
	var registry *pb.ImageRegistry
	var routing *pb.Routing
	var backups model.BackupPlan
	agreed, observed := false, &pb.ObservedSet{}
	err := s.store.Read(ctx, func(tx *store.Tx) error {
		node, err := tx.Node(s.node.ID)
		if err != nil {
			return err
		}
		agreed = node.Epoch == s.epoch
		known, err := tx.Observed(s.node.ID)
		if err != nil {
			return err
		}
		for _, workload := range known {
			observed.Keys = append(observed.Keys, workload.Workload.Key)
		}
		if registry, err = s.imageRegistry(tx, s.node.ID); err != nil {
			return err
		}
		if routing, err = s.routingFor(tx, s.node.ID); err != nil {
			return err
		}
		if backups, err = s.backupPlan(tx, s.node.ID); err != nil {
			return err
		}
		intent, err = s.nodeIntent(tx, s.node.ID)
		return err
	})
	if err != nil {
		return err
	}
	if err := s.stream.Send(&pb.SessionResponse{Message: &pb.SessionResponse_ObservedSet{ObservedSet: observed}}); err != nil {
		return err
	}
	if addresses := s.tailnetAddresses.Load(); addresses != nil {
		message := &pb.SessionResponse_ControllerAddresses{ControllerAddresses: &pb.ControllerAddresses{Tailnet: *addresses}}
		if err := s.stream.Send(&pb.SessionResponse{Message: message}); err != nil {
			return err
		}
	}
	// An intent before the end of the recovery would overwrite the history of the agent. R16
	if !agreed {
		return nil
	}
	if intent.Authority, err = s.store.Authority(ctx); err != nil {
		return err
	}
	// The registry comes first, because the intent can need an image from it.
	if err := s.stream.Send(&pb.SessionResponse{Message: &pb.SessionResponse_ImageRegistry{ImageRegistry: registry}}); err != nil {
		return err
	}
	if err := s.stream.Send(&pb.SessionResponse{Message: &pb.SessionResponse_Routing{Routing: routing}}); err != nil {
		return err
	}
	s.sent++
	if err := s.stream.Send(&pb.SessionResponse{Message: &pb.SessionResponse_Intent{Intent: wire.FromNodeIntent(intent, s.sent)}}); err != nil {
		return err
	}
	// The plan names workloads of the intent, so it comes after it.
	content, err := json.Marshal(backups)
	if err != nil {
		return err
	}
	return s.stream.Send(&pb.SessionResponse{Message: &pb.SessionResponse_BackupPlan{BackupPlan: &pb.BackupPlan{Content: content}}})
}

func (s *agentSession) handle(ctx context.Context, message *pb.SessionRequest) error {
	switch content := message.GetMessage().(type) {
	case *pb.SessionRequest_IntentSaved:
		saved := content.IntentSaved
		if saved.GetError() == "" {
			s.confirmed = max(s.confirmed, saved.GetSequence())
			s.refusal = ""
		} else if saved.GetError() != s.refusal {
			s.refusal = saved.GetError()
			s.nodeEvent(ctx, s.node.ID, store.Event{Kind: "node.intent_refused", Severity: store.SeverityError, Message: saved.GetError()})
		}
	case *pb.SessionRequest_Report:
		return s.report(ctx, content.Report)
	case *pb.SessionRequest_BackupReport:
		return s.takeBackupReport(ctx, content.BackupReport)
	case *pb.SessionRequest_Inventory:
		return s.inventory(ctx, content.Inventory)
	case *pb.SessionRequest_Metrics:
		return s.takeMetrics(content.Metrics)
	case *pb.SessionRequest_SleepAnnounced:
		// A restarted controller finds the sleep in the activity log, so nobody sees it before it is saved.
		s.nodeEvent(ctx, s.node.ID, store.Event{Kind: "node.sleep", Message: "the host announced sleep"})
		s.fleet.announceSleep(s.live)
		s.metrics.Announce(s.node.ID, time.Now())
	case *pb.SessionRequest_SuspendFailed:
		s.fleet.suspendFailed(s.live, content.SuspendFailed.GetError())
	case *pb.SessionRequest_SavedIntents:
		s.fleet.keepSavedIntents(s.live, content.SavedIntents)
	case nil:
		// A newer agent can send a message that this version does not know.
	default:
		return connect.NewError(connect.CodeInvalidArgument, fmt.Errorf("unexpected message %T", content))
	}
	return nil
}

func (s *agentSession) report(ctx context.Context, report *pb.Report) error {
	if len(report.GetWorkloads()) > 1000 || len(report.GetReasons()) > 20 || len(report.GetTunnels()) > 1000 || len(report.GetSleepObstacles()) > 1000 {
		return connect.NewError(connect.CodeInvalidArgument, errors.New("the report is too long"))
	}
	if err := s.closeTunnels(ctx, report.GetTunnels()); err != nil {
		return err
	}
	var statuses []model.WorkloadStatus
	for _, status := range report.GetWorkloads() {
		statuses = append(statuses, wire.ToStatus(status))
	}
	if err := s.offerSnapshot(wire.ToTime(report.GetSnapshotAt())); err != nil {
		return err
	}
	fresh := s.fleet.report(s.live, report.GetChallenge(), report.GetSampleAge().AsDuration(), statuses, slices.Clone(report.GetReasons()), slices.Clone(report.GetSleepObstacles()))
	return s.progress(ctx, fresh)
}

// offerSnapshot tells the agent about a newer snapshot, and repeats it once per minute.
func (s *agentSession) offerSnapshot(saved time.Time) error {
	s.fleet.setSnapshot(s.live, saved)
	newest, err := s.snapshots.files.Newest()
	if err != nil || !newest.After(saved) || newest.Equal(s.offered) && time.Since(s.offeredAt) < time.Minute {
		return err
	}
	s.offered, s.offeredAt = newest, time.Now()
	return s.stream.Send(&pb.SessionResponse{Message: &pb.SessionResponse_SnapshotAvailable{SnapshotAvailable: &pb.SnapshotAvailable{At: wire.FromTime(newest)}}})
}

// nodeIntent collects the intent and the needed secrets of a node.
func (c *Controller) nodeIntent(tx *store.Tx, nodeID string) (model.NodeIntent, error) {
	workloads, err := tx.NodeWorkloads(nodeID)
	if err != nil {
		return model.NodeIntent{}, err
	}
	copies, err := tx.OldCopies(nodeID)
	if err != nil {
		return model.NodeIntent{}, err
	}
	var intent model.NodeIntent
	for _, removal := range copies {
		encoded, err := model.NewEncodedIntent(removal.Intent)
		if err != nil {
			return model.NodeIntent{}, err
		}
		intent.Workloads = append(intent.Workloads, encoded)
	}
	needed := map[string]bool{}
	for _, workload := range workloads {
		encoded, err := model.NewEncodedIntent(workload.Intent)
		if err != nil {
			return model.NodeIntent{}, err
		}
		intent.Workloads = append(intent.Workloads, encoded)
		for _, name := range workload.Intent.SecretNames() {
			needed[name] = true
		}
	}
	secrets, err := tx.Secrets()
	if err != nil {
		return model.NodeIntent{}, err
	}
	for _, secret := range secrets {
		if !needed[secret.Name] {
			continue
		}
		value, err := c.secrets.open(secret.Name, secret.Encrypted)
		if err != nil {
			return model.NodeIntent{}, fmt.Errorf("the secret %s cannot be decrypted: %w", secret.Name, err)
		}
		intent.Secrets = append(intent.Secrets, model.Secret{Name: secret.Name, Version: secret.Version, Value: value})
	}
	if size := proto.Size(wire.FromNodeIntent(intent, 0)); size > maximumIntent {
		return model.NodeIntent{}, fmt.Errorf("%w: the stacks and secrets of the node need %d KiB, and the limit is %d KiB", store.ErrInvalid, size>>10, maximumIntent>>10)
	}
	return intent, nil
}
