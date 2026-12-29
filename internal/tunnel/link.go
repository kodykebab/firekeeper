package tunnel

import (
	"context"
	"crypto/tls"
	"net"

	"github.com/kodykebab/firekeeper/internal/identity"
)

const linkProtocol = "firekeeper-link/1"

type linkRequest struct {
	WorkloadID string `json:"workload_id"`
	Port       uint16 `json:"port"`
}

// OpenLink connects a stack of this node to a workload of another node.
func OpenLink(ctx context.Context, key identity.Key, node Node, workloadID string, port uint16) (net.Conn, error) {
	return node.connect(ctx, key, linkProtocol, linkRequest{workloadID, port}, answerTimeout)
}

func (s *Server) acceptLink(ctx context.Context, connection *tls.Conn, node identity.PublicKey) (net.Conn, error) {
	var request linkRequest
	if err := receive(connection, &request); err != nil {
		return nil, err
	}
	return s.reach(ctx, connection, func(ctx context.Context) (net.Conn, error) {
		return s.Link(ctx, node, request.WorkloadID, request.Port)
	})
}
