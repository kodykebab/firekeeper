package identity

import (
	"bytes"
	"strings"
	"testing"
	"time"
)

func TestTicket(t *testing.T) {
	controller, device := newKey(t), newKey(t)
	issued := time.Now()
	ticket := Ticket{Device: device.Public(), WorkloadID: "w1", Port: 22, ExpiresAt: issued.Add(TicketLifetime)}
	signed, err := controller.SignTicket(ticket)
	if err != nil {
		t.Fatal(err)
	}
	opened, err := signed.Open(controller.Public(), device.Public(), issued.Add(59*time.Second))
	if err != nil || opened.WorkloadID != "w1" || opened.Port != 22 {
		t.Fatalf("%+v, %v", opened, err)
	}

	forged, err := device.SignTicket(ticket)
	if err != nil {
		t.Fatal(err)
	}
	changed := SignedTicket{bytes.Replace(signed.Content, []byte(`"port":22`), []byte(`"port":23`), 1), signed.Signature}
	bare := SignedTicket{signed.Content, controller.Sign(signed.Content)}
	for name, test := range map[string]struct {
		ticket SignedTicket
		device PublicKey
		now    time.Time
		want   string
	}{
		"another port":        {changed, device.Public(), issued, "did not sign"},
		"another signer":      {forged, device.Public(), issued, "did not sign"},
		"another purpose":     {bare, device.Public(), issued, "did not sign"},
		"nothing":             {SignedTicket{}, device.Public(), issued, "did not sign"},
		"another device":      {signed, newKey(t).Public(), issued, "another device"},
		"clock ahead of it":   {signed, device.Public(), issued.Add(5 * time.Minute), "5m0s ahead of"},
		"clock behind it":     {signed, device.Public(), issued.Add(-2 * time.Minute), "2m0s behind"},
		"just after its time": {signed, device.Public(), issued.Add(61 * time.Second), "1m1s ahead of"},
	} {
		if _, err := test.ticket.Open(controller.Public(), test.device, test.now); err == nil || !strings.Contains(err.Error(), test.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
