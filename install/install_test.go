package install

import (
	"cmp"
	"context"
	"encoding/base64"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"

	"helm.sh/helm/v4/pkg/chart"
	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/yaml"

	"github.com/JumpAsAService/Tabularia-easy-installer/engine"
)

func TestWhatOthersSay(t *testing.T) {
	for s, want := range map[string]int64{"512MiB": 512 << 20, "1.5GiB": 3 << 29, "0B": 0, "?": 0} {
		if got := bytesOf(s); got != want {
			t.Errorf("%s: %d, want %d", s, got, want)
		}
	}
	if got := plain(" • Preparing nodes 📦   ..."); got != "• Preparing nodes ..." {
		t.Errorf("%q", got)
	}
}

func opts() Options { return Options{Name: "test", Port: 18080, Email: "ada@example.com"} }

func TestTheGraphRuns(t *testing.T) {
	if err := engine.Validate(Steps(opts(), Home(t.TempDir()))); err != nil {
		t.Fatal(err)
	}
}

func TestTheReleasedChartTakesOurValues(t *testing.T) {
	v := values(opts(), NewKeys(""), "Europe/Rome", 0)
	m, err := render(v)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(m, "kind: Ingress\n") {
		t.Error("the door does the Ingress's work: none must be made")
	}
	// the door sends to these two by name and port
	for _, s := range []string{"name: tabularia-tabularia-gateway\n", "name: tabularia-tabularia-frontend\n"} {
		if !strings.Contains(m, "kind: Service\nmetadata:\n  "+s) {
			t.Errorf("no Service %s", s)
		}
	}
	// the Monitoring page has its history, and measures the database and the storage too
	if !strings.Contains(m, "name: tabularia-tabularia-metrics-store\n") || !strings.Contains(m, "namespace: "+depsNS+"\n") {
		t.Error("the Monitoring page would be empty, or without the services next to Tabularia")
	}
	refs, err := chartImages(v)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"backend", "frontend", "gateway", "gateway-go"}
	for i, w := range want {
		want[i] = "jumpasaservice/tabularia-" + w + ":" + Version
	}
	want = append(want, "victoriametrics/victoria-metrics:v1.158.0")
	slices.Sort(want)
	if !slices.Equal(refs, want) {
		t.Errorf("images %v, want %v", refs, want)
	}
}

// The chart lets the three workers take 18 GB: on a computer they get a part of what is
// there, and still enough to work.
func TestTheWorkersLeaveRoomForTheRest(t *testing.T) {
	theirs := map[string]int64{"worker": 8 * gb, "documentsWorker": 6 * gb, "previewWorker": 4 * gb}
	for _, docker := range []int64{4 * gb, 8*gb - 300<<20, 16 * gb, 64 * gb} {
		v, all := values(opts(), NewKeys(""), "UTC", docker), int64(0)
		for w, chart := range theirs {
			limit := v[w].(vals)["resources"].(vals)["limits"].(vals)["memory"].(string)
			mib, err := strconv.ParseInt(strings.TrimSuffix(limit, "Mi"), 10, 64)
			if n := mib << 20; err != nil || n < gb || n > chart {
				t.Errorf("of %d MiB, %s gets %s", docker>>20, w, limit)
			}
			all += mib << 20
		}
		if docker > 7*gb && all > docker*3/4 {
			t.Errorf("of %d MiB, together they take %d", docker>>20, all>>20)
		}
	}
	c, err := chart.NewAccessor(must(loadChart()))
	if err != nil {
		t.Fatal(err)
	}
	for w, want := range theirs { // what the numbers above were worked out from
		if got, _ := c.Values()[w].(vals)["resources"].(vals)["limits"].(vals)["memory"].(string); got != fmt.Sprintf("%dGi", want/gb) {
			t.Errorf("the chart gives %s to %s", got, w)
		}
	}
}

// Administration → Workers sets how many workers there are and the memory of each, without
// anybody having to know of an option of the chart.
func TestTheWorkersAreSetFromThePanel(t *testing.T) {
	for docker, most := range map[int64]map[string]string{
		0:       {"worker": "", "documentsWorker": "", "previewWorker": ""}, // not known: the chart's own
		4 * gb:  {"worker": "2048Mi", "documentsWorker": "2048Mi", "previewWorker": "2048Mi"},
		24 * gb: {"worker": "22528Mi", "documentsWorker": "22528Mi", "previewWorker": "22528Mi"},
	} {
		v := values(opts(), NewKeys(""), "UTC", docker)
		for w, want := range most {
			if got, _ := v[w].(vals)["panelMaxMemory"].(string); got != want {
				t.Errorf("of %d GB, %s goes up to %q, want %q", docker/gb, w, got, want)
			}
		}
		if got, _ := v["adminScaling"].(vals)["machineMemory"].(string); (got != "") != (docker > 0) {
			t.Errorf("of %d GB, the panel is told %q", docker/gb, got)
		}
		m := must(render(v))
		if !strings.Contains(m, "name: KUBERNETES__SCALING\n") || !strings.Contains(m, "kind: Role\nmetadata:\n  name: tabularia-tabularia-scaler\n") {
			t.Errorf("of %d GB, the panel cannot change the workers", docker/gb)
		}
	}
}

// All that is made asks for less memory than Docker has at least, also while an upgrade has
// each program there twice. What does not fit is never started.
func TestTheLeastMemoryIsEnough(t *testing.T) {
	asked := func(manifests string) (all int64) {
		for _, m := range strings.Split(manifests, "\n---") {
			var o struct {
				Spec struct{ Template corev1.PodTemplateSpec }
			}
			if err := yaml.Unmarshal([]byte(m), &o); err != nil {
				t.Fatal(err)
			}
			for _, c := range o.Spec.Template.Spec.InitContainers {
				if c.RestartPolicy != nil { // it stays, beside the others
					all += c.Resources.Requests.Memory().Value()
				}
			}
			for _, c := range o.Spec.Template.Spec.Containers {
				all += cmp.Or(c.Resources.Requests.Memory().Value(), c.Resources.Limits.Memory().Value()) // as Kubernetes does
			}
		}
		return all
	}
	all := 2*asked(must(render(values(opts(), NewKeys(""), "UTC", needMem)))) + 290<<20 // of Kubernetes itself
	for _, f := range []string{"database", "queue", "storage", "door", "samples", "samples-job"} {
		all += asked(string(must(assets.ReadFile("assets/" + f + ".yaml"))))
	}
	if all > needMem {
		t.Errorf("%d MiB asked, of %d", all>>20, needMem>>20)
	}
}

// What cannot be changed afterwards: the node is made once.
func TestTheClusterThatIsMade(t *testing.T) {
	c := clusterOn(18080)
	// Windows gives its programs the ports from 49152 on, and keeps some for itself
	if p := c.Networking.APIServerPort; p < apiPort || p >= 32768 {
		t.Errorf("the way into the cluster is on %d", p)
	}
	if m := c.Nodes[0].ExtraPortMappings[0]; m.HostPort != 18080 || m.ListenAddress != "127.0.0.1" {
		t.Errorf("%+v", m)
	}
	if !strings.Contains(strings.Join(c.KubeadmConfigPatches, "\n"), "failCgroupV1: false") {
		t.Error("it would not start on an older Linux")
	}
}

func TestNamesOfImages(t *testing.T) {
	for in, want := range map[string]string{
		"postgres:16-alpine":                "docker.io/library/postgres:16-alpine",
		"jumpasaservice/tabularia-x:1.5.4":  "docker.io/jumpasaservice/tabularia-x:1.5.4",
		"registry.example.com:5000/a/b:1.0": "registry.example.com:5000/a/b:1.0",
	} {
		if got := fullName(in); got != want {
			t.Errorf("%s → %s, want %s", in, got, want)
		}
	}
}

func TestKeys(t *testing.T) {
	k := NewKeys("")
	if b, err := base64.URLEncoding.DecodeString(k.Fernet); err != nil || len(b) != 32 {
		t.Errorf("encryption key: %d bytes, %v", len(b), err)
	}
	if len(k.JWT) < 32 || !k.AdminMade || len(k.AdminPassword) < MinPassword || k.AdminPassword == NewPassword() {
		t.Errorf("weak keys: jwt %d, password %d", len(k.JWT), len(k.AdminPassword))
	}
	if k := NewKeys("a password of mine"); k.AdminMade || k.AdminPassword != "a password of mine" {
		t.Error("a chosen password must stay")
	}
}

func TestFilesAreForTheirOwnerOnly(t *testing.T) {
	h := Home(filepath.Join(t.TempDir(), "x"))
	if s, err := h.State(); s != nil || err != nil {
		t.Fatalf("nothing there: %v %v", s, err)
	}
	if err := h.write("keys.json", NewKeys("")); err != nil {
		t.Fatal(err)
	}
	if err := h.write("keys.json", NewKeys("second time around")); err != nil {
		t.Fatal(err)
	}
	k, err := h.Keys()
	if err != nil || k.AdminPassword != "second time around" {
		t.Fatalf("%+v %v", k, err)
	}
	if runtime.GOOS != "windows" {
		for p, want := range map[string]os.FileMode{h.KeysFile(): 0o600, string(h): 0o700} {
			if i, _ := os.Stat(p); i.Mode().Perm() != want {
				t.Errorf("%s: %v", p, i.Mode().Perm())
			}
		}
	}
	if l, _ := os.ReadDir(string(h)); len(l) != 1 {
		t.Errorf("temporary files left: %v", l)
	}
}

func keysStep(t *testing.T, o Options, h Home) error {
	t.Helper()
	for _, s := range Steps(o, h) {
		if s.ID == StepKeys {
			_, err := s.Do(context.Background(), engine.NewReporter(s.ID, func(engine.Event) {}))
			return err
		}
	}
	t.Fatal("no step")
	return nil
}

func TestKeysOfAClusterAreNeverMadeAgain(t *testing.T) {
	pretend(t, by(goodInfo, noNode))
	h := Home(t.TempDir())
	if err := keysStep(t, opts(), h); err != nil {
		t.Fatal(err)
	}
	one, _ := h.Keys()

	// before the cluster exists the answers may still change
	o := opts()
	o.Port, o.Password = 18081, "another password"
	if err := keysStep(t, o, h); err != nil {
		t.Fatal(err)
	}
	two, _ := h.Keys()
	st, _ := h.State()
	// the secrets nobody chose stay: a copy of an older database may need them
	if two.Fernet != one.Fernet || two.AdminPassword != "another password" || st.Port != 18081 {
		t.Fatalf("the new answers were not taken: %+v", st)
	}

	st.NodeID = "abc"
	h.write("state.json", st)
	if err := keysStep(t, opts(), h); err != nil {
		t.Fatal(err)
	}
	if three, _ := h.Keys(); *three != *two {
		t.Fatal("the keys of a cluster changed")
	}
	if s, ok := Settled(opts(), h); !ok || s.Port != 18081 {
		t.Fatalf("settled: %+v %v", s, ok)
	}

	os.Remove(h.KeysFile()) // they are in the settings of the chart too
	if err := keysStep(t, opts(), h); err != nil {
		t.Fatal(err)
	}
	if four, err := h.Keys(); err != nil || four.Fernet != two.Fernet || four.JWT != two.JWT || four.Database != two.Database || four.Storage != two.Storage || four.AdminPassword != two.AdminPassword || four.AdminMade {
		t.Fatalf("the keys did not come back: %v", err)
	}
	if h.read("keys.json", &Keys{}) != nil {
		t.Fatal("their file was not written again")
	}

	os.Remove(h.KeysFile())
	os.Remove(h.ValuesFile())
	if p := engine.AsProblem(keysStep(t, opts(), h)); p.Code != "keys_lost" {
		t.Fatalf("lost keys must stop everything, got %v", p)
	}
}

func TestAnswers(t *testing.T) {
	if bad := opts().Validate(); len(bad) != 0 {
		t.Errorf("good answers refused: %v", bad)
	}
	bad := Options{Name: "No", Port: 80, Email: "ada", Password: "short"}.Validate()
	for _, f := range []string{"name", "port", "email", "password"} {
		if bad[f] == nil {
			t.Errorf("%s accepted", f)
		}
	}
	for _, e := range []string{"Ada <ada@example.com>", "ada@localhost", "", "a b@example.com"} {
		if EmailProblem(e) == nil {
			t.Errorf("%q accepted", e)
		}
	}
}

func TestATakenPort(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	if portFree(l.Addr().(*net.TCPAddr).Port) {
		t.Error("a port in use looks free")
	}
}

func TestBytesNeverGoBack(t *testing.T) {
	var y tally
	y.complete("unknown") // before anything is known: nothing to do
	y.set("a", 0, 100)
	y.set("b", 0, 50)
	y.set("a", 60, 100)
	y.set("a", 10, 100) // the store lost sight of it: unpacked and dropped
	if c, n := y.sum(); c != 60 || n != 150 {
		t.Errorf("%d of %d", c, n)
	}
	y.complete("a")
	y.set("b", 80, 50)
	if c, n := y.sum(); c != 150 || n != 150 {
		t.Errorf("%d of %d", c, n)
	}
}

func TestTheNodesStore(t *testing.T) {
	got := parseStore("B aaa 12\nI k8s.io/1/layer-sha256:bbb 7\nI manifest-sha256:ccc x\nnoise\n")
	if len(got) != 2 || got["sha256:aaa"] != 12 || got["sha256:bbb"] != 7 {
		t.Errorf("%v", got)
	}
}

func TestAPasswordMadeHereIsKnown(t *testing.T) {
	for range 50 {
		if p := NewPassword(); !madeHere.MatchString(p) {
			t.Fatal(p)
		}
	}
}
