// Package remote is the side of an agent or a device that knows one controller.
package remote

import (
	"crypto/tls"
	"errors"
	"net/http"

	"github.com/kodykebab/firekeeper/internal/directory"
	"github.com/kodykebab/firekeeper/internal/identity"
	"github.com/kodykebab/firekeeper/internal/transport"
)

// URL is the base of every call. The saved addresses decide where the connection goes.
const URL = "https://controller.firekeeper"

// Controller is what enrollment saves about a controller.
type Controller struct {
	Addresses []string           `json:"addresses"`
	PublicKey identity.PublicKey `json:"public_key"`
}

// Load reads the file of Save.
func Load(path string) (controller Controller, err error) {
	return controller, directory.LoadJSON(path, &controller)
}

// Save writes the file for Load.
func (c Controller) Save(path string) error { return directory.SaveJSON(path, c) }

// Client returns a client that accepts only the saved controller.
func (c Controller) Client(key identity.Key) (*http.Client, error) {
	configuration, err := key.ClientTLS(c.PublicKey)
	if err != nil {
		return nil, err
	}
	return transport.NewClient(configuration, c.Addresses), nil
}

// Enroll connects to the controller that the token names. The call sends the secret.
func Enroll(key identity.Key, token identity.Token, call func(*http.Client) error) (Controller, error) {
	configuration, err := key.EnrollmentTLS(token)
	if err != nil {
		return Controller{}, err
	}
	controller := Controller{Addresses: token.Addresses}
	verify := configuration.VerifyConnection
	configuration.VerifyConnection = func(state tls.ConnectionState) error {
		if err := verify(state); err != nil {
			return err
		}
		controller.PublicKey, err = identity.PeerKey(state)
		return err
	}
	client := transport.NewClient(configuration, token.Addresses)
	defer client.CloseIdleConnections()
	if err := call(client); err != nil {
		return Controller{}, err
	}
	if controller.PublicKey == nil {
		return Controller{}, errors.New("the call did not reach the controller")
	}
	return controller, nil
}
