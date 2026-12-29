package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"log/slog"
	"maps"
	"net"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/kodykebab/firekeeper/internal/agent/store"
	"github.com/kodykebab/firekeeper/internal/identity"
	"github.com/kodykebab/firekeeper/internal/model"
	"github.com/kodykebab/firekeeper/internal/runtime"
	"github.com/kodykebab/firekeeper/internal/tunnel"
)

const (
	linkInterval = 30 * time.Second
	// linkTimeout covers the first start of several helpers on a slow disk.
	linkTimeout            = 2 * time.Minute
	maximumLinkConnections = 512
)

// links connects the containers of this node to workloads of other stacks. A helper container in the network of the stack
// has the name of the link. It passes each connection to a socket of the agent, which knows the way to the workload.
type links struct {
	// directory holds one directory for each socket. A helper sees only its own.
	directory  string
	containers runtime.Containers
	routes     *routes
	store      *store.Store
	log        *slog.Logger
	changed    chan struct{}
	slots      chan struct{}
	// listeners belong to run.
	listeners map[runtime.Link]net.Listener
}

func newLinks(options Options, containers runtime.Containers, routes *routes, database *store.Store) *links {
	return &links{
		directory: filepath.Join(options.Directory, "links"), containers: containers, routes: routes, store: database, log: options.Log,
		changed: make(chan struct{}, 1), slots: make(chan struct{}, maximumLinkConnections), listeners: map[runtime.Link]net.Listener{},
	}
}

func (l *links) notify() {
	select {
	case l.changed <- struct{}{}:
	default:
	}
}

// run keeps a socket and a helper for each saved link, also without the controller. The helpers outlive the agent.
func (l *links) run(ctx context.Context) {
	defer func() {
		for _, listener := range l.listeners {
			listener.Close()
		}
	}()
	ticker := time.NewTicker(linkInterval)
	defer ticker.Stop()
	for {
		if err := l.keep(ctx); err != nil && ctx.Err() == nil {
			l.log.Error("the links of the stacks do not work", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case <-l.changed:
		}
	}
}

func (l *links) keep(ctx context.Context) error {
	routing, err := l.store.Routing(ctx)
	if err != nil {
		return err
	}
	wanted := map[runtime.Link]bool{}
	for _, target := range routing.Links {
		wanted[l.linkOf(target)] = true
	}
	// A link with a new port has the same socket. The end of the old listener deletes that file, so it comes first.
	for link, listener := range l.listeners {
		if !wanted[link] {
			listener.Close()
			delete(l.listeners, link)
		}
	}
	var problems []error
	for link := range wanted {
		if err := l.listen(ctx, link); err != nil {
			problems = append(problems, err)
			delete(wanted, link)
		}
	}
	ctx, cancel := context.WithTimeout(ctx, linkTimeout)
	defer cancel()
	problems = append(problems, l.containers.KeepLinks(ctx, slices.Collect(maps.Keys(wanted))), l.removeOldDirectories())
	return errors.Join(problems...)
}

func (l *links) linkOf(target model.LinkTarget) runtime.Link {
	// The path of a socket has a limit of about 100 characters.
	sum := sha256.Sum256([]byte(target.Stack + "/" + target.Name))
	return runtime.Link{Stack: target.Stack, Name: target.Name, Port: target.Port, Directory: filepath.Join(l.directory, hex.EncodeToString(sum[:6]))}
}

func (l *links) listen(ctx context.Context, link runtime.Link) error {
	if l.listeners[link] != nil {
		return nil
	}
	if err := os.MkdirAll(link.Directory, 0o755); err != nil {
		return err
	}
	path := filepath.Join(link.Directory, runtime.LinkSocket)
	listener, err := listenSocket(ctx, path)
	if err != nil {
		return err
	}
	// The helper runs without any right. No other user of the host can enter the directory of the agent.
	if err := errors.Join(os.Chmod(link.Directory, 0o755), os.Chmod(path, 0o666)); err != nil {
		return errors.Join(err, listener.Close())
	}
	l.listeners[link] = listener
	go l.serve(ctx, link, listener)
	return nil
}

func (l *links) removeOldDirectories() error {
	entries, err := os.ReadDir(l.directory)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	for _, entry := range entries {
		path := filepath.Join(l.directory, entry.Name())
		used := false
		for link := range l.listeners {
			used = used || link.Directory == path
		}
		if !used {
			err = errors.Join(err, os.RemoveAll(path))
		}
	}
	return err
}

func (l *links) serve(ctx context.Context, link runtime.Link, listener net.Listener) {
	for {
		connection, err := listener.Accept()
		if errors.Is(err, net.ErrClosed) {
			return
		}
		if err != nil {
			l.log.Warn("cannot accept a connection of a link", "error", err)
			time.Sleep(100 * time.Millisecond)
			continue
		}
		select {
		case l.slots <- struct{}{}:
			go func() {
				defer func() { <-l.slots }()
				l.join(ctx, link, connection)
			}()
		default:
			l.log.Warn("too many connections of links are open", "limit", maximumLinkConnections)
			connection.Close()
		}
	}
}

func (l *links) join(ctx context.Context, link runtime.Link, connection net.Conn) {
	defer connection.Close()
	defer context.AfterFunc(ctx, func() { connection.Close() })()
	workload, err := l.dial(ctx, link)
	if err != nil {
		l.log.Warn("a link leads nowhere", "stack", link.Stack, "link", link.Name, "error", err)
		return
	}
	defer context.AfterFunc(ctx, func() { workload.Close() })()
	tunnel.Join(connection, workload)
}

// dial reads the target each time, because the workload can have moved.
func (l *links) dial(ctx context.Context, link runtime.Link) (net.Conn, error) {
	routing, err := l.store.Routing(ctx)
	if err != nil {
		return nil, err
	}
	index := slices.IndexFunc(routing.Links, func(target model.LinkTarget) bool { return l.linkOf(target) == link })
	if index < 0 {
		return nil, errors.New("the link was removed")
	}
	return l.routes.dialPort(ctx, routing.Links[index].WorkloadPlace, link.Port)
}

// accept connects a stack of another node to a workload of this node.
func (l *links) accept(ctx context.Context, key identity.PublicKey, workloadID string, port uint16) (net.Conn, error) {
	routing, err := l.store.Routing(ctx)
	if err != nil {
		return nil, err
	}
	if !slices.ContainsFunc(routing.LinkSources, func(source model.LinkSource) bool {
		return key.Equal(source.NodeKey) && source.WorkloadID == workloadID && source.Port == port
	}) {
		return nil, errors.New("no stack on this node has a link to the port")
	}
	return l.routes.engine.Dial(ctx, workloadID, port)
}
