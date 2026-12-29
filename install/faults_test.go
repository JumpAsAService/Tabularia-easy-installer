package install

import (
	"archive/tar"
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	kuberuntime "k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	kubetesting "k8s.io/client-go/testing"
	kindexec "sigs.k8s.io/kind/pkg/exec"

	"github.com/JumpAsAService/Tabularia-easy-installer/engine"
)

// pretend puts a docker of ours first in the PATH: a script, which writes down what it is
// asked in the file it gives back.
func pretend(t *testing.T, script string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("a shell script")
	}
	dir := t.TempDir()
	asked := filepath.Join(dir, "asked")
	if err := os.WriteFile(filepath.Join(dir, "docker"), []byte("#!/bin/sh\n[ -n \"$inside\" ] || echo \"$*\" >>'"+asked+"'\n"+strings.ReplaceAll(goes, "DIR", dir)+script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":/usr/bin:/bin")
	t.Setenv("DOCKER_HOST", "")
	was := stubborn
	stubborn = time.Second
	t.Cleanup(func() { stubborn = was })
	return asked
}

// goes: what was deleted is not there any more when it is asked for by the same name.
const goes = `case "$1 $2 $3" in
"rm --force --volumes") if [ -z "$inside" ]; then inside=1 "$0" "$@"; code=$?; [ $code = 0 ] && : >"DIR/gone-$4"; exit $code; fi;;
"inspect --type container") if [ -e "DIR/gone-$4" ]; then echo "Error: No such container: x" >&2; exit 1; fi;;
esac
`

const (
	goodInfo = `info) echo '{"NCPU":8,"MemTotal":33000000000,"ServerVersion":"29.0","DockerRootDir":"/","OSType":"linux"}';; context) echo unix:///nowhere.sock;; `
	noNode   = `inspect) echo "Error: No such container: x" >&2; exit 1;; `
)

// node is what docker says of a cluster called "test".
func node(id, port string) string { return nodeOf(id, port, time.Now()) }

func nodeOf(id, port string, made time.Time) string {
	return `inspect) echo '[{"Id":"` + id + `","Created":"` + made.Format(time.RFC3339Nano) + `","State":{"Running":true},"HostConfig":{"PortBindings":{"30080/tcp":[{"HostIp":"127.0.0.1","HostPort":"` + port + `"}]}}}]';; `
}

func by(cases ...string) string {
	return "case \"$1\" in " + strings.Join(cases, "") + "*) exit 1;; esac\n"
}

func remember(t *testing.T, st State) Home {
	t.Helper()
	h := Home(filepath.Join(t.TempDir(), "test"))
	st.Name, st.Port, st.Email, st.Version = "test", 18080, "ada@example.com", Version
	if err := errors.Join(h.write("state.json", st), h.write("keys.json", NewKeys(""))); err != nil {
		t.Fatal(err)
	}
	return h
}

func codeOf(err error) string {
	if err == nil {
		return ""
	}
	return engine.AsProblem(err).Code
}

// Each way in which Docker is not there has its own remedy, and nothing is touched.
func TestWithoutDocker(t *testing.T) {
	for want, script := range map[string]string{
		"docker_stopped":            `echo "Cannot connect to the Docker daemon" >&2; exit 1`,
		"docker_permission":         `echo "permission denied while trying to connect" >&2; exit 1`,
		"docker_elsewhere":          `echo tcp://build.example.com:2376`,
		"docker_podman":             by(`context) exit 1;; `, `info) echo '{"host":{"arch":"amd64"}}';; `),
		"docker_windows_containers": by(`context) echo npipe:////./pipe/x;; `, `info) echo '{"ServerVersion":"29.0","OSType":"windows"}';; `),
	} {
		pretend(t, script)
		h := Home(filepath.Join(t.TempDir(), "test"))
		all := Checks(context.Background(), opts(), h)
		if len(all) != 1 || all[0].Level != Blocked || all[0].Problem.Code != want {
			t.Errorf("%s: %+v", want, all)
		}
		if err := Run(context.Background(), h, Steps(opts(), h), func(engine.Event) {}); codeOf(err) != want {
			t.Errorf("%s: the installation ended with %v", want, err)
		}
		if _, err := os.Stat(string(h)); err == nil {
			t.Errorf("%s: something was written", want)
		}
	}
	nowhere(t)
	if _, p := askDocker(context.Background()); p == nil || p.Code != "docker_missing" {
		t.Errorf("no docker at all: %v", p)
	}
}

// The page has a button for it: a file for the computer it runs on.
func TestWhereDockerDesktopIs(t *testing.T) {
	end := map[string]string{"windows": "/Docker%20Desktop%20Installer.exe", "darwin": "/Docker.dmg"}[runtime.GOOS]
	if at := DesktopURL(); (at == "") != (end == "") || !strings.HasSuffix(at, end) || end != "" && !strings.HasPrefix(at, "https://desktop.docker.com/") {
		t.Errorf("%q", at)
	}
}

// nowhere: Docker is not installed, wherever these tests run.
func nowhere(t *testing.T) (its string) {
	its = t.TempDir()
	was := dockerDirs
	t.Cleanup(func() { dockerDirs = was })
	dockerDirs = func() []string { return []string{filepath.Join(its, "other"), its} }
	t.Setenv("PATH", t.TempDir())
	return its
}

// Docker installed while the installer is open is found without opening it again, and by
// kind too.
func TestDockerInstalledMeanwhile(t *testing.T) {
	pretend(t, by(goodInfo))
	script, err := exec.LookPath("docker")
	if err != nil {
		t.Fatal(err)
	}
	its := nowhere(t)
	if _, p := askDocker(context.Background()); p == nil || p.Code != "docker_missing" {
		t.Fatalf("%v", p)
	}
	if err := os.Symlink(script, filepath.Join(its, "docker")); err != nil {
		t.Fatal(err)
	}
	if d, p := askDocker(context.Background()); p != nil || d.NCPU != 8 {
		t.Errorf("it is there now: %+v %v", d, p)
	}
	if _, err := exec.LookPath("docker"); err != nil {
		t.Errorf("not in the PATH, where kind looks: %v", err)
	}
}

func TestWhereDockerIs(t *testing.T) {
	for host, want := range map[string]bool{
		"": true, "unix:///var/run/docker.sock": true, "npipe:////./pipe/docker_engine": true,
		"tcp://localhost:2375": true, "tcp://127.0.0.1:2375": true, "tcp://[::1]:2375": true,
		"tcp://10.0.0.7:2376": false, "ssh://ada@build.example.com": false,
	} {
		if here(host) != want {
			t.Errorf("%q: %v", host, !want)
		}
	}
}

// volumes is what docker copies out of a node that has, or has not yet, volumes of Kubernetes.
func volumes(t *testing.T, names ...string) string {
	t.Helper()
	if len(names) == 0 {
		return `cp) echo "Error response from daemon: Could not find the file /var/local-path-provisioner in container def" >&2; exit 1;; `
	}
	file := filepath.Join(t.TempDir(), "volumes.tar")
	var b bytes.Buffer
	w := tar.NewWriter(&b)
	for _, n := range append([]string{""}, names...) {
		if err := w.WriteHeader(&tar.Header{Typeflag: tar.TypeDir, Name: "local-path-provisioner/" + n, Mode: 0o755}); err != nil {
			t.Fatal(err)
		}
	}
	if err := errors.Join(w.Close(), os.WriteFile(file, b.Bytes(), 0o600)); err != nil {
		t.Fatal(err)
	}
	return "cp) cat '" + file + "';; "
}

// A cluster somebody else gave the same name to is never taken for ours: ours is deleted
// and made again when it was left half way.
func TestAClusterOfSomebodyElse(t *testing.T) {
	now := time.Now()
	for name, x := range map[string]struct {
		st   State
		node string
		mine bool
	}{
		"finished":               {State{NodeID: "abc"}, node("abc", "18080"), true},
		"finished, another now":  {State{NodeID: "abc"}, node("def", "18080"), false},
		"half made":              {State{Making: 18080, Begun: now}, nodeOf("def", "18080", now.Add(2*time.Second)) + volumes(t), true},
		"half made, no volume":   {State{Making: 18080, Begun: now}, nodeOf("def", "18080", now.Add(2*time.Second)) + volumes(t, "x/"), true},
		"another's, at once":     {State{Making: 18080, Begun: now}, nodeOf("def", "18080", now.Add(2*time.Minute)) + volumes(t, "pvc-1_tabularia_db/"), false},
		"half made, another now": {State{Making: 18080, Begun: now}, nodeOf("def", "9999", now.Add(2*time.Second)), false},
		// Docker went away before it made ours. Everybody is given the same name and port
		"never made, another's since":  {State{Making: 18080, Begun: now}, nodeOf("def", "18080", now.Add(time.Hour)), false},
		"never made, another's before": {State{Making: 18080, Begun: now}, nodeOf("def", "18080", now.Add(-time.Hour)), false},
		"half made, a plain kind":      {State{Making: 18080, Begun: now}, `inspect) echo '[{"Id":"def","State":{"Running":true}}]';; `, false},
		"never begun":                  {State{}, node("def", "18080"), false},
	} {
		asked := pretend(t, by(goodInfo, x.node))
		h := remember(t, x.st)
		if _, _, err := ours(context.Background(), "test", h); (err == nil) != x.mine {
			t.Errorf("%s: %v", name, err)
		}
		if x.mine {
			continue
		}
		whose := "installed_by_other"
		if !strings.Contains(x.node, "30080") {
			whose = "cluster_not_ours"
		}
		if err := makeCluster(context.Background(), opts(), h, engine.NewReporter("x", func(engine.Event) {})); codeOf(err) != whose {
			t.Errorf("%s: making: %v", name, err)
		}
		// uninstalling takes our files, when they are all there is of ours
		said := ""
		err := engine.Run(context.Background(), RemoveSteps("test", h), func(e engine.Event) {
			if e.Step == "remove" && e.Msg != nil {
				said = e.Msg.Key
			}
		})
		if err == nil && said != "done.remove_nothing" {
			t.Errorf("%s: it says %q", name, said)
		}
		if left := codeOf(err) == whose; left != (x.st.NodeID != "") {
			t.Errorf("%s: uninstalling: %v", name, err)
		}
		if b, _ := os.ReadFile(asked); strings.Contains(string(b), "rm ") || strings.Contains(string(b), "stop") {
			t.Errorf("%s: it was touched:\n%s", name, b)
		}
	}
}

// Installed with sudo, or by a colleague on the same server: it is not «not installed».
func TestSomebodyElsesTabularia(t *testing.T) {
	none := Home(filepath.Join(t.TempDir(), "test"))
	for want, script := range map[string]string{
		"installed_by_other": node("abc", "18080"),
		"":                   `inspect) echo '[{"Id":"def","State":{"Running":true}}]';; `, // a kind of their own
	} {
		pretend(t, by(goodInfo, script))
		if s, err := StatusOf(t.Context(), "test", none); s.Phase != Absent || codeOf(err) != want {
			t.Errorf("%s %v, want %q", s.Phase, err, want)
		}
		_, _, err := ours(t.Context(), "test", none)
		if codeOf(err) != cmp.Or(want, "not_installed") {
			t.Errorf("stop, start, uninstall: %v", err)
		}
		for _, c := range Checks(t.Context(), opts(), none) {
			if c.ID == "cluster" && c.Problem.Code != cmp.Or(want, "cluster_not_ours") {
				t.Errorf("the checks: %+v", c.Problem)
			}
		}
	}
}

// up is a node that has been running for that long.
func up(since time.Duration) string {
	return `inspect) echo '[{"Id":"abc","State":{"Running":true,"StartedAt":"` + time.Now().Add(-since).Format(time.RFC3339) + `"}}]';; `
}

// After a restart Kubernetes itself does not answer for a while: that is no reason to call
// the installation half made, with «Uninstall» under it. Nor is it on its way for ever.
func TestTabulariaDoesNotAnswer(t *testing.T) {
	was := moment
	t.Cleanup(func() { moment = was })
	moment = 10 * time.Millisecond
	empty := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(r.URL.Path, "/secrets") { // where Helm keeps its releases
			w.Write([]byte(`{"kind":"SecretList","apiVersion":"v1","metadata":{},"items":[]}`))
			return
		}
		w.Write([]byte(`{"major":"1","minor":"37"}`))
	}))
	defer empty.Close()
	for name, x := range map[string]struct {
		st    State
		since time.Duration
		api   string
		want  Phase
	}{
		"the computer was just restarted":   {State{NodeID: "abc"}, time.Minute, "https://127.0.0.1:7", Waking},
		"half an hour later":                {State{NodeID: "abc"}, 30 * time.Minute, "https://127.0.0.1:7", Silent},
		"Tabularia was never there":         {State{NodeID: "abc", Open: true}, time.Minute, "https://127.0.0.1:7", Partial},
		"nor is it, and Kubernetes says so": {State{NodeID: "abc"}, time.Minute, empty.URL, Partial},
	} {
		pretend(t, by(goodInfo, up(x.since)))
		h := remember(t, x.st)
		h.writeRaw("kubeconfig", []byte(strings.Replace(someKubeconfig, "https://127.0.0.1:7", x.api, 1)))
		if s, err := StatusOf(t.Context(), "test", h); err != nil || s.Phase != x.want {
			t.Errorf("%s: %s %v, want %s", name, s.Phase, err, x.want)
		}
	}
}

// Busy after an hour of work it is given more time, before it is said not to answer.
func TestTabulariaTakesItsTime(t *testing.T) {
	was := moment
	t.Cleanup(func() { moment = was })
	moment = 400 * time.Millisecond
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			time.Sleep(600 * time.Millisecond)
		}
	}))
	defer srv.Close()
	h := remember(t, State{NodeID: "abc"})
	st, _ := h.State()
	st.Port = srv.Listener.Addr().(*net.TCPAddr).Port
	h.write("state.json", st)
	for since, want := range map[time.Duration]Phase{time.Hour: Running, time.Minute: Waking} {
		pretend(t, by(goodInfo, up(since)))
		if s, err := StatusOf(t.Context(), "test", h); err != nil || s.Phase != want {
			t.Errorf("up since %v: %s %v, want %s", since, s.Phase, err, want)
		}
	}
}

func TestAClusterThatIsGone(t *testing.T) {
	pretend(t, by(goodInfo, noNode))
	h := remember(t, State{NodeID: "abc", Backup: "x"})
	st, _ := h.State()
	st.Version = "1.0.0"
	h.write("state.json", st)
	keys, _ := h.Keys()

	s, err := StatusOf(context.Background(), "test", h)
	if err != nil || s.Phase != Gone || s.Upgrade != "" {
		t.Fatalf("%+v %v", s, err)
	}
	for _, c := range Checks(context.Background(), opts(), h) {
		if c.ID == "version" {
			t.Errorf("the version of nothing is in the way: %+v", c.Problem)
		}
	}
	if !Lost(t.Context(), "test", h) || Lost(t.Context(), "test", remember(t, State{})) {
		t.Error("lost is what was there")
	}
	// going on, as they would after a stop half way, would begin a new one in silence
	for name, steps := range map[string][]engine.Step{"start": StartSteps("test", h), "stop": StopSteps("test", h)} {
		if err := engine.Run(t.Context(), steps, func(engine.Event) {}); codeOf(err) != "cluster_gone" {
			t.Errorf("%s: %v", name, err)
		}
	}
	o := opts()
	o.Upgrade = true
	found := false
	for _, c := range Checks(context.Background(), o, h) {
		found = found || c.Problem != nil && c.Problem.Code == "cluster_gone"
	}
	if !found {
		t.Error("there is nothing to upgrade, and it was not said")
	}
	if err := keysStep(t, opts(), h); err != nil {
		t.Fatal(err)
	}
	st, _ = h.State()
	if k, _ := h.Keys(); st.Version != Version || *k != *keys || st.Backup != "x" {
		t.Errorf("the next one begins badly: %+v", st)
	}
}

func TestDockerStoppedLater(t *testing.T) {
	pretend(t, `echo "Cannot connect to the Docker daemon" >&2; exit 1`)
	s, err := StatusOf(context.Background(), "test", remember(t, State{NodeID: "abc"}))
	if s.Phase != Unknown || codeOf(err) != "docker_stopped" {
		t.Errorf("%+v %v", s, err)
	}
	pretend(t, `echo "permission denied" >&2; exit 1`)
	if _, err := StatusOf(context.Background(), "test", remember(t, State{NodeID: "abc"})); codeOf(err) != "docker_permission" {
		t.Errorf("%v", err)
	}
}

// What was needed to make an installation is only worth knowing when it goes on.
func TestGoingOnNeedsLess(t *testing.T) {
	for id, want := range map[string]Level{"abc": Warning, "": Blocked} {
		pretend(t, by(strings.Replace(goodInfo, `"NCPU":8`, `"NCPU":1`, 1), node("abc", "18080")))
		for _, c := range Checks(context.Background(), opts(), remember(t, State{NodeID: id})) {
			if c.ID == "cpu" && c.Level != want {
				t.Errorf("%q: %s is %s", id, c.ID, c.Level)
			}
		}
	}
}

// The network and the disk of a computer with Docker Desktop are seen from the wrong side:
// they are worth knowing, and never in the way.
func TestWhatOnlyWarns(t *testing.T) {
	was := http.DefaultClient.Transport
	t.Cleanup(func() { http.DefaultClient.Transport = was })
	http.DefaultClient.Transport = noWay{}
	asked := func(info string) map[string]Check {
		pretend(t, by(strings.Replace(goodInfo, `"OSType"`, info+`,"OSType"`, 1), noNode))
		got := map[string]Check{}
		for _, c := range Checks(context.Background(), opts(), Home(filepath.Join(t.TempDir(), "test"))) {
			got[c.ID] = c
		}
		return got
	}
	if c := asked(`"x":1`)["network"]; c.Level != Warning || c.Problem.Code != "no_network" {
		t.Errorf("%+v", c)
	}
	const desktop = `"OperatingSystem":"Docker Desktop"`
	if c := asked(desktop)["disk"]; c.Level != Fine && c.Level != Warning {
		t.Errorf("the disk of Docker Desktop: %+v", c)
	}
	if dir, worst := (dockerInfo{OperatingSystem: "Docker Desktop", DockerRootDir: "/var/lib/docker"}).disk(); worst != Warning || dir == "/var/lib/docker" {
		t.Errorf("a folder of the virtual machine: %s, at worst %s", dir, worst)
	}
	// the second MemTotal is the one that counts
	for mib, want := range map[int]string{3500: "no_memory", 3700: "little_memory_desktop", 7600: ""} {
		c := asked(fmt.Sprintf(`"MemTotal":%d,`, mib<<20) + desktop)["memory"]
		got := ""
		if c.Problem != nil {
			got = c.Problem.Code
		}
		if got != want || (c.Level == Blocked) != (want == "no_memory") {
			t.Errorf("Docker Desktop with %d MiB: %s %q", mib, c.Level, got)
		}
	}
}

type noWay struct{}

func (noWay) RoundTrip(*http.Request) (*http.Response, error) { return nil, errors.New("i/o timeout") }

func TestTwoInstallers(t *testing.T) {
	h := remember(t, State{})
	left := filepath.Join(string(h), ".new-123")
	os.WriteFile(left, []byte("keys"), 0o600)
	begun, over := make(chan struct{}), make(chan struct{})
	first := make(chan error, 1)
	go func() {
		first <- Run(context.Background(), h, []engine.Step{{ID: "a", Do: func(context.Context, *engine.Reporter) (engine.Msg, error) {
			close(begun)
			<-over
			return engine.M("x"), nil
		}}}, func(engine.Event) {})
	}()
	<-begun
	if _, err := os.Stat(left); err == nil {
		t.Error("the keys of a killed installer were left around")
	}
	did, kinds := false, ""
	second := []engine.Step{{ID: "a", Ready: func(context.Context) (engine.Msg, bool) { did = true; return engine.Msg{}, true },
		Do: func(context.Context, *engine.Reporter) (engine.Msg, error) { did = true; return engine.Msg{}, nil }}}
	err := Run(context.Background(), h, second, func(e engine.Event) { kinds += string(e.Kind) + " " })
	if codeOf(err) != "busy_installer" || did || kinds != "plan start failed finish " {
		t.Errorf("%v, worked: %v, told: %s", err, did, kinds)
	}
	close(over)
	if err := <-first; err != nil {
		t.Error(err)
	}
	if err := Run(context.Background(), h, second, func(engine.Event) {}); err != nil || !did {
		t.Errorf("once the first is over: %v", err)
	}
	if err := engine.Run(context.Background(), RemoveSteps("test", h), func(engine.Event) {}); err == nil {
		free, err := h.lock()
		if err != nil {
			t.Fatal(err)
		}
		if free(); len(must(os.ReadDir(filepath.Dir(string(h))))) != 0 {
			t.Error("uninstalled, and something is left")
		}
	}
}

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

const someKubeconfig = `{"apiVersion":"v1","kind":"Config","current-context":"a","contexts":[{"name":"a","context":{"cluster":"a","user":"a"}}],"clusters":[{"name":"a","cluster":{"server":"https://127.0.0.1:7"}}],"users":[{"name":"a","user":{}}]}`

func TestHelmGoesNowhereElse(t *testing.T) {
	t.Setenv("HELM_KUBEAPISERVER", "https://work.example.com:6443")
	t.Setenv("HELM_KUBETOKEN", "theirs")
	h := Home(t.TempDir())
	h.writeRaw("kubeconfig", []byte(someKubeconfig))
	c, err := h.helmCluster().ToRESTConfig()
	if err != nil {
		t.Fatal(err)
	}
	if c.Host != "https://127.0.0.1:7" || c.BearerToken != "" {
		t.Errorf("Helm would go to %s", c.Host)
	}
}

func TestAPortTakenOnTheOtherLocalhost(t *testing.T) {
	l, err := net.Listen("tcp", "[::1]:0")
	if err != nil {
		t.Skip("no IPv6 here")
	}
	defer l.Close()
	if portFree(l.Addr().(*net.TCPAddr).Port) {
		t.Error("the browser would open the other program")
	}
}

func TestPasswordsTabulariaRefuses(t *testing.T) {
	for p, want := range map[string]string{
		"": "", "a good one, long enough": "", strings.Repeat("a", 72): "",
		"short": "short_password", strings.Repeat("a", 73): "long_password", strings.Repeat("è", 40): "long_password",
		"Administrator": "known_password", " change-me-2026 ": "known_password",
	} {
		got := ""
		if x := PasswordProblem(p); x != nil {
			got = x.Code
		}
		if got != want {
			t.Errorf("%q: %q, want %q", p, got, want)
		}
	}
}

func TestAnswersAreRemembered(t *testing.T) {
	pretend(t, by(goodInfo, noNode))
	h := Home(t.TempDir())
	o := opts()
	o.Password, o.Samples, o.Lang = "chosen by a person", "small", "it"
	if err := keysStep(t, o, h); err != nil {
		t.Fatal(err)
	}
	if got := Remembered(Options{Name: "test"}, h); !reflect.DeepEqual(got, o) {
		t.Errorf("%+v", got)
	}
	if got := Remembered(Options{Name: "test", Port: 9000, Email: "bob@example.com"}, h); got.Port != 9000 || got.Email != "bob@example.com" {
		t.Errorf("what is said now counts more: %+v", got)
	}
	// changed their mind: an empty password is one to make
	o.Password = ""
	keysStep(t, o, h)
	if k, _ := h.Keys(); !k.AdminMade || k.AdminPassword == "chosen by a person" {
		t.Error("the old password stayed")
	}
	if got := Remembered(Options{Name: "test"}, h); got.Password != "" {
		t.Error("a password made here was taken for one that was chosen")
	}
}

func TestABrokenState(t *testing.T) {
	h := Home(t.TempDir())
	h.writeRaw("state.json", []byte("{"))
	if _, err := h.State(); codeOf(err) != "state_broken" {
		t.Error(err)
	}
}

// Files that are there and cannot be opened are not lost: nobody should be told to make
// everything again.
func TestFilesThatCannotBeOpened(t *testing.T) {
	var h Home
	for _, f := range []string{"state.json", "keys.json", "values.yaml"} {
		h = remember(t, State{NodeID: "abc"})
		h.writeRaw("values.yaml", []byte("secrets: {}\n"))
		if f == "values.yaml" { // where the keys are looked for next
			os.Remove(h.KeysFile())
		}
		os.Chmod(h.file(f), 0)
		_, no := h.State()
		_, err := h.Keys()
		if codeOf(cmp.Or(no, err)) != "file_closed" && runtime.GOOS != "windows" && os.Getuid() != 0 {
			t.Errorf("%s of somebody else: %v, %v", f, no, err)
		}
	}
	os.Remove(h.ValuesFile())
	os.Mkdir(h.ValuesFile(), 0o700) // there, and no way to read it
	if _, err := h.Keys(); codeOf(err) != "file_busy" {
		t.Errorf("%v", err)
	}
}

// An antivirus or an indexer opens a new file for a moment, and Windows then refuses.
func TestAFileBusyForAMoment(t *testing.T) {
	tries := 0
	if err := unlessBusy(func() error {
		if tries++; tries < 3 {
			return errors.New("the process cannot access the file")
		}
		return nil
	}); err != nil || tries != 3 {
		t.Errorf("%v after %d", err, tries)
	}
	tries = 0
	if unlessBusy(func() error { tries++; return fs.ErrNotExist }); tries != 1 {
		t.Error("a file that is not there was waited for")
	}
}

// Docker brings the node back by itself, but not after «Stop», and a Docker that refuses to
// be told is no reason to stop.
func TestTheNodeComesBackUnlessStopped(t *testing.T) {
	for name, refuses := range map[string]string{"told": "", "refused": "exit 1"} {
		asked := pretend(t, by(goodInfo, `start) :;; `, `update) `+refuses+`;; `))
		h := remember(t, State{NodeID: "abc"})
		h.writeRaw("kubeconfig", []byte(someKubeconfig))
		if err := wake(t.Context(), "test", &container{ID: "abc"}, h); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		if b, _ := os.ReadFile(asked); !strings.Contains(string(b), "update --restart unless-stopped abc\nstart abc\n") {
			t.Errorf("%s:\n%s", name, b)
		}
	}
}

// On a machine with 4 GB what runs in the node has some 600 threads, and ClickHouse wants more.
func TestTheNodeHasRoomForThreads(t *testing.T) {
	asked := pretend(t, by(goodInfo, `update|exec) :;; `))
	h := remember(t, State{NodeID: "abc"})
	h.writeRaw("kubeconfig", []byte(someKubeconfig))
	node := &container{ID: "abc"}
	node.State.Running = true
	if err := wake(t.Context(), "test", node, h); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(asked)
	for _, want := range []string{"update --pids-limit -1 abc\n", "exec abc sh -c", "DefaultTasksMax=infinity", "systemctl daemon-reload"} {
		if !strings.Contains(string(b), want) {
			t.Errorf("%q is not there:\n%s", want, b)
		}
	}
}

// After a restart the port may be somebody else's. Choosing another is not a way out: the
// node was made with that one.
func TestTheirPortIsTakenAtTheStart(t *testing.T) {
	const off = `inspect) echo '[{"Id":"abc","State":{"Running":false}}]';; update) :;; `
	for name, said := range map[string]string{
		"a program":       "Bind for 127.0.0.1:18080 failed: port is already allocated",
		"kept by Windows": "listen tcp 127.0.0.1:16443: bind: An attempt was made to access a socket in a way forbidden by its access permissions.",
	} {
		pretend(t, by(goodInfo, off, `start) echo "`+said+`" >&2; exit 1;; `))
		err := engine.Run(t.Context(), StartSteps("test", remember(t, State{NodeID: "abc"})), func(engine.Event) {})
		if codeOf(err) != "port_busy" || !strings.Contains(engine.AsProblem(err).Detail, said) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// Going on with one that is there cannot change the port either; before there is a cluster
// another one is the way.
func TestThePortCanBeChangedOrNot(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	o := opts()
	o.Port = l.Addr().(*net.TCPAddr).Port
	for want, x := range map[string]struct {
		st   State
		node string
	}{
		"port_busy":  {State{NodeID: "abc"}, `inspect) echo '[{"Id":"abc","State":{"Running":false}}]';; `},
		"port_taken": {State{}, noNode},
	} {
		pretend(t, by(goodInfo, x.node))
		for _, c := range Checks(t.Context(), o, remember(t, x.st)) {
			if c.ID == "port" && (c.Problem == nil || c.Problem.Code != want) {
				t.Errorf("%+v, want %s", c.Problem, want)
			}
		}
	}
}

// Two gigabytes of images: the one of the node goes with it, unless it was there before.
func TestTheImageOfTheNode(t *testing.T) {
	for name, theirs := range map[string]bool{"downloaded for this": false, "there before": true} {
		// a Docker with a cluster that somebody made while the image arrived: ours is not to be
		dir := t.TempDir()
		if theirs {
			os.WriteFile(filepath.Join(dir, "image"), nil, 0o600)
		}
		was := `image) [ -f "` + dir + `/image" ] || { echo "No such image: x" >&2; exit 1; }; [ "$2" = inspect ] || rm "` + dir + `/image";; pull) touch "` + dir + `/image" "` + dir + `/node";; context) echo npipe:////./pipe/x;; `
		h := remember(t, State{})
		if theirs {
			was = strings.Replace(was, "exit 1; }; ", `exit 1; }; [ "$2" = inspect ] && touch "`+dir+`/node"; `, 1)
		}
		asked := pretend(t, by(was, `inspect) [ -f "`+dir+`/node" ] || { echo "No such container" >&2; exit 1; }; echo '[{"Id":"theirs"}]';; `, goodInfo))
		if err := makeCluster(t.Context(), opts(), h, silent()); codeOf(err) != "cluster_not_ours" {
			t.Errorf("%s: %v", name, err)
		}
		if b, _ := os.ReadFile(asked); strings.Contains(string(b), "rm ") || strings.Contains(string(b), "run ") {
			t.Errorf("%s: the cluster of somebody else was touched:\n%s", name, b)
		}
		st, _ := h.State()
		if st.Making != 0 || (st.Base == "") != theirs {
			t.Errorf("%s: %+v", name, st)
		}

		// and of an installation that came to its end
		st.NodeID = "abc"
		asked = pretend(t, by(goodInfo, node("abc", "18080"), `ps) :;; rm) :;; `))
		if err := engine.Run(t.Context(), RemoveSteps("test", remember(t, *st)), func(engine.Event) {}); err != nil {
			t.Fatal(err)
		}
		if b, _ := os.ReadFile(asked); strings.Contains(string(b), "image rm kindest/node:") == theirs {
			t.Errorf("%s:\n%s", name, b)
		}
	}
}

// An image that did not come is not ours: the person may take it by themselves later.
func TestTheImageThatDidNotCome(t *testing.T) {
	was := between
	between = time.Millisecond
	t.Cleanup(func() { between = was })
	pretend(t, by(`image) echo "No such image: x" >&2; exit 1;; pull) echo "x509: no" >&2; exit 1;; context) echo npipe:////./pipe/x;; `, noNode, goodInfo))
	h := remember(t, State{})
	if err := makeCluster(t.Context(), opts(), h, silent()); err == nil {
		t.Fatal("it was made")
	}
	if st, _ := h.State(); st.Base != "" || st.Making != 0 {
		t.Errorf("%+v", st)
	}
}

// A cluster of the person's that lost its first node: kind would delete the others.
func TestAClusterWithoutItsFirstNode(t *testing.T) {
	asked := pretend(t, by(goodInfo, noNode, `ps) echo test-worker;; image) :;; rm) :;; `))
	h := remember(t, State{})
	if err := makeCluster(t.Context(), opts(), h, silent()); codeOf(err) != "cluster_not_ours" {
		t.Error(err)
	}
	if b, _ := os.ReadFile(asked); strings.Contains(string(b), "rm ") || strings.Contains(string(b), "run ") {
		t.Errorf("it was touched:\n%s", b)
	}
}

// Uninstalling takes what the installer wrote, by name: the rest of the folder is the person's.
func TestWhatElseIsInTheFolder(t *testing.T) {
	pretend(t, by(goodInfo, node("abc", "18080"), `ps|rm) :;; `))
	h := remember(t, State{NodeID: "abc"})
	ours := []string{"backups/1.5.4-20270101-101010.dump", "backups/keys-20270101-101010.json", "backups/.new-1", "cache/discovery/x.json", "cache/http/x"}
	theirs := []string{"backups/all.tabularia", "backups/photos.zip", "backups/accounting.dump", "backups/keys-mine.json", "backups/.new-mine", "cache/mine.txt", "notes.txt"}
	for _, f := range append(ours, theirs...) {
		if err := errors.Join(os.MkdirAll(filepath.Dir(h.file(f)), 0o700), os.WriteFile(h.file(f), nil, 0o600)); err != nil {
			t.Fatal(err)
		}
	}
	if err := Run(t.Context(), h, RemoveSteps("test", h), func(engine.Event) {}); err != nil {
		t.Fatal(err)
	}
	for _, f := range ours {
		if _, err := os.Stat(h.file(f)); err == nil {
			t.Errorf("%s was left", f)
		}
	}
	for _, f := range theirs {
		if _, err := os.Stat(h.file(f)); err != nil {
			t.Errorf("%s went away", f)
		}
	}
	if _, err := os.Stat(h.file("state.json")); err == nil {
		t.Error("the installation is still there")
	}
}

// Docker can refuse to delete a node, or say so while it does: it is asked again, and what
// counts is whether the node is there. The state stays until all the rest is gone.
func TestANodeThatDoesNotGoAtOnce(t *testing.T) {
	run := func(refusals int, patience time.Duration) (Home, string, error) {
		mark := filepath.Join(t.TempDir(), "tries")
		there := node("abc", "18080")
		asked := pretend(t, `n=$(cat '`+mark+`' 2>/dev/null || echo 0)
gone() { [ "$n" -gt `+fmt.Sprint(refusals)+` ]; }
`+by(goodInfo, `ps) :;; `, `rm) n=$((n+1)); echo $n >'`+mark+`'; if gone; then exit 0; fi; echo "removal of container abc is already in progress" >&2; exit 1;; `,
			strings.Replace(there, "inspect) ", `inspect) if gone; then echo "Error: No such container: x" >&2; exit 1; fi; `, 1)))
		stubborn = patience
		h := remember(t, State{NodeID: "abc"})
		os.WriteFile(h.file("kubeconfig.lock"), nil, 0o600) // of a program that was killed
		return h, asked, Run(t.Context(), h, RemoveSteps("test", h), func(engine.Event) {})
	}
	h, asked, err := run(2, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(must(os.ReadFile(asked))), "rm --force --volumes abc"); n != 3 {
		t.Errorf("asked %d times", n)
	}
	if _, err := os.Stat(string(h)); err == nil {
		t.Error("its folder is still there")
	}
	h, _, err = run(1000, 50*time.Millisecond)
	if p := engine.AsProblem(err); p.Code != "remove_refused" || !strings.Contains(p.Detail, "already in progress") {
		t.Errorf("%+v", p)
	}
	if _, err := os.Stat(h.file("state.json")); err != nil {
		t.Error("nothing is left to try again with")
	}
}

// Uninstalling takes the copy that was left half written, and no other.
func TestTheCopyLeftHalfWritten(t *testing.T) {
	pretend(t, by(goodInfo, noNode, `ps|rm) :;; `))
	t.Setenv("TABULARIA_INSTALLER_HOME", t.TempDir())
	h := remember(t, State{NodeID: "0123456789abcdef"})
	dir, err := CopiesDir()
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{".new-test.0123456789ab.77", ".new-test.fedcba987654.77", "x.tabularia"} {
		if err := errors.Join(os.MkdirAll(dir, 0o700), os.WriteFile(filepath.Join(dir, f), nil, 0o600)); err != nil {
			t.Fatal(err)
		}
	}
	if err := Run(t.Context(), h, RemoveSteps("test", h), func(engine.Event) {}); err != nil {
		t.Fatal(err)
	}
	left, _ := os.ReadDir(dir)
	if len(left) != 2 || left[0].Name() != ".new-test.fedcba987654.77" || left[1].Name() != "x.tabularia" {
		t.Errorf("%v", left)
	}
}

// Two computers save in one folder of the network, both with the name everybody is given.
func TestTheCopySomebodyElseIsMaking(t *testing.T) {
	up := t.TempDir()
	dir, near := filepath.Join(up, "a[bc]"), filepath.Join(up, "ab")
	st := &State{Name: "test", NodeID: "0123456789abcdef"}
	files := map[string]bool{ // whether it stays
		filepath.Join(dir, ".new-test.0123456789ab.77"):  false,
		filepath.Join(dir, ".new-test.fedcba987654.77"):  true,
		filepath.Join(dir, ".new-test2.0123456789ab.77"): true,
		filepath.Join(near, ".new-test.0123456789ab.77"): true,
	}
	for f := range files {
		if err := errors.Join(os.MkdirAll(filepath.Dir(f), 0o700), os.WriteFile(f, nil, 0o600)); err != nil {
			t.Fatal(err)
		}
	}
	if err := takeAway(dir, st.unfinished()); err != nil {
		t.Fatal(err)
	}
	for f, stays := range files {
		if _, err := os.Stat(f); (err == nil) != stays {
			t.Errorf("%s: %v", f, err)
		}
	}
	if err := takeAway(filepath.Join(up, "none"), "*"); err != nil {
		t.Error(err)
	}
}

// Kubernetes says nothing of why it does not start: Docker knows.
func TestWhyTheClusterDidNotStart(t *testing.T) {
	const fails = `inspect) [ "$2" = --type=image ] || { echo "No such container" >&2; exit 1; };; image|network|ps|rm) :;; run) echo "the kubelet is not running" >&2; exit 1;; `
	info := func(cgroup string) string {
		return strings.Replace(goodInfo, `"OSType"`, `"CgroupVersion":"`+cgroup+`","OSType"`, 1)
	}
	for want, script := range map[string]string{
		"old_linux":      by(info("1"), fails),
		"cluster_failed": by(info("2"), fails),
		"docker_stopped": `[ -f "$0.off" ] && { echo "Cannot connect to the Docker daemon" >&2; exit 1; }; [ "$1" = run ] && touch "$0.off"` + "\n" + by(info("2"), fails),
	} {
		pretend(t, script)
		err := makeCluster(t.Context(), opts(), remember(t, State{}), engine.NewReporter("x", func(engine.Event) {}))
		if codeOf(err) != want {
			t.Errorf("%v, want %s", err, want)
		}
	}
}

// «Stop here» while Docker is making the node: there is nothing to delete yet, and kind, which
// deletes what it could not finish, may not be listened to either. Nothing is left.
func TestStoppedWhileTheNodeIsMade(t *testing.T) {
	asked := pretend(t, `cd "${0%/*}"
case "$1" in
ps) [ -f begun ] && touch looked
  [ -f node ] && { [ -f busy ] || { touch busy; exit 1; }; echo test-control-plane; }; exit 0;;
rm) rm -f node;;
run) touch begun; while [ ! -f looked ]; do sleep .02; done; touch node; exit 1;;
image|network) :;;
inspect) [ "$2" = --type=image ] || [ -f node ] || { echo "No such container" >&2; exit 1; }; echo '[{"Id":"abc"}]';;
`+strings.TrimPrefix(by(goodInfo), `case "$1" in `))
	dir := filepath.Dir(asked)
	ctx, stop := context.WithCancel(t.Context())
	go func() {
		for {
			if _, err := os.Stat(filepath.Join(dir, "begun")); err == nil {
				stop()
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
	}()
	h := remember(t, State{})
	if err := makeCluster(ctx, opts(), h, engine.NewReporter("x", func(engine.Event) {})); !errors.Is(err, context.Canceled) {
		t.Error(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "node")); err == nil {
		t.Error("half a cluster was left")
	}
	if st, _ := h.State(); st.Making != 0 {
		t.Error("and it is still said to be ours")
	}
}

// Docker closed half way: said in a minute, and not after the quarter of an hour that is
// given to a slow start.
func TestTheClusterGoesSilent(t *testing.T) {
	was := patience
	t.Cleanup(func() { patience = was })
	patience = 2
	k := &clients{Interface: fake.NewClientset()}
	k.Interface.(*fake.Clientset).PrependReactor("*", "*", func(kubetesting.Action) (bool, kuberuntime.Object, error) {
		return true, nil, errors.New("connection refused")
	})
	r := engine.NewReporter("x", func(engine.Event) {})

	pretend(t, `echo "Cannot connect to the Docker daemon" >&2; exit 1`)
	if err := k.waitFor(t.Context(), "a", "app=x", time.Minute, func(int, int, []string) {}); codeOf(err) != "docker_stopped" {
		t.Errorf("the services: %v", err)
	}
	if err := k.watchSamples(t.Context(), r); codeOf(err) != "docker_stopped" {
		t.Errorf("the sample data: %v", err)
	}
	pretend(t, by(goodInfo))
	if err := k.watchSamples(t.Context(), r); codeOf(err) != "cluster_failed" {
		t.Errorf("Docker is there: %v", err)
	}
}

func TestWhatKindSays(t *testing.T) {
	for said, want := range map[string]string{
		"Error: Bind for 127.0.0.1:8080 failed: port is already allocated":                                                      "port_taken",
		"ports are not available: exposing port TCP 127.0.0.1:8080 -> 0.0.0.0:0":                                                "port_taken",
		"listen tcp 127.0.0.1:8080: bind: An attempt was made to access a socket in a way forbidden by its access permissions.": "port_taken",
		"write /var/lib/docker/x: no space left on device":                                                                      "disk_full",
		"exit status 1": "cluster_failed",
	} {
		p := kindProblem(&kindexec.RunError{Command: []string{"docker", "run"}, Output: []byte(said), Inner: errors.New("exit status 125")}, 8080)
		if p.Code != want || !strings.Contains(p.Detail, said) {
			t.Errorf("%s: %+v", said, p)
		}
	}
}

// Trying again must not stop at once on what the time before gave up on.
func TestPodsThatGaveUp(t *testing.T) {
	pod := func(name, why string, again int32) *corev1.Pod {
		return &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "a", Labels: map[string]string{"app": "x"}},
			Status: corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{{Name: "c", RestartCount: again, State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: why}}}}}}
	}
	late := pod("late", "", 0)
	late.Status = corev1.PodStatus{Conditions: []corev1.PodCondition{{Type: corev1.PodScheduled, Status: corev1.ConditionFalse,
		Reason: corev1.PodReasonUnschedulable, LastTransitionTime: metav1.NewTime(time.Now().Add(-time.Hour))}}}
	k := &clients{Interface: fake.NewClientset(pod("pull", "ImagePullBackOff", 0), pod("crash", "CrashLoopBackOff", 9),
		pod("early", "CrashLoopBackOff", 1), pod("fine", "ContainerCreating", 0), late)}
	ctx := context.Background()
	if k.stuck(ctx, "a", "app=x") == nil {
		t.Fatal("they are stuck")
	}
	for _, what := range []string{"crash", "late"} { // the name is for who reads the details, not for the title
		if p := k.gaveUp(ctx, must(k.CoreV1().Pods("a").Get(ctx, what, metav1.GetOptions{}))); p == nil || !strings.HasPrefix(p.Detail, what+": ") {
			t.Errorf("%s is not named: %+v", what, p)
		}
	}
	k.again(ctx, "a", "app=x")
	left := must(k.CoreV1().Pods("a").List(ctx, metav1.ListOptions{})).Items
	if len(left) != 2 || left[0].Name != "early" || left[1].Name != "fine" {
		t.Errorf("%d left", len(left))
	}
	if p := k.stuck(ctx, "a", "app=x"); p != nil {
		t.Error(p)
	}
}

func TestTheSizeThatIsThere(t *testing.T) {
	job := &batchv1.Job{}
	if scale(nil) != "" || scale(job) != "" {
		t.Error("no size")
	}
	for name, want := range map[string]string{"SAMPLES_SCALE": "medium", "SAMPLES_medium": "small"} { // the second is how it was called once
		job.Spec.Template.Spec.Containers = []corev1.Container{{Env: []corev1.EnvVar{{Name: name, Value: "medium"}}}}
		if scale(job) != want {
			t.Errorf("%s: %q", name, scale(job))
		}
	}
}
