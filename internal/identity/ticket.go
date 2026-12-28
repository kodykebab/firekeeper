package identity

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// TicketLifetime is the time in which a device must use its ticket.
const TicketLifetime = 60 * time.Second

// ticketContext keeps the signature of a ticket apart from every other signature of the key.
const ticketContext = "firekeeper ticket v1\x00"

// Ticket lets one device open tunnels to one port of one workload, or open one shell in it.
type Ticket struct {
	Device     PublicKey `json:"device"`
	WorkloadID string    `json:"workload_id"`
	Port       uint16    `json:"port"`
	Shell      bool      `json:"shell,omitempty"`
	ExpiresAt  time.Time `json:"expires_at"`
}

// SignedTicket is a ticket that only the controller can create.
type SignedTicket struct {
	Content   []byte `json:"content"`
	Signature []byte `json:"signature"`
}

// SignTicket signs a ticket with the key of the controller.
func (k Key) SignTicket(ticket Ticket) (SignedTicket, error) {
	content, err := json.Marshal(ticket)
	return SignedTicket{content, k.Sign(append([]byte(ticketContext), content...))}, err
}

// Open checks the ticket of a device by the clock of this host.
func (s SignedTicket) Open(controller, device PublicKey, now time.Time) (Ticket, error) {
	if !controller.Verify(append([]byte(ticketContext), s.Content...), s.Signature) {
		return Ticket{}, errors.New("the controller did not sign this ticket")
	}
	var ticket Ticket
	if err := json.Unmarshal(s.Content, &ticket); err != nil {
		return Ticket{}, fmt.Errorf("the ticket is not readable: %w", err)
	}
	if !ticket.Device.Equal(device) {
		return Ticket{}, errors.New("the ticket belongs to another device")
	}
	if age := now.Sub(ticket.ExpiresAt.Add(-TicketLifetime)); age.Abs() > TicketLifetime {
		direction := "ahead of"
		if age < 0 {
			direction = "behind"
		}
		return Ticket{}, fmt.Errorf("the ticket is not valid now: the clock of the node is %s %s the clock of the controller, or the ticket is old", age.Abs().Round(time.Second), direction)
	}
	return ticket, nil
}
