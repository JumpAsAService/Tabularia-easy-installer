//go:build !windows

package cli

import (
	"os/exec"
	"runtime"
)

// openFile has the desktop open a file with the program for its kind, and tells how it went.
func openFile(file string) <-chan error {
	by := "xdg-open"
	if runtime.GOOS == "darwin" {
		by = "open"
	}
	went := make(chan error, 1)
	cmd := exec.Command(by, file)
	if err := cmd.Start(); err != nil {
		went <- err
		return went
	}
	go func() { went <- cmd.Wait() }()
	return went
}
