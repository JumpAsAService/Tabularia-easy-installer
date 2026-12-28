package cli

import (
	"context"
	"errors"
	"html"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// The page of the installer opens with a key, and what a program is started with everybody on
// this computer can read. So the browser is started with a file that only its owner can read,
// and the file sends it to the page.

const pageFolder = "Tabularia-page-"

// waits is how long the browser may take to look at the file.
var waits = 2 * time.Minute

// openPage opens an address that is good once. What it gives is closed when the file is gone:
// as soon as the address is spent, when ctx ends, or after a while. Where the file cannot be
// made or opened the browser gets the address without the key, whose page says what to do.
func openPage(ctx context.Context, once string, spent func() bool) <-chan struct{} {
	over := make(chan struct{})
	if !screen() {
		close(over)
		return over
	}
	keyless, _, _ := strings.Cut(once, "?")
	file, err := pageFile(once)
	if err != nil {
		OpenBrowser(keyless)
		close(over)
		return over
	}
	opened := openFile(file)
	go func() {
		defer close(over)
		defer removePage(file)
		ctx, cancel := context.WithTimeout(ctx, waits)
		defer cancel()
		look := time.NewTicker(300 * time.Millisecond)
		defer look.Stop()
		for !spent() {
			select {
			case err := <-opened:
				if opened = nil; err != nil && !spent() {
					OpenBrowser(keyless)
					return
				}
			case <-look.C:
			case <-ctx.Done():
				return
			}
		}
	}()
	return over
}

// pageFile makes the file, in a folder of its own that nobody else can enter.
func pageFile(to string) (string, error) {
	var dir string
	err := errors.New("no folder")
	if home, no := os.UserHomeDir(); no == nil && runtime.GOOS == "linux" {
		// some browsers there see neither /tmp nor what is hidden in the person's folder
		sweepPages(home)
		dir, err = os.MkdirTemp(home, pageFolder+"*") // 0700
	}
	if err != nil {
		sweepPages(os.TempDir())
		dir, err = os.MkdirTemp("", pageFolder+"*")
	}
	if err != nil {
		return "", err
	}
	file := filepath.Join(dir, "Tabularia.html")
	at := html.EscapeString(to)
	err = os.WriteFile(file, []byte(`<!doctype html>
<meta charset="utf-8">
<meta name="referrer" content="no-referrer">
<meta http-equiv="refresh" content="0; url=`+at+`">
<title>Tabularia</title>
<p><a href="`+at+`">Tabularia</a></p>
`), 0o600)
	if err != nil {
		removePage(file)
		return "", err
	}
	return file, nil
}

// removePage takes away the file and its folder. On Windows a file that somebody is reading
// stays for a moment.
func removePage(file string) {
	for range 20 {
		if err := os.Remove(file); err == nil || errors.Is(err, fs.ErrNotExist) {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	os.Remove(filepath.Dir(file)) // only if nothing else was put there
}

// sweepPages takes away what a program that was killed left: its keys open nothing any more.
func sweepPages(dir string) {
	all, _ := os.ReadDir(dir)
	for _, d := range all {
		if i, err := d.Info(); err == nil && d.IsDir() && strings.HasPrefix(d.Name(), pageFolder) && time.Since(i.ModTime()) > 2*waits {
			removePage(filepath.Join(dir, d.Name(), "Tabularia.html"))
		}
	}
}
