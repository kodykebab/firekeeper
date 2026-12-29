package model

// Link gives a workload of another stack a name in the network of a stack.
type Link struct {
	Name string
	// Stack and Workload are the target.
	Stack    string
	Workload string
	Port     uint16
}

// WorkloadPlace says where another node finds a workload.
type WorkloadPlace struct {
	WorkloadID string   `json:"workload_id"`
	NodeKey    []byte   `json:"node_key"`
	Addresses  []string `json:"addresses"`
	// NetworkCard is set when the host can sleep. The other node then wakes it.
	NetworkCard NetworkCard `json:"network_card,omitzero"`
}

// LinkTarget is a link of a stack on this node.
type LinkTarget struct {
	Stack string `json:"stack"`
	Name  string `json:"name"`
	Port  uint16 `json:"port"`
	WorkloadPlace
}

// LinkSource is a node that may connect to a port of a workload on this node.
type LinkSource struct {
	NodeKey    []byte `json:"node_key"`
	WorkloadID string `json:"workload_id"`
	Port       uint16 `json:"port"`
}
