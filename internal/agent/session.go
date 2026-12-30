package agent

import (
	"context"
	"errors"
	"io"
	"path/filepath"
	"slices"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/durationpb"

	"github.com/kodykebab/firekeeper/internal/agent/store"
	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	pbconnect "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1/firekeeperv1connect"
	"github.com/kodykebab/firekeeper/internal/model"
	"github.com/kodykebab/firekeeper/internal/remote"
	"github.com/kodykebab/firekeeper/internal/wire"
)

const (
	protocolVersion = 1
	// maximumSilence is three challenge intervals.
	maximumSilence = 30 * time.Second
	// reportDelay joins the changes of a busy moment into one report.
	reportDelay = 100 * time.Millisecond
	// addressInterval is how soon the controller learns a new address, for example of a tailscaled that started later.
	addressInterval = 30 * time.Second
)

// session is one open stream to the controller.
type session struct {
	*Agent
	service   pbconnect.AgentServiceClient
	stream    *connect.BidiStreamForClient[pb.SessionRequest, pb.SessionResponse]
	received  chan *pb.SessionResponse
	failed    chan error
	challenge []byte
	// unsaved means that the store refused the newest intent.
	unsaved bool
	// logs holds the open log streams.
	logs      map[string]context.CancelFunc
	logsEnded chan string
	// fetching holds one token while a snapshot download runs.
	fetching chan struct{}
	sent     sentObservation
	// sentBackups is the last state of the backups that the controller got.
	sentBackups []byte
	sleep       hostSleep
	// addresses are the ones that the controller knows.
	addresses, publicAddresses []string
}

func (s *session) receive(ctx context.Context) {
	for {
		message, err := s.stream.Receive()
		if err != nil {
			s.failed <- err
			return
		}
		select {
		case s.received <- message:
		case <-ctx.Done():
			return
		}
	}
}

// send returns the error of the server, because a send only reports that the stream is closed.
func (s *session) send(message *pb.SessionRequest) error {
	err := s.stream.Send(message)
	if !errors.Is(err, io.EOF) {
		return err
	}
	select {
	case reason := <-s.failed:
		return reason
	case <-time.After(time.Second):
		return err
	}
}

func (s *session) run(ctx context.Context) error {
	silence := time.NewTimer(maximumSilence)
	defer silence.Stop()
	addresses := time.NewTicker(addressInterval)
	defer addresses.Stop()
	sleepCheck := time.NewTicker(sleepCheckInterval)
	defer sleepCheck.Stop()
	var reportDue <-chan time.Time
	for {
		var err error
		select {
		case message := <-s.received:
			silence.Reset(maximumSilence)
			s.heard = time.Now().Round(0)
			err = s.handle(ctx, message)
		case id := <-s.logsEnded:
			delete(s.logs, id)
		case <-s.published:
			if reportDue == nil {
				reportDue = time.After(reportDelay)
			}
		case <-reportDue:
			reportDue = nil
			if err = s.report(ctx); err == nil {
				err = errors.Join(s.sendObservation(), s.sendBackups(ctx))
			}
		case announced := <-s.sleeping:
			err = s.announce(ctx, announced)
		case <-sleepCheck.C:
			s.considerSleep(ctx)
		case failure := <-s.sleep.suspended:
			err = s.endSuspend(failure)
		case err = <-s.failed:
		case <-addresses.C:
			if !slices.Equal(s.access.listen(ctx), s.addresses) || !slices.Equal(s.routes.publicAddresses(ctx), s.publicAddresses) {
				err = errors.New("the addresses of this host changed")
			}
		case <-s.connectNow:
			err = errors.New("the controller moved or the host resumed")
		case <-silence.C:
			err = errors.New("the controller does not answer")
		case <-ctx.Done():
			err = ctx.Err()
		}
		if err != nil {
			return err
		}
	}
}

func (s *session) handle(ctx context.Context, message *pb.SessionResponse) error {
	switch content := message.GetMessage().(type) {
	case *pb.SessionResponse_Accepted:
		if err := s.store.AcceptAuthority(ctx, wire.ToAuthority(content.Accepted.GetAuthority()), content.Accepted.GetRecoveryHold()); err != nil {
			return err
		}
		s.log.Info("connected to the controller")
		s.engine.Wake()
	case *pb.SessionResponse_SendSavedIntents:
		return s.sendIntents(ctx, content.SendSavedIntents.GetRequestId())
	case *pb.SessionResponse_SnapshotAvailable:
		s.fetchSnapshot(ctx, wire.ToTime(content.SnapshotAvailable.GetAt()))
	case *pb.SessionResponse_Challenge:
		s.challenge = content.Challenge.GetValue()
		// This report is the heartbeat. The pass that it wakes sends a younger sample.
		s.engine.Wake()
		return s.report(ctx)
	case *pb.SessionResponse_Intent:
		return s.accept(ctx, content.Intent)
	case *pb.SessionResponse_SetMaintenance:
		return s.setMaintenance(ctx, content.SetMaintenance.GetHold())
	case *pb.SessionResponse_KeepAwake:
		lease := content.KeepAwake
		if err := s.store.SetLease(ctx, lease.GetWorkloadId(), lease.GetLeaseId(), time.Now().Add(lease.GetDuration().AsDuration())); err != nil {
			s.log.Error("the lease was not saved", "error", err)
		}
		s.engine.Wake()
	case *pb.SessionResponse_ImageRegistry:
		return s.saveImageRegistry(ctx, content.ImageRegistry)
	case *pb.SessionResponse_Routing:
		defer s.links.notify()
		return s.routes.save(ctx, content.Routing)
	case *pb.SessionResponse_BackupPlan:
		return s.backups.save(ctx, content.BackupPlan)
	case *pb.SessionResponse_SleepPolicy:
		s.setSleepPolicy(ctx, content.SleepPolicy)
	case *pb.SessionResponse_SuspendHost:
		return s.testSuspend(ctx)
	case *pb.SessionResponse_SendWakePacket:
		s.sendWakePacket(ctx, content.SendWakePacket)
	case *pb.SessionResponse_ControllerAddresses:
		return remote.SaveTailnet(filepath.Join(s.directory, controllerFile), content.ControllerAddresses.GetTailnet())
	case *pb.SessionResponse_OpenBuild:
		go s.build(ctx, content.OpenBuild, false)
	case *pb.SessionResponse_PrepareDeploy:
		request := content.PrepareDeploy
		s.engine.Prepare(request.GetWorkloadId(), request.GetGeneration(), request.GetDeployId(), request.GetImage())
	case *pb.SessionResponse_OpenTests:
		go s.build(ctx, content.OpenTests, true)
	case *pb.SessionResponse_CloseTunnel:
		s.access.Close(content.CloseTunnel.GetTunnelId())
	case *pb.SessionResponse_ObservedSet:
		s.observer.Observe(content.ObservedSet.GetKeys())
	case *pb.SessionResponse_OpenStream:
		s.openLogs(ctx, content.OpenStream)
	case *pb.SessionResponse_CloseStream:
		if cancel := s.logs[content.CloseStream.GetStreamId()]; cancel != nil {
			cancel()
		}
	}
	// A newer controller can send a message that this version does not know.
	return nil
}

func (s *session) accept(ctx context.Context, message *pb.NodeIntent) error {
	reply := &pb.IntentSaved{Sequence: message.GetSequence()}
	err := s.store.Accept(ctx, wire.ToNodeIntent(message))
	s.unsaved = err != nil
	switch {
	case err == nil:
		s.engine.Wake()
		s.calls.wake() // before the host can sleep, because its clock needs the time of the next call
	case errors.Is(err, store.ErrOldEpoch), ctx.Err() != nil:
		return err
	default:
		s.log.Error("the intent was refused", "error", err)
		reply.Error = err.Error()
		if errors.Is(err, store.ErrConflict) {
			if err := s.store.SetHold(ctx, model.ReasonRecoveryHold, err.Error()); err != nil {
				return err
			}
			s.engine.Wake()
		}
	}
	return s.send(&pb.SessionRequest{Message: &pb.SessionRequest_IntentSaved{IntentSaved: reply}})
}

func (s *session) setMaintenance(ctx context.Context, hold bool) error {
	change := s.store.ClearHold
	if hold {
		change = func(ctx context.Context, reason model.Reason) error {
			return s.store.SetHold(ctx, reason, "requested through the controller")
		}
	}
	if err := change(ctx, model.ReasonMaintenance); err != nil {
		return err
	}
	s.engine.Wake()
	return s.report(ctx)
}

func (s *session) report(ctx context.Context) error {
	if s.challenge == nil {
		return nil
	}
	statuses, problem := s.engine.Statuses()
	snapshotAt, err := s.snapshots.Newest()
	if err != nil {
		return err
	}
	message := &pb.Report{Challenge: s.challenge, SnapshotAt: wire.FromTime(snapshotAt), Tunnels: s.access.report(), SleepObstacles: s.sleep.obstacles}
	var age time.Duration
	for _, status := range statuses {
		age = max(age, model.Age(status.SampledAt))
		status.Calls = s.calls.of(status.WorkloadID)
		message.Workloads = append(message.Workloads, wire.FromStatus(status))
	}
	message.SampleAge = durationpb.New(age)
	if s.unsaved && problem != model.ReasonStateUnwritable {
		message.Reasons = append(message.Reasons, string(model.ReasonStateUnwritable))
	}
	if problem != model.ReasonNone {
		message.Reasons = append(message.Reasons, string(problem))
	}
	holds, err := s.store.Holds(ctx)
	if err != nil {
		return err
	}
	for reason := range holds {
		message.Reasons = append(message.Reasons, string(reason))
	}
	return s.send(&pb.SessionRequest{Message: &pb.SessionRequest_Report{Report: message}})
}
