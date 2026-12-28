// Package tailnet joins the controller to the Tailscale network of the user. Only the program of the controller imports
// it, because the library is larger than the rest of Firekeeper.
package tailnet

import (
	"context"
	"crypto/tls"
	"errors"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"tailscale.com/client/local"
	"tailscale.com/feature/buildfeatures"
	"tailscale.com/ipn"
	"tailscale.com/ipn/ipnstate"
	"tailscale.com/tsnet"

	"github.com/kodykebab/firekeeper/internal/controller/store"
	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	"github.com/kodykebab/firekeeper/internal/transport"
)

const (
	hostname = "firekeeper"
	apiPort  = "7443"
	// A new certificate comes from a public authority, which can take a minute.
	certificateTimeout = 2 * time.Minute
	// The authority allows only a few failures in an hour.
	certificateRetry = 15 * time.Minute
	loginRetry       = time.Minute
	checkInterval    = 5 * time.Second
	callTimeout      = 10 * time.Second
)

// unwanted means that a build tag is missing. The library would then listen on every address of the host, ask the home
// router to open a port to the internet, or send its log to Tailscale.
const unwanted = buildfeatures.HasPeerAPIServer || buildfeatures.HasPortMapper || buildfeatures.HasLogTail

// Node is this controller in the network. Its directory exists only while the user wants the connection.
type Node struct {
	directory string
	log       *slog.Logger

	mutex    sync.Mutex
	services *services // set while Run runs
	running  *connection
}

type services struct {
	browser, api http.Handler
	apiSecurity  *tls.Config
}

// New returns a node that keeps its state in the directory.
func New(directory string, log *slog.Logger) *Node { return &Node{directory: directory, log: log} }

// Run serves the web UI with HTTPS and the API with its own security until the context ends. It connects at once if the
// user connected before.
func (n *Node) Run(ctx context.Context, browser, api http.Handler, apiSecurity *tls.Config) {
	n.mutex.Lock()
	n.services = &services{browser, api, apiSecurity}
	_, err := os.Stat(n.directory)
	if err == nil {
		err = n.start()
	}
	n.mutex.Unlock()
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		n.log.Error("cannot connect to the tailnet", "error", err)
	}
	<-ctx.Done()
	n.mutex.Lock()
	defer n.mutex.Unlock()
	n.services = nil
	if err := n.stop(); err != nil {
		n.log.Error("cannot close the connection to the tailnet", "error", err)
	}
}

// Connect starts the connection.
func (n *Node) Connect() error {
	n.mutex.Lock()
	defer n.mutex.Unlock()
	if n.running != nil {
		return nil
	}
	if err := os.MkdirAll(n.directory, 0o700); err != nil {
		return err
	}
	return n.start()
}

// Disconnect leaves the network and deletes the state.
func (n *Node) Disconnect(ctx context.Context) error {
	n.mutex.Lock()
	defer n.mutex.Unlock()
	if n.running != nil {
		ctx, cancel := context.WithTimeout(ctx, callTimeout)
		defer cancel()
		// Without an answer, the machine stays in the list of the network until the user removes it there.
		if err := n.running.client.Logout(ctx); err != nil {
			n.log.Warn("cannot sign out of the tailnet", "error", err)
		}
	}
	return errors.Join(n.stop(), os.RemoveAll(n.directory))
}

// Status returns the present state of the connection.
func (n *Node) Status(ctx context.Context) (*pb.Tailnet, error) {
	n.mutex.Lock()
	running := n.running
	n.mutex.Unlock()
	if running == nil {
		return &pb.Tailnet{State: pb.TailnetState_TAILNET_STATE_OFF}, nil
	}
	return running.status(ctx)
}

// Machine returns the machine behind an address of the network.
func (n *Node) Machine(ctx context.Context, address string) (store.Machine, error) {
	n.mutex.Lock()
	running := n.running
	n.mutex.Unlock()
	if running == nil {
		return store.Machine{}, errors.New("the controller left the tailnet")
	}
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	found, err := running.client.WhoIs(ctx, address)
	if err != nil {
		return store.Machine{}, err
	}
	return store.Machine{ID: string(found.Node.StableID), Name: strings.TrimSuffix(found.Node.Name, ".")}, nil
}

// Dial connects to a machine of the network. Without a connection of its own, it uses the one that the host may have.
func (n *Node) Dial(ctx context.Context, network, address string) (net.Conn, error) {
	n.mutex.Lock()
	running := n.running
	n.mutex.Unlock()
	if running == nil {
		return (&net.Dialer{}).DialContext(ctx, network, address)
	}
	return running.server.Dial(ctx, network, address)
}

func (n *Node) start() error {
	if n.services == nil {
		return errors.New("the controller is stopping")
	}
	if unwanted {
		return errors.New("this program was built without the tags for Tailscale, see the README")
	}
	quiet := func(string, ...any) {}
	// The user log holds the login link.
	server := &tsnet.Server{Dir: n.directory, Hostname: hostname, Logf: quiet, UserLogf: quiet}
	// Both listeners are only inside the network, never in Funnel.
	forBrowsers, err := server.Listen("tcp", ":443")
	if err != nil {
		return errors.Join(err, server.Close())
	}
	forAPI, err := server.Listen("tcp", ":"+apiPort)
	if err != nil {
		return errors.Join(err, server.Close())
	}
	client, err := server.LocalClient()
	if err != nil {
		return errors.Join(err, server.Close())
	}
	ctx, cancel := context.WithCancel(context.Background())
	n.running = &connection{server: server, client: client, log: n.log, cancel: cancel}
	n.running.web = transport.NewServer(n.services.browser, &tls.Config{GetCertificate: client.GetCertificate, MinVersion: tls.VersionTLS12})
	n.running.web.Protocols.SetHTTP1(true) // for WebSocket
	n.running.api = transport.NewServer(n.services.api, n.services.apiSecurity)
	n.running.web.ErrorLog = slog.NewLogLogger(n.log.Handler(), slog.LevelDebug)
	n.running.api.ErrorLog = n.running.web.ErrorLog
	n.running.workers.Go(func() { n.running.web.ServeTLS(forBrowsers, "", "") })
	n.running.workers.Go(func() { n.running.api.ServeTLS(forAPI, "", "") })
	n.running.workers.Go(func() { n.running.keepCertificate(ctx) })
	n.running.workers.Go(func() { n.running.keepLogin(ctx) })
	return nil
}

func (n *Node) stop() error {
	if n.running == nil {
		return nil
	}
	running := n.running
	n.running = nil
	running.cancel()
	err := errors.Join(running.web.Close(), running.api.Close(), running.server.Close())
	running.workers.Wait()
	return err
}

type connection struct {
	server  *tsnet.Server
	client  *local.Client
	web     *http.Server
	api     *http.Server
	log     *slog.Logger
	cancel  context.CancelFunc
	workers sync.WaitGroup

	mutex sync.Mutex
	// certified is the host name with a certificate.
	certified string
	problem   string
}

func (c *connection) status(ctx context.Context) (*pb.Tailnet, error) {
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	status, err := c.client.StatusWithoutPeers(ctx)
	if err != nil {
		return nil, err
	}
	result := &pb.Tailnet{State: pb.TailnetState_TAILNET_STATE_STARTING}
	switch status.BackendState {
	case ipn.NeedsLogin.String():
		if status.AuthURL != "" {
			result.State, result.LoginUrl = pb.TailnetState_TAILNET_STATE_NEEDS_LOGIN, status.AuthURL
		}
	case ipn.NeedsMachineAuth.String():
		result.State = pb.TailnetState_TAILNET_STATE_NEEDS_APPROVAL
	case ipn.Running.String():
		for _, host := range apiHosts(status.Self) {
			result.ApiAddresses = append(result.ApiAddresses, net.JoinHostPort(host, apiPort))
		}
		if len(status.CertDomains) == 0 {
			result.State = pb.TailnetState_TAILNET_STATE_NEEDS_HTTPS
			break
		}
		result.State, result.Host = pb.TailnetState_TAILNET_STATE_ONLINE, status.CertDomains[0]
		c.mutex.Lock()
		defer c.mutex.Unlock()
		if c.certified != result.Host {
			result.State, result.Problem = pb.TailnetState_TAILNET_STATE_NEEDS_CERTIFICATE, c.problem
		}
	}
	return result, nil
}

// apiHosts prefers the address. The name still works after the machine joined the network again with another address.
func apiHosts(machine *ipnstate.PeerStatus) (hosts []string) {
	if len(machine.TailscaleIPs) > 0 {
		hosts = append(hosts, machine.TailscaleIPs[0].String())
	}
	if name := strings.TrimSuffix(machine.DNSName, "."); name != "" {
		hosts = append(hosts, name)
	}
	return hosts
}

// keepLogin asks for a login link when the login ended. The library asks only at its start.
func (c *connection) keepLogin(ctx context.Context) {
	wait := checkInterval
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		wait = checkInterval
		asked, err := c.askLogin(ctx)
		if err != nil && ctx.Err() == nil {
			c.log.Error("cannot ask for a new login to the tailnet", "error", err)
		}
		if asked || err != nil {
			wait = loginRetry
		}
	}
}

func (c *connection) askLogin(ctx context.Context) (asked bool, err error) {
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	status, err := c.client.StatusWithoutPeers(ctx)
	if err != nil || status.BackendState != ipn.NeedsLogin.String() || status.AuthURL != "" {
		return false, err
	}
	return true, c.client.StartLoginInteractive(ctx)
}

// keepCertificate gets the certificate of each new host name, so that the first visitor does not wait for it. The library
// renews it.
func (c *connection) keepCertificate(ctx context.Context) {
	wait := checkInterval
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		wait = checkInterval
		status, err := c.status(ctx)
		if err != nil || status.GetState() != pb.TailnetState_TAILNET_STATE_NEEDS_CERTIFICATE {
			continue
		}
		err = c.fetchCertificate(ctx, status.GetHost())
		if err != nil && ctx.Err() == nil {
			c.log.Error("cannot get a certificate for the web UI", "host", status.GetHost(), "error", err)
			wait = certificateRetry
		}
	}
}

func (c *connection) fetchCertificate(ctx context.Context, host string) error {
	ctx, cancel := context.WithTimeout(ctx, certificateTimeout)
	defer cancel()
	_, _, err := c.client.CertPair(ctx, host)
	c.mutex.Lock()
	defer c.mutex.Unlock()
	if err != nil {
		c.problem = err.Error()
		return err
	}
	c.certified, c.problem = host, ""
	return nil
}
