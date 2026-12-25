package identity

import (
	"crypto/ed25519"
	"crypto/tls"
	"crypto/x509"
	"errors"
)

// ErrWrongKey means that the peer does not hold the expected key.
var ErrWrongKey = errors.New("the peer has another key than the one that was saved at enrollment")

// ServerTLS returns the configuration of a listener. Every client must show a key. The caller
// decides what that key may do.
func (k Key) ServerTLS() (*tls.Config, error) {
	certificate, err := k.certificate()
	if err != nil {
		return nil, err
	}
	return &tls.Config{
		MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{certificate},
		ClientAuth: tls.RequireAnyClientCert, NextProtos: []string{"h2"},
		VerifyConnection: func(state tls.ConnectionState) error {
			_, err := PeerKey(state)
			return err
		},
	}, nil
}

// ClientTLS returns the configuration for a connection to the holder of the given key.
func (k Key) ClientTLS(server PublicKey) (*tls.Config, error) { return k.clientTLS(server.Equal) }

// EnrollmentTLS returns the configuration for the first connection. The token names the controller.
func (k Key) EnrollmentTLS(token Token) (*tls.Config, error) { return k.clientTLS(token.Matches) }

func (k Key) clientTLS(expected func(PublicKey) bool) (*tls.Config, error) {
	certificate, err := k.certificate()
	if err != nil {
		return nil, err
	}
	return &tls.Config{
		MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{certificate},
		// No certificate authority exists. VerifyConnection compares the key instead, and
		// TLS proves that the peer holds it.
		InsecureSkipVerify: true,
		VerifyConnection: func(state tls.ConnectionState) error {
			key, err := PeerKey(state)
			if err != nil {
				return err
			}
			if !expected(key) {
				return ErrWrongKey
			}
			return nil
		},
	}, nil
}

// PeerKey returns the key that the peer proved during the handshake.
func PeerKey(state tls.ConnectionState) (PublicKey, error) {
	if len(state.PeerCertificates) == 0 {
		return nil, errors.New("the peer sent no certificate")
	}
	certificate := state.PeerCertificates[0]
	key, ok := certificate.PublicKey.(ed25519.PublicKey)
	if !ok || certificate.PublicKeyAlgorithm != x509.Ed25519 {
		return nil, errors.New("the peer does not use an Ed25519 key")
	}
	return PublicKey(key), nil
}
