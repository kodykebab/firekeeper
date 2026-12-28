package mdns

import (
	"log/slog"
	"net/netip"
	"testing"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

var (
	router  = netip.MustParseAddr("192.168.1.20")
	laptop  = netip.MustParseAddrPort("192.168.1.30:5353")
	printer = netip.MustParseAddr("192.168.1.40")
)

type sent struct {
	message dnsmessage.Message
	to      netip.AddrPort
}

type fixture struct {
	*testing.T
	owner *owner
	sent  []sent
	now   time.Time
}

func newFixture(t *testing.T, names ...string) *fixture {
	f := &fixture{T: t, now: time.Now()}
	f.owner = &owner{
		address: router, network: netip.MustParsePrefix("192.168.1.0/24"), log: slog.New(slog.DiscardHandler), names: map[string]*name{},
		send: func(message dnsmessage.Message, to netip.AddrPort) {
			if _, err := message.Pack(); err != nil {
				t.Errorf("%v: %v", message, err)
			}
			f.sent = append(f.sent, sent{message, to})
		},
	}
	f.owner.want(names)
	return f
}

func (f *fixture) tick(count int) {
	for range count {
		f.owner.tick(f.now)
	}
}

func (f *fixture) take() []sent {
	taken := f.sent
	f.sent = nil
	return taken
}

func (f *fixture) receive(from netip.AddrPort, message dnsmessage.Message) {
	f.Helper()
	content, err := message.Pack()
	if err != nil {
		f.Fatal(err)
	}
	f.owner.receive(packet{from, content})
}

func question(name string, kind dnsmessage.Type, class dnsmessage.Class) dnsmessage.Message {
	return dnsmessage.Message{Header: dnsmessage.Header{ID: 7}, Questions: []dnsmessage.Question{{Name: dnsmessage.MustNewName(name), Type: kind, Class: class}}}
}

func TestNewName(t *testing.T) {
	f := newFixture(t, "notes.local")
	f.tick(probes)
	f.receive(laptop, question("notes.local.", dnsmessage.TypeA, dnsmessage.ClassINET))
	for _, packet := range f.take() {
		if packet.message.Response {
			t.Error("the name was used before the end of the probes")
		}
	}
	f.tick(5)
	packets := f.take()
	if len(packets) != announcements {
		t.Fatalf("%d announcements", len(packets))
	}
	if found := addressesOf(packets[0].message); found["notes.local"] != router || packets[0].to != group {
		t.Errorf("%v", packets[0])
	}
	f.owner.want(nil)
	if packets := f.take(); len(packets) != 1 || packets[0].message.Answers[0].Header.TTL != 0 {
		t.Errorf("the end of a name: %v", packets)
	}
}

func TestQuestions(t *testing.T) {
	f := newFixture(t, "notes.local")
	f.tick(probes + announcements)
	f.take()
	legacy := netip.AddrPortFrom(laptop.Addr(), 40000)
	for _, test := range []struct {
		what   string
		from   netip.AddrPort
		query  dnsmessage.Message
		to     netip.AddrPort
		answer dnsmessage.Type
	}{
		{"everybody", laptop, question("Notes.local.", dnsmessage.TypeA, dnsmessage.ClassINET), group, dnsmessage.TypeA},
		{"a direct answer", laptop, question("notes.local.", dnsmessage.TypeA, dnsmessage.ClassINET|uniqueBit), laptop, dnsmessage.TypeA},
		{"no IPv6", laptop, question("notes.local.", dnsmessage.TypeAAAA, dnsmessage.ClassINET), group, typeNSEC},
		{"a plain DNS client", legacy, question("notes.local.", dnsmessage.TypeA, dnsmessage.ClassINET), legacy, dnsmessage.TypeA},
	} {
		f.receive(test.from, test.query)
		packets := f.take()
		if len(packets) != 1 || packets[0].to != test.to || packets[0].message.Answers[0].Header.Type != test.answer {
			t.Errorf("%s: %v", test.what, packets)
			continue
		}
		if fromLegacy := test.from == legacy; fromLegacy != (packets[0].message.ID == 7) || fromLegacy != (len(packets[0].message.Questions) == 1) {
			t.Errorf("%s: %v", test.what, packets[0].message)
		}
	}
	f.receive(laptop, question("other.local.", dnsmessage.TypeA, dnsmessage.ClassINET))
	f.receive(netip.MustParseAddrPort("203.0.113.5:5353"), question("notes.local.", dnsmessage.TypeA, dnsmessage.ClassINET))
	f.owner.receive(packet{laptop, []byte("nonsense")})
	if packets := f.take(); len(packets) != 0 {
		t.Errorf("answers to questions that are not for this host: %v", packets)
	}
}

func TestConflict(t *testing.T) {
	f := newFixture(t, "notes.local")
	f.tick(1)
	f.receive(netip.AddrPortFrom(router, port), announcement("notes.local", router, lifetimeSeconds))
	f.receive(netip.AddrPortFrom(printer, port), announcement("notes.local", printer, lifetimeSeconds))
	f.take()
	f.tick(10)
	f.receive(laptop, question("notes.local.", dnsmessage.TypeA, dnsmessage.ClassINET))
	if packets := f.take(); len(packets) != 0 {
		t.Fatalf("two devices use one name: %v", packets)
	}
	f.now = f.now.Add(conflictPause + time.Second)
	f.tick(probes + announcements)
	if packets := f.take(); len(packets) != probes+announcements {
		t.Errorf("the name does not come back: %v", packets)
	}
}
