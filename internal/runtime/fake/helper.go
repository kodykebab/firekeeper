package fake

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/kodykebab/firekeeper/internal/backup"
	"github.com/kodykebab/firekeeper/internal/runtime"
)

// RunHelper implements runtime.Containers. The helper runs in this process, and links take the place of its mounts.
func (c *Containers) RunHelper(ctx context.Context, request runtime.HelperRequest) (err error) {
	if request.Command != backup.Command {
		return fmt.Errorf("the helper does not know the command %s", request.Command)
	}
	if c.outcome("helper").Refuse {
		return runtime.ErrRefused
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
		if err := os.Symlink(directory.Source, link); err != nil {
			return err
		}
	}
	return (&backup.Helper{Root: root}).Run(ctx)
}
