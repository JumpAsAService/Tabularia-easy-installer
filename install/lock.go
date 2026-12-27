package install

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"

	"github.com/gofrs/flock"

	"github.com/JumpAsAService/tabularia-installer/engine"
)

// Run does the steps with the installation to itself. The page and a terminal can be open
// on the same one, and two runs at a time would each undo what the other does.
func Run(ctx context.Context, h Home, steps []engine.Step, sink func(engine.Event)) error {
	free, err := h.lock()
	if err != nil {
		steps = slices.Clone(steps)
		steps[0].Ready, steps[0].Do = nil, func(context.Context, *engine.Reporter) (engine.Msg, error) { return engine.Msg{}, err }
		return engine.Run(ctx, steps, sink)
	}
	defer free()
	h.tidy()
	return engine.Run(ctx, steps, sink)
}

// lock takes the installation, or says that another installer has it. The system lets it
// go when the program ends, however it ends.
func (h Home) lock() (free func(), err error) {
	if err := os.MkdirAll(filepath.Dir(string(h)), 0o700); err != nil {
		return nil, engine.Fail("cannot_write", err, "dir", filepath.Dir(string(h)))
	}
	file := h.beside(".lock")
	l := flock.New(file, flock.SetPermissions(0o600))
	mine, err := l.TryLock()
	switch {
	case errors.Is(err, os.ErrPermission):
		return nil, engine.Fail("cannot_write", err, "dir", filepath.Dir(string(h)))
	case err != nil: // a disk that knows no locks: better without than not at all
		return func() {}, nil
	case !mine:
		return nil, engine.Fail("busy_installer", nil)
	}
	return func() {
		_, gone := os.Stat(string(h))
		l.Unlock()
		if errors.Is(gone, os.ErrNotExist) {
			os.Remove(file)
		}
	}, nil
}

// beside is a file next to the folder and not in it: uninstalling takes the folder away.
func (h Home) beside(end string) string {
	return filepath.Join(filepath.Dir(string(h)), "."+h.name()+end)
}

// PageFile says where the page of this installation is, while one is open.
func (h Home) PageFile() string { return h.beside(".page") }

// tidy takes away the files that were being written when a program was killed: some hold
// the keys or the database. Docker's installer goes too, once it has done its work. Only who has the lock may do it.
func (h Home) tidy() {
	for _, dir := range []string{string(h), h.backups()} {
		old, _ := filepath.Glob(filepath.Join(dir, ".new-*"))
		for _, f := range old {
			os.Remove(f)
		}
	}
	if DesktopURL() != "" && findDocker() == nil {
		os.RemoveAll(downloads())
	}
}
