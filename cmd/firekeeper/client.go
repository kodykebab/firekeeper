package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/spf13/cobra"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"

	"github.com/kodykebab/firekeeper/internal/directory"
	pb "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1"
	pbconnect "github.com/kodykebab/firekeeper/internal/gen/firekeeper/v1/firekeeperv1connect"
	"github.com/kodykebab/firekeeper/internal/identity"
	"github.com/kodykebab/firekeeper/internal/remote"
)

const (
	keyFile        = "device.key"
	controllerFile = "controller.json"
	callTimeout    = 15 * time.Second
	// requestLifetime stays below the 90 days for which the controller keeps a request.
	requestLifetime = 80 * 24 * time.Hour
)

// client calls the controller with the key of this device.
type client struct {
	home       string
	key        identity.Key
	connection *http.Client
	// messages gets what a person should know while a call continues.
	messages   io.Writer
	stacks     pbconnect.StackServiceClient
	catalog    pbconnect.CatalogServiceClient
	workloads  pbconnect.WorkloadServiceClient
	deploys    pbconnect.DeployServiceClient
	jobs       pbconnect.JobServiceClient
	events     pbconnect.EventServiceClient
	nodes      pbconnect.NodeServiceClient
	identities pbconnect.IdentityServiceClient
	secrets    pbconnect.SecretServiceClient
	access     pbconnect.AccessServiceClient
	discovery  pbconnect.DiscoveryServiceClient
	metrics    pbconnect.MetricsServiceClient
	tailnet    pbconnect.TailnetServiceClient
	cloudflare pbconnect.CloudflareServiceClient
	github     pbconnect.GitHubServiceClient
	channels   pbconnect.ChannelServiceClient
	backups    pbconnect.BackupServiceClient
}

// home returns the directory with the key and the controller of this device.
func home() (string, error) {
	if path := os.Getenv("FIREKEEPER_HOME"); path != "" {
		return path, nil
	}
	directory, err := os.UserHomeDir()
	if person := invoker(); person != nil {
		directory = person.HomeDir
	}
	return filepath.Join(directory, ".config", "firekeeper"), err
}

// invoker returns the person behind sudo. `sudo fk init` makes the device of this person, not
// of root.
func invoker() *user.User {
	if os.Geteuid() != 0 {
		return nil
	}
	person, err := user.LookupId(os.Getenv("SUDO_UID"))
	if err != nil || person.Uid == "0" {
		return nil
	}
	return person
}

// giveToInvoker makes the files of the device belong to the person behind sudo.
func giveToInvoker(home string) error {
	person := invoker()
	if person == nil {
		return nil
	}
	uid, err := strconv.Atoi(person.Uid)
	if err != nil {
		return err
	}
	gid, err := strconv.Atoi(person.Gid)
	if err != nil {
		return err
	}
	// Another parent, such as /var/lib, does not belong to the person.
	if parent := filepath.Dir(home); strings.HasPrefix(parent, person.HomeDir+"/") {
		if err := os.Lchown(parent, uid, gid); err != nil {
			return err
		}
	}
	return filepath.WalkDir(home, func(path string, _ fs.DirEntry, err error) error {
		return errors.Join(err, os.Lchown(path, uid, gid))
	})
}

func newClient() (*client, error) {
	path, err := home()
	if err != nil {
		return nil, err
	}
	controller, err := remote.Load(filepath.Join(path, controllerFile))
	if errors.Is(err, os.ErrNotExist) {
		return nil, usageError("this device belongs to no controller. Run `fk init` on the controller host, or `fk device join TOKEN`")
	}
	if err != nil {
		return nil, err
	}
	return deviceClient(path, controller)
}

func deviceClient(path string, controller remote.Controller) (*client, error) {
	key, err := identity.LoadKey(filepath.Join(path, keyFile))
	if err != nil {
		return nil, err
	}
	connection, err := controller.Client(key)
	if err != nil {
		return nil, err
	}
	connection.Transport = tailnetFollower{connection.Transport, path}
	return &client{
		home: path, key: key, connection: connection, messages: os.Stderr,
		stacks:     pbconnect.NewStackServiceClient(connection, remote.URL),
		catalog:    pbconnect.NewCatalogServiceClient(connection, remote.URL),
		workloads:  pbconnect.NewWorkloadServiceClient(connection, remote.URL),
		deploys:    pbconnect.NewDeployServiceClient(connection, remote.URL),
		jobs:       pbconnect.NewJobServiceClient(connection, remote.URL),
		events:     pbconnect.NewEventServiceClient(connection, remote.URL),
		nodes:      pbconnect.NewNodeServiceClient(connection, remote.URL),
		identities: pbconnect.NewIdentityServiceClient(connection, remote.URL),
		secrets:    pbconnect.NewSecretServiceClient(connection, remote.URL),
		access:     pbconnect.NewAccessServiceClient(connection, remote.URL),
		discovery:  pbconnect.NewDiscoveryServiceClient(connection, remote.URL),
		metrics:    pbconnect.NewMetricsServiceClient(connection, remote.URL),
		tailnet:    pbconnect.NewTailnetServiceClient(connection, remote.URL),
		cloudflare: pbconnect.NewCloudflareServiceClient(connection, remote.URL),
		github:     pbconnect.NewGitHubServiceClient(connection, remote.URL),
		channels:   pbconnect.NewChannelServiceClient(connection, remote.URL),
		backups:    pbconnect.NewBackupServiceClient(connection, remote.URL),
	}, nil
}

// tailnetFollower saves where the controller is in the tailnet, so that this device finds it away from home.
type tailnetFollower struct {
	http.RoundTripper
	home string
}

func (f tailnetFollower) RoundTrip(request *http.Request) (*http.Response, error) {
	response, err := f.RoundTripper.RoundTrip(request)
	if err != nil || response.Header[remote.TailnetHeader] == nil {
		return response, err
	}
	addresses := strings.FieldsFunc(response.Header.Get(remote.TailnetHeader), func(separator rune) bool { return separator == ',' })
	if err := errors.Join(remote.SaveTailnet(filepath.Join(f.home, controllerFile), addresses), giveToInvoker(f.home)); err != nil {
		fmt.Fprintln(os.Stderr, "fk: cannot save the Tailscale address of the controller:", err)
	}
	return response, nil
}

// withClient connects the action of a command to the controller.
func withClient(action func(*cobra.Command, *client, []string) error) func(*cobra.Command, []string) error {
	return func(command *cobra.Command, given []string) error {
		c, err := newClient()
		if err != nil {
			return err
		}
		return action(command, c, given)
	}
}

type call[Request, Response any] func(context.Context, *connect.Request[Request]) (*connect.Response[Response], error)

// read calls a method that changes nothing.
func read[Request, Response any](ctx context.Context, method call[Request, Response], request *Request) (*Response, error) {
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	response, err := method(ctx, connect.NewRequest(request))
	if err != nil {
		return nil, err
	}
	return response.Msg, nil
}

// change calls a method that changes something. It saves the request ID first, so the same
// command never applies twice, even after a lost reply.
func change[Request, Response any](ctx context.Context, c *client, method call[Request, Response], request *Request) (*Response, error) {
	message := any(request).(proto.Message)
	path, id, err := c.requestID(message)
	if err != nil {
		return nil, err
	}
	reflection := message.ProtoReflect()
	field := reflection.Descriptor().Fields().ByName("change")
	reflection.Set(field, protoreflect.ValueOfMessage((&pb.Change{RequestId: id}).ProtoReflect()))
	var response *Response
	for attempt := range 3 {
		if attempt > 0 {
			fmt.Fprintln(c.messages, "fk: no reply, trying again")
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(time.Second):
			}
		}
		response, err = read(ctx, method, request)
		if !unknownResult(err) {
			return response, errors.Join(err, os.Remove(path))
		}
	}
	switch message.(type) {
	case *pb.StartConversionRequest, *pb.UndoConversionRequest:
		return nil, exitError{exitUnknown, fmt.Errorf("conversion not confirmed: %w\nCheck fk convert STACK --status before another attempt", err)}
	}
	if apply, ok := message.(*pb.ApplyRequest); ok && apply.GetTakeoverVersion() != "" {
		return nil, exitError{exitUnknown, fmt.Errorf("takeover not confirmed: %w\nCheck fk job and refresh fk discover before another attempt", err)}
	}
	return nil, exitError{exitUnknown, fmt.Errorf("the result is not known: %w\nRun the same command again to see the result. It cannot apply twice", err)}
}

// unknownResult reports whether the controller may have run the request anyway.
func unknownResult(err error) bool {
	switch connect.CodeOf(err) {
	case connect.CodeUnavailable, connect.CodeDeadlineExceeded, connect.CodeCanceled, connect.CodeUnknown, connect.CodeInternal:
		return err != nil
	}
	return false
}

type pendingRequest struct {
	ID      string    `json:"id"`
	SavedAt time.Time `json:"saved_at"`
}

// requestID returns the ID of an equal request without a known result, or a new one.
func (c *client) requestID(message proto.Message) (path, id string, err error) {
	content, err := proto.MarshalOptions{Deterministic: true}.Marshal(message)
	if err != nil {
		return "", "", err
	}
	// The signature hides the content, which can be a short secret.
	hash := sha256.Sum256(c.key.Sign(append([]byte(message.ProtoReflect().Descriptor().FullName()+"\x00"), content...)))
	pending := filepath.Join(c.home, "pending")
	if err := os.MkdirAll(pending, 0o700); err != nil {
		return "", "", err
	}
	path = filepath.Join(pending, hex.EncodeToString(hash[:16])+".json")
	var saved pendingRequest
	if err := directory.LoadJSON(path, &saved); err == nil && time.Since(saved.SavedAt) < requestLifetime {
		return path, saved.ID, nil
	}
	saved = pendingRequest{ID: uuid.NewString(), SavedAt: time.Now()}
	return path, saved.ID, directory.SaveJSON(path, saved)
}

// enrollDevice uses an invitation and saves the controller.
func enrollDevice(ctx context.Context, text, name string) (fingerprint string, approved bool, err error) {
	token, err := identity.ParseToken(text)
	if err != nil {
		return "", false, exitError{exitUsage, err}
	}
	path, key, known, err := deviceKey()
	if err != nil {
		return "", false, err
	}
	if known != nil {
		return "", false, errKnownController
	}
	controller, err := remote.Enroll(ctx, key, token, func(connection *http.Client) error {
		response, err := read(ctx, pbconnect.NewIdentityServiceClient(connection, remote.URL).EnrollDevice, &pb.EnrollDeviceRequest{Secret: token.Secret, Name: name})
		approved = response.GetApproved()
		return err
	})
	if err != nil {
		return "", false, err
	}
	return key.Public().Fingerprint(), approved, controller.Save(filepath.Join(path, controllerFile))
}

var errKnownController = usageError("this device already belongs to a controller. FIREKEEPER_HOME can name another directory for a second one")

// deviceKey returns the key of this device, and the key of its controller or nil.
func deviceKey() (path string, key identity.Key, known identity.PublicKey, err error) {
	if path, err = home(); err != nil {
		return "", key, nil, err
	}
	saved, err := remote.Load(filepath.Join(path, controllerFile))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", key, nil, err
	}
	if err := os.MkdirAll(path, 0o700); err != nil {
		return "", key, nil, err
	}
	key, err = identity.LoadKey(filepath.Join(path, keyFile))
	if errors.Is(err, os.ErrNotExist) {
		key, err = identity.CreateKey(filepath.Join(path, keyFile))
	}
	return path, key, saved.PublicKey, err
}
