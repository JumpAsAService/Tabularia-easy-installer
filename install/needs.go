package install

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/user"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/JumpAsAService/Tabularia-easy-installer/engine"
)

// Need is something Tabularia stands on, that this computer does not have and that can be
// installed from here: after the person has read what it is, and accepted.
type Need struct {
	ID      string `json:"id"`                // of its sentences: need.<ID>
	Terms   string `json:"terms,omitempty"`   // where its conditions are
	Bytes   int64  `json:"bytes,omitempty"`   // to download, more or less; 0: nobody knows
	Command string `json:"command,omitempty"` // what is done as administrator, as one would write it

	step    string
	restart bool // the computer has to be restarted before the next one
	do      func(ctx context.Context, terminal bool, r *engine.Reporter) (engine.Msg, error)
}

const (
	StepWSL    = "wsl"
	StepDocker = "docker"

	desktopTerms = "https://www.docker.com/legal/docker-subscription-service-agreement"
	engineTerms  = "https://www.apache.org/licenses/LICENSE-2.0"

	desktopBytes = 600e6 // from 563 to 636 MB, by system and processor, in December 2026
)

// Missing says what there is to install. Nothing, when Docker is there, and also when this
// computer has no way of its own to install it, or has to be restarted first: then the
// problem of Docker says what to do.
func Missing(ctx context.Context) []Need {
	if findDocker() == nil {
		return nil
	}
	switch runtime.GOOS {
	case "windows":
		return onWindows(ctx)
	case "darwin":
		return []Need{{ID: "docker_mac", Terms: desktopTerms, Bytes: desktopBytes, step: StepDocker, do: openDesktop}}
	}
	d := thisLinux()
	if _, err := exec.LookPath(d.tool); err != nil {
		return nil
	}
	order := d.order(whose())
	return []Need{{ID: "docker_linux", Terms: engineTerms, Bytes: d.bytes, Command: inWords(order, os.Geteuid() == 0), step: StepDocker, do: packages(order)}}
}

// NeedSteps installs what was accepted, one thing after the other, up to the first that wants
// the computer restarted: the rest is missing still when this program is opened again. In a
// terminal the administrator's password is asked there, else in a window of the system.
func NeedSteps(needs []Need, terminal bool) []engine.Step {
	var steps []engine.Step
	for i, n := range needs {
		s := engine.Step{ID: n.step, Do: func(ctx context.Context, r *engine.Reporter) (engine.Msg, error) { return n.do(ctx, terminal, r) }}
		if i > 0 {
			s.Needs = []string{needs[i-1].step}
		}
		steps = append(steps, s)
		if n.restart {
			break
		}
	}
	return steps
}

// DockerProblem is why Docker cannot be used now; nil when it can.
func DockerProblem(ctx context.Context) *engine.Problem {
	_, p := askDocker(ctx)
	return p
}

// ── Linux: the packages of the distribution, which it signs ──

type distro struct {
	tool, install string
	bytes         int64 // measured in December 2026 on a system with nothing in it; 0: not measured
}

var osRelease = "/etc/os-release"

func thisLinux() distro {
	release, _ := os.ReadFile(osRelease)
	return distribution(string(release))
}

// distribution reads what is in osRelease. Red Hat and those made from it are left out: they have
// Podman, and Docker comes from a repository that whoever looks after them has to choose.
func distribution(release string) distro {
	said := map[string]string{}
	for line := range strings.Lines(release) {
		k, v, _ := strings.Cut(strings.TrimSpace(line), "=")
		said[k] = strings.Trim(v, `"'`)
	}
	id := said["ID"]
	is := func(names ...string) bool {
		return slices.ContainsFunc(append(strings.Fields(said["ID_LIKE"]), id), func(s string) bool { return slices.Contains(names, s) })
	}
	switch {
	case is("debian", "ubuntu"):
		// a repository that does not answer, among many, is not a reason to stop. Taking away a
		// package that is there is: the others refuse to by themselves
		return distro{"apt-get", "apt-get update || true; DEBIAN_FRONTEND=noninteractive apt-get install -y --no-remove -o DPkg::Lock::Timeout=300 docker.io", 130e6}
	case id == "fedora":
		return distro{"dnf", "dnf install -y moby-engine", 130e6}
	case is("opensuse") || strings.HasPrefix(id, "opensuse"):
		return distro{"zypper", "zypper --non-interactive install docker", 0}
	case is("arch"):
		return distro{"pacman", "pacman -S --needed --noconfirm docker", 0}
	}
	return distro{}
}

// allowed is the first thing the command writes: only who was given the permission gets there.
// What the packages say would not do: some say everything among the errors.
const allowed = "permission-given"

// order is the one command to be run as administrator. The name of the user is an argument
// of it: it never becomes part of the script.
func (d distro) order(name string) []string {
	script := "set -e; echo " + allowed + "; " + d.install + "; systemctl enable --now docker"
	if name == "" {
		return []string{"sh", "-c", script}
	}
	return []string{"sh", "-c", script + `; usermod -aG docker "$1"`, "sh", name}
}

// whose is the user to let use Docker; empty for root, who already may.
func whose() string {
	if os.Geteuid() == 0 {
		if name := os.Getenv("SUDO_USER"); name != "root" {
			return name
		}
		return ""
	}
	if u, err := user.Current(); err == nil {
		return u.Username
	}
	return ""
}

// inWords is a command as one pastes it in a terminal.
func inWords(order []string, root bool) string {
	var words []string
	if !root {
		words = []string{"sudo"}
	}
	for _, w := range order {
		if strings.Trim(w, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-_./") != "" {
			w = "'" + strings.ReplaceAll(w, "'", `'\''`) + "'"
		}
		words = append(words, w)
	}
	return strings.Join(words, " ")
}

// raised puts in front of a command what asks for the administrator's password.
func raised(order []string, root, terminal bool) []string {
	switch {
	case root:
		return order
	case terminal:
		return append([]string{"sudo"}, order...)
	}
	return append([]string{"pkexec", "--disable-internal-agent"}, order...) // its own would ask in a terminal nobody looks at
}

func packages(order []string) func(context.Context, bool, *engine.Reporter) (engine.Msg, error) {
	return func(ctx context.Context, terminal bool, r *engine.Reporter) (engine.Msg, error) {
		root := os.Geteuid() == 0
		if !root {
			r.Note(engine.M("note.need_password"))
		}
		began, err := follow(ctx, raised(order, root, terminal), r)
		switch {
		case err == nil:
			return engine.M("done.docker"), nil
		case !began && !root:
			return engine.Msg{}, engine.Fail("need_admin", err)
		}
		return engine.Msg{}, engine.Fail("need_failed", err)
	}
}

// follow runs a command and tells what it writes. began: it wrote that it was allowed to, which
// is not told. From then on it is not interrupted but waited for: packages half
// installed are worse than a minute more.
func follow(ctx context.Context, order []string, r *engine.Reporter) (began bool, err error) {
	var writing atomic.Bool
	var mu sync.Mutex
	var tail []string
	tell := func(line string) {
		mu.Lock()
		defer mu.Unlock()
		r.Log(line)
		tail = append(tail[max(0, len(tail)-39):], line)
	}
	out := &liner{tell: func(line string) {
		if line == allowed {
			writing.Store(true)
			r.Note(engine.M("note.need_installing"))
			return
		}
		tell(line)
	}}
	errs := &liner{tell: tell}
	cmd := exec.CommandContext(ctx, order[0], order[1:]...)
	cmd.Stdout, cmd.Stderr = out, errs
	cmd.Cancel = func() error {
		if writing.Load() {
			r.Note(engine.M("note.need_ending"))
			return nil
		}
		return cmd.Process.Kill()
	}
	err = cmd.Run()
	out.end()
	errs.end()
	if err != nil {
		err = fmt.Errorf("%s%w", strings.Join(append(tail, ""), "\n"), err)
	}
	return writing.Load(), err
}

// liner hands over what is written to it a line at a time.
type liner struct {
	rest string
	tell func(string)
}

func (l *liner) Write(b []byte) (int, error) {
	lines := strings.FieldsFunc(l.rest+string(b)+"\x00", func(c rune) bool { return c == '\n' || c == '\r' })
	last := len(lines) - 1
	for _, s := range lines[:last] {
		l.tell(s)
	}
	l.rest = strings.TrimSuffix(lines[last], "\x00")
	return len(b), nil
}

func (l *liner) end() {
	if l.rest != "" {
		l.tell(l.rest)
	}
}

// joined: this user was let use Docker after they signed in, and it counts from the next time.
var joined = func() bool {
	u, err := user.Current()
	if err != nil {
		return false
	}
	ids, _ := u.GroupIds()
	g, err := user.LookupGroup("docker")
	if err != nil || !slices.Contains(ids, g.Gid) {
		return false
	}
	gid, _ := strconv.Atoi(g.Gid)
	now, _ := os.Getgroups()
	return !slices.Contains(now, gid)
}

// ── Windows and Mac: Docker's own installer, whose windows the person follows ──

// onWindows is Docker Desktop, and before it the part of Windows it works in. That one is not
// asked for twice: after the restart Docker itself says if something is still wrong with it.
func onWindows(ctx context.Context) []Need {
	added, restarted := addedWSL()
	if added && !restarted {
		return nil
	}
	desktop := Need{ID: "docker_windows", Terms: desktopTerms, Bytes: desktopBytes, step: StepDocker, do: openDesktop}
	way := wsl.missing(ctx)
	add := slices.Contains(way, "--install")
	if way == nil || add && added {
		return []Need{desktop}
	}
	return []Need{{ID: "wsl", Command: "wsl " + strings.Join(way, " "), step: StepWSL, restart: add, do: addWSL(way)}, desktop}
}

// wslMark is written when WSL is added from here, and goes away with the other downloads.
func wslMark() string { return filepath.Join(downloads(), "wsl-added") }

// addedWSL says whether WSL was added from here, and the computer restarted since: before
// that it does not work, and Windows says so only in a window that closes.
func addedWSL() (added, restarted bool) {
	mark, err := os.Stat(wslMark())
	return err == nil, err == nil && mark.ModTime().Before(time.Now().Add(-sinceBoot()))
}

// wsl remembers the answer for a while: the page asks every few seconds, and where that part of
// Windows is not there wsl.exe may take its time to say so.
var wsl wslAnswer

type wslAnswer struct {
	sync.Mutex
	at  time.Time
	way []string
}

func (w *wslAnswer) missing(ctx context.Context) []string {
	w.Lock()
	defer w.Unlock()
	if time.Since(w.at) > time.Minute {
		w.way, w.at = wslWay(wslVersion(context.WithoutCancel(ctx))), time.Now()
	}
	return w.way
}

func (w *wslAnswer) forget() {
	w.Lock()
	defer w.Unlock()
	w.at = time.Time{}
}

// wslVersion asks Windows for the part of it that Docker Desktop works in.
func wslVersion(ctx context.Context) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "wsl.exe", "--version")
	cmd.WaitDelay = time.Second
	out, err := cmd.Output()
	return string(out), err
}

// wslWay is what wsl.exe has to be asked for; nil when it is there and new enough. The
// version is the first number of what it says, in the language of Windows and in UTF-16.
func wslWay(said string, err error) []string {
	if err != nil {
		return []string{"--install", "--no-distribution"}
	}
	said = strings.ReplaceAll(said, "\x00", "")
	at := strings.IndexAny(said, "0123456789")
	if at < 0 {
		return nil // it answers: Docker will say if it is not enough
	}
	var v [3]int
	fmt.Sscanf(said[at:], "%d.%d.%d", &v[0], &v[1], &v[2])
	if slices.Compare(v[:], []int{2, 1, 5}) < 0 {
		return []string{"--update"}
	}
	return nil
}

func addWSL(way []string) func(context.Context, bool, *engine.Reporter) (engine.Msg, error) {
	return func(ctx context.Context, _ bool, r *engine.Reporter) (engine.Msg, error) {
		defer wsl.forget()
		r.Note(engine.M("note.need_allow"))
		if _, err := follow(ctx, []string{"powershell.exe", "-NoProfile", "-NonInteractive", "-Command", asAdmin("wsl.exe", way)}, r); err != nil {
			return engine.Msg{}, engine.Fail("need_wsl", err)
		}
		if slices.Contains(way, "--install") {
			if err := errors.Join(os.MkdirAll(downloads(), 0o700), os.WriteFile(wslMark(), nil, 0o600)); err != nil {
				return engine.Msg{}, engine.Fail("cannot_write", err, "dir", downloads())
			}
		}
		return engine.M("done.wsl"), nil
	}
}

// asAdmin is how PowerShell runs a program with the request of Windows, and waits for it. A
// request that is refused must be an error: without Stop it would seem to have gone well.
func asAdmin(name string, args []string) string {
	return fmt.Sprintf("$ErrorActionPreference = 'Stop'; exit (Start-Process '%s' -ArgumentList '%s' -Verb RunAs -Wait -PassThru).ExitCode", name, strings.Join(args, "','"))
}

// openDesktop downloads Docker's installer and opens it. Its conditions are not accepted
// here: Docker asks for that itself, the first time it is opened.
func openDesktop(ctx context.Context, _ bool, r *engine.Reporter) (engine.Msg, error) {
	from, file := DesktopURL(), desktopFile()
	if _, err := os.Stat(file); err != nil { // or the one of before, which was closed too soon
		r.Note(engine.M("note.need_downloading"))
		if err := save(ctx, from, file, r); err != nil {
			if said := strings.ToLower(err.Error()); strings.Contains(said, "no space left") || strings.Contains(said, "not enough space") {
				return engine.Msg{}, engine.Fail("disk_full", err)
			}
			return engine.Msg{}, engine.Fail("need_download", err)
		}
	}
	if err := openFile(file); err != nil {
		return engine.Msg{}, engine.Fail("need_failed", err)
	}
	return engine.M("done.docker_opened"), nil
}

func desktopFile() string {
	name, _ := url.PathUnescape(path.Base(DesktopURL()))
	return filepath.Join(downloads(), name)
}

// downloads is a folder for the time it takes: tidy clears it once Docker is there.
func downloads() string {
	dir, err := os.UserCacheDir()
	if err != nil {
		dir = os.TempDir()
	}
	return filepath.Join(dir, "tabularia-installer")
}

// web only follows encrypted addresses.
var web = &http.Client{CheckRedirect: func(to *http.Request, via []*http.Request) error {
	if to.URL.Scheme != "https" || len(via) > 9 {
		return errors.New("sent to " + to.URL.Redacted())
	}
	return nil
}}

// silence is how long a download may say nothing before it is given up.
var silence = time.Minute

// save writes a file as it arrives, under another name until it is whole.
func save(ctx context.Context, from, file string, r *engine.Reporter) (err error) {
	ctx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	dead := time.AfterFunc(silence, func() { stop(fmt.Errorf("%s: silent for %s", from, silence)) })
	defer dead.Stop()
	defer func() {
		if err != nil && ctx.Err() != nil {
			err = cmp.Or(context.Cause(ctx), err)
		}
	}()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, from, nil)
	if err != nil {
		return err
	}
	res, err := web.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("%s: %s", from, res.Status)
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		return err
	}
	part := file + ".part"
	f, err := os.Create(part)
	if err != nil {
		return err
	}
	defer os.Remove(part)
	var came int64
	var told time.Time
	_, err = io.Copy(f, io.TeeReader(res.Body, tellsBytes(func(n int) {
		dead.Reset(silence)
		came += int64(n)
		if now := time.Now(); res.ContentLength > 0 && (now.Sub(told) > 200*time.Millisecond || came == res.ContentLength) {
			told = now
			r.Progress(came, res.ContentLength, "bytes")
		}
	})))
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	return os.Rename(part, file)
}

type tellsBytes func(int)

func (t tellsBytes) Write(b []byte) (int, error) { t(len(b)); return len(b), nil }
