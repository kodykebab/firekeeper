package store

import (
	"database/sql"
	"errors"
)

// Cloudflare is the tunnel of this cluster. The key and the token are encrypted.
type Cloudflare struct {
	AccountID   string
	TunnelID    string
	APIKey      []byte
	TunnelToken []byte
	// Leaving means that the tunnel and its names must go.
	Leaving bool
}

// Cloudflare returns the tunnel, or ErrNotFound.
func (t *Tx) Cloudflare() (tunnel Cloudflare, err error) {
	err = t.tx.QueryRow("SELECT account_id, tunnel_id, api_key, tunnel_token, leaving FROM cloudflare").
		Scan(&tunnel.AccountID, &tunnel.TunnelID, &tunnel.APIKey, &tunnel.TunnelToken, &tunnel.Leaving)
	if errors.Is(err, sql.ErrNoRows) {
		return tunnel, ErrNotFound
	}
	return tunnel, err
}

// SaveCloudflare replaces the tunnel.
func (t *Tx) SaveCloudflare(tunnel Cloudflare) error {
	return t.exec(nil, "INSERT OR REPLACE INTO cloudflare VALUES (1, ?, ?, ?, ?, ?)",
		tunnel.AccountID, tunnel.TunnelID, tunnel.APIKey, tunnel.TunnelToken, tunnel.Leaving)
}

// ForgetCloudflare deletes the tunnel from the database.
func (t *Tx) ForgetCloudflare() error { return t.exec(nil, "DELETE FROM cloudflare") }
