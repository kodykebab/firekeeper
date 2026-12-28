package store

import (
	"encoding/json"
	"errors"

	"github.com/kodykebab/firekeeper/internal/identity"
)

// Passkey lets a browser act as a device.
type Passkey struct {
	Credential json.RawMessage
	// DeviceKey is the encrypted private key of the device.
	DeviceKey []byte
}

// CheckDeviceInvite reports whether an invitation still works. It does not use it up.
func (t *Tx) CheckDeviceInvite(secret []byte) error {
	var one int
	err := found(t.tx.QueryRow("SELECT 1 FROM invites WHERE secret_hash = ? AND kind = ? AND used_at = 0 AND expires_at > ?",
		identity.SecretHash(secret), InviteDevice, milliseconds(t.now)).Scan(&one))
	if errors.Is(err, ErrNotFound) {
		return ErrInvitation
	}
	return err
}

// SavePasskey adds the passkey of a device or replaces it.
func (t *Tx) SavePasskey(deviceID string, passkey Passkey) error {
	_, err := t.tx.Exec(`INSERT INTO passkeys VALUES (?, ?, ?)
		ON CONFLICT (device_id) DO UPDATE SET credential = excluded.credential, device_key = excluded.device_key`,
		deviceID, string(passkey.Credential), passkey.DeviceKey)
	return err
}

// Passkey returns the passkey of a device, or ErrNotFound.
func (t *Tx) Passkey(deviceID string) (Passkey, error) {
	var passkey Passkey
	err := t.tx.QueryRow("SELECT credential, device_key FROM passkeys WHERE device_id = ?", deviceID).
		Scan((*[]byte)(&passkey.Credential), &passkey.DeviceKey)
	return passkey, found(err)
}
