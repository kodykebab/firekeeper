// Package wire converts the shared types to and from protobuf messages.
package wire

import (
	"strings"
	"time"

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
		SecretVersions: status.Instance.Secrets,
	}
}

// ToStatus converts the message back. A value that this version does not know becomes UNKNOWN.
func ToStatus(message *pb.WorkloadStatus) model.WorkloadStatus {
	status := model.WorkloadStatus{
		WorkloadID: message.GetWorkloadId(), AcceptedGeneration: message.GetAcceptedGeneration(), ObservedGeneration: message.GetObservedGeneration(),
		Converged: message.GetConverged(), State: Name[model.ObservedState](message.GetState(), "OBSERVED_STATE_"),
		Health: Name[model.Health](message.GetHealth(), "HEALTH_"),
		Action: message.GetAction(), Blocked: message.GetBlocked(), Reason: model.Reason(message.GetReason()), Detail: message.GetDetail(),
		Operation: message.GetOperationId(),
		Instance: model.Instance{
			RuntimeID: message.GetRuntimeId(), WorkloadID: message.GetWorkloadId(), Generation: message.GetInstanceGeneration(),
			RawState: message.GetRawState(), ExitCode: int(message.GetExitCode()), StartedAt: ToTime(message.GetStartedAt()), ImageDigest: message.GetImageDigest(),
			Secrets: message.GetSecretVersions(),
		},
	}
	if status.State == "" {
		status.State, status.ObservedGeneration, status.Converged = model.ObservedUnknown, 0, false
	}
	status.Instance.State = status.State
	return status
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
