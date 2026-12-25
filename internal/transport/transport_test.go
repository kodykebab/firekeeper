package transport

import (
	"errors"
	"testing"
)

func TestListenRefusesPublicAddresses(t *testing.T) {
	for _, address := range []string{"0.0.0.0:0", "[::]:0", "8.8.8.8:0", "100.128.0.1:0", "[2001:4860::1]:0", "[::ffff:8.8.8.8]:0"} {
		if listener, err := Listen(t.Context(), address); !errors.Is(err, ErrPublicAddress) {
			t.Errorf("%s: got %v, %v", address, listener, err)
		}
	}
	for _, address := range []string{":7443", "localhost:7443"} {
		if _, err := Listen(t.Context(), address); err == nil {
			t.Errorf("%s was accepted", address)
		}
	}
	listener, err := Listen(t.Context(), "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	listener.Close()
}
