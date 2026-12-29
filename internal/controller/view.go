package controller

import (
	"strings"
	"time"

	"google.golang.org/protobuf/types/known/durationpb"

	"github.com/kodykebab/firekeeper/internal/controller/store"
	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/model"
	"github.com/kodykebab/firekeeper/internal/wire"
)

func desiredState(desired model.DesiredState) pb.DesiredState {
	return wire.Enum[pb.DesiredState](pb.DesiredState_value, "DESIRED_STATE_", desired)
}

// clusterFacts are the parts of the cluster that the view of a workload needs.
type clusterFacts struct {
	secretVersions map[string]uint64
	router         *store.Node
	cloudflare     *pb.Cloudflare
	// oldNodes holds the names of the nodes that may still run an old copy, by the ID of the workload.
	oldNodes map[string][]string
}

func (c *Controller) readClusterFacts(tx *store.Tx) (clusterFacts, error) {
	secrets, err := tx.Secrets()
	if err != nil {
		return clusterFacts{}, err
	}
	facts := clusterFacts{secretVersions: map[string]uint64{}, cloudflare: c.publicNames.status.Load()}
	for _, secret := range secrets {
		facts.secretVersions[secret.Name] = secret.Version
	}
	nodes, err := tx.Nodes()
	if err != nil {
		return clusterFacts{}, err
	}
	facts.router = routerNode(nodes)
	facts.oldNodes, err = tx.OldNodes()
	return facts, err
}

// workloadView joins the saved intent with the last observation.
func (c *Controller) workloadView(node store.Node, workload store.Workload, facts clusterFacts) *pb.Workload {
	intent := workload.Intent
	view := &pb.Workload{
		Id: intent.WorkloadID, Stack: intent.Stack, Name: intent.Name, Node: node.Name, Kind: pb.WorkloadKind_WORKLOAD_KIND_VM,
		Desired: desiredState(intent.Desired), Generation: intent.Generation, HasSsh: intent.SSH != nil, Isolated: intent.Isolated(),
		OldNodes: facts.oldNodes[intent.WorkloadID],
	}
	if intent.SSH != nil {
		view.SshUser, view.SshPort = intent.SSH.User, uint32(intent.SSH.Port)
	}
	if intent.Container != nil {
		view.Kind, view.Image, view.MemoryBytes = pb.WorkloadKind_WORKLOAD_KIND_CONTAINER, intent.Container.Image, intent.Container.MemoryBytes
	}
	if intent.CreatesVM() {
		view.Image, view.MemoryBytes = intent.VM.New.Image, intent.VM.New.MemoryBytes
	}
	view.Existing = intent.TakesOver()
	if intent.Route != nil && facts.router != nil {
		view.Url = routeURL(intent.Route.Host, facts.router.Information.RouterAddress)
	}
	if intent.Route != nil && intent.Route.IsPublic() {
		view.PublicUrl, view.PublicProblem = publicAddress(*intent.Route, facts.router, facts.cloudflare)
	}
	if intent.FreezeAfter > 0 {
		view.FreezeAfter = durationpb.New(time.Duration(intent.FreezeAfter))
	}
	if intent.StopAfter > 0 {
		view.StopAfter = durationpb.New(time.Duration(intent.StopAfter))
	}
	if intent.Task != nil {
		view.Task = &pb.Task{Schedule: intent.Task.Schedule, Timeout: durationpb.New(time.Duration(intent.Task.Timeout))}
	}
	status, at := workload.Status, workload.ObservedAt
	live, fresh, found := c.fleet.observed(node.ID, intent.WorkloadID)
	if found {
		status, at = live.status, live.at
	}
	view.Fresh = fresh
	if view.Existing {
		view.Image, view.MemoryBytes = status.Instance.ImageDigest, status.Instance.MemoryBytes
	}
	if !at.IsZero() {
		view.Status, view.Age = wire.FromStatus(status), durationpb.New(time.Since(at))
	}
	if intent.Desired == model.DesiredRunning && intent.Task == nil {
		for name, version := range status.Instance.Secrets {
			view.SecretChanged = view.SecretChanged || facts.secretVersions[name] > version
		}
	}
	if volumes := status.Instance.ImageVolumes; len(volumes) > 0 {
		view.Warning = "The image keeps data in " + strings.Join(volumes, " and ") + ", and no volume of the stack is mounted there. `fk restart`, a stop and start, or an update creates a new container without this data."
	}
	view.Summary = summary(intent, status, fresh, c.fleet.node(node.ID).online())
	if view.Summary == pb.Summary_SUMMARY_BLOCKED {
		view.Advice = advice[status.Reason]
	}
	return view
}

func summary(intent model.Intent, status model.WorkloadStatus, fresh, online bool) pb.Summary {
	switch {
	case !fresh && !online && status.AcceptedGeneration < intent.Generation:
		return pb.Summary_SUMMARY_WAITING
	case !fresh:
		return pb.Summary_SUMMARY_UNKNOWN
	case status.ObservedGeneration != intent.Generation:
		return pb.Summary_SUMMARY_WORKING
	case status.Blocked, status.Reason == model.ReasonRecoveryHold:
		return pb.Summary_SUMMARY_BLOCKED
	case status.Converged && intent.Desired == model.DesiredStopped:
		return pb.Summary_SUMMARY_STOPPED
	case status.Converged && intent.Desired == model.DesiredRunning && status.Task != nil && status.State != model.ObservedRunning:
		if status.Task.Last.Problem != "" {
			return pb.Summary_SUMMARY_FAILED
		}
		return pb.Summary_SUMMARY_READY
	case status.Converged && intent.Desired == model.DesiredRunning && status.State != model.ObservedRunning:
		return pb.Summary_SUMMARY_ASLEEP
	case status.Converged && intent.Desired == model.DesiredRunning && status.Health == model.HealthUnhealthy:
		return pb.Summary_SUMMARY_UNHEALTHY
	case status.Converged && intent.Desired == model.DesiredRunning:
		return pb.Summary_SUMMARY_RUNNING
	case status.Action == "WAIT":
		return pb.Summary_SUMMARY_WAITING
	}
	return pb.Summary_SUMMARY_WORKING
}

// advice names the next step for each reason that needs a person.
var advice = map[model.Reason]string{
	model.ReasonStopTimeout:      "The workload ignores the stop request. Wait, set `init: true`, or run `fk stop --force`.",
	model.ReasonCrashLoop:        "Read the logs, fix the cause, then run `fk retry`.",
	model.ReasonActionFailed:     "Fix the cause, then run `fk retry`.",
	model.ReasonOperationUnknown: "Check the workload on its host, then run `fk resolve`.",
	model.ReasonPaused:           "Another tool paused the workload. Resume or stop it with that tool.",
	model.ReasonDuplicate:        "Two containers have the same identity. Remove the wrong one on the host.",
	model.ReasonNewerGeneration:  "The host has a newer container than the controller knows. Check for a restored controller.",
	model.ReasonDomainMissing:    "The VM does not exist on the host. Create it again, or run `fk rm`.",
	model.ReasonDomainUnsafe:     "Change the VM as the detail says, then run `fk retry`.",
	model.ReasonDomainCrashed:    "Check the VM on its host. Shut it off there, then run `fk retry`.",
	model.ReasonContainerMissing: "Create the container again and take it over, or run `fk rm`.",
	model.ReasonContainerUnsafe:  "Change the container or the manifest as the detail says, or run `fk rm`.",
	model.ReasonReplacedRuns:     "Stop the old container on its host. Then this one starts by itself.",
	model.ReasonUnexpectedState:  "Check the workload on its host.",
	model.ReasonVersionFailed:    "Read the logs, then deploy or apply a corrected version. `fk rollback` goes back to the image before.",
	model.ReasonNotDeployed:      "Run `fk deploy` with the source of the app.",
	model.ReasonRecoveryHold:     "Run `fk node recover` for the node.",
}

func (c *Controller) nodeView(tx *store.Tx, node store.Node) (*pb.Node, error) {
	live := c.fleet.node(node.ID)
	view := &pb.Node{
		Id: node.ID, Name: node.Name, Approved: node.Approved, Fingerprint: node.Key.Fingerprint(), Connectivity: live.connectivity,
		Ready: live.online() && len(live.reasons) == 0, Reasons: live.reasons, AnnouncedSleepAt: wire.FromTime(live.sleepAnnounced),
		AgentVersion: node.Information.AgentVersion, MemoryBytes: node.Information.MemoryBytes,
		Addresses: node.Information.Addresses, OperatingSystem: node.Information.OperatingSystem,
		SnapshotAt: wire.FromTime(live.snapshotAt), RefusedMachine: node.RefusedMachine.Name,
		BuildLimits:        wire.FromBuildLimits(node.BuildLimits.OrDefault(node.Information.MemoryBytes)),
		DefaultBuildLimits: wire.FromBuildLimits(model.BuildLimits{}.OrDefault(node.Information.MemoryBytes)),
	}
	if live.heard {
		view.LastHeartbeatAge = durationpb.New(live.heartbeatAge)
	}
	var err error
	view.Sleep, err = c.hostSleepView(tx, node, live)
	return view, err
}
