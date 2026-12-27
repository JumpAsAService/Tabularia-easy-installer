//go:build unix

package install

import (
	"os/exec"
	"runtime"
	"time"

	"golang.org/x/sys/unix"
)

func diskFree(dir string) (int64, error) {
	var s unix.Statfs_t
	if err := unix.Statfs(dir, &s); err != nil {
		return 0, err
	}
	return int64(s.Bavail) * int64(s.Bsize), nil
}

func systemZone() string { return "" } // /etc/localtime said it already

func processor() string { return runtime.GOARCH }

// sinceBoot is only asked on Windows.
var sinceBoot = func() time.Duration { return 0 }

// openFile opens a file as a double click does. Only a Mac has one to open.
func openFile(file string) error { return exec.Command("open", file).Run() }
