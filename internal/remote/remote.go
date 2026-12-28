// Package remote is the side of an agent or a device that knows one controller.
package remote

import (
	"context"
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

// Enroll finds the controller that the token names. The call sends the secret to it.
func Enroll(ctx context.Context, key identity.Key, token identity.Token, call func(*http.Client) error) (Controller, error) {
	configuration, err := key.EnrollmentTLS(token)
	if err != nil {
		return Controller{}, err
	}
	connection, err := transport.Dial(ctx, nil, token.Addresses, configuration)
	if err != nil {
		return Controller{}, err
	}
	defer connection.Close()
	controller := Controller{Addresses: token.Addresses}
	if controller.PublicKey, err = identity.PeerKey(connection.ConnectionState()); err != nil {
		return Controller{}, err
	}
	client, err := controller.Client(key)
	if err != nil {
		return Controller{}, err
	}
	defer client.CloseIdleConnections()
	return controller, call(client)
}
