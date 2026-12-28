package install

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/JumpAsAService/Tabularia-easy-installer/engine"
)

func TestWhichPackages(t *testing.T) {
	for release, want := range map[string]string{
		"ID=ubuntu\nID_LIKE=debian\n":                     "apt-get",
		"ID=debian\n":                                     "apt-get",
		"ID=linuxmint\nID_LIKE=\"ubuntu debian\"\n":       "apt-get",
		"NAME=\"Fedora Linux\"\nID=fedora\n":              "dnf",
		"ID=\"opensuse-leap\"\nID_LIKE=\"suse opensuse\"": "zypper",
		"ID=arch\n":                                        "pacman",
		"ID=manjaro\nID_LIKE=arch\n":                       "pacman",
		"ID=\"rhel\"\nID_LIKE=\"fedora\"\n":                "",
		"ID=\"rocky\"\nID_LIKE=\"rhel centos fedora\"\n":   "",
		"ID=\"almalinux\"\nID_LIKE='rhel centos fedora'\n": "",
		"ID=\"sles\"\nID_LIKE=\"suse\"\n":                  "",
		"ID=alpine\n":                                      "",
		"":                                                 "",
	} {
		if got := distribution(release).tool; got != want {
			t.Errorf("%q: %q, want %q", release, got, want)
		}
	}
}

// The name of the user is an argument, whatever it is; and what is shown is what is run.
func TestTheOneCommand(t *testing.T) {
	dir := t.TempDir()
	for _, tool := range []string{"apt-get", "systemctl", "usermod", "sudo"} {
		script := "#!/bin/sh\necho \"" + tool + " $*\" >>" + dir + "/asked\n"
		if tool == "sudo" {
			script = "#!/bin/sh\nexec \"$@\"\n"
		}
		os.WriteFile(filepath.Join(dir, tool), []byte(script), 0o755)
	}
	t.Setenv("PATH", dir+":/usr/bin:/bin")
	if runtime.GOOS == "windows" {
		t.Skip("a shell script")
	}
	order := distribution("ID=debian").order("a'; touch x; $(id)")
	for _, run := range [][]string{raised(order, false, true), {"sh", "-c", inWords(order, false)}} {
		os.Remove(filepath.Join(dir, "asked"))
		if out, err := exec.Command(run[0], run[1:]...).CombinedOutput(); err != nil {
			t.Fatalf("%v %s", err, out)
		}
		b, _ := os.ReadFile(filepath.Join(dir, "asked"))
		want := "apt-get update\napt-get install -y --no-remove -o DPkg::Lock::Timeout=300 docker.io\nsystemctl enable --now docker\nusermod -aG docker a'; touch x; $(id)\n"
		if string(b) != want {
			t.Errorf("%q: %q", run, b)
		}
	}
	if s := strings.Join(distribution("ID=fedora").order(""), " "); strings.Contains(s, "usermod") {
		t.Errorf("root was let use Docker: %s", s)
	}
	if got := raised(order, false, false); got[0] != "pkexec" || !slices.Equal(got[2:], order) {
		t.Errorf("from the page: %q", got)
	}
}

func TestWhatThePackagesSay(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("the password is asked of a user, by a shell script")
	}
	const yes = `exec "$@"`
	for _, c := range []struct{ sudo, dnf, want string }{
		{"echo 'a password is required' >&2; exit 1", "", "need_admin"},
		{"echo 'Sorry, try again.'; exit 1", "", "need_admin"},
		{"exit 126", "", "need_admin"},
		{yes, "echo Reading; echo 'E: no space' >&2; exit 100", "need_failed"},
		{yes, "echo 'E: no space, and all of it among the errors' >&2; exit 1", "need_failed"}, // as dnf does without a network
		{yes, "printf 'one\\rtwo\\n\\nthree\\n'", ""},
	} {
		dir := t.TempDir()
		for tool, script := range map[string]string{"sudo": c.sudo, "dnf": c.dnf, "systemctl": "", "usermod": ""} {
			os.WriteFile(filepath.Join(dir, tool), []byte("#!/bin/sh\n"+script), 0o755)
		}
		t.Setenv("PATH", dir+":/usr/bin:/bin")
		var said, notes []string
		steps := NeedSteps([]Need{{step: StepDocker, do: packages(distribution("ID=fedora").order("ada"))}}, true)
		err := engine.Run(t.Context(), steps, func(e engine.Event) {
			switch e.Kind {
			case engine.Log:
				said = append(said, e.Line)
			case engine.Note:
				notes = append(notes, e.Msg.Key)
			}
		})
		if codeOf(err) != c.want {
			t.Errorf("%+v: %v", c, err)
		}
		if slices.Contains(notes, "note.need_installing") != (c.sudo == yes) {
			t.Errorf("%+v: %q", c, notes)
		}
		if c.want == "need_failed" && !strings.Contains(engine.AsProblem(err).Detail, "E: no space") {
			t.Errorf("why is not said: %v", err)
		}
		if err != nil && strings.Contains(engine.AsProblem(err).Detail, "permission-given") {
			t.Errorf("our own mark is told: %v", err)
		}
		if c.want == "" && !slices.Equal(said, []string{"one", "two", "three"}) {
			t.Errorf("%q", said)
		}
	}
}

// Interrupted before it is allowed to begin it ends there; afterwards it is let finish.
func TestPackagesAreNotLeftHalfWay(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a shell script")
	}
	for script, whole := range map[string]bool{"echo asked >&2; exec sleep 20": false, "echo permission-given; echo Reading; sleep 1; touch done": true} {
		t.Chdir(t.TempDir())
		ctx, cancel := context.WithCancel(t.Context())
		began := time.Now()
		_, err := follow(ctx, []string{"sh", "-c", script}, engine.NewReporter("x", func(e engine.Event) {
			if e.Kind == engine.Log {
				cancel()
			}
		}))
		cancel()
		if _, no := os.Stat("done"); err == nil || (no == nil) != whole || time.Since(began) > 10*time.Second {
			t.Errorf("%s: %v, whole: %v, %s", script, err, no == nil, time.Since(began))
		}
	}
}

func TestThePartOfWindows(t *testing.T) {
	wide := func(s string) string { return strings.Join(strings.Split(s, ""), "\x00") + "\x00" }
	for _, c := range []struct {
		said string
		err  error
		want string
	}{
		{"", errors.New("exit status 1"), "--install --no-distribution"},
		{wide("Versione WSL: 2.0.9.0\r\nVersione kernel: 5.15.133.1\r\n"), nil, "--update"},
		{"WSL version: 2.1.4.0\r\n", nil, "--update"},
		{wide("WSL version: 2.1.5.0\r\nKernel version: 5.15\r\n"), nil, ""},
		{"WSL version: 2.10.0.0\r\n", nil, ""},
		{"?", nil, ""},
	} {
		if got := strings.Join(wslWay(c.said, c.err), " "); got != c.want {
			t.Errorf("%q: %q, want %q", c.said, got, c.want)
		}
	}
	if got := asAdmin("wsl.exe", []string{"--install", "--no-distribution"}); !strings.Contains(got, "Stop") || !strings.Contains(got, "-ArgumentList '--install','--no-distribution' -Verb RunAs -Wait") {
		t.Error(got)
	}
}

// Where WSL is not there it is added, and that is all until the computer is restarted. Then
// Docker is what is missing, and WSL is not asked for again, not even if it is slow to answer.
func TestTheRestartOfWindows(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell scripts")
	}
	for name, c := range map[string]struct {
		before, after string // what wsl.exe answers
		listed, left  string
		restart       bool
	}{
		"not there": {"exit 1", "echo WSL version: 2.6.1.0", "wsl docker_windows", "docker_windows", true},
		"slow":      {"exit 1", "exit 1", "wsl docker_windows", "docker_windows", true},
		"old":       {"echo WSL version: 2.0.9.0", "echo WSL version: 2.6.1.0", "wsl docker_windows", "docker_windows", false},
		"there":     {"echo WSL version: 2.6.1.0", "echo WSL version: 2.6.1.0", "docker_windows", "docker_windows", false},
	} {
		dir := t.TempDir()
		t.Setenv("HOME", dir)
		t.Setenv("XDG_CACHE_HOME", dir)
		t.Setenv("PATH", dir)
		was, wasDirs := sinceBoot, dockerDirs
		up := time.Hour
		sinceBoot, dockerDirs = func() time.Duration { return up }, func() []string { return nil }
		windows := func(wsl string) {
			os.WriteFile(filepath.Join(dir, "wsl.exe"), []byte("#!/bin/sh\n"+wsl), 0o755)
		}
		ids := func(needs []Need) string {
			var all []string
			for _, n := range needs {
				all = append(all, n.ID)
			}
			return strings.Join(all, " ")
		}
		windows(c.before)
		os.WriteFile(filepath.Join(dir, "powershell.exe"), []byte("#!/bin/sh\n"), 0o755)
		wsl.forget()
		needs := onWindows(t.Context())
		if got := ids(needs); got != c.listed {
			t.Errorf("%s: %q", name, got)
		}
		if len(needs) == 2 {
			steps := NeedSteps(needs, false)
			if (len(steps) == 1) != c.restart {
				t.Errorf("%s: %d steps", name, len(steps))
			}
			if err := engine.Run(t.Context(), steps[:1], func(engine.Event) {}); err != nil {
				t.Errorf("%s: %v", name, err)
			}
		}
		windows(c.after)
		p := DockerProblem(t.Context())
		if (p.Code == "docker_restart") != c.restart || c.restart && onWindows(t.Context()) != nil {
			t.Errorf("%s: before the restart %v, %v", name, p, onWindows(t.Context()))
		}
		time.Sleep(20 * time.Millisecond)
		up = 0 // it was restarted now
		wsl.forget()
		if got := ids(onWindows(t.Context())); got != c.left || DockerProblem(t.Context()).Code == "docker_restart" {
			t.Errorf("%s: after the restart %q, %v", name, got, DockerProblem(t.Context()))
		}
		sinceBoot, dockerDirs = was, wasDirs
	}
	wsl.forget()
}

// Where nothing can be installed from here, the person is sent to who can.
func TestALinuxToAskFor(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("of Linux")
	}
	t.Setenv("PATH", t.TempDir())
	was, wasDirs := osRelease, dockerDirs
	defer func() { osRelease, dockerDirs = was, wasDirs }()
	osRelease, dockerDirs = filepath.Join(t.TempDir(), "os-release"), func() []string { return nil }
	for release, want := range map[string]string{"ID=rhel\n": "docker_ask", "ID=alpine\n": "docker_ask", "ID=ubuntu\n": "docker_missing"} {
		os.WriteFile(osRelease, []byte(release), 0o644)
		if p := DockerProblem(t.Context()); p.Code != want {
			t.Errorf("%s: %v", release, p)
		}
	}
}

// A file has its name only when it is whole.
func TestDownloadOfAProgram(t *testing.T) {
	body := strings.Repeat("x", 1<<20)
	var s *httptest.Server
	s = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/gone":
			w.WriteHeader(http.StatusNotFound)
		case "/clear":
			http.Redirect(w, r, "http://"+s.Listener.Addr().String()+"/good", http.StatusFound)
		case "/cut":
			w.Header().Set("Content-Length", "9999999")
			w.Write([]byte(body))
		case "/silent":
			w.Header().Set("Content-Length", "9999999")
			w.Write([]byte(body))
			w.(http.Flusher).Flush()
			<-r.Context().Done()
		default:
			w.Header().Set("Content-Length", "1048576")
			w.Write([]byte(body))
		}
	}))
	defer s.Close()
	was, wasFor := web.Transport, silence
	web.Transport, silence = s.Client().Transport, 200*time.Millisecond
	defer func() { web.Transport, silence = was, wasFor }()
	for path, good := range map[string]bool{"/good": true, "/gone": false, "/clear": false, "/cut": false, "/silent": false} {
		var last engine.Event
		file := filepath.Join(t.TempDir(), "new", "Docker.dmg")
		err := save(t.Context(), s.URL+path, file, engine.NewReporter("x", func(e engine.Event) { last = e }))
		_, there := os.Stat(file)
		_, half := os.Stat(file + ".part")
		if (err == nil) != good || (there == nil) != good || half == nil {
			t.Errorf("%s: %v, there: %v, half: %v", path, err, there, half)
		}
		if good && (last.Current != 1<<20 || last.Total != 1<<20) {
			t.Errorf("%+v", last)
		}
		if path == "/silent" && !strings.Contains(err.Error(), "silent for") {
			t.Error(err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := save(ctx, s.URL+"/good", filepath.Join(t.TempDir(), "x"), engine.NewReporter("x", func(engine.Event) {})); !errors.Is(err, context.Canceled) {
		t.Errorf("interrupted: %v", err)
	}
}

// Who was just let use Docker has nothing to ask for: only to sign in again.
func TestLetInFromTheNextTime(t *testing.T) {
	was := joined
	joined = func() bool { return true }
	defer func() { joined = was }()
	pretend(t, `echo "permission denied while trying to connect" >&2; exit 1`)
	if _, p := askDocker(t.Context()); p == nil || p.Code != "docker_signout" {
		t.Errorf("%v", p)
	}
}

func TestNothingIsMissing(t *testing.T) {
	pretend(t, "exit 1")
	if n := Missing(t.Context()); n != nil {
		t.Errorf("Docker is there, stopped, and it was to be installed: %v", n)
	}
}
