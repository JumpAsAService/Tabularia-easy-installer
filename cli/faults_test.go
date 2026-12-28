package cli

import (
	"archive/zip"
	"context"
	"encoding/json"
	"flag"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/JumpAsAService/Tabularia-easy-installer/engine"
	"github.com/JumpAsAService/Tabularia-easy-installer/i18n"
	"github.com/JumpAsAService/Tabularia-easy-installer/install"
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
	t.Setenv("HOME", t.TempDir())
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
	out = said(t, func() { code = Main(args) })
	return code, out
}

// said is all that was written to the terminal meanwhile.
func said(t *testing.T, do func()) string {
	t.Helper()
	r, w, _ := os.Pipe()
	was, wasErr := os.Stdout, os.Stderr
	os.Stdout, os.Stderr = w, w
	defer func() { os.Stdout, os.Stderr = was, wasErr }()
	all := make(chan string)
	go func() { b, _ := io.ReadAll(r); all <- string(b) }()
	do()
	w.Close()
	return <-all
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
	if code, out := main(t, "install", "--yes", "--https", "on"); code != 2 || !strings.Contains(out, "share") {
		t.Errorf("%d %s", code, out) // it would seem to be encrypted
	}
	for _, line := range []string{"install --file x", "status --file x", "save --from x", "--from x", "install --from x --email a@example.com", "install --from x --samples small", "install --from x --clickhouse cluster"} {
		if code, out := main(t, strings.Fields(line)...); code != 2 {
			t.Errorf("%s: %d %s", line, code, out)
		}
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
		if !strings.Contains(out, "no longer in Docker") {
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

// Who may not use Docker is told that, and not that Docker does not answer.
func TestDockerIsNotForThisUser(t *testing.T) {
	home(t, "")
	docker(t, `info) echo "permission denied while trying to connect to the Docker daemon socket" >&2; exit 1;; `)
	if code, out := main(t, "check", "--lang", "en", "--plain"); code != 1 || !strings.Contains(out, "may not use Docker") || strings.Contains(out, "does not answer") {
		t.Errorf("%d %s", code, out)
	}
}

// How long it takes is what one asks oneself while waiting.
func TestHowLongItTakes(t *testing.T) {
	m := &runner{w: i18n.Load("en"), p: colours(true), title: "Start", usual: "It takes a while."}
	if v := m.View().Content; !strings.Contains(v, m.usual) {
		t.Errorf("not said:\n%s", v)
	}
	m.over = true
	if v := m.View().Content; strings.Contains(v, m.usual) {
		t.Errorf("said when it is over:\n%s", v)
	}
	home(t, strings.Replace(finished, "1.0.0", install.Version, 1))
	docker(t, `inspect) echo '[{"Id":"abc","State":{"Running":true,"StartedAt":"`+time.Now().Format(time.RFC3339)+`"}}]';; `)
	if _, out := main(t, "status", "--lang", "en", "--plain"); !strings.Contains(out, "is starting") || !strings.Contains(out, "a couple of minutes") {
		t.Error(out)
	}
}

// What not to do while it is stopped is said, also when there is a newer version to tell of.
func TestStoppedAndOlder(t *testing.T) {
	home(t, finished)
	docker(t, `inspect) echo '[{"Id":"abc","State":{"Running":false}}]';; `)
	_, out := main(t, "status", "--lang", "en", "--plain")
	for _, want := range []string{"«tabularia-control-plane»", " start\n", " upgrade\n", "in keys.json: «administratorPassword»"} {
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
	os.Args[0] = "./tabularia-installer"
	if got := (&app{opts: install.Options{Name: install.DefaultName}}).command("start"); got != "./tabularia-installer start" {
		t.Error(got)
	}
	for path, want := range map[string][2]string{
		`/My Files/x`: {"linux", `"/My Files/x"`}, `C:\Users\Marta Rossi\x.exe`: {"windows", `& "C:\Users\Marta Rossi\x.exe"`}, `C:\Users\Marta\x.exe`: {"windows", `C:\Users\Marta\x.exe`},
	} {
		if got := typed(path, want[0]); got != want[1] {
			t.Errorf("%s, want %s", got, want[1])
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

// Started with a double click it opens the page. On a server nobody would see a browser: it is
// not opened, nor said to be.
func TestStartedWithNoCommand(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the browser is a script")
	}
	dir := home(t, "")
	opened := filepath.Join(dir, "opened")
	os.WriteFile(filepath.Join(os.Getenv("PATH"), "xdg-open"), []byte("#!/bin/sh\necho \"$1\" >"+opened+"\nexec /bin/cat \"$1\" >>"+opened+"\n"), 0o755)
	over, end := context.WithCancel(t.Context())
	end() // the page closes as soon as it is there
	run := func(ctx context.Context, do func(*app, context.Context) int) string {
		var b strings.Builder
		a := &app{w: i18n.Load("en"), opts: install.Options{Name: install.DefaultName}, home: install.Home(filepath.Join(dir, "tabularia")), out: &b}
		if code := do(a, ctx); code != 0 {
			t.Errorf("ended with %d", code)
		}
		return b.String()
	}
	t.Setenv("WAYLAND_DISPLAY", "")
	t.Setenv("DISPLAY", ":0")
	t.Setenv("SSH_CONNECTION", "10.0.0.2 50000 10.0.0.1 22")
	out := run(over, (*app).ui)
	for _, want := range []string{"no browser here", " install\n", "ssh -L ", "http://127.0.0.1:"} {
		if !strings.Contains(out, want) {
			t.Errorf("%q is not said on a server:\n%s", want, out)
		}
	}
	t.Setenv("SSH_CONNECTION", "")
	open, shut := context.WithCancel(t.Context())
	go func() {
		for range 200 {
			if b, _ := os.ReadFile(opened); strings.Contains(string(b), "</p>") {
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
		shut()
	}()
	out = run(open, (*app).open)
	b, _ := os.ReadFile(opened)
	at, page, _ := strings.Cut(string(b), "\n")
	if !strings.HasPrefix(at, os.Getenv("HOME")) || strings.Contains(at, "key=") || !strings.Contains(page, `url=http://127.0.0.1:`) || !strings.Contains(out, "Keep this window open") {
		t.Errorf("opened %q, and said:\n%s", b, out)
	}
	if left := must(os.ReadDir(os.Getenv("HOME"))); len(left) > 0 {
		t.Errorf("closed, and %v is still there", left)
	}

	// on a server, with one installed already: the colleagues come first, and no favourites
	os.Mkdir(filepath.Join(dir, "tabularia"), 0o700)
	os.WriteFile(filepath.Join(dir, "tabularia", "state.json"), []byte(finished), 0o600)
	os.WriteFile(filepath.Join(dir, "tabularia", "keys.json"), []byte(`{"encryptionKey":"x","administratorPassword":"chosen by a person"}`), 0o600)
	ready := func(a *app, _ context.Context) int { a.ready(a.palette()); return 0 }
	if out = run(over, ready); !strings.Contains(out, "Tomorrow: ") || strings.Index(out, " share\n") < strings.Index(out, "Tomorrow: ") {
		t.Errorf("here:\n%s", out)
	}
	t.Setenv("SSH_CONNECTION", "10.0.0.2 50000 10.0.0.1 22")
	if out = run(over, ready); strings.Contains(out, "Tomorrow: ") || strings.Index(out, " share\n") > strings.Index(out, "only on this computer. A copy") {
		t.Errorf("on a server:\n%s", out)
	}
	if out = run(over, (*app).ui); !strings.Contains(out, " status\n") || strings.Contains(out, " install\n") {
		t.Errorf("the page, on a server:\n%s", out)
	}
	t.Setenv("SSH_CONNECTION", "")

	t.Setenv("DISPLAY", "") // in a terminal, with one installed already: how it is, and not the form
	docker(t, `inspect) echo '[{"Id":"abc","State":{"Running":false}}]';; `)
	if out = run(t.Context(), (*app).open); !strings.Contains(out, "Tabularia is stopped") {
		t.Error(out)
	}
	if code, out := main(t, "--lang", "en"); code != 0 || !strings.Contains(out, "Commands") {
		t.Errorf("with nobody there: %d\n%s", code, out)
	}
}

func TestSomebodyElsesTabularia(t *testing.T) {
	home(t, "")
	docker(t, `inspect) echo '[{"Id":"abc","State":{"Running":true},"HostConfig":{"PortBindings":{"30080/tcp":[{"HostIp":"127.0.0.1","HostPort":"18080"}]}}}]';; `)
	for _, c := range [][]string{{"status"}, {"start"}, {"stop"}, {"upgrade"}, {"add", "--yes"}, {"share"}, {"unshare"}, {"uninstall", "--yes"}} {
		if code, out := main(t, append(c, "--lang", "en", "--plain")...); code != 1 || !strings.Contains(out, "Another user") {
			t.Errorf("%v: %d\n%s", c, code, out)
		}
	}
}

// The colleagues are at another address than this computer: it is said wherever one looks
// for it, with how to change it.
func TestWhereTheColleaguesComeIn(t *testing.T) {
	t.Setenv("SSH_CONNECTION", "")
	t.Setenv("DISPLAY", ":0") // on a server there are no favourites
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer srv.Close()
	port := srv.URL[strings.LastIndex(srv.URL, ":")+1:]
	dir := home(t, strings.Replace(finished, "18080", port, 1))
	h := install.Home(filepath.Join(dir, "tabularia"))
	const node = `[{"Id":"abc","State":{"Running":true}}]`
	docker(t, `inspect) echo '`+node+`';; `)
	_, out := main(t, "status", "--lang", "en", "--plain")
	if !strings.Contains(out, "http://localhost:"+port) || !strings.Contains(out, " upgrade\n") {
		t.Errorf("closed:\n%s", out)
	}
	os.WriteFile(filepath.Join(string(h), "state.json"), []byte(strings.NewReplacer("18080", port, "1.0.0", install.Version).Replace(finished)), 0o600)
	if _, out = main(t, "status", "--lang", "en", "--plain"); !strings.Contains(out, " share\n") {
		t.Errorf("closed, and how to open it:\n%s", out)
	}

	docker(t, `inspect) case "$4" in *-network) echo '[{"Id":"net","State":{"Running":true},"Config":{"Labels":{"tabularia-installer.node":"abc"}},"HostConfig":{"PortBindings":{"8080/tcp":[{"HostIp":"0.0.0.0","HostPort":"8099"}]}}}]';; *) echo '`+node+`';; esac;; `)
	st := must(h.State())
	theirs := install.Address(t.Context(), install.DefaultName, st)
	var b strings.Builder
	a := &app{w: i18n.Load("en"), opts: install.Options{Name: install.DefaultName}, home: h, out: &b, plain: true}
	a.shared(a.palette())
	a.back(a.palette(), "back")
	a.ready(a.palette())
	_, out = main(t, "status", "--lang", "en", "--plain")
	if theirs == install.URL(st.Port) { // a computer in no network: their address is not known, the port is
		if !strings.Contains(b.String(), "port is 8099") || !strings.Contains(out, "port is 8099") {
			t.Errorf("%s\n%s", b.String(), out)
		}
	} else if /* the one among the favourites */ strings.Count(b.String(), install.URL(st.Port)) != 1 || strings.Count(b.String(), theirs) < 3 || !strings.Contains(out, theirs) || !strings.HasSuffix(theirs, ":8099") {
		t.Errorf("not everywhere %s:\n%s\n%s", theirs, b.String(), out)
	}
	for _, want := range []string{"1. In Administration", "2. In Administration", "3. In Explore", "allow port 8099", "must stay on", "not encrypted", " unshare\n"} {
		if !strings.Contains(b.String(), want) {
			t.Errorf("%q is not said:\n%s", want, b.String())
		}
	}
	if !strings.Contains(out, " unshare\n") || strings.Contains(b.String(), " share\n") {
		t.Errorf("how to close it:\n%s\n%s", out, b.String())
	}

	docker(t, `inspect) echo '[{"Id":"abc","State":{"Running":false}}]';; `)
	if code, out := main(t, "share", "--lang", "en", "--plain"); code != 1 || !strings.Contains(out, "Tabularia is stopped") || !strings.Contains(out, " start\n") {
		t.Errorf("%d %s", code, out)
	}
}

// Upgraded, and the colleagues are out: it is not a component, and what lets them in again is
// not «add».
func TestTheUpgradeLeftThemOut(t *testing.T) {
	home(t, finished)
	step := engine.Step{ID: install.StepShare, Optional: true, Do: func(context.Context, *engine.Reporter) (engine.Msg, error) {
		return engine.Msg{}, engine.Fail("share_closed", nil)
	}}
	out := said(t, func() {
		a := &app{w: i18n.Load("en"), opts: install.Options{Name: install.DefaultName}, home: must(install.HomeOf(install.DefaultName)), out: os.Stdout, plain: true}
		if code := a.operate(t.Context(), "", []engine.Step{step}, func(palette) {}); code != 1 {
			t.Errorf("ended with %d", code)
		}
	})
	if !strings.Contains(out, "cannot come in now") || !strings.Contains(out, " share\n") || strings.Contains(out, " add\n") {
		t.Error(out)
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

// From the terminal too: a file that is not a copy stops everything, and Tabularia asleep is
// told how to wake.
func TestCopiesFromTheTerminal(t *testing.T) {
	dir := home(t, "")
	docker(t, noNode)
	file := filepath.Join(dir, "x.tabularia")
	os.WriteFile(file, []byte("not a copy"), 0o600)
	if code, out := main(t, "install", "--from", file, "--lang", "en"); code != 1 || !strings.Contains(out, "not a copy of Tabularia") || strings.Contains(out, "… Checks") {
		t.Errorf("%d %s", code, out)
	}
	home(t, finished)
	docker(t, `inspect) echo '[{"Id":"abc","State":{"Running":false}}]';; `)
	if code, out := main(t, "save", "--lang", "en"); code != 1 || !strings.Contains(out, "is stopped") || !strings.Contains(out, " start\n") {
		t.Errorf("%d %s", code, out)
	}
	if _, out := main(t, "status", "--lang", "en"); !strings.Contains(out, "No copy has been saved from here yet") {
		t.Error(out)
	}
	if code, out := main(t, "save", "--json"); code != 1 || !strings.Contains(out, `"copy_asleep"`) {
		t.Errorf("%d %s", code, out)
	}
}

// --yes accepts what is ours to ask, not the conditions of others; and every sentence is there.
func TestWhatIsMissingIsAccepted(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("what is missing here is another thing")
	}
	home(t, "")
	dir := t.TempDir() // a computer without Docker, whose packages can be asked for
	for _, tool := range []string{"apt-get", "dnf", "zypper", "pacman"} {
		os.WriteFile(filepath.Join(dir, tool), []byte("#!/bin/sh\n"), 0o755)
	}
	os.WriteFile(filepath.Join(dir, "sudo"), []byte("#!/bin/sh\n/bin/touch "+dir+"/asked\necho no >&2; exit 1\n"), 0o755)
	t.Setenv("PATH", dir)
	if len(install.Missing(t.Context())) == 0 {
		t.Skip("this Linux is one whose Docker is not installed from here")
	}
	code, out := main(t, "install", "--yes", "--lang", "en", "--email", "ada@example.com")
	if _, err := os.Stat(filepath.Join(dir, "asked")); err == nil || code != 1 || !strings.Contains(out, "--accept-needs") || !strings.Contains(out, "usermod") {
		t.Errorf("%d %v %s", code, err, out)
	}
	if _, out := main(t, "install", "--plain", "--email", "ada@example.com", "--port", "18099", "--samples", "none", "--clickhouse", "cluster", "--lang", "en"); !strings.Contains(out, " install --clickhouse cluster --email ada@example.com --port 18099 --samples none --accept-needs\n") {
		t.Errorf("the answers given are not repeated: %s", out)
	}
	// and a copy to start from is not lost on the way, also where a Tabularia was before
	for _, state := range []string{"", finished} {
		file := aCopy(t)
		home(t, state)
		t.Setenv("PATH", dir)
		if code, out := main(t, "install", "--from", file, "--port", "18099", "--plain", "--lang", "en"); code != 1 || !strings.Contains(out, "usermod") || !strings.Contains(out, ` install --from "`+file+`" --port 18099 --accept-needs`) {
			t.Errorf("%d %s", code, out)
		}
	}
	if os.Geteuid() == 0 {
		return
	}
	code, out = main(t, "install", "--yes", "--accept-needs", "--lang", "en", "--email", "ada@example.com")
	if _, err := os.Stat(filepath.Join(dir, "asked")); err != nil || code != 1 || !strings.Contains(out, "permission did not arrive") {
		t.Errorf("%d %v %s", code, err, out)
	}
}

func TestEveryNeedIsExplained(t *testing.T) {
	a := &app{w: i18n.Load("en"), plain: true}
	for _, id := range []string{"wsl", "docker_windows", "docker_mac", "docker_linux"} {
		n := install.Need{ID: id}
		if id != "wsl" {
			n.Terms = "https://example.com"
		}
		if out := a.list(a.palette(), []install.Need{n}); strings.Contains(out, "need.") {
			t.Errorf("%s: %s", id, out)
		}
	}
}

// aCopy is one as «Save a copy» makes them, as far as it is looked at before the work begins.
func aCopy(t *testing.T) string {
	t.Helper()
	file := filepath.Join(t.TempDir(), "my copy.tabularia")
	f := must(os.Create(file))
	defer f.Close()
	z := zip.NewWriter(f)
	for _, p := range [][2]string{{"keys.json", `{"encryptionKey":"` + strings.Repeat("A", 43) + `=","sessionKey":"s","databasePassword":"d","storagePassword":"s","administratorPassword":"chosen by a person"}`}, {"components.json", "{}"}, {"database.dump", "d"}, {"files.tar", "f"},
		{"copy.json", `{"format":1,"version":"` + install.Version + `","made":"2026-12-27T10:30:00Z","name":"tabularia","email":"bob@example.com","port":18081}`}} {
		io.WriteString(must(z.Create(p[0])), p[1])
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return file
}

// It ended at the checks, before anything was remembered: what to write next still has the
// copy in it, or they would get an empty Tabularia.
func TestTheCopyIsNotForgotten(t *testing.T) {
	const low = `info) echo '{"NCPU":8,"MemTotal":1000000000,"ServerVersion":"29.0","DockerRootDir":"/","OSType":"linux"}';; context) echo unix:///nowhere.sock;; `
	for name, x := range map[string]struct {
		state, node string
		keeps       bool // it goes on by itself
	}{
		"a new computer":        {"", noNode, false},
		"gone":                  {finished, noNode, false},
		"gone, after a copy":    {strings.Replace(finished, "{", `{"back":"2026-12-01T10:00:00Z",`, 1), noNode, false},
		"stopped after a while": {`{"name":"tabularia","port":18081,"email":"bob@example.com","from":"FILE"}`, noNode, true},
	} {
		file := aCopy(t)
		home(t, strings.Replace(x.state, "FILE", file, 1))
		docker(t, low+x.node)
		code, out := main(t, "install", "--from", file, "--port", "18085", "--lang", "en", "--plain")
		if again := strings.Contains(out, ` install --from "`+file+`" --port 18085`+"\n"); code != 1 || again == x.keeps || !strings.Contains(out, "To go on:") {
			t.Errorf("%s: %d\n%s", name, code, out)
		}
	}

	// and once its data is back, it is not named again
	file := aCopy(t)
	home(t, strings.Replace(finished, "{", `{"back":"2026-12-27T10:30:00Z",`, 1))
	docker(t, `inspect) echo '[{"Id":"abc","State":{"Running":true}}]';; `)
	if code, out := main(t, "install", "--from", file, "--lang", "en", "--plain"); code != 1 || !strings.Contains(out, "is here already") || !strings.Contains(out, " install\n") {
		t.Errorf("%d\n%s", code, out)
	}
	if _, out := main(t, "install", "--from", file, "--json"); strings.Contains(out, " install\n") {
		t.Errorf("not JSON: %s", out)
	}
}

// Stopped while it saved, there is nothing to go on with: no copy was made, and it says so.
func TestASaveThatWasStopped(t *testing.T) {
	home(t, finished)
	w := i18n.Load("en")
	ctx, stop := context.WithCancel(t.Context())
	step := engine.Step{ID: install.StepCopy, Do: func(ctx context.Context, _ *engine.Reporter) (engine.Msg, error) {
		stop()
		return engine.Msg{}, ctx.Err()
	}}
	out := said(t, func() {
		a := &app{w: w, opts: install.Options{Name: install.DefaultName}, home: must(install.HomeOf(install.DefaultName)), out: os.Stdout, plain: true}
		if code := a.operate(ctx, w.T("ui.save"), []engine.Step{step}, func(palette) { t.Error("it was said to be saved") }); code != 1 {
			t.Errorf("ended with %d", code)
		}
	})
	if !strings.Contains(out, w.T("problem.copy_stopped.fix")) || strings.Contains(out, w.T("problem.stopped.fix")) || strings.Contains(out, "To go on") {
		t.Error(out)
	}
}

// Only what passes by itself is waited for: the rest is said, with its remedy.
func TestWaitingForDocker(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a shell script")
	}
	was := desktopURL
	desktopURL = func() string { return "https://example.com" } // as on Windows and on a Mac
	defer func() { desktopURL = was }()
	t.Setenv("DOCKER_HOST", "")
	for answer, waits := range map[string]bool{
		`echo '{"ServerVersion":"29.0","OSType":"windows"}'`:           false,
		`echo "permission denied while trying to connect" >&2; exit 1`: false,
		`echo "Cannot connect to the Docker daemon" >&2; exit 1`:       true,
	} {
		dir := t.TempDir()
		os.WriteFile(filepath.Join(dir, "docker"), []byte("#!/bin/sh\n[ \"$1\" = info ] || exit 0\n"+answer), 0o755)
		t.Setenv("PATH", dir+":/usr/bin:/bin")
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		a := &app{w: i18n.Load("en"), out: os.Stdout}
		out := said(t, func() {
			a.out = os.Stdout
			if code, on := a.await(ctx); code != 1 || on {
				t.Errorf("%s: %d %v", answer, code, on)
			}
		})
		if waited := ctx.Err() != nil; waited != waits || strings.Contains(out, "To go on:") == waits {
			t.Errorf("%s: waited %v, %s", answer, waited, out)
		}
		cancel()
	}
}
