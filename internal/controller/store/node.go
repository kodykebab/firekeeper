package store

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/kodykebab/firekeeper/internal/identity"
	"github.com/kodykebab/firekeeper/internal/model"
)

// NodeInformation is what an agent says about its host.
type NodeInformation struct {
	HasController   bool                             `json:"has_controller,omitempty"`
	Locations       map[string]model.StorageLocation `json:"locations,omitempty"`
	Addresses       []string                         `json:"addresses,omitempty"`
	AgentVersion    string                           `json:"agent_version,omitempty"`
	OperatingSystem string                           `json:"operating_system,omitempty"`
	MemoryBytes     int64                            `json:"memory_bytes,omitempty"`
	Architecture    string                           `json:"architecture,omitempty"`
	// KeepsImages means that the node offers a directory for the images of deployed apps.
	KeepsImages bool `json:"keeps_images,omitempty"`
	// RouterAddress is where the router of the node listens, or empty.
	RouterAddress string `json:"router_address,omitempty"`
	// PublicAddresses are where the internet reaches this router, such as nas.example.ts.net:443.
	PublicAddresses []string `json:"public_addresses,omitempty"`
	// NetworkCard gets the packets that wake the host.
	NetworkCard model.NetworkCard `json:"network_card,omitzero"`
	// VolumeDirectory is where the agent creates volumes, on the filesystem VolumeFilesystem. Both can be empty.
	VolumeDirectory      string `json:"volume_directory,omitempty"`
	VolumeFilesystem     string `json:"volume_filesystem,omitempty"`
	SupportsBeforeDeploy bool   `json:"supports_before_deploy,omitempty"`
	SupportsOpenTests    bool   `json:"supports_open_tests,omitempty"`
	CreatesVMs           bool   `json:"creates_vms,omitempty"`
}

// Machine is a machine in the tailnet. Its ID stays when its name or its address changes.
type Machine struct {
	ID   string `json:"id,omitempty"`
	Name string `json:"name,omitempty"`
}

// Node is a host that runs one agent.
type Node struct {
	Labels      map[string]string
	ID          string
	Name        string
	Key         identity.PublicKey
	Approved    bool
	CreatedAt   time.Time
	Information NodeInformation
	// Epoch is the last epoch in which the controller and the agent agreed about history.
	Epoch uint64
	// Machine is empty until the node connects through the tailnet. Only an approval replaces it.
	Machine Machine
	// RefusedMachine is another machine that came with the key of the node.
	RefusedMachine Machine
	// BuildLimits are only what an admin set.
	BuildLimits model.BuildLimits
	Sleep       model.HostSleep
	WakeTest    model.WakeTest
}

// EnrollNode uses up an invitation and saves the key of the node.
func (t *Tx) EnrollNode(secret []byte, hostname string, key identity.PublicKey) (Node, error) {
	// The agent repeats the call after a lost reply. Its key proves that it is the same agent.
	if node, err := t.NodeByKey(key); err == nil {
		return node, nil
	}
	invite, err := t.useInvite(secret, InviteNode)
	if err != nil {
		return Node{}, err
	}
	node := Node{ID: uuid.NewString(), Name: invite.Name, Key: key, Approved: !invite.NeedsApproval, CreatedAt: t.now}
	authority, err := t.Authority()
	if err != nil {
		return Node{}, err
	}
	node.Epoch = authority.Epoch
	if node.Name == "" {
		node.Name = hostname
	}
	err = t.exec(fmt.Errorf("%w: a node named %s exists", ErrInvalid, node.Name),
		"INSERT INTO nodes (id, name, public_key, approved, created_at, epoch) VALUES (?, ?, ?, ?, ?, ?) ON CONFLICT DO NOTHING",
		node.ID, node.Name, []byte(key), node.Approved, milliseconds(node.CreatedAt), node.Epoch)
	return node, err
}

const selectNode = "SELECT id, name, public_key, approved, created_at, information, epoch, machine, refused_machine, build_limits, sleep, wake_test, labels FROM nodes "

// Nodes returns all nodes.
func (t *Tx) Nodes() ([]Node, error) { return t.nodes(selectNode + "ORDER BY name") }

// Node returns the node with the ID or the name, or ErrNotFound.
func (t *Tx) Node(idOrName string) (Node, error) {
	return first(t.nodes(selectNode+"WHERE ? IN (id, name)", idOrName))
}

// NodeByKey returns the node with the key, or ErrNotFound.
func (t *Tx) NodeByKey(key identity.PublicKey) (Node, error) {
	return first(t.nodes(selectNode+"WHERE public_key = ?", []byte(key)))
}

func first(nodes []Node, err error) (Node, error) {
	if err != nil {
		return Node{}, err
	}
	if len(nodes) == 0 {
		return Node{}, ErrNotFound
	}
	return nodes[0], nil
}

func (t *Tx) nodes(query string, values ...any) ([]Node, error) {
	rows, err := t.tx.Query(query, values...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var nodes []Node
	for rows.Next() {
		var node Node
		var createdAt int64
		var information, machine, refused, limits, sleep, wakeTest, labels string
		if err := rows.Scan(&node.ID, &node.Name, (*[]byte)(&node.Key), &node.Approved, &createdAt, &information, &node.Epoch, &machine, &refused, &limits, &sleep, &wakeTest, &labels); err != nil {
			return nil, err
		}
		if err := errors.Join(json.Unmarshal([]byte(information), &node.Information), json.Unmarshal([]byte(machine), &node.Machine),
			json.Unmarshal([]byte(refused), &node.RefusedMachine), json.Unmarshal([]byte(limits), &node.BuildLimits),
			json.Unmarshal([]byte(sleep), &node.Sleep), json.Unmarshal([]byte(wakeTest), &node.WakeTest), json.Unmarshal([]byte(labels), &node.Labels)); err != nil {
			return nil, err
		}
		node.Key, node.CreatedAt = bytes.Clone(node.Key), timeOf(createdAt)
		nodes = append(nodes, node)
	}
	return nodes, rows.Err()
}

// SaveNodeInformation saves what the agent said about its host.
func (t *Tx) SaveNodeInformation(id string, information NodeInformation) error {
	return t.saveNodeField("information", id, information)
}

// SaveLabels changes the labels of one node without changing agent information.
func (t *Tx) SaveLabels(id string, labels map[string]string) error {
	return t.saveNodeField("labels", id, labels)
}

// Strategy returns the default placement strategy.
func (t *Tx) Strategy() (string, error) {
	var name string
	err := t.tx.QueryRow("SELECT strategy FROM meta").Scan(&name)
	return name, err
}

// SaveStrategy changes the cluster default for future placements.
func (t *Tx) SaveStrategy(name string) error {
	return t.exec(nil, "UPDATE meta SET strategy = ?", name)
}

// SaveBuildLimits replaces the limits that an admin set.
func (t *Tx) SaveBuildLimits(id string, limits model.BuildLimits) error {
	return t.saveNodeField("build_limits", id, limits)
}

// SaveHostSleep replaces what an admin set about the sleep of the host.
func (t *Tx) SaveHostSleep(id string, sleep model.HostSleep) error {
	return t.saveNodeField("sleep", id, sleep)
}

// SaveWakeTest replaces the result of the last wake test.
func (t *Tx) SaveWakeTest(id string, test model.WakeTest) error {
	return t.saveNodeField("wake_test", id, test)
}

func (t *Tx) saveNodeField(column, id string, value any) error {
	content, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return t.exec(ErrNotFound, "UPDATE nodes SET "+column+" = ? WHERE id = ?", string(content), id)
}

// SaveMachine keeps the first machine of a node. Every other one waits for an approval.
func (t *Tx) SaveMachine(id string, machine Machine) error {
	content, err := json.Marshal(machine)
	if err != nil {
		return err
	}
	return t.exec(ErrNotFound, `UPDATE nodes SET machine = CASE machine WHEN '{}' THEN ?1 ELSE machine END,
		refused_machine = CASE machine WHEN '{}' THEN '{}' ELSE ?1 END WHERE id = ?2`, string(content), id)
}

// ForgetMachines forgets the machines of all nodes.
func (t *Tx) ForgetMachines() error {
	_, err := t.tx.Exec("UPDATE nodes SET machine = '{}', refused_machine = '{}'")
	return err
}

// RemoveNode forgets a node, its stacks and its open requests about backups.
func (t *Tx) RemoveNode(id string) error {
	workloads, err := t.NodeWorkloads(id)
	if err != nil {
		return err
	}
	for _, workload := range workloads {
		if err := t.supersedeJobs(workload.Intent.WorkloadID); err != nil {
			return err
		}
		if err := t.deleteWorkload(workload.Intent); err != nil {
			return err
		}
	}
	return t.exec(ErrNotFound, "DELETE FROM nodes WHERE id = ?", id)
}
