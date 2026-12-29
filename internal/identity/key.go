// Package identity holds the keys, fingerprints and invitations of nodes and devices.
package identity

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base32"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"os"
	"strings"
	"time"
)

// Key is the private key of a controller, an agent or a device.
type Key struct {
	private ed25519.PrivateKey
}

// NewKey makes a random key.
func NewKey() (Key, error) {
	_, private, err := ed25519.GenerateKey(rand.Reader)
	return Key{private}, err
}

// CreateKey makes a key and saves it in a new file.
func CreateKey(path string) (Key, error) {
	key, err := NewKey()
	if err != nil {
		return Key{}, err
	}
	content, err := key.Encode()
	if err != nil {
		return Key{}, err
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return Key{}, err
	}
	_, err = file.Write(content)
	return key, errors.Join(err, file.Sync(), file.Close())
}

// LoadKey reads a key file. It refuses a file that other users can read.
func LoadKey(path string) (Key, error) {
	information, err := os.Stat(path)
	if err != nil {
		return Key{}, err
	}
	if information.Mode().Perm()&0o077 != 0 {
		return Key{}, fmt.Errorf("%s: other users can read this key. set its mode to 0600", path)
	}
	content, err := os.ReadFile(path)
	if err != nil {
		return Key{}, err
	}
	key, err := ParseKey(content)
	if err != nil {
		return Key{}, fmt.Errorf("%s: %w", path, err)
	}
	return key, nil
}

// Encode returns the content of a key file.
func (k Key) Encode() ([]byte, error) {
	content, err := x509.MarshalPKCS8PrivateKey(k.private)
	return pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: content}), err
}

// ParseKey reads the content of a key file.
func ParseKey(content []byte) (Key, error) {
	block, _ := pem.Decode(content)
	if block == nil {
		return Key{}, errors.New("not a PEM file")
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return Key{}, errors.New("not a private key")
	}
	private, ok := parsed.(ed25519.PrivateKey)
	if !ok {
		return Key{}, errors.New("not an Ed25519 key")
	}
	return Key{private}, nil
}

// Public returns the public key.
func (k Key) Public() PublicKey {
	return PublicKey(k.private.Public().(ed25519.PublicKey))
}

// Sign signs a message.
func (k Key) Sign(message []byte) []byte { return ed25519.Sign(k.private, message) }

// ServerName is the name in every certificate, for a program that cannot compare keys.
const ServerName = "controller.firekeeper"

// certificate wraps the key for TLS. Peers of Firekeeper compare the key and ignore every other field. Prometheus
// compares the whole certificate with a saved one, so the same key must always give the same bytes.
func (k Key) certificate() (tls.Certificate, error) {
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "firekeeper"},
		NotBefore: time.Unix(0, 0), NotAfter: time.Date(9999, 12, 31, 23, 59, 59, 0, time.UTC),
		KeyUsage: x509.KeyUsageDigitalSignature, DNSNames: []string{ServerName},
	}
	content, err := x509.CreateCertificate(rand.Reader, template, template, k.private.Public(), k.private)
	return tls.Certificate{Certificate: [][]byte{content}, PrivateKey: k.private}, err
}

// CertificatePEM returns the certificate of the key for a program that reads it from a file.
func (k Key) CertificatePEM() ([]byte, error) {
	certificate, err := k.certificate()
	if err != nil {
		return nil, err
	}
	return EncodeCertificate(certificate.Certificate[0]), nil
}

// EncodeCertificate returns the content of a certificate file.
func EncodeCertificate(content []byte) []byte {
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: content})
}

// PublicKey identifies a controller, an agent or a device.
type PublicKey []byte

// Verify checks a signature of the key.
func (p PublicKey) Verify(message, signature []byte) bool {
	return len(p) == ed25519.PublicKeySize && ed25519.Verify(ed25519.PublicKey(p), message, signature)
}

// Equal reports whether both keys are the same.
func (p PublicKey) Equal(other PublicKey) bool {
	return len(p) == ed25519.PublicKeySize && string(p) == string(other)
}

// Fingerprint returns a short form that a person can compare. It covers 100 bits of the hash.
func (p PublicKey) Fingerprint() string {
	sum := sha256.Sum256(p)
	text := base32.StdEncoding.EncodeToString(sum[:])[:20]
	return strings.Join([]string{text[:5], text[5:10], text[10:15], text[15:]}, "-")
}
