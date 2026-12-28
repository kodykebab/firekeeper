package store

import (
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/kodykebab/firekeeper/internal/identity"
)

// ErrInvitation means that an invitation is unknown, used or too old. The message does not say
// which, because the caller is a stranger.
var ErrInvitation = errors.New("the invitation is not valid")

// Role is a set of rights.
type Role string

const (
	RoleViewer   Role = "viewer"
	RoleOperator Role = "operator"
	RoleAdmin    Role = "admin"
)

var ranks = map[Role]int{RoleViewer: 1, RoleOperator: 2, RoleAdmin: 3}

// Includes reports whether the role has every right of the other role.
func (r Role) Includes(other Role) bool { return ranks[other] > 0 && ranks[r] >= ranks[other] }

// Grant gives a role on the cluster, on one node or on one stack.
type Grant struct {
	Role   Role
	NodeID string
	Stack  string
}

// Device is a computer or browser that a person uses.
type Device struct {
	ID        string
	Name      string
	Key       identity.PublicKey
	Approved  bool
	CreatedAt time.Time
	Grants    []Grant
}

// Kinds of invitations.
const (
	InviteNode   = "node"
	InviteDevice = "device"
)

// Invite is an open invitation. Only the hash of its secret is saved.
type Invite struct {
	SecretHash    []byte
	Kind          string
	Name          string
	Role          Role
	NeedsApproval bool
	ExpiresAt     time.Time
}

// SaveInvite saves an invitation.
func (t *Tx) SaveInvite(invite Invite) error {
	_, err := t.tx.Exec("INSERT INTO invites (secret_hash, kind, name, role, needs_approval, expires_at) VALUES (?, ?, ?, ?, ?, ?)",
		invite.SecretHash, invite.Kind, invite.Name, invite.Role, invite.NeedsApproval, milliseconds(invite.ExpiresAt))
	return err
}

func (t *Tx) useInvite(secret []byte, kind string) (Invite, error) {
	invite := Invite{SecretHash: identity.SecretHash(secret), Kind: kind}
	err := t.tx.QueryRow(`UPDATE invites SET used_at = ? WHERE secret_hash = ? AND kind = ? AND used_at = 0 AND expires_at > ?
		RETURNING name, role, needs_approval`, milliseconds(t.now), invite.SecretHash, kind, milliseconds(t.now)).
		Scan(&invite.Name, &invite.Role, &invite.NeedsApproval)
	if err = found(err); errors.Is(err, ErrNotFound) {
		return Invite{}, ErrInvitation
	}
	return invite, err
}

// EnrollDevice uses up an invitation and saves the key of the device.
func (t *Tx) EnrollDevice(secret []byte, name string, key identity.PublicKey) (Device, error) {
	if device, err := t.DeviceByKey(key); err == nil {
		return device, nil
	}
	invite, err := t.useInvite(secret, InviteDevice)
	if err != nil {
		return Device{}, err
	}
	return t.AddDevice(name, key, !invite.NeedsApproval, Grant{Role: invite.Role})
}

// AddDevice saves a device with its first grant.
func (t *Tx) AddDevice(name string, key identity.PublicKey, approved bool, grant Grant) (Device, error) {
	device := Device{ID: uuid.NewString(), Name: name, Key: key, Approved: approved, CreatedAt: t.now, Grants: []Grant{grant}}
	_, err := t.tx.Exec("INSERT INTO devices VALUES (?, ?, ?, ?, ?)", device.ID, name, []byte(key), approved, milliseconds(t.now))
	if err != nil {
		return Device{}, err
	}
	return device, t.AddGrant(device.ID, grant)
}

// AddGrant gives a role to a device.
func (t *Tx) AddGrant(deviceID string, grant Grant) error {
	if ranks[grant.Role] == 0 || grant.NodeID != "" && grant.Stack != "" {
		return fmt.Errorf("%w: a grant needs a role and at most one of node and stack", ErrInvalid)
	}
	_, err := t.tx.Exec("INSERT INTO grants VALUES (?, ?, ?, ?) ON CONFLICT DO NOTHING", deviceID, grant.Role, grant.NodeID, grant.Stack)
	return err
}

// RemoveGrant takes a role from a device.
func (t *Tx) RemoveGrant(deviceID string, grant Grant) error {
	return t.exec(ErrNotFound, "DELETE FROM grants WHERE device_id = ? AND role = ? AND node_id = ? AND stack = ?",
		deviceID, grant.Role, grant.NodeID, grant.Stack)
}

// Devices returns all devices with their grants.
func (t *Tx) Devices() ([]Device, error) {
	rows, err := t.tx.Query("SELECT id, name, public_key, approved, created_at FROM devices ORDER BY created_at, id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var devices []Device
	for rows.Next() {
		var device Device
		var createdAt int64
		if err := rows.Scan(&device.ID, &device.Name, (*[]byte)(&device.Key), &device.Approved, &createdAt); err != nil {
			return nil, err
		}
		device.CreatedAt = timeOf(createdAt)
		devices = append(devices, device)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for index := range devices {
		if devices[index].Grants, err = t.grants(devices[index].ID); err != nil {
			return nil, err
		}
	}
	return devices, nil
}

func (t *Tx) grants(deviceID string) ([]Grant, error) {
	rows, err := t.tx.Query("SELECT role, node_id, stack FROM grants WHERE device_id = ? ORDER BY role, node_id, stack", deviceID)
	if err != nil {
		return nil, err
	}
	return collect(rows, func(grant *Grant) []any { return []any{&grant.Role, &grant.NodeID, &grant.Stack} })
}

// DeviceByKey returns the device with the key, or ErrNotFound.
func (t *Tx) DeviceByKey(key identity.PublicKey) (Device, error) {
	device := Device{Key: key}
	var createdAt int64
	err := t.tx.QueryRow("SELECT id, name, approved, created_at FROM devices WHERE public_key = ?", []byte(key)).
		Scan(&device.ID, &device.Name, &device.Approved, &createdAt)
	if err != nil {
		return Device{}, found(err)
	}
	device.CreatedAt = timeOf(createdAt)
	device.Grants, err = t.grants(device.ID)
	return device, err
}

// ApproveDevice approves a device after a comparison of the fingerprint.
func (t *Tx) ApproveDevice(id, fingerprint string) error {
	return t.approve("devices", id, fingerprint)
}

// ApproveNode approves a node after a comparison of the fingerprint, and also the machine from which it was refused.
func (t *Tx) ApproveNode(id, fingerprint string) error {
	if err := t.approve("nodes", id, fingerprint); err != nil {
		return err
	}
	_, err := t.tx.Exec("UPDATE nodes SET machine = refused_machine, refused_machine = '{}' WHERE id = ? AND refused_machine != '{}'", id)
	return err
}

func (t *Tx) approve(table, id, fingerprint string) error {
	var key []byte
	if err := t.tx.QueryRow("SELECT public_key FROM "+table+" WHERE id = ?", id).Scan(&key); err != nil {
		return found(err)
	}
	if identity.PublicKey(key).Fingerprint() != fingerprint {
		return fmt.Errorf("%w: the fingerprint does not match", ErrInvalid)
	}
	_, err := t.tx.Exec("UPDATE "+table+" SET approved = 1 WHERE id = ?", id)
	return err
}

// RemoveDevice revokes a device. The last admin of the cluster stays.
func (t *Tx) RemoveDevice(id string) error {
	if err := t.exec(ErrNotFound, "DELETE FROM devices WHERE id = ?", id); err != nil {
		return err
	}
	return t.CheckAdmin()
}

// CheckAdmin fails when a change leaves the cluster without an admin.
func (t *Tx) CheckAdmin() error {
	var admins int
	err := t.tx.QueryRow(`SELECT count(*) FROM grants JOIN devices ON devices.id = device_id
		WHERE approved = 1 AND role = ? AND node_id = '' AND stack = ''`, RoleAdmin).Scan(&admins)
	if err == nil && admins == 0 {
		return fmt.Errorf("%w: the cluster would have no admin", ErrInvalid)
	}
	return err
}
