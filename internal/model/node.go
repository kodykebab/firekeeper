package model

import "fmt"

// Authority identifies one cluster. A restore raises the epoch.
type Authority struct {
	ID    string `json:"id"`
	Epoch uint64 `json:"epoch"`
}

// NodeIntent is the complete intent of one node.
type NodeIntent struct {
	Authority Authority
	Workloads []EncodedIntent
	Secrets   []Secret
}

// EncodedIntent is one intent in the exact bytes that its hash covers.
type EncodedIntent struct {
	WorkloadID string
	Generation uint64
	Hash       string
	Content    []byte
}

// Secret is one version of a secret value.
type Secret struct {
	Name    string
	Version uint64
	Value   []byte
}

// NewEncodedIntent encodes an intent for storage and transport.
func NewEncodedIntent(intent Intent) (EncodedIntent, error) {
	content, err := intent.Encode()
	if err != nil {
		return EncodedIntent{}, err
	}
	return EncodedIntent{WorkloadID: intent.WorkloadID, Generation: intent.Generation, Hash: ContentHash(content), Content: content}, nil
}

// Decode checks the hash and the identity, then returns the intent.
func (e EncodedIntent) Decode() (Intent, error) {
	if ContentHash(e.Content) != e.Hash {
		return Intent{}, fmt.Errorf("workload %s: the content does not match its hash", e.WorkloadID)
	}
	intent, err := DecodeIntent(e.Content)
	if err != nil {
		return Intent{}, err
	}
	if intent.WorkloadID != e.WorkloadID || intent.Generation != e.Generation {
		return Intent{}, fmt.Errorf("workload %s: the content belongs to another workload or generation", e.WorkloadID)
	}
	return intent, nil
}
