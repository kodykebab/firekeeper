package tunnel

import (
	"context"
	"crypto/tls"
	"errors"

	"github.com/kodykebab/firekeeper/internal/identity"
)

const moveProtocol = "firekeeper-move/1"

// Move tells an agent where a restored controller listens.
type Move struct {
	Epoch     uint64   `json:"epoch"`
	Addresses []string `json:"addresses"`
}

// Announce sends the message to an agent. The key of the controller proves it.
func Announce(ctx context.Context, controller identity.Key, agent identity.PublicKey, addresses []string, move Move) error {
	connection, err := connect(ctx, controller, agent, addresses, moveProtocol, move, openTimeout)
	if err != nil {
		return err
	}
	return connection.Close()
}

func (s *Server) acceptMove(ctx context.Context, connection *tls.Conn, peer identity.PublicKey) error {
	controller, err := s.Controller()
	if err != nil {
		return err
	}
	if !controller.Equal(peer) {
		return errors.New("only the controller can say that it moved")
	}
	var move Move
	if err := receive(connection, &move); err != nil {
		return err
	}
	var answer reply
	if err := s.Moved(ctx, move); err != nil {
		answer.Error = err.Error()
	}
	return send(connection, answer)
}
