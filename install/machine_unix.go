//go:build unix

package install

import (
	"runtime"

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
