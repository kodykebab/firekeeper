package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"

	"connectrpc.com/connect"
	"github.com/spf13/cobra"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	pbconnect "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1/firekeeperv1connect"
	"github.com/kodykebab/firekeeper/internal/identity"
	"github.com/kodykebab/firekeeper/internal/remote"
)

const (
	prometheusKeyFile         = "client.key"
	prometheusCertificateFile = "client.crt"
	prometheusControllerFile  = "controller.crt"
)

func prometheusCommand() *cobra.Command {
	var name string
	command := &cobra.Command{
		Use: "prometheus DIRECTORY", Short: "Let Prometheus read the metrics. Writes its key and certificates into a directory", Args: arguments(1, 1),
		RunE: withClient(func(command *cobra.Command, c *client, given []string) error {
			directory, err := filepath.Abs(given[0])
			if err != nil {
				return err
			}
			address, err := c.connectPrometheus(command.Context(), directory, name)
			if err != nil {
				return err
			}
			fmt.Fprintf(os.Stderr, "Prometheus is now the device %q with the role viewer. Add this to prometheus.yml:\n\n", name)
			fmt.Printf(`scrape_configs:
  - job_name: firekeeper
    scheme: https
    static_configs:
      - targets: [%q]
    tls_config:
      server_name: %s
      ca_file: %s
      cert_file: %s
      key_file: %s
`, address, identity.ServerName, filepath.Join(directory, prometheusControllerFile), filepath.Join(directory, prometheusCertificateFile), filepath.Join(directory, prometheusKeyFile))
			return nil
		}),
	}
	command.Flags().StringVar(&name, "name", "prometheus", "name of the device")
	return command
}

// connectPrometheus makes a device for Prometheus and returns the address of the controller. A second run with the same
// directory continues with the same key.
func (c *client) connectPrometheus(ctx context.Context, directory, name string) (string, error) {
	if err := os.MkdirAll(directory, 0o700); err != nil {
		return "", err
	}
	key, err := identity.LoadKey(filepath.Join(directory, prometheusKeyFile))
	if errors.Is(err, os.ErrNotExist) {
		key, err = identity.CreateKey(filepath.Join(directory, prometheusKeyFile))
	}
	if err != nil {
		return "", err
	}
	invitation, err := change(ctx, c, c.identities.InviteDevice, &pb.InviteDeviceRequest{Role: pb.Role_ROLE_VIEWER, WithoutApproval: true})
	if err != nil {
		return "", err
	}
	token, err := identity.ParseToken(invitation.GetToken())
	if err != nil {
		return "", err
	}
	controller, err := remote.Enroll(ctx, key, token, func(connection *http.Client) error {
		_, err := read(ctx, pbconnect.NewIdentityServiceClient(connection, remote.URL).EnrollDevice, &pb.EnrollDeviceRequest{Secret: token.Secret, Name: name})
		return err
	})
	if err != nil {
		return "", err
	}
	certificate, err := scrapeOnce(ctx, controller, key)
	if err != nil {
		return "", err
	}
	own, err := key.CertificatePEM()
	if err != nil {
		return "", err
	}
	return controller.Addresses[0], errors.Join(
		os.WriteFile(filepath.Join(directory, prometheusCertificateFile), own, 0o644),
		os.WriteFile(filepath.Join(directory, prometheusControllerFile), certificate, 0o644),
	)
}

// scrapeOnce reads the metrics as Prometheus will do, and returns the certificate of the controller.
func scrapeOnce(ctx context.Context, controller remote.Controller, key identity.Key) ([]byte, error) {
	client, err := controller.Client(key)
	if err != nil {
		return nil, err
	}
	defer client.CloseIdleConnections()
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, remote.URL+remote.PrometheusPath, nil)
	if err != nil {
		return nil, err
	}
	response, err := client.Do(request)
	if err != nil {
		return nil, connect.NewError(connect.CodeUnavailable, err)
	}
	defer response.Body.Close()
	if _, err := io.Copy(io.Discard, response.Body); err != nil {
		return nil, err
	}
	if response.StatusCode == http.StatusNotFound {
		return nil, errors.New("this controller is too old for Prometheus. Run `fk upgrade` first")
	}
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("the controller refused the metrics: %s", response.Status)
	}
	return identity.EncodeCertificate(response.TLS.PeerCertificates[0].Raw), nil
}
