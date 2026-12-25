package main

import (
	"fmt"
	"os"

	"github.com/kodykebab/firekeeper/internal/runtime/container"
)

// runDialHelper ends the process when the agent started itself inside the namespaces of a container.
func runDialHelper() {
	if len(os.Args) != 3 || os.Args[1] != container.DialCommand {
		return
	}
	if err := container.RunDialHelper(os.Args[2]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(0)
}
