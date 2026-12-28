package tunnel

import (
	"context"
	"crypto/tls"
	"net"
	"net/http"

	"github.com/kodykebab/firekeeper/internal/identity"
)

const backupProtocol = "firekeeper-backup/1"

type backupRequest struct {
	Repository string `json:"repository"`
}

// OpenBackup connects a node to a backup repository in a directory of another node. The connection carries HTTP.
func OpenBackup(ctx context.Context, key identity.Key, node Node, repository string) (net.Conn, error) {
	return node.connect(ctx, key, backupProtocol, backupRequest{repository}, openTimeout)
}

func (s *Server) serveBackup(connection *tls.Conn, node identity.PublicKey) error {
	var request backupRequest
	if err := receive(connection, &request); err != nil {
		return err
	}
	return serveHTTP(connection, func() (http.Handler, error) { return s.Backup(node, request.Repository) })
}
