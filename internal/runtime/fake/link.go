package fake

import (
	"context"
	"fmt"
	"net"
	"path/filepath"

	"github.com/kodykebab/firekeeper/internal/runtime"
)

// KeepLinks implements runtime.Containers.
func (c *Containers) KeepLinks(_ context.Context, links []runtime.Link) error {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	c.links = links
	return nil
}

// DialLink connects to a link as a container of the stack does.
func (c *Containers) DialLink(stack, name string, port uint16) (net.Conn, error) {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	for _, link := range c.links {
		if link.Stack == stack && link.Name == name && link.Port == port {
			return net.Dial("unix", filepath.Join(link.Directory, runtime.LinkSocket))
		}
	}
	return nil, fmt.Errorf("the network of %s does not know %s with the port %d", stack, name, port)
}
