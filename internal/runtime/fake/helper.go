package fake

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/kodykebab/firekeeper/internal/backup"
	"github.com/kodykebab/firekeeper/internal/runtime"
)

// RunHelper implements runtime.Containers. The helper runs in this process, and links take the place of its mounts.
func (c *Containers) RunHelper(ctx context.Context, request runtime.HelperRequest) (err error) {
	if request.Command != backup.Command {
		return fmt.Errorf("the helper does not know the command %s", request.Command)
	}
	outcome := c.outcome("helper")
	if outcome.Refuse {
		return runtime.ErrRefused
	}
	select {
	case <-time.After(outcome.Delay):
	case <-ctx.Done():
		return ctx.Err()
	}
	// The path of a socket has a limit of about 100 characters.
	root, err := os.MkdirTemp("/tmp", "fk")
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(root)) }()
	for _, directory := range request.Directories {
		link := filepath.Join(root, directory.Path)
		if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
			return err
		}
		if err := os.Symlink(cmp.Or(directory.Source, c.volumeDirectory(directory.Volume)), link); err != nil {
			return err
		}
	}
	err = (&backup.Helper{Root: root}).Run(ctx)
	if err == nil && outcome.LoseReply {
		return errLost
	}
	return err
}
