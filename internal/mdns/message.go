package mdns

import (
	"net/netip"
	"strings"

	"golang.org/x/net/dns/dnsmessage"
)

const (
	// uniqueBit marks the only owner of a record. In a question, the same bit asks for a direct answer.
	uniqueBit = 1 << 15
	typeNSEC  = dnsmessage.Type(47)

	lifetimeSeconds = 120
	// legacySeconds is for clients that do not know multicast DNS. They keep an answer without a check.
	legacySeconds = 10
)

func record(name string, body dnsmessage.ResourceBody, class dnsmessage.Class, lifetime uint32) dnsmessage.Resource {
	return dnsmessage.Resource{Header: dnsmessage.ResourceHeader{Name: dnsmessage.MustNewName(name + "."), Class: class, TTL: lifetime}, Body: body}
}

// onlyIPv4 says that a name has nothing but an IPv4 address, so nobody waits for an IPv6 address.
func onlyIPv4(name string) dnsmessage.ResourceBody {
	var data []byte
	for label := range strings.SplitSeq(name, ".") {
		data = append(append(data, byte(len(label))), label...)
	}
	// The end of the name, then a bitmap with the type A.
	return &dnsmessage.UnknownResource{Type: typeNSEC, Data: append(data, 0, 0, 1, 1<<6)}
}

// announcement gives the address of a name to everybody. A lifetime of zero takes it back.
func announcement(name string, address netip.Addr, lifetime uint32) dnsmessage.Message {
	class := dnsmessage.ClassINET | uniqueBit
	return dnsmessage.Message{
		Header:  dnsmessage.Header{Response: true, Authoritative: true},
		Answers: []dnsmessage.Resource{record(name, &dnsmessage.AResource{A: address.As4()}, class, lifetime), record(name, onlyIPv4(name), class, lifetime)},
	}
}

// probe asks whether another device has the name.
func probe(name string) dnsmessage.Message {
	return dnsmessage.Message{Questions: []dnsmessage.Question{{
		Name: dnsmessage.MustNewName(name + "."), Type: dnsmessage.TypeALL, Class: dnsmessage.ClassINET | uniqueBit,
	}}}
}

// answer replies to one question about a name. A legacy client sent it from another port than 5353.
func answer(query dnsmessage.Message, question dnsmessage.Question, address netip.Addr, legacy bool) dnsmessage.Message {
	name := nameOf(question.Name)
	message := announcement(name, address, lifetimeSeconds)
	if question.Type == dnsmessage.TypeAAAA {
		message.Answers[0], message.Answers[1] = message.Answers[1], message.Answers[0]
	}
	message.Answers, message.Additionals = message.Answers[:1], message.Answers[1:]
	if legacy {
		message.ID = query.ID
		message.Questions = []dnsmessage.Question{{Name: question.Name, Type: question.Type, Class: dnsmessage.ClassINET}}
		message.Additionals = nil
		message.Answers[0].Header.Class, message.Answers[0].Header.TTL = dnsmessage.ClassINET, legacySeconds
	}
	return message
}

func nameOf(name dnsmessage.Name) string {
	return strings.ToLower(strings.TrimSuffix(name.String(), "."))
}

// addressesOf returns the IPv4 addresses that a message gives to names.
func addressesOf(message dnsmessage.Message) map[string]netip.Addr {
	found := map[string]netip.Addr{}
	for _, resource := range append(message.Answers, message.Additionals...) {
		if body, ok := resource.Body.(*dnsmessage.AResource); ok && resource.Header.TTL > 0 {
			found[nameOf(resource.Header.Name)] = netip.AddrFrom4(body.A)
		}
	}
	return found
}
