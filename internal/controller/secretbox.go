package controller

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"os"
)

// secretBox encrypts secret values with a key that is not in the database.
type secretBox struct {
	key    []byte
	cipher cipher.AEAD
}

func createSecretKey(path string) error {
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return err
	}
	return os.WriteFile(path, key, 0o600)
}

func loadSecretBox(path string) (secretBox, error) {
	key, err := os.ReadFile(path)
	if err != nil {
		return secretBox{}, err
	}
	if len(key) != 32 {
		return secretBox{}, errors.New("the secret key file is damaged")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return secretBox{}, err
	}
	sealer, err := cipher.NewGCMWithRandomNonce(block)
	return secretBox{key: key, cipher: sealer}, err
}

// seal binds the value to its name, so nobody can swap two values in the database.
func (b secretBox) seal(name string, value []byte) []byte {
	return b.cipher.Seal(nil, nil, value, []byte(name))
}

func (b secretBox) open(name string, encrypted []byte) ([]byte, error) {
	return b.cipher.Open(nil, nil, encrypted, []byte(name))
}

// derive returns a value that only this controller can compute, and always the same one.
func (b secretBox) derive(purpose string, content []byte) []byte {
	mac := hmac.New(sha256.New, b.key)
	mac.Write([]byte(purpose + "\x00"))
	mac.Write(content)
	return mac.Sum(nil)
}
