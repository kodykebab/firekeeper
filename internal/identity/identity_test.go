package identity

import (
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func newKey(t *testing.T) Key {
	t.Helper()
	key, err := NewKey()
	if err != nil {
		t.Fatal(err)
	}
	return key
}

// connect returns both ends of a loopback connection. A deadline ends a test that hangs.
func connect(t *testing.T) (server, client net.Conn) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	if client, err = net.Dial("tcp", listener.Addr().String()); err != nil {
		t.Fatal(err)
	}
	if server, err = listener.Accept(); err != nil {
		t.Fatal(err)
	}
	for _, connection := range []net.Conn{server, client} {
		connection.SetDeadline(time.Now().Add(5 * time.Second))
		t.Cleanup(func() { connection.Close() })
	}
	return server, client
}

// handshake returns the client error and the key that the server saw.
func handshake(t *testing.T, server, client Key, expected PublicKey) (PublicKey, error) {
	t.Helper()
	serverConfiguration, err := server.ServerTLS()
	if err != nil {
		t.Fatal(err)
	}
	clientConfiguration, err := client.ClientTLS(expected)
	if err != nil {
		t.Fatal(err)
	}
	left, right := connect(t)
	seen := make(chan PublicKey, 1)
	go func() {
		connection := tls.Server(left, serverConfiguration)
		connection.Handshake()
		key, _ := PeerKey(connection.ConnectionState())
		seen <- key
	}()
	err = tls.Client(right, clientConfiguration).Handshake()
	right.Close()
	return <-seen, err
}

func TestHandshakePinsTheKey(t *testing.T) {
	server, client := newKey(t), newKey(t)
	seen, err := handshake(t, server, client, server.Public())
	if err != nil || !seen.Equal(client.Public()) {
		t.Fatalf("seen %s, err %v", seen.Fingerprint(), err)
	}
	if _, err := handshake(t, server, client, newKey(t).Public()); !errors.Is(err, ErrWrongKey) {
		t.Fatalf("another controller was accepted: %v", err)
	}
}

func TestServerNeedsAClientKey(t *testing.T) {
	configuration, err := newKey(t).ServerTLS()
	if err != nil {
		t.Fatal(err)
	}
	left, right := connect(t)
	go tls.Client(right, &tls.Config{InsecureSkipVerify: true}).Handshake()
	if err := tls.Server(left, configuration).Handshake(); err == nil {
		t.Fatal("a client without a key was accepted")
	}
}

func TestKeyFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "key")
	created, err := CreateKey(path)
	if err != nil {
		t.Fatal(err)
	}
	loaded, err := LoadKey(path)
	if err != nil || !loaded.Public().Equal(created.Public()) {
		t.Fatalf("load: %v", err)
	}
	if _, err := CreateKey(path); err == nil {
		t.Fatal("CreateKey replaced a key")
	}
	if err := os.Chmod(path, 0o640); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadKey(path); err == nil {
		t.Fatal("a key that the group can read was accepted")
	}
}

func TestToken(t *testing.T) {
	controller := newKey(t).Public()
	token, err := NewToken([]string{"192.0.2.1:7443"}, controller)
	if err != nil {
		t.Fatal(err)
	}
	text, err := token.Encode()
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := ParseToken(" " + text + "\n")
	if err != nil || !parsed.Matches(controller) || parsed.Matches(newKey(t).Public()) {
		t.Fatalf("%+v %v", parsed, err)
	}
	for _, damaged := range []string{"", text[:len(text)-9], "fk1-e30", text[4:]} {
		if _, err := ParseToken(damaged); err == nil {
			t.Errorf("%q was accepted", damaged)
		}
	}
}

// TestCertificateNeverChanges protects the copy that Prometheus keeps of the certificate of the controller.
func TestCertificateNeverChanges(t *testing.T) {
	key := Key{ed25519.NewKeyFromSeed(make([]byte, ed25519.SeedSize))}
	content, err := key.CertificatePEM()
	if err != nil {
		t.Fatal(err)
	}
	if sum := fmt.Sprintf("%x", sha256.Sum256(content)); sum != "2742870ff1a1264034511d498a52f024b2f50d04f0debb660e6ee81f6966be90" {
		t.Errorf("the certificate changed, now %s:\n%s", sum, content)
	}
}
