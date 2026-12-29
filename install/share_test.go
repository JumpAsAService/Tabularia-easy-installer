package install

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/JumpAsAService/Tabularia-easy-installer/engine"
	"github.com/JumpAsAService/Tabularia-easy-installer/i18n"
)

// neighbour is a docker of ours that keeps the node of "test" and the container next to it.
type neighbour struct {
	t          *testing.T
	dir, asked string
}

func withNeighbour(t *testing.T, node string) *neighbour {
	was := moment
	t.Cleanup(func() { moment = was })
	moment = 10 * time.Millisecond // Kubernetes is not there
	dir := t.TempDir()
	n := &neighbour{t: t, dir: dir}
	n.node(node)
	n.asked = pretend(t, `cd '`+dir+`'
none() { echo "Error: No such container: $1" >&2; exit 1; }
case "$1 $4" in
"inspect test-control-plane") cat node 2>/dev/null || none "$4";;
"inspect test-network") cat network 2>/dev/null || none "$4";;
"info "*) echo '{"ServerVersion":"29.0","OSType":"linux"}';;
"context "*) echo npipe:////./pipe/x;;
"ps "*) echo test-control-plane;;
"rm "*) case "$*" in *net) rm network;; esac;;
"pull "*) touch image;;
"image "*) [ -f image ] || { echo "Error response from daemon: No such image: x" >&2; exit 1; }; [ "$2" = inspect ] || rm image;;
"stop "*) :;;
"cp "*) cat >given;;
"start "*)
  for p in $(cat busy 2>/dev/null); do case "$(tr '\0' ' ' <run)" in *"0.0.0.0:$p:8080"*)
    echo "Bind for 0.0.0.0:$p failed: port is already allocated" >&2; exit 125;; esac; done;;
"create "*)
  [ -f network ] && { echo 'Conflict. The container name "/test-network" is already in use' >&2; exit 125; }
  printf '%s\0' "$@" >run
  echo '[{"Id":"net","State":{"Running":false},"Config":{"Labels":{"`+shareLabel+`":"abc"}}}]' >network;;
"run "*)
  [ -f network ] && { echo 'Conflict. The container name "/test-network" is already in use' >&2; exit 125; }
  printf '%s\0' "$@" >run
  for p in $(cat busy 2>/dev/null); do case "$*" in *"0.0.0.0:$p:8080"*)
    echo '[{"Id":"net","State":{"Running":false},"Config":{"Labels":{"`+shareLabel+`":"abc"}}}]' >network # made, and not started
    echo "Bind for 0.0.0.0:$p failed: port is already allocated" >&2; exit 125;; esac; done;;
*) exit 1;;
esac
`)
	return n
}

func (n *neighbour) put(name, content string) {
	n.t.Helper()
	if err := os.WriteFile(filepath.Join(n.dir, name), []byte(content), 0o600); err != nil {
		n.t.Fatal(err)
	}
}

func (n *neighbour) node(state string) {
	n.put("node", `[{"Id":"abc","State":`+state+`,"NetworkSettings":{"Networks":{"its-network":{}}},"HostConfig":{"PortBindings":{"30080/tcp":[{"HostIp":"127.0.0.1","HostPort":"18080"}]}}}]`)
}

// ran gives the words of the last «docker run», and has the container there as they say.
func (n *neighbour) ran() []string {
	n.t.Helper()
	b, err := os.ReadFile(filepath.Join(n.dir, "run"))
	if err != nil {
		n.t.Fatal("no container was made")
	}
	os.Remove(filepath.Join(n.dir, "run"))
	words := strings.Split(strings.TrimSuffix(string(b), "\x00"), "\x00")
	after := func(flag string) string { return words[slices.Index(words, flag)+1] }
	labels := map[string]string{}
	for i, w := range words {
		if w == "--label" {
			key, value, _ := strings.Cut(words[i+1], "=")
			labels[key] = value
		}
	}
	port := strings.Split(after("--publish"), ":")
	is, _ := json.Marshal([]any{map[string]any{"Id": "net", "State": map[string]any{"Running": true},
		"Config":     map[string]any{"Image": words[slices.Index(words, "sh")-1], "Env": []string{"PATH=/bin", after("--env")}, "Labels": labels},
		"HostConfig": map[string]any{"PortBindings": map[string]any{"8080/tcp": []any{map[string]string{"HostIp": port[0], "HostPort": port[1]}}}}}})
	n.put("network", string(is))
	return words
}

func (n *neighbour) said() string {
	b, _ := os.ReadFile(n.asked)
	os.Remove(n.asked)
	return string(b)
}

const (
	awake  = `{"Running":true}`
	asleep = `{"Running":false}`
	theirs = `[{"Id":"other","State":{"Running":true},"Config":{"Image":"nginx"},"HostConfig":{"PortBindings":{"8080/tcp":[{"HostIp":"0.0.0.0","HostPort":"8081"}]}}}]`
)

// shareIt is the step alone: the one before it is of Kubernetes.
func shareIt(t *testing.T, h Home) (port int, err error) {
	t.Helper()
	return shareWith(t, h, nil)
}

func shareWith(t *testing.T, h Home, how *HTTPS) (port int, err error) {
	t.Helper()
	engine.Run(t.Context(), []engine.Step{{ID: StepShare, Do: func(ctx context.Context, r *engine.Reporter) (engine.Msg, error) {
		var https *HTTPS
		if https, err = h.settleHTTPS(how); err == nil {
			port, err = share(ctx, "test", h, https, r)
		}
		return engine.Msg{}, err
	}}}, func(engine.Event) {})
	return
}

func reachedAt(t *testing.T, ip string) {
	was := lan
	t.Cleanup(func() { lan = was })
	lan = func() string { return ip }
}

func TestTheColleaguesComeIn(t *testing.T) {
	n := withNeighbour(t, awake)
	h := remember(t, State{NodeID: "abc", Lang: "it"})
	reachedAt(t, "192.168.1.67")
	first := freeFrom(sharePort)
	n.put("busy", strconv.Itoa(first)) // in Docker's eyes only
	port, err := shareIt(t, h)
	if err != nil || port <= first {
		t.Fatalf("%d %v, after %d", port, err, first)
	}
	words := n.ran()
	run := strings.Join(words, " ")
	door, _ := assets.ReadFile("assets/door.yaml")
	image := imagesOf(string(door))[0]
	for _, want := range []string{"--name test-network ", "--label " + shareLabel + "=abc ", "--network its-network ", fmt.Sprintf("--publish 0.0.0.0:%d:8080 ", port),
		"--restart unless-stopped ", "--cap-drop ALL ", "--read-only ", "--security-opt no-new-privileges ", "--user 65534:65534 ", "--memory 128m ", " " + image + " sh -c "} {
		if !strings.Contains(run, want) {
			t.Errorf("without %q:\n%s", want, run)
		}
	}
	for _, not := range []string{"--volume", "--mount", "--privileged", " -v "} {
		if strings.Contains(run, not) {
			t.Errorf("with %q", not)
		}
	}
	w := i18n.Load("it")
	config := words[slices.IndexFunc(words, func(s string) bool { return strings.HasPrefix(s, "CADDYFILE=") })]
	for _, want := range []string{"reverse_proxy test-control-plane:30080", w.T("ui.page_asleep"), w.T("ui.page_outside"), `lang="it"`} {
		if !strings.Contains(config, want) {
			t.Errorf("the container does not know %q", want)
		}
	}

	// from now on that is the address, for whoever installed it too
	if st, _ := h.State(); st.Network != port || Address(t.Context(), "test", st) != fmt.Sprintf("http://192.168.1.67:%d", port) {
		t.Errorf("%+v, at %s", st, Address(t.Context(), "test", st))
	}
	if s, err := StatusOf(t.Context(), "test", h); err != nil || s.Shared == nil || s.URL != fmt.Sprintf("http://192.168.1.67:%d", port) {
		t.Errorf("%+v %v", s, err)
	}
	reachedAt(t, "") // out of every network, it is still there for this computer
	if s, _ := StatusOf(t.Context(), "test", h); s.Shared == nil || s.Shared.Port != port || s.Shared.URL != "" || s.URL != "http://localhost:18080" {
		t.Errorf("without a network: %+v", s)
	}

	// done again, nothing is
	n.said()
	if again, err := shareIt(t, h); err != nil || again != port {
		t.Errorf("again: %d %v", again, err)
	}
	if said := n.said(); strings.Contains(said, "run ") || strings.Contains(said, "rm ") {
		t.Errorf("it was made again:\n%s", said)
	}

	// closed and opened: the address the colleagues have is still good, even if a smaller one is free now
	n.put("busy", "")
	if err := engine.Run(t.Context(), UnshareSteps("test", h), func(engine.Event) {}); err != nil {
		t.Fatal(err)
	}
	if st, _ := h.State(); shared(t.Context(), "test") != nil || Address(t.Context(), "test", st) != "http://localhost:18080" {
		t.Error("still open")
	}
	if again, err := shareIt(t, h); err != nil || again != port {
		t.Errorf("another port: %d %v", again, err)
	}
	n.ran()
	if err := engine.Run(t.Context(), UnshareSteps("test", h), func(engine.Event) {}); err != nil {
		t.Fatal(err)
	}
	n.put("busy", strconv.Itoa(port))
	if _, err := shareIt(t, h); codeOf(err) != "share_port" {
		t.Errorf("their port is taken: %v", err)
	}
}

// Of a cluster made again, of an older image, in another language: it is made as it should
// be, on the same port.
func TestTheWayInIsPutRight(t *testing.T) {
	n := withNeighbour(t, awake)
	h := remember(t, State{NodeID: "abc", Network: 8099})
	if _, err := shareIt(t, h); err != nil {
		t.Fatal(err)
	}
	n.ran()
	was, _ := os.ReadFile(filepath.Join(n.dir, "network"))
	for what, change := range map[string][2]string{
		"another node": {`node":"abc"`, `node":"old"`}, "another image": {shareImage(), "caddy:2.0"},
		"other words": {"CADDYFILE=", "CADDYFILE=# "}, "stopped by hand": {`"Running":true`, `"Running":false`},
	} {
		n.put("network", strings.Replace(string(was), change[0], change[1], 1))
		if port, err := shareIt(t, h); err != nil || port != 8099 {
			t.Errorf("%s: %d %v", what, port, err)
		}
		n.ran()
	}
}

// The new version may come with another image, or other words: whoever was in stays in.
func TestTheUpgradeKeepsTheWayIn(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer srv.Close()
	n := withNeighbour(t, awake)
	h, o := remember(t, State{NodeID: "abc", Network: 8099}), opts()
	o.Port, _ = strconv.Atoi(srv.URL[strings.LastIndex(srv.URL, ":")+1:])
	o.Upgrade = true
	open := func() (end engine.Event) {
		t.Helper()
		all := Steps(o, h)
		last := all[slices.IndexFunc(all, func(s engine.Step) bool { return s.ID == StepOpen }):]
		last[0].Needs = nil
		if err := engine.Run(t.Context(), last, func(e engine.Event) {
			if e.Kind == engine.Finish || e.Kind == engine.Failed {
				end.Without = e.Without
				end.Problem = cmp.Or(end.Problem, e.Problem)
			}
		}); err != nil {
			t.Fatal(err)
		}
		return
	}
	if open(); strings.Contains(n.said(), "run ") {
		t.Error("nobody was in, and now they are")
	}
	if _, err := shareIt(t, h); err != nil {
		t.Fatal(err)
	}
	n.ran()
	was, _ := os.ReadFile(filepath.Join(n.dir, "network"))
	n.put("network", strings.Replace(string(was), shareImage(), "caddy:2.0", 1))
	open()
	if words := n.ran(); !slices.Contains(words, shareImage()) || !slices.Contains(words, "0.0.0.0:8099:8080") {
		t.Errorf("%q", words)
	}

	// their port was taken in the moment between the old one and the new one: Tabularia is
	// upgraded, and it is said that they are out
	n.put("network", strings.Replace(string(was), shareImage(), "caddy:2.0", 1))
	n.put("busy", "8099")
	if end := open(); !slices.Equal(end.Without, []string{StepShare}) || end.Problem == nil || end.Problem.Code != "share_closed" || !strings.Contains(end.Problem.Detail, "8099 failed") {
		t.Errorf("%+v", end)
	}
	if shared(t.Context(), "test") != nil {
		t.Error("they are in")
	}
}

// A container with that name that somebody else made is seen by nobody and touched by nobody.
func TestTheNameIsTaken(t *testing.T) {
	n := withNeighbour(t, awake)
	h := remember(t, State{NodeID: "abc", Network: 8081})
	n.put("network", theirs)
	if _, err := shareIt(t, h); codeOf(err) != "share_taken" {
		t.Errorf("%v", err)
	}
	if s, _ := StatusOf(t.Context(), "test", h); s.Shared != nil || s.URL != "http://localhost:18080" {
		t.Errorf("%+v", s)
	}
	for _, steps := range [][]engine.Step{UnshareSteps("test", h), RemoveSteps("test", h)} {
		if err := engine.Run(t.Context(), steps, func(engine.Event) {}); err != nil {
			t.Error(err)
		}
	}
	if said := n.said(); strings.Contains(said, "rm --force --volumes other") || strings.Contains(said, "run ") {
		t.Errorf("it was touched:\n%s", said)
	}
}

// Nobody comes in to what is not there or is stopped, and the reason says what to do.
func TestNothingToShare(t *testing.T) {
	for want, st := range map[string]State{"share_asleep": {NodeID: "abc"}, "not_finished": {NodeID: "abc", Making: 18080}} {
		n := withNeighbour(t, asleep)
		if err := engine.Run(t.Context(), ShareSteps("test", remember(t, st), nil), func(engine.Event) {}); codeOf(err) != want {
			t.Errorf("%v, want %s", err, want)
		}
		if strings.Contains(n.said(), "run ") {
			t.Error("a container was made")
		}
	}
	n := withNeighbour(t, awake)
	// with another version goes another door: the one that is there is left as it is
	older := remember(t, State{NodeID: "abc"})
	st, _ := older.State()
	for v, want := range map[string]bool{Version: false, "1.0.0": true} { // Kubernetes is not there to be asked
		st.Version = v
		older.write("state.json", st)
		if err := engine.Run(t.Context(), ShareSteps("test", older, nil)[:1], func(engine.Event) {}); (err == nil) != want {
			t.Errorf("%s: %v", v, err)
		}
	}
	os.Remove(filepath.Join(n.dir, "node"))
	for want, h := range map[string]Home{"cluster_gone": remember(t, State{NodeID: "abc"}), "not_installed": Home(filepath.Join(t.TempDir(), "test"))} {
		if err := engine.Run(t.Context(), ShareSteps("test", h, nil), func(engine.Event) {}); codeOf(err) != want {
			t.Errorf("%v, want %s", err, want)
		}
	}
}

// Stopping leaves it: the page it shows says that Tabularia is stopped. Uninstalling takes
// it away before anything else.
func TestTheWayInAtTheEnd(t *testing.T) {
	n := withNeighbour(t, awake)
	h := remember(t, State{NodeID: "abc"})
	if _, err := shareIt(t, h); err != nil {
		t.Fatal(err)
	}
	n.ran()
	n.said()
	engine.Run(t.Context(), StopSteps("test", h), func(engine.Event) {})
	if said := n.said(); strings.Contains(said, "rm ") || !strings.Contains(said, "update --restart unless-stopped abc") {
		t.Errorf("stopping took it away, or lets the node come back by itself:\n%s", said)
	}
	n.node(asleep)
	if s, _ := StatusOf(t.Context(), "test", h); s.Phase != Asleep || s.Shared == nil {
		t.Errorf("%+v", s)
	}
	if err := engine.Run(t.Context(), RemoveSteps("test", h), func(engine.Event) {}); err != nil {
		t.Fatal(err)
	}
	said := n.said()
	first, node := strings.Index(said, "rm --force --volumes net"), strings.Index(said, "rm --force --volumes abc")
	if first < 0 || node < first || !strings.Contains(said, "image rm "+shareImage()) {
		t.Errorf("%d %d:\n%s", first, node, said)
	}

	n = withNeighbour(t, awake) // of a person who had that image already
	n.put("image", "")
	h = remember(t, State{NodeID: "abc"})
	if _, err := shareIt(t, h); err != nil {
		t.Fatal(err)
	}
	n.ran()
	if err := engine.Run(t.Context(), RemoveSteps("test", h), func(engine.Event) {}); err != nil {
		t.Fatal(err)
	}
	if said := n.said(); strings.Contains(said, "image rm "+shareImage()) {
		t.Errorf("theirs was taken away:\n%s", said)
	}
}

// The container adds the address of who comes in, and the door has to believe it: without,
// the wrong passwords of one keep everybody out.
func TestTheDoorBelievesTheContainer(t *testing.T) {
	b, _ := assets.ReadFile("assets/door.yaml")
	for _, want := range []string{"trusted_proxies static private_ranges", `config: "3"`} {
		if !strings.Contains(string(b), want) {
			t.Errorf("without %s", want)
		}
	}
}

// The two pages are written inside the settings of the container: a word of theirs must not
// become one of those.
func TestThePagesOfTheContainer(t *testing.T) {
	for _, l := range i18n.Languages {
		w := i18n.Load(l)
		for _, k := range []string{"ui.page_asleep", "ui.page_outside"} {
			if s := w.T(k); strings.ContainsAny(s, "\"\\{}`<&\n") {
				t.Errorf("%s %s: %s", l, k, s)
			}
		}
		for _, https := range []bool{false, true} {
			s := shareConfig("test", l, https)
			if strings.Contains(s, "NODE") || strings.Contains(s, "LANGUAGE") || strings.Contains(s, "ASLEEP") || strings.Contains(s, "OUTSIDE") || https && strings.Contains(s, "#https") {
				t.Errorf("something was left to fill in:\n%s", s)
			}
			// the last: with one name for both, going back in clear nobody could sign in
			if in := regexp.MustCompile(`(?m)^\s*(tls /tls|http_redirect|header_down Set-Cookie "\^\(tab_token\|tab_share\)=" "\$\{1\}_https=")`).FindAllString(s, -1); len(in) != map[bool]int{true: 3}[https] {
				t.Errorf("https %v: %q", https, in)
			}
		}
	}
}

func TestTheAddressToGive(t *testing.T) {
	for ip, want := range map[string]bool{"192.168.1.67": true, "10.0.0.12": true, "100.100.4.2": true, "93.184.216.34": false, "127.0.0.1": false} {
		if letsIn(netip.MustParseAddr(ip)) != want {
			t.Errorf("%s: %v", ip, !want)
		}
	}
	ip := lan()
	if ip == "" {
		t.Skip("in no network")
	}
	if strings.HasPrefix(ip, "127.") || strings.Contains(ip, ":") {
		t.Errorf("%s is of nobody else", ip)
	}
}
