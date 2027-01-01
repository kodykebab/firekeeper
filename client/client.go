// Package client reads a Firekeeper controller as an enrolled device.
package client

//go:generate go run ./internal/reference

import (
	"context"
	"net/http"
	"path/filepath"
	"time"

	"connectrpc.com/connect"

	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	rpc "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1/firekeeperv1connect"
	"github.com/kodykebab/firekeeper/internal/identity"
	"github.com/kodykebab/firekeeper/internal/remote"
)

// Client shares one pinned connection pool across reads.
type Client struct{ connection *http.Client }

// Open reads controller.json and device.key from an enrolled device directory.
func Open(directory string) (*Client, error) {
	controller, err := remote.Load(filepath.Join(directory, "controller.json"))
	if err != nil {
		return nil, err
	}
	key, err := identity.LoadKey(filepath.Join(directory, "device.key"))
	if err != nil {
		return nil, err
	}
	connection, err := controller.Client(key)
	if err != nil {
		return nil, err
	}
	connection.Timeout = 15 * time.Second
	return &Client{connection}, nil
}

// Close releases idle connections.
func (c *Client) Close() { c.connection.CloseIdleConnections() }

// Identity is the IdentityService.WhoAmI response.
type Identity = pb.WhoAmIResponse

// WhoAmI returns this device, its grants and the controller version.
func (c *Client) WhoAmI(ctx context.Context) (*Identity, error) {
	service := rpc.NewIdentityServiceClient(c.connection, remote.URL)
	reply, err := service.WhoAmI(ctx, connect.NewRequest(&pb.WhoAmIRequest{}))
	if err != nil {
		return nil, err
	}
	return reply.Msg, nil
}

// Nodes is the NodeService.List response.
type Nodes = pb.NodeServiceListResponse

// Nodes lists visible nodes.
func (c *Client) Nodes(ctx context.Context) (*Nodes, error) {
	service := rpc.NewNodeServiceClient(c.connection, remote.URL)
	reply, err := service.List(ctx, connect.NewRequest(&pb.NodeServiceListRequest{}))
	if err != nil {
		return nil, err
	}
	return reply.Msg, nil
}

// Stacks is the StackService.List response.
type Stacks = pb.StackServiceListResponse

// Stacks lists visible stacks and their workloads.
func (c *Client) Stacks(ctx context.Context) (*Stacks, error) {
	service := rpc.NewStackServiceClient(c.connection, remote.URL)
	reply, err := service.List(ctx, connect.NewRequest(&pb.StackServiceListRequest{}))
	if err != nil {
		return nil, err
	}
	return reply.Msg, nil
}

// Workloads is the WorkloadService.List response.
type Workloads = pb.WorkloadServiceListResponse

// Workloads lists visible workloads, optionally filtered by stack name.
func (c *Client) Workloads(ctx context.Context, stack string) (*Workloads, error) {
	service := rpc.NewWorkloadServiceClient(c.connection, remote.URL)
	reply, err := service.List(ctx, connect.NewRequest(&pb.WorkloadServiceListRequest{Stack: stack}))
	if err != nil {
		return nil, err
	}
	return reply.Msg, nil
}

// Deployments is the DeployService.List response.
type Deployments = pb.DeployServiceListResponse

// Deployments lists recent deployments, optionally filtered by workload ID.
func (c *Client) Deployments(ctx context.Context, workloadID string) (*Deployments, error) {
	service := rpc.NewDeployServiceClient(c.connection, remote.URL)
	reply, err := service.List(ctx, connect.NewRequest(&pb.DeployServiceListRequest{WorkloadId: workloadID}))
	if err != nil {
		return nil, err
	}
	return reply.Msg, nil
}

// Discovery is the DiscoveryService.List response.
type Discovery = pb.DiscoveryServiceListResponse

// Discover lists unmanaged workloads on one node or all visible nodes.
func (c *Client) Discover(ctx context.Context, node string) (*Discovery, error) {
	service := rpc.NewDiscoveryServiceClient(c.connection, remote.URL)
	reply, err := service.List(ctx, connect.NewRequest(&pb.DiscoveryServiceListRequest{Node: node}))
	if err != nil {
		return nil, err
	}
	return reply.Msg, nil
}
