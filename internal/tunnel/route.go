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

type routeRequest struct {
	WorkloadID string `json:"workload_id"`
}

// OpenRoute connects the router to the workload of a route.
func OpenRoute(ctx context.Context, key identity.Key, node identity.PublicKey, addresses []string, workloadID string) (net.Conn, error) {
	return connect(ctx, key, node, addresses, routeProtocol, routeRequest{workloadID}, answerTimeout)
}

func (s *Server) acceptRoute(ctx context.Context, connection *tls.Conn, router identity.PublicKey) (net.Conn, error) {
	var request routeRequest
	if err := receive(connection, &request); err != nil {
		return nil, err
	}
	return s.reach(ctx, connection, func(ctx context.Context) (net.Conn, error) { return s.Route(ctx, router, request.WorkloadID) })
}

// reach connects to the workload, which can first have to wake, and tells the other side about a refusal.
func (s *Server) reach(ctx context.Context, connection *tls.Conn, dial func(context.Context) (net.Conn, error)) (net.Conn, error) {
	connection.SetDeadline(time.Now().Add(answerTimeout))
	ctx, cancel := context.WithTimeout(ctx, WakeTimeout)
	defer cancel()
	workload, err := dial(ctx)
	if err != nil {
		return nil, errors.Join(err, send(connection, reply{Error: err.Error()}))
	}
	if err := send(connection, reply{}); err != nil {
		workload.Close()
		return nil, err
	}
	return workload, nil
}
