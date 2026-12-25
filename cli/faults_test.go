package cli

import (
	"encoding/json"
	"flag"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/JumpAsAService/tabularia-installer/engine"
	"github.com/JumpAsAService/tabularia-installer/install"
)

func TestOptionsAnywhere(t *testing.T) {
	for line, want := range map[string]string{
		"install --yes": "install", "--yes install": "install", "--name a install --yes": "install",
		"uninstall --yes prova": "uninstall prova", "": "", "--yes": "",
	} {
		fs := flag.NewFlagSet("x", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		yes := fs.Bool("yes", false, "")
		fs.String("name", "", "")
		words, err := parse(fs, strings.Fields(line))
		if err != nil || strings.Join(words, " ") != want || *yes != strings.Contains(line, "--yes") {
			t.Errorf("%q: %v %v, yes: %v", line, words, err, *yes)
		}
	}
}

// home prepares an installation the tests can look for, and Main's way out.
func home(t *testing.T, state string) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("TABULARIA_INSTALLER_HOME", dir)
	t.Setenv("PATH", t.TempDir()) // no Docker at all
	t.Setenv("TABULARIA_ADMIN_PASSWORD", "")
	if state != "" {
		os.Mkdir(filepath.Join(dir, "tabularia"), 0o700)
		os.WriteFile(filepath.Join(dir, "tabularia", "state.json"), []byte(state), 0o600)
		os.WriteFile(filepath.Join(dir, "tabularia", "keys.json"), []byte(`{"encryptionKey":"x","administratorPassword":"chosen by a person"}`), 0o600)
	}
	return dir
}

func main(t *testing.T, args ...string) (code int, out string) {
	t.Helper()
	r, w, _ := os.Pipe()
	was, wasErr := os.Stdout, os.Stderr
	os.Stdout, os.Stderr = w, w
	defer func() { os.Stdout, os.Stderr = was, wasErr }()
	said := make(chan string)
	go func() { b, _ := io.ReadAll(r); said <- string(b) }()
	code = Main(args)
	w.Close()
	return code, <-said
}

const finished = `{"name":"tabularia","port":18080,"email":"ada@example.com","version":"1.0.0","nodeId":"abc"}`

func TestWordsThatMeanNothing(t *testing.T) {
	dir := home(t, finished)
	if code, out := main(t, "uninstall", "--yes", "prova"); code != 2 || !strings.Contains(out, "prova") {
		t.Errorf("%d %s", code, out)
	}
	if _, err := os.Stat(filepath.Join(dir, "tabularia", "keys.json")); err != nil {
		t.Error("another installation was removed")
	}
	if code, _ := main(t, "--lang", "en", "instal"); code != 2 {
		t.Errorf("a command that does not exist ended with %d", code)
	}
}

// An answer that cannot be taken any more is refused, not ignored.
func TestAnswersThatCameTooLate(t *testing.T) {
	home(t, finished)
	late := func(args ...string) bool {
		_, out := main(t, append([]string{"install", "--yes", "--lang", "en"}, args...)...)
		return strings.Contains(out, "18080") && strings.Contains(out, "already has its answers")
	}
	for _, a := range [][]string{{"--port", "9000"}, {"--email", "bob@example.com"}} {
		if !late(a...) {
			t.Errorf("%v was taken", a)
		}
	}
	if late("--port", "18080", "--email", "ada@example.com") {
		t.Error("the same answers were refused")
	}
	t.Setenv("TABULARIA_ADMIN_PASSWORD", "changed in Tabularia since")
	if late() { // the sample data is loaded with it
		t.Error("the password of now was refused")
	}
}

func TestStatusForAProgram(t *testing.T) {
	home(t, finished)
	code, out := main(t, "status", "--json")
	var s struct {
		Phase   install.Phase
		Problem *engine.Problem
	}
	if err := json.Unmarshal([]byte(out), &s); err != nil || code != 1 || s.Phase != install.Unknown || s.Problem == nil || s.Problem.Code != "docker_missing" {
		t.Errorf("%d %s", code, out)
	}
}

// docker puts one of ours in the PATH: a script.
func docker(t *testing.T, script string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("a shell script")
	}
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "docker"), []byte("#!/bin/sh\ncase \"$1\" in "+script+" *) exit 1;; esac\n"), 0o755)
	t.Setenv("PATH", dir+":/usr/bin:/bin")
	t.Setenv("DOCKER_HOST", "")
}

const noNode = `inspect) echo "Error: No such container: x" >&2; exit 1;; `

// Docker was cleaned up while Tabularia was stopped: what they did is lost, and installing
// again must not hide it behind a new one that is empty.
func TestTheClusterIsGone(t *testing.T) {
	home(t, finished)
	docker(t, noNode)
	for _, c := range []string{"status", "start", "stop", "install"} {
		_, out := main(t, c, "--lang", "en", "--plain")
		if !strings.Contains(out, "no longer has Tabularia's container") {
			t.Errorf("%s does not say it:\n%s", c, out)
		}
		if again := strings.Contains(out, "install --yes"); again != (c == "status" || c == "install") {
			t.Errorf("%s, how to begin again: %v\n%s", c, again, out)
		}
		if strings.Contains(out, "… Checks") {
			t.Errorf("%s went on:\n%s", c, out)
		}
	}
	if _, out := main(t, "install", "--yes", "--lang", "en", "--plain"); !strings.Contains(out, "is lost") || !strings.Contains(out, "… Checks") {
		t.Errorf("it was asked for twice, and did not begin:\n%s", out)
	}
}

// What not to do while it is stopped is said, also when there is a newer version to tell of.
func TestStoppedAndOlder(t *testing.T) {
	home(t, finished)
	docker(t, `inspect) echo '[{"Id":"abc","State":{"Running":false}}]';; `)
	_, out := main(t, "status", "--lang", "en", "--plain")
	for _, want := range []string{"«tabularia-control-plane»", " start\n", " upgrade\n"} {
		if !strings.Contains(out, want) {
			t.Errorf("%q is not there:\n%s", want, out)
		}
	}
}

// A program that was only downloaded is not found by its name, and what is told to be
// written must work.
func TestTheCommandsCanBeWritten(t *testing.T) {
	bin, me := t.TempDir(), must(os.Executable())
	t.Setenv("PATH", bin)
	was := os.Args[0]
	t.Cleanup(func() { os.Args[0] = was })
	for typed, want := range map[string]string{"./tabularia-installer": "./tabularia-installer start", "/My Files/tabularia-installer": `"/My Files/tabularia-installer" start`} {
		os.Args[0] = typed
		if got := (&app{opts: install.Options{Name: install.DefaultName}}).command("start"); got != want {
			t.Errorf("%s, want %s", got, want)
		}
	}
	other := filepath.Join(bin, program)
	os.WriteFile(other, []byte("an older one"), 0o755)
	if self() == program && runtime.GOOS != "windows" {
		t.Error("another version would be called")
	}
	os.Remove(other)
	if os.Symlink(me, other) == nil && self() != program && runtime.GOOS != "windows" {
		t.Errorf("it is in the PATH, and is called %s", self())
	}
}

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

func TestSomebodyElsesTabularia(t *testing.T) {
	home(t, "")
	docker(t, `inspect) echo '[{"Id":"abc","State":{"Running":true},"HostConfig":{"PortBindings":{"30080/tcp":[{"HostIp":"127.0.0.1","HostPort":"18080"}]}}}]';; `)
	for _, c := range [][]string{{"status"}, {"start"}, {"stop"}, {"upgrade"}, {"add", "--yes"}, {"uninstall", "--yes"}} {
		if code, out := main(t, append(c, "--lang", "en", "--plain")...); code != 1 || !strings.Contains(out, "Another user") {
			t.Errorf("%v: %d\n%s", c, code, out)
		}
	}
}

func TestLongDetails(t *testing.T) {
	if s := "a\nb"; shorten(s, 5) != s {
		t.Error("short ones stay")
	}
	var l []string
	for i := range 300 {
		l = append(l, string(rune('0'+i%10)))
	}
	l[299] = "the reason"
	got := strings.Split(shorten(strings.Join(l, "\n"), 14), "\n")
	if len(got) != 14 || got[13] != "the reason" || !slices.ContainsFunc(got, func(s string) bool { return strings.HasPrefix(s, "… +") }) {
		t.Errorf("%q", got)
	}
}

// Not waiting is offered only once the sample data arrives without us.
func TestNotWaitingForTheSamples(t *testing.T) {
	var tr track
	note := func(key string) {
		m := engine.M(key)
		tr.take(engine.Event{Kind: engine.Note, Step: install.StepSamples, Msg: &m})
	}
	done := engine.M("done.open")
	tr.take(engine.Event{Kind: engine.Plan, Steps: []engine.StepInfo{{ID: install.StepOpen}, {ID: install.StepSamples}}})
	tr.take(engine.Event{Kind: engine.Done, Step: install.StepOpen, Msg: &done})
	tr.take(engine.Event{Kind: engine.Start, Step: install.StepSamples})
	if note("note.service"); tr.onlySamples() {
		t.Error("nothing is loading them yet")
	}
	if note(install.NoteAlone); !tr.onlySamples() {
		t.Error("they go on by themselves")
	}
	if note("note.samples_orders"); !tr.onlySamples() {
		t.Error("they still do")
	}
}
