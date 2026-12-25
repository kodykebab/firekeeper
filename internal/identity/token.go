package identity

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// TokenLifetime is the time in which an invitation must be used.
const TokenLifetime = 15 * time.Minute

const tokenPrefix = "fk1-"

// Token invites one node or one device. It is a secret until it is used.
type Token struct {
	Addresses []string `json:"a"`
	// ControllerHash is the SHA-256 of the public key of the controller.
	ControllerHash []byte `json:"k"`
	Secret         []byte `json:"s"`
}

// NewToken makes a token with a random 128-bit secret.
func NewToken(addresses []string, controller PublicKey) (Token, error) {
	secret := make([]byte, 16)
	if _, err := rand.Read(secret); err != nil {
		return Token{}, err
	}
	hash := sha256.Sum256(controller)
	return Token{Addresses: addresses, ControllerHash: hash[:], Secret: secret}, nil
}

// Encode returns the text form.
func (t Token) Encode() (string, error) {
	content, err := json.Marshal(t)
	return tokenPrefix + base64.RawURLEncoding.EncodeToString(content), err
}

// ParseToken reads the text form. Its errors never repeat the token.
func ParseToken(text string) (Token, error) {
	encoded, found := strings.CutPrefix(strings.TrimSpace(text), tokenPrefix)
	if !found {
		return Token{}, fmt.Errorf("a token starts with %s", tokenPrefix)
	}
	content, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil {
		return Token{}, errors.New("the token is damaged")
	}
	var token Token
	if err := json.Unmarshal(content, &token); err != nil || len(token.Secret) != 16 || len(token.ControllerHash) != sha256.Size || len(token.Addresses) == 0 {
		return Token{}, errors.New("the token is damaged")
	}
	return token, nil
}

// Matches reports whether the key belongs to the controller that made the token.
func (t Token) Matches(controller PublicKey) bool {
	hash := sha256.Sum256(controller)
	return string(hash[:]) == string(t.ControllerHash)
}

// SecretHash returns the only form in which the controller stores the secret.
func SecretHash(secret []byte) []byte {
	hash := sha256.Sum256(secret)
	return hash[:]
}
