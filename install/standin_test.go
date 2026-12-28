package install

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	chartv2 "helm.sh/helm/v4/pkg/chart/v2"
	"helm.sh/helm/v4/pkg/release/common"
	releasev1 "helm.sh/helm/v4/pkg/release/v1"
	"helm.sh/helm/v4/pkg/storage/driver"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/httpstream"
	"k8s.io/apimachinery/pkg/util/httpstream/spdy"
	"k8s.io/client-go/kubernetes/fake"

	"github.com/JumpAsAService/Tabularia-easy-installer/engine"
)

// standIn is a cluster with Tabularia in it, as far as a copy looks: the folders of the
// node are here, and what is run in a pod is only written down.
type standIn struct {
	root string // where the claims have their folders

	mu  sync.Mutex
	ran []string // in the pods
	put string   // what the database was given
	pod int      // of the services, made again at each restart
}

// runsHere is a docker that runs the commands for the node on this computer.
const runsHere = `exec) shift
while :; do case "$1" in -i) shift;; --env) export "$2"; shift 2;; *) break;; esac; done; shift
[ "$1" = pkill ] && exit 1
[ "$1" = rm ] && sleep 0.3
exec "$@";; `

// copiesAsTheNode: the cp of this computer does what the one of the node does.
func copiesAsTheNode(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	from := filepath.Join(dir, "from")
	os.Mkdir(from, 0o755)
	os.WriteFile(filepath.Join(from, "x"), nil, 0o644)
	for range 2 {
		if exec.Command("cp", "-al", "--update=none", from+"/.", filepath.Join(dir, "to")+"/").Run() != nil {
			t.Skip("another cp")
		}
	}
}

func pretendCluster(t *testing.T, h Home) *standIn {
	t.Helper()
	copiesAsTheNode(t)
	pretend(t, by(goodInfo, node("abc", "18080"), runsHere))
	c := &standIn{root: t.TempDir()}
	os.MkdirAll(filepath.Join(c.root, "pvc-minio", storageBucket), 0o755)
	srv := httptest.NewServer(c)
	t.Cleanup(srv.Close)
	h.writeRaw("kubeconfig", []byte(strings.Replace(someKubeconfig, "https://127.0.0.1:7", srv.URL, 1)))
	return c
}

func (c *standIn) bucket() string { return filepath.Join(c.root, "pvc-minio", storageBucket) }

func (c *standIn) commands() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.ran)
}

func (c *standIn) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	c.mu.Lock()
	uid := string(rune('a' + c.pod))
	if r.Method == http.MethodDelete {
		c.pod++
	}
	c.mu.Unlock()
	app := strings.TrimPrefix(r.URL.Query().Get("labelSelector"), "app=")
	var is any
	switch p := r.URL.Path; {
	case strings.HasSuffix(p, "/exec"):
		c.exec(w, r)
		return
	case strings.HasSuffix(p, "/namespaces/kube-system"):
		is = &corev1.Namespace{TypeMeta: metav1.TypeMeta{Kind: "Namespace", APIVersion: "v1"}}
	case strings.HasSuffix(p, "/namespaces/"+appNS+"/secrets"): // where Helm keeps its releases
		is = releases()
	case strings.HasSuffix(p, "/persistentvolumeclaims/minio"):
		is = &corev1.PersistentVolumeClaim{TypeMeta: metav1.TypeMeta{Kind: "PersistentVolumeClaim", APIVersion: "v1"}, Spec: corev1.PersistentVolumeClaimSpec{VolumeName: "v"}}
	case strings.HasSuffix(p, "/persistentvolumes/v"):
		is = &corev1.PersistentVolume{TypeMeta: metav1.TypeMeta{Kind: "PersistentVolume", APIVersion: "v1"}, Spec: corev1.PersistentVolumeSpec{PersistentVolumeSource: corev1.PersistentVolumeSource{HostPath: &corev1.HostPathVolumeSource{Path: filepath.Dir(c.bucket())}}}}
	case strings.HasSuffix(p, "/pods"):
		is = &corev1.PodList{TypeMeta: metav1.TypeMeta{Kind: "PodList", APIVersion: "v1"}, Items: []corev1.Pod{{
			ObjectMeta: metav1.ObjectMeta{Name: app, UID: types.UID(uid), Labels: map[string]string{"app": app}},
			Status:     corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{{Ready: true}}},
		}}}
	case strings.HasSuffix(p, "/deployments"):
		is = map[string]any{"kind": "DeploymentList", "apiVersion": "apps/v1", "items": []any{map[string]any{
			"metadata": map[string]any{"name": app}, "spec": map[string]any{"replicas": 1, "selector": map[string]any{"matchLabels": map[string]any{"app": app}}},
			"status": map[string]any{"replicas": 1, "updatedReplicas": 1, "availableReplicas": 1},
		}}}
	case p == "/version":
		is = map[string]string{"major": "1", "minor": "37"}
	default:
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		json.NewEncoder(w).Encode(metav1.Status{TypeMeta: metav1.TypeMeta{Kind: "Status", APIVersion: "v1"}, Status: metav1.StatusFailure, Reason: metav1.StatusReasonNotFound, Code: http.StatusNotFound, Message: p + " not found"})
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(is)
}

// releases are what Helm wrote when it installed Tabularia.
func releases() *corev1.SecretList {
	all := fake.NewClientset().CoreV1().Secrets(appNS)
	if err := driver.NewSecrets(all).Create("sh.helm.release.v1."+release+".v1", &releasev1.Release{Name: release, Namespace: appNS, Version: 1,
		Info: &releasev1.Info{Status: common.StatusDeployed}, Chart: &chartv2.Chart{Metadata: &chartv2.Metadata{Name: release, Version: Version, AppVersion: Version}}}); err != nil {
		panic(err)
	}
	list := must(all.List(context.Background(), metav1.ListOptions{}))
	list.TypeMeta = metav1.TypeMeta{Kind: "SecretList", APIVersion: "v1"}
	return list
}

// exec answers as the kubelet does, and does what the database would.
func (c *standIn) exec(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if _, err := httpstream.Handshake(r, w, []string{"v4.channel.k8s.io"}); err != nil {
		return
	}
	came := make(chan httpstream.Stream, 4)
	conn := spdy.NewResponseUpgrader().UpgradeResponse(w, r, func(s httpstream.Stream, _ <-chan struct{}) error { came <- s; return nil })
	if conn == nil {
		return
	}
	defer conn.Close()
	by, many := map[string]httpstream.Stream{}, 3
	if q.Get("stdin") == "true" {
		many++
	}
	for range many {
		s := <-came
		by[s.Headers().Get("streamType")] = s
	}
	command := strings.Join(q["command"], " ")
	given := ""
	if in := by["stdin"]; in != nil {
		b, _ := io.ReadAll(in)
		given = string(b)
	}
	c.mu.Lock()
	c.ran = append(c.ran, command)
	if strings.HasPrefix(command, "pg_restore -U") {
		c.put = given
	}
	c.mu.Unlock()
	switch {
	case strings.Contains(command, "pg_database_size"):
		io.WriteString(by["stdout"], "1000\n")
	case strings.HasPrefix(command, "pg_dump"):
		io.WriteString(by["stdout"], "the database")
	}
	json.NewEncoder(by["error"]).Encode(metav1.Status{Status: metav1.StatusSuccess})
	for _, s := range by {
		s.Close()
	}
}

// saved runs «Save a copy» and opens what it made.
func saved(t *testing.T, ctx context.Context, h Home) *archive {
	t.Helper()
	if err := Run(ctx, h, SaveSteps("test", h, ""), func(engine.Event) {}); err != nil {
		t.Fatalf("it was not saved: %v", err)
	}
	st := must(h.State())
	if st.Copy == nil {
		t.Fatal("it was saved, and nobody knows")
	}
	c, p := openCopy(st.Copy.File)
	if p != nil {
		t.Fatal(p)
	}
	t.Cleanup(func() { c.Close() })
	return c
}

// The scripts were asked for and never got here: Tabularia works, and can be saved as it is.
func TestSavingWithoutWhatNeverCame(t *testing.T) {
	t.Setenv("TABULARIA_INSTALLER_HOME", t.TempDir())
	h := remember(t, State{NodeID: "abc"})
	pretendCluster(t, h)
	h.write(extrasFile, Extras{AI: {{"kind": "anthropic", outcome: "yes"}}})
	o, _ := Settled(Options{Name: "test", Extras: Extras{Scripts: {{"where": Here}}, ClickHouse: {{"where": Here}}, Servers: {{"name": "night", "where": Here}}}}, h)
	if err := keysStep(t, o, h); err != nil { // and then the network goes away
		t.Fatal(err)
	}
	c := saved(t, t.Context(), h)
	if c.part(imagesPart) != nil || len(c.extras) != 1 || !c.extras.has(AI) {
		t.Errorf("in the copy there is %v", c.extras)
	}
	if x := must(h.Extras()); !x.has(Scripts) || !slices.Contains(must(h.State()).Pending, Scripts) {
		t.Errorf("here they can still be tried again: %v", x)
	}
	if o, p := FromCopy(t.Context(), Options{Name: "other"}, nobody(t), c.File.Name()); p == nil && len(o.Validate()) > 0 {
		t.Errorf("nobody can start from it: %v", o.Validate())
	}
}

// Stopped when the file has its name already, and only the node is still being tidied up.
func TestStoppedWhenItWasSaved(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("TABULARIA_INSTALLER_HOME", dir)
	h := remember(t, State{NodeID: "abc"})
	pretendCluster(t, h)
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	go func() {
		for ctx.Err() == nil {
			if made, _ := filepath.Glob(filepath.Join(dir, "*", "*"+copyEnd)); len(made) > 0 {
				stop()
			}
			time.Sleep(5 * time.Millisecond)
		}
	}()
	saved(t, ctx, h)
	if ctx.Err() == nil {
		t.Error("it was not stopped in time")
	}
}

// All the way: saved in one place, put back in another. What was at work then is closed once
// the database is back, and before Tabularia can look at it.
func TestTheDataComesBack(t *testing.T) {
	t.Setenv("TABULARIA_INSTALLER_HOME", t.TempDir())
	h := remember(t, State{NodeID: "abc"})
	there := pretendCluster(t, h)
	os.WriteFile(filepath.Join(there.bucket(), "a table"), []byte("its rows"), 0o644)
	c := saved(t, t.Context(), h)
	file := c.File.Name()

	h = remember(t, State{NodeID: "abc", Open: true, From: file})
	h.write("keys.json", c.keys)
	back := pretendCluster(t, h)
	refill := func() error {
		o, _ := Settled(Options{Name: "test"}, h)
		steps := Steps(o, h)
		i := slices.IndexFunc(steps, func(s engine.Step) bool { return s.ID == StepRefill })
		if i < 0 {
			return errors.New("there is nothing to put back")
		}
		_, err := steps[i].Do(t.Context(), silent())
		return err
	}
	if err := refill(); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(back.bucket(), "a table")); string(b) != "its rows" || back.put != "the database" {
		t.Errorf("%q and %q came back", b, back.put)
	}
	var ran []string
	for _, c := range back.commands() {
		ran = append(ran, strings.Fields(c)[0])
	}
	if !slices.Equal(ran, []string{"dropdb", "createdb", "pg_restore", "psql"}) || !strings.HasSuffix(back.commands()[3], closeRuns) {
		t.Errorf("in the database: %q", back.commands())
	}
	if st := must(h.State()); st.From != "" || st.Open {
		t.Errorf("%+v", st)
	}

	// something after it failed, and the same command is given again: the data is there, and
	// saving and uninstalling would be the wrong advice
	if _, p := FromCopy(t.Context(), Options{Name: "test"}, h, file); p == nil || p.Code != "copy_back" {
		t.Errorf("the same copy again: %v", p)
	}
	other := theCopy
	if _, p := FromCopy(t.Context(), Options{Name: "test"}, h, saveIt(t, of(other, must(h.Keys()), Extras{}))); p == nil || p.Code != "copy_live" {
		t.Errorf("another one: %v", p)
	}
	pretend(t, by(goodInfo, noNode)) // gone, and begun again from empty: nothing came back in this one
	o, _ := Settled(Options{Name: "test"}, h)
	if err := keysStep(t, o, h); err != nil {
		t.Fatal(err)
	}
	pretend(t, by(goodInfo, node("abc", "18080")))
	if _, p := FromCopy(t.Context(), Options{Name: "test"}, h, file); p == nil || p.Code != "copy_live" {
		t.Errorf("after an empty one: %v", p)
	}
}
