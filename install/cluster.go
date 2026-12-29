package install

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"sigs.k8s.io/kind/pkg/apis/config/defaults"
	"sigs.k8s.io/kind/pkg/apis/config/v1alpha4"
	"sigs.k8s.io/kind/pkg/cluster"
	"sigs.k8s.io/kind/pkg/exec"
	"sigs.k8s.io/kind/pkg/log"

	"github.com/JumpAsAService/Tabularia-easy-installer/engine"
)

func nodeName(cluster string) string { return cluster + "-control-plane" }

const (
	doorPort = 30080 // where the door listens on the node (assets/door.yaml)
	apiPort  = 16443 // of this computer, for the installer's way into the cluster: this one or one of the next
)

// oldLinux lets Kubernetes start where Linux still has the first version of the cgroups:
// left to itself it refuses to. Elsewhere it changes nothing.
const oldLinux = "kind: KubeletConfiguration\nfailCgroupV1: false\n"

// stays has the node come back when Docker does, unless somebody stopped it. kind has it
// come back anyway. Docker may refuse: it is no reason to stop.
func stays(ctx context.Context, node string) {
	docker(ctx, "update", "--restart", "unless-stopped", node)
}

// roomy lets what runs in the node have the threads it asks for. On Linux Docker gives the
// node 15% of those of the machine, and the systemd in the node gives each container 15% of
// that: with 4 GB of memory they are about 600, and ClickHouse does not start with so few.
// It is for the containers that are made from here on.
func roomy(ctx context.Context, node string) {
	docker(ctx, "update", "--pids-limit", "-1", node)
	docker(ctx, "exec", node, "sh", "-c", `f=/etc/systemd/system.conf.d/tabularia.conf; [ -f $f ] && exit
mkdir -p ${f%/*} && printf '[Manager]\nDefaultTasksMax=infinity\n' >$f && systemctl daemon-reload`)
}

// clusterOn is the cluster, answering on that port of this computer and of no other.
func clusterOn(port int) *v1alpha4.Cluster {
	return &v1alpha4.Cluster{
		Nodes: []v1alpha4.Node{{
			Role:  v1alpha4.ControlPlaneRole,
			Image: defaults.Image,
			ExtraPortMappings: []v1alpha4.PortMapping{{
				ContainerPort: doorPort, HostPort: int32(port), ListenAddress: "127.0.0.1", Protocol: v1alpha4.PortMappingProtocolTCP,
			}},
		}},
		// kind would take any port, for good: of the high ones Windows keeps some for itself,
		// others at every restart, and then the node could not start again
		Networking:           v1alpha4.Networking{APIServerPort: int32(freeFrom(apiPort))},
		KubeadmConfigPatches: []string{oldLinux},
		// where to take the images of a registry of ours, or of a company's (trust)
		ContainerdConfigPatches: []string{trustsRegistry},
	}
}

func makeCluster(ctx context.Context, o Options, h Home, r *engine.Reporter) error {
	st, err := h.State()
	if err != nil {
		return err
	}
	kind := cluster.NewProvider(cluster.ProviderWithDocker(), cluster.ProviderWithLogger(kindLog{r}))
	if node, err := inspect(ctx, nodeName(o.Name)); err != nil {
		return err
	} else if node != nil {
		if mine, err := st.has(ctx, node); err != nil {
			return err
		} else if !mine {
			return notOurs(o.Name, node)
		}
		if st.Making == 0 { // it was finished once, so there may be data in it
			return engine.Fail("cluster_failed", errors.New("the cluster is there and does not answer"))
		}
		// left half made by an interruption, or never got ready: there is nothing in it
		r.Note(engine.M("note.cluster_again"))
		if err := takeDown(ctx, r, node.ID); err != nil {
			return err
		}
	}
	r.Note(engine.M("note.node_image"))
	theirs := onHost(ctx, defaults.Image)
	if err := fetch(ctx, defaults.Image, r); err != nil {
		return err
	}
	if !theirs { // uninstalling takes it away again, and never one that was there
		st.Base = defaults.Image
		if err := h.write("state.json", st); err != nil {
			return err
		}
	}
	// it took minutes: whoever made a cluster with this name meanwhile keeps it. So does who has
	// one that lost its first node: kind deletes every node of that name
	if node, err := inspect(ctx, nodeName(o.Name)); err != nil {
		return err
	} else if node != nil {
		return notOurs(o.Name, node)
	}
	if nodes, err := kind.ListNodes(o.Name); err != nil {
		return trouble(ctx, err)
	} else if len(nodes) > 0 {
		return engine.Fail("cluster_not_ours", nil, "name", o.Name)
	}
	info, off := askDocker(ctx)
	if off != nil {
		return off
	}
	st.Making, st.Begun, st.NodeID = o.Port, info.SystemTime, ""
	if st.Begun.IsZero() {
		st.Begun = time.Now()
	}
	if err := h.write("state.json", st); err != nil {
		return err
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	r.Note(engine.M("note.cluster_making"))
	// kind cannot be interrupted, but it fails at once when its node goes away. A cluster
	// half made has nothing in it, so that is what stopping does.
	made := make(chan struct{})
	gone := make(chan struct{})
	go func() {
		defer close(gone)
		select {
		case <-made:
			return
		case <-ctx.Done():
		}
		for { // again: the node may not have been there yet the first time
			kind.Delete(o.Name, h.Kubeconfig())
			select {
			case <-made:
				kind.Delete(o.Name, h.Kubeconfig())
				return
			case <-time.After(2 * time.Second):
			}
		}
	}()
	os.Remove(h.file("kubeconfig.lock")) // left by a program that was killed, kind would stop at it
	err = kind.Create(o.Name,
		cluster.CreateWithV1Alpha4Config(clusterOn(o.Port)),
		cluster.CreateWithKubeconfigPath(h.Kubeconfig()),
		cluster.CreateWithDisplayUsage(false), cluster.CreateWithDisplaySalutation(false))
	close(made)
	<-gone
	if ctx.Err() != nil || err != nil {
		if node, no := inspect(context.WithoutCancel(ctx), nodeName(o.Name)); no == nil && node == nil {
			st.Making, st.Begun = 0, time.Time{} // from here on a cluster with this name is somebody else's
			h.write("state.json", st)
		}
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		p := kindProblem(err, o.Port)
		if info, off := askDocker(ctx); off != nil {
			return off
		} else if p.Code == "cluster_failed" && info.CgroupVersion == "1" {
			return engine.Fail("old_linux", err)
		}
		return p
	}
	node, err := inspect(ctx, nodeName(o.Name))
	if err != nil || node == nil {
		return engine.Fail("cluster_failed", errors.Join(err, errors.New("the node is not there")))
	}
	stays(ctx, node.ID)
	roomy(ctx, node.ID)
	r.Note(engine.M("note.kind_wait"))
	k, err := connect(h)
	if err != nil {
		return err
	}
	if err := k.waitNode(ctx, 3*time.Minute); err != nil {
		return engine.Fail("cluster_failed", err)
	}
	st.Making, st.Begun, st.NodeID = 0, time.Time{}, node.ID // from here on it is never made again
	if err := h.write("state.json", st); err != nil {
		return err
	}
	return nil
}

// kindProblem reads what kind stopped on. Its error only names the command that failed:
// what the command said is kept aside.
func kindProblem(err error, port int) *engine.Problem {
	if run := exec.RunErrorForError(err); run != nil && len(run.Output) > 0 {
		err = fmt.Errorf("%w\n%s", err, strings.TrimSpace(string(run.Output)))
	}
	said := strings.ToLower(err.Error())
	has := func(s string) bool { return strings.Contains(said, s) }
	switch {
	case has("port is already allocated"), has("address already in use"), has("ports are not available"),
		has("only one usage of each socket address"), has("forbidden by its access permissions"):
		return engine.Fail("port_taken", err, "port", port)
	case has("no space left"):
		return engine.Fail("disk_full", err)
	}
	return engine.Fail("cluster_failed", err)
}

// clusterThere: ours, whole, and answering.
func clusterThere(ctx context.Context, o Options, h Home) bool {
	st, err := h.State()
	if err != nil || st == nil || st.Making != 0 {
		return false
	}
	node, err := inspect(ctx, nodeName(o.Name))
	if err != nil || !st.owns(node) || wake(ctx, o.Name, node, h) != nil {
		return false
	}
	k, err := connect(h)
	if err != nil {
		return false
	}
	if k.waitAPI(ctx, 90*time.Second) != nil {
		return false
	}
	if node, err = inspect(ctx, node.ID); err == nil && node != nil {
		k.waitFresh(ctx, node.State.StartedAt, 90*time.Second)
	}
	return true
}

// wake starts the node, and what a stop interrupted half way left off in it. The way into
// the cluster is written again when its file was lost.
func wake(ctx context.Context, name string, node *container, h Home) error {
	stays(ctx, node.ID)
	if !node.State.Running {
		if _, err := docker(ctx, "start", node.ID); err != nil {
			return err
		}
	} else {
		docker(ctx, "exec", node.ID, "systemctl", "start", "kubelet") // when it did not help, the wait after this tells
		roomy(ctx, node.ID)                                           // one made by an older installer
	}
	if _, err := connect(h); err == nil {
		return nil
	}
	os.Remove(h.Kubeconfig()) // broken: kind would try to add to it
	return cluster.NewProvider(cluster.ProviderWithDocker()).ExportKubeConfig(name, h.Kubeconfig(), false)
}

// kindLog turns kind's own story into notes and log lines.
type kindLog struct{ r *engine.Reporter }

func (l kindLog) Warn(m string)                { l.line(m) }
func (l kindLog) Warnf(f string, a ...any)     { l.line(fmt.Sprintf(f, a...)) }
func (l kindLog) Error(m string)               { l.line(m) }
func (l kindLog) Errorf(f string, a ...any)    { l.line(fmt.Sprintf(f, a...)) }
func (l kindLog) V(v log.Level) log.InfoLogger { return kindInfo{l, v == 0} }

type kindInfo struct {
	kindLog
	on bool
}

func (i kindInfo) Enabled() bool { return i.on }
func (i kindInfo) Info(m string) {
	if i.on {
		i.line(m)
	}
}
func (i kindInfo) Infof(f string, a ...any) { i.Info(fmt.Sprintf(f, a...)) }

// the phases of kind worth telling, by how kind calls them
var kindPhases = []struct{ says, key string }{
	{"Preparing nodes", "note.kind_nodes"},
	{"Starting control-plane", "note.kind_control"},
	{"Installing CNI", "note.kind_network"},
	{"Installing StorageClass", "note.kind_storage"},
}

// plain takes the pictures out of what kind says: they are of no use in a log.
func plain(m string) string {
	return strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		if r > 0x2300 && r != '✓' && r != '✗' { // every letter and sign of an error message comes before
			return -1
		}
		return r
	}, m)), " ")
}

func (l kindLog) line(m string) {
	m = plain(m)
	if m == "" {
		return
	}
	l.r.Log(m)
	if !strings.HasPrefix(m, "•") {
		return
	}
	for _, p := range kindPhases {
		if strings.Contains(m, p.says) {
			l.r.Note(engine.M(p.key))
		}
	}
}
