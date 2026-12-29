// Package remote is the side of an agent or a device that knows one controller.
package remote

import (
	"context"
	"net/http"
	"slices"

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
	// TailnetAddresses come from the controller itself. Nobody else changes them.
	TailnetAddresses []string `json:"tailnet_addresses,omitempty"`
}

// TailnetHeader tells a device in each reply where the controller is in the tailnet, separated by commas.
const TailnetHeader = "Firekeeper-Tailnet-Addresses"

// PrometheusPath is where the controller answers a scrape of Prometheus.
const PrometheusPath = "/metrics"

// Load reads the file of Save.
func Load(path string) (controller Controller, err error) {
	return controller, directory.LoadJSON(path, &controller)
}

// Save writes the file for Load.
func (c Controller) Save(path string) error { return directory.SaveJSON(path, c) }

// SaveTailnet changes only the addresses in the tailnet, if they are new.
func SaveTailnet(path string, addresses []string) error {
	controller, err := Load(path)
	if err != nil || slices.Equal(controller.TailnetAddresses, addresses) {
		return err
	}
	controller.TailnetAddresses = addresses
	// An invitation puts all addresses into one list.
	controller.Addresses = slices.DeleteFunc(controller.Addresses, func(address string) bool { return slices.Contains(addresses, address) })
	return controller.Save(path)
}

// Client returns a client that accepts only the saved controller.
func (c Controller) Client(key identity.Key) (*http.Client, error) {
	configuration, err := key.ClientTLS(c.PublicKey)
	if err != nil {
		return nil, err
	}
	return transport.NewClient(configuration, slices.Concat(c.Addresses, c.TailnetAddresses)), nil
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
