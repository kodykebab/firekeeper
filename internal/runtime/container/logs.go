package container

import (
	"context"
	"io"
	"strconv"

	"github.com/moby/moby/api/pkg/stdcopy"
	"github.com/moby/moby/client"
)

// Logs implements runtime.Containers.
func (d *Driver) Logs(ctx context.Context, id string, follow bool, tail int, stdout, stderr io.Writer) error {
	details, err := d.client.ContainerInspect(ctx, id, client.ContainerInspectOptions{})
	if err != nil {
		return err
	}
	stream, err := d.client.ContainerLogs(ctx, id, client.ContainerLogsOptions{
		ShowStdout: true, ShowStderr: true, Follow: follow, Tail: strconv.Itoa(tail),
	})
	if err != nil {
		return err
	}
	defer stream.Close()
	if details.Container.Config.Tty {
		// An existing container with a terminal has one output without marks.
		_, err = io.Copy(stdout, stream)
		return err
	}
	_, err = stdcopy.StdCopy(stdout, stderr, stream)
	return err
}
