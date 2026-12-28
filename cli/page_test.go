package cli

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const onceAt = "http://127.0.0.1:1234/?key=SECRET"

// browser is an xdg-open that writes down what it was started with, and ends with that code.
func browser(t *testing.T, code string) (args func() string) {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skip("the browser is a script")
	}
	home(t, "")
	t.Setenv("SSH_CONNECTION", "")
	t.Setenv("DISPLAY", ":0")
	file := filepath.Join(t.TempDir(), "args")
	os.WriteFile(filepath.Join(os.Getenv("PATH"), "xdg-open"), []byte("#!/bin/sh\necho \"$@\" >>"+file+"\nexit "+code+"\n"), 0o755)
	return func() string {
		b, _ := os.ReadFile(file)
		return string(b)
	}
}

func until(t *testing.T, what string, is func() bool) {
	t.Helper()
	for range 250 {
		if is() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("never: %s", what)
}

func gone(t *testing.T, over <-chan struct{}) {
	t.Helper()
	select {
	case <-over:
	case <-time.After(5 * time.Second):
		t.Fatal("it does not end")
	}
	if left := must(os.ReadDir(os.Getenv("HOME"))); len(left) > 0 {
		t.Errorf("%v is still there", left)
	}
}

func TestTheKeyIsNotAmongTheArguments(t *testing.T) {
	args := browser(t, "0")
	var spent atomic.Bool
	over := openPage(t.Context(), onceAt, spent.Load)
	until(t, "the browser was started", func() bool { return args() != "" })
	file := strings.TrimSpace(args())
	if strings.Contains(file, "SECRET") || filepath.Dir(filepath.Dir(file)) != os.Getenv("HOME") || strings.Contains(strings.TrimPrefix(file, os.Getenv("HOME")), "/.") {
		t.Errorf("started with %q", file)
	}
	b, err := os.ReadFile(file)
	if err != nil || !strings.Contains(string(b), onceAt) {
		t.Errorf("%v %s", err, b)
	}
	if f, d := must(os.Stat(file)).Mode().Perm(), must(os.Stat(filepath.Dir(file))).Mode().Perm(); f != 0o600 || d != 0o700 {
		t.Errorf("%v in %v", f, d)
	}
	spent.Store(true)
	gone(t, over)

	ctx, stop := context.WithCancel(t.Context()) // closed before the browser came
	over = openPage(ctx, onceAt, func() bool { return false })
	stop()
	gone(t, over)

	was := waits
	defer func() { waits = was }()
	waits = 50 * time.Millisecond // it never comes
	gone(t, openPage(t.Context(), onceAt, func() bool { return false }))
}

// Without the file the browser is started all the same, on the page that says what to do.
func TestWhenTheFileCannotBeOpened(t *testing.T) {
	args := browser(t, "3")
	gone(t, openPage(t.Context(), onceAt, func() bool { return false }))
	until(t, "the address without the key", func() bool { return strings.Contains(args(), "http://127.0.0.1:1234/\n") })

	args = browser(t, "0")
	t.Setenv("HOME", filepath.Join(t.TempDir(), "nowhere"))
	t.Setenv("TMPDIR", filepath.Join(t.TempDir(), "nowhere"))
	<-openPage(t.Context(), onceAt, func() bool { return false })
	until(t, "the browser was started", func() bool { return args() != "" })
	if args() != "http://127.0.0.1:1234/\n" {
		t.Errorf("started with %q", args())
	}

	args = browser(t, "0")
	t.Setenv("DISPLAY", "")
	t.Setenv("WAYLAND_DISPLAY", "")
	<-openPage(t.Context(), onceAt, func() bool { return false })
	if left := must(os.ReadDir(os.Getenv("HOME"))); len(left) > 0 || args() != "" {
		t.Errorf("nobody would see it: %v %q", left, args())
	}
}

// Killed, a program leaves its file. The next one takes it away, and nothing else.
func TestThePagesLeftBehind(t *testing.T) {
	browser(t, "0")
	dir := os.Getenv("HOME")
	old := time.Now().Add(-time.Hour)
	for name, at := range map[string]time.Time{pageFolder + "1": old, pageFolder + "2": time.Now(), pageFolder + "mine": old, "Tabularia-copies": old} {
		os.Mkdir(filepath.Join(dir, name), 0o700)
		if name == pageFolder+"mine" {
			os.WriteFile(filepath.Join(dir, name, "notes.txt"), nil, 0o600)
		} else {
			os.WriteFile(filepath.Join(dir, name, "Tabularia.html"), nil, 0o600)
		}
		os.Chtimes(filepath.Join(dir, name), at, at)
	}
	sweepPages(dir)
	var left []string
	for _, d := range must(os.ReadDir(dir)) {
		left = append(left, d.Name())
	}
	if want := "Tabularia-copies " + pageFolder + "2 " + pageFolder + "mine"; strings.Join(left, " ") != want {
		t.Errorf("%v are left, not %s", left, want)
	}
}
