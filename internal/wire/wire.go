// Package wire converts the shared types to and from protobuf messages.
package wire

import (
	"net/netip"
	"strings"
	"time"

	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/model"
)

// FromIntents converts encoded intents.
func FromIntents(intents []model.EncodedIntent) []*pb.WorkloadIntent {
	var messages []*pb.WorkloadIntent
	for _, intent := range intents {
		messages = append(messages, &pb.WorkloadIntent{WorkloadId: intent.WorkloadID, Generation: intent.Generation, Hash: intent.Hash, Content: intent.Content})
	}
	return messages
}

// ToIntents converts the messages back.
func ToIntents(messages []*pb.WorkloadIntent) []model.EncodedIntent {
	var intents []model.EncodedIntent
	for _, message := range messages {
		intents = append(intents, model.EncodedIntent{
			WorkloadID: message.GetWorkloadId(), Generation: message.GetGeneration(), Hash: message.GetHash(), Content: message.GetContent(),
		})
	}
	return intents
}

// FromNodeIntent converts the complete intent of a node.
func FromNodeIntent(intent model.NodeIntent, sequence uint64) *pb.NodeIntent {
	message := &pb.NodeIntent{Sequence: sequence, Authority: FromAuthority(intent.Authority), Workloads: FromIntents(intent.Workloads)}
	for _, secret := range intent.Secrets {
		message.Secrets = append(message.Secrets, &pb.SecretValue{Name: secret.Name, Version: secret.Version, Value: secret.Value})
	}
	return message
}

// ToNodeIntent converts the message back.
func ToNodeIntent(message *pb.NodeIntent) model.NodeIntent {
	intent := model.NodeIntent{Authority: ToAuthority(message.GetAuthority()), Workloads: ToIntents(message.GetWorkloads())}
	for _, secret := range message.GetSecrets() {
		intent.Secrets = append(intent.Secrets, model.Secret{Name: secret.GetName(), Version: secret.GetVersion(), Value: secret.GetValue()})
	}
	return intent
}

// FromAuthority converts an authority.
func FromAuthority(authority model.Authority) *pb.Authority {
	return &pb.Authority{Id: authority.ID, Epoch: authority.Epoch}
}

// ToAuthority converts the message back.
func ToAuthority(message *pb.Authority) model.Authority {
	return model.Authority{ID: message.GetId(), Epoch: message.GetEpoch()}
}

// FromStatus converts one observation. The report carries its age.
func FromStatus(status model.WorkloadStatus) *pb.WorkloadStatus {
	return &pb.WorkloadStatus{
		WorkloadId: status.WorkloadID, AcceptedGeneration: status.AcceptedGeneration, ObservedGeneration: status.ObservedGeneration,
		Converged: status.Converged, State: Enum[pb.ObservedState](pb.ObservedState_value, "OBSERVED_STATE_", status.State),
		RawState: status.Instance.RawState, Health: Enum[pb.Health](pb.Health_value, "HEALTH_", status.Health),
		Action: status.Action, Blocked: status.Blocked, Reason: string(status.Reason), Detail: status.Detail, OperationId: status.Operation,
		RuntimeId: status.Instance.RuntimeID, InstanceGeneration: status.Instance.Generation, ExitCode: int32(status.Instance.ExitCode),
		StartedAt: FromTime(status.Instance.StartedAt), ImageDigest: status.Instance.ImageDigest,
		SecretVersions: status.Instance.Secrets, MemoryBytes: status.Instance.MemoryBytes, ImageVolumes: status.Instance.ImageVolumes,
		LeaseId: status.LeaseID, AwakeUntil: FromTime(status.AwakeUntil), Task: fromTask(status.Task),
		Calls: fromCalls(status.Calls), PreparationId: status.PreparationID, PreparationResult: status.PreparationResult,
	}
}

// ToStatus converts the message back. A value that this version does not know becomes UNKNOWN.
func ToStatus(message *pb.WorkloadStatus) model.WorkloadStatus {
	status := model.WorkloadStatus{
		WorkloadID: message.GetWorkloadId(), AcceptedGeneration: message.GetAcceptedGeneration(), ObservedGeneration: message.GetObservedGeneration(),
		Converged: message.GetConverged(), State: Name[model.ObservedState](message.GetState(), "OBSERVED_STATE_"),
		Health: Name[model.Health](message.GetHealth(), "HEALTH_"),
		Action: message.GetAction(), Blocked: message.GetBlocked(), Reason: model.Reason(message.GetReason()), Detail: message.GetDetail(),
		Operation: message.GetOperationId(), LeaseID: message.GetLeaseId(), AwakeUntil: ToTime(message.GetAwakeUntil()), Task: toTask(message.GetTask()),
		Calls: toCalls(message.GetCalls()), PreparationID: message.GetPreparationId(), PreparationResult: message.GetPreparationResult(),
		Instance: model.Instance{
			RuntimeID: message.GetRuntimeId(), WorkloadID: message.GetWorkloadId(), Generation: message.GetInstanceGeneration(),
			RawState: message.GetRawState(), ExitCode: int(message.GetExitCode()), StartedAt: ToTime(message.GetStartedAt()), ImageDigest: message.GetImageDigest(),
			Secrets: message.GetSecretVersions(), MemoryBytes: message.GetMemoryBytes(), ImageVolumes: message.GetImageVolumes(),
		},
	}
	if status.State == "" {
		status.State, status.ObservedGeneration, status.Converged = model.ObservedUnknown, 0, false
	}
	status.Instance.State = status.State
	return status
}

func fromTask(task *model.TaskStatus) *pb.TaskStatus {
	if task == nil {
		return nil
	}
	return &pb.TaskStatus{NextAt: FromTime(task.NextAt), MissedAt: FromTime(task.MissedAt), Last: fromRun(task.Last)}
}

func fromRun(run model.TaskRun) *pb.TaskRun {
	if run.WantedAt.IsZero() {
		return nil
	}
	return &pb.TaskRun{WantedAt: FromTime(run.WantedAt), StartedAt: FromTime(run.StartedAt), FinishedAt: FromTime(run.FinishedAt), Problem: run.Problem}
}

func toRun(message *pb.TaskRun) model.TaskRun {
	return model.TaskRun{WantedAt: ToTime(message.GetWantedAt()), StartedAt: ToTime(message.GetStartedAt()), FinishedAt: ToTime(message.GetFinishedAt()), Problem: message.GetProblem()}
}

func fromCalls(calls []model.CallStatus) (messages []*pb.CallStatus) {
	for _, call := range calls {
		messages = append(messages, &pb.CallStatus{Path: call.Path, Schedule: call.Schedule, NextAt: FromTime(call.NextAt), MissedAt: FromTime(call.MissedAt), Last: fromRun(call.Last)})
	}
	return messages
}

func toCalls(messages []*pb.CallStatus) (calls []model.CallStatus) {
	for _, message := range messages {
		calls = append(calls, model.CallStatus{
			Path: message.GetPath(), Schedule: message.GetSchedule(), NextAt: ToTime(message.GetNextAt()), MissedAt: ToTime(message.GetMissedAt()), Last: toRun(message.GetLast()),
		})
	}
	return calls
}

func toTask(message *pb.TaskStatus) *model.TaskStatus {
	if message == nil {
		return nil
	}
	return &model.TaskStatus{NextAt: ToTime(message.GetNextAt()), MissedAt: ToTime(message.GetMissedAt()), Last: toRun(message.GetLast())}
}

// FromBuildLimits returns the message for the limits of a build.
func FromBuildLimits(limits model.BuildLimits) *pb.BuildLimits {
	message := &pb.BuildLimits{MemoryBytes: limits.MemoryBytes}
	if limits.Time != 0 {
		message.Time = durationpb.New(limits.Time)
	}
	return message
}

// ToBuildLimits returns the limits of a message.
func ToBuildLimits(message *pb.BuildLimits) model.BuildLimits {
	return model.BuildLimits{Time: message.GetTime().AsDuration(), MemoryBytes: message.GetMemoryBytes()}
}

// FromNetworkCard returns nil for a host without an address in a LAN.
func FromNetworkCard(card model.NetworkCard) *pb.NetworkCard {
	if card.IsZero() {
		return nil
	}
	return &pb.NetworkCard{Address: card.Address, Network: card.Network.String()}
}

// ToNetworkCard returns the zero value for a message without a valid network.
func ToNetworkCard(message *pb.NetworkCard) model.NetworkCard {
	network, err := netip.ParsePrefix(message.GetNetwork())
	if err != nil {
		return model.NetworkCard{}
	}
	return model.NetworkCard{Address: message.GetAddress(), Network: network}
}

// ToRouting converts what a node knows about the router and the links.
func ToRouting(message *pb.Routing) model.Routing {
	routing := model.Routing{RouterKey: message.GetRouterKey(), TunnelToken: message.GetTunnelToken()}
	for _, target := range message.GetTargets() {
		routing.Targets = append(routing.Targets, model.RouteTarget{
			Host: target.GetHost(), PublicPort: uint16(target.GetPublicPort()), PublicHost: target.GetPublicHost(), WorkloadPlace: toWorkloadPlace(target),
		})
	}
	for _, target := range message.GetLinks() {
		routing.Links = append(routing.Links, model.LinkTarget{
			Stack: target.GetStack(), Name: target.GetName(), Port: uint16(target.GetPort()), WorkloadPlace: toWorkloadPlace(target),
		})
	}
	for _, source := range message.GetLinkSources() {
		routing.LinkSources = append(routing.LinkSources, model.LinkSource{NodeKey: source.GetNodeKey(), WorkloadID: source.GetWorkloadId(), Port: uint16(source.GetPort())})
	}
	return routing
}

func toWorkloadPlace(target interface {
	GetWorkloadId() string
	GetNodeKey() []byte
	GetAddresses() []string
	GetNetworkCard() *pb.NetworkCard
}) model.WorkloadPlace {
	return model.WorkloadPlace{
		WorkloadID: target.GetWorkloadId(), NodeKey: target.GetNodeKey(), Addresses: target.GetAddresses(), NetworkCard: ToNetworkCard(target.GetNetworkCard()),
	}
}

// FromDiscovered converts a workload that Firekeeper does not manage.
func FromDiscovered(workload model.Discovered) *pb.Discovered {
	return &pb.Discovered{
		Kind: Enum[pb.WorkloadKind](pb.WorkloadKind_value, "WORKLOAD_KIND_", workload.Kind), Runtime: workload.Runtime, Name: workload.Name,
		State:    Enum[pb.ObservedState](pb.ObservedState_value, "OBSERVED_STATE_", workload.State),
		RawState: workload.RawState, StartedAt: FromTime(workload.StartedAt), Image: workload.Image,
		ComposeProject: workload.ComposeProject, ComposeService: workload.ComposeService, DependsOn: workload.DependsOn,
		VagrantDirectory: workload.VagrantDirectory, Ports: workload.Ports, Mounts: workload.Mounts,
		Networks: workload.Networks, RestartPolicy: workload.RestartPolicy, EnvironmentNames: workload.EnvironmentNames,
		MemoryLimitBytes: workload.MemoryLimitBytes, RuntimeId: workload.RuntimeID, TakeoverProblem: workload.TakeoverProblem,
	}
}

// ToDiscovered converts the message back.
func ToDiscovered(message *pb.Discovered) model.Discovered {
	workload := model.Discovered{
		Key:  model.DiscoveryKey(message.GetRuntime(), message.GetName()),
		Kind: Name[string](message.GetKind(), "WORKLOAD_KIND_"), Runtime: message.GetRuntime(), Name: message.GetName(),
		State:    Name[model.ObservedState](message.GetState(), "OBSERVED_STATE_"),
		RawState: message.GetRawState(), StartedAt: ToTime(message.GetStartedAt()), Image: message.GetImage(),
		ComposeProject: message.GetComposeProject(), ComposeService: message.GetComposeService(), DependsOn: message.GetDependsOn(),
		VagrantDirectory: message.GetVagrantDirectory(), Ports: message.GetPorts(), Mounts: message.GetMounts(),
		Networks: message.GetNetworks(), RestartPolicy: message.GetRestartPolicy(), EnvironmentNames: message.GetEnvironmentNames(),
		MemoryLimitBytes: message.GetMemoryLimitBytes(), RuntimeID: message.GetRuntimeId(), TakeoverProblem: message.GetTakeoverProblem(),
	}
	if workload.State == "" {
		workload.State = model.ObservedUnknown
	}
	return workload
}

// Enum returns the number of an enum value. The names are the names of the model with a prefix.
func Enum[E ~int32, S ~string](values map[string]int32, prefix string, name S) E {
	return E(values[prefix+strings.ToUpper(string(name))])
}

// Name returns the name in the model, or "" for an unset or unknown value.
func Name[S ~string](value interface{ String() string }, prefix string) S {
	name, found := strings.CutPrefix(value.String(), prefix)
	if !found || name == "UNSPECIFIED" {
		return ""
	}
	return S(name)
}

// AgeOf leaves the age of an unset time out.
func AgeOf(at time.Time) *durationpb.Duration {
	if at.IsZero() {
		return nil
	}
	return durationpb.New(time.Since(at))
}

// FromTime leaves an unset time out.
func FromTime(at time.Time) *timestamppb.Timestamp {
	if at.IsZero() {
		return nil
	}
	return timestamppb.New(at)
}

// ToTime converts the message back.
func ToTime(message *timestamppb.Timestamp) time.Time {
	if message == nil {
		return time.Time{}
	}
	return message.AsTime()
}
