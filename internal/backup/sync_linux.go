package backup

import (
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

// syncFilesystem writes the changes of one filesystem to its disk. After it, the kernel gives a file a new time when
// a program writes to it through memory, also when that memory was mapped before.
func syncFilesystem(directory string) error {
	opened, err := os.Open(directory)
	if err != nil {
		return err
	}
	return errors.Join(unix.Syncfs(int(opened.Fd())), opened.Close())
}
