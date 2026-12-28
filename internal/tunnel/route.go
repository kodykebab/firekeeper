package tunnel

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"time"

	"github.com/kodykebab/firekeeper/internal/identity"
)

const routeProtocol = "firekeeper-route/1"

// RouteTimeout is how long a request waits for a workload that wakes or starts.
const RouteTimeout = 30 * time.Second

type routeRequest struct {
	WorkloadID string `json:"workload_id"`
}

// OpenRoute connects the router to the workload of a route.
func OpenRoute(ctx context.Context, key identity.Key, node identity.PublicKey, addresses []string, workloadID string) (net.Conn, error) {
	// The node gives up before the router, so its answer still arrives.
	return connect(ctx, key, node, addresses, routeProtocol, routeRequest{workloadID}, RouteTimeout+5*time.Second)
}

// acceptRoute returns the connection to the workload.
func (s *Server) acceptRoute(ctx context.Context, connection *tls.Conn, router identity.PublicKey) (net.Conn, error) {
	var request routeRequest
	if err := receive(connection, &request); err != nil {
		return nil, err
	}
	connection.SetDeadline(time.Now().Add(RouteTimeout + openTimeout))
	ctx, cancel := context.WithTimeout(ctx, RouteTimeout)
	defer cancel()
	workload, err := s.Route(ctx, router, request.WorkloadID)
	if err != nil {
		return nil, errors.Join(err, send(connection, reply{Error: err.Error()}))
	}
	if err := send(connection, reply{}); err != nil {
		workload.Close()
		return nil, err
	}
	return workload, nil
}
