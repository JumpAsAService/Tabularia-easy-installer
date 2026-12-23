package install

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"sigs.k8s.io/kind/pkg/apis/config/defaults"
	"sigs.k8s.io/kind/pkg/apis/config/v1alpha4"
	"sigs.k8s.io/kind/pkg/cluster"
	"sigs.k8s.io/kind/pkg/log"

	"github.com/JumpAsAService/tabularia-installer/engine"
)

func nodeName(cluster string) string { return cluster + "-control-plane" }

// doorPort is where the door listens on the node (assets/door.yaml).
const doorPort = 30080

func makeCluster(ctx context.Context, o Options, h Home, r *engine.Reporter) error {
	st, err := h.State()
	if err != nil {
		return err
	}
	kind := cluster.NewProvider(cluster.ProviderWithDocker(), cluster.ProviderWithLogger(kindLog{r}))
	if node, err := inspect(ctx, nodeName(o.Name)); err != nil {
		return err
	} else if node != nil {
		if !st.Making && st.NodeID != node.ID {
			return engine.Fail("cluster_not_ours", nil, "name", o.Name)
		}
		if !st.Making { // it was finished once, so there may be data in it
			return engine.Fail("cluster_failed", errors.New("the cluster is there and does not answer"))
		}
		// left half made by an interruption, or never got ready: there is nothing in it
		r.Note(engine.M("note.cluster_again"))
		if err := kind.Delete(o.Name, h.Kubeconfig()); err != nil {
			return engine.Fail("cluster_failed", err)
		}
	}
	r.Note(engine.M("note.node_image"))
	if err := pullOnHost(ctx, defaults.Image, r); err != nil {
		return err
	}
	st.Making, st.NodeID = true, ""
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
	err = kind.Create(o.Name,
		cluster.CreateWithV1Alpha4Config(&v1alpha4.Cluster{
			Nodes: []v1alpha4.Node{{
				Role:  v1alpha4.ControlPlaneRole,
				Image: defaults.Image,
				ExtraPortMappings: []v1alpha4.PortMapping{{
					ContainerPort: doorPort, HostPort: int32(o.Port), ListenAddress: "127.0.0.1", Protocol: v1alpha4.PortMappingProtocolTCP,
				}},
			}},
		}),
		cluster.CreateWithKubeconfigPath(h.Kubeconfig()),
		cluster.CreateWithDisplayUsage(false), cluster.CreateWithDisplaySalutation(false))
	close(made)
	<-gone
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		if strings.Contains(err.Error(), "port is already allocated") || strings.Contains(err.Error(), "address already in use") {
			return engine.Fail("port_taken", err, "port", o.Port)
		}
		return engine.Fail("cluster_failed", err)
	}
	node, err := inspect(ctx, nodeName(o.Name))
	if err != nil || node == nil {
		return engine.Fail("cluster_failed", errors.Join(err, errors.New("the node is not there")))
	}
	r.Note(engine.M("note.kind_wait"))
	k, err := connect(h)
	if err != nil {
		return err
	}
	if err := k.waitNode(ctx, 3*time.Minute); err != nil {
		return engine.Fail("cluster_failed", err)
	}
	st.Making, st.NodeID = false, node.ID // from here on it is never made again
	if err := h.write("state.json", st); err != nil {
		return err
	}
	return nil
}

// clusterThere: ours, whole, and answering.
func clusterThere(ctx context.Context, o Options, h Home) bool {
	st, err := h.State()
	if err != nil || st == nil || st.Making || st.NodeID == "" {
		return false
	}
	node, err := inspect(ctx, nodeName(o.Name))
	if err != nil || node == nil || node.ID != st.NodeID {
		return false
	}
	if !node.State.Running {
		if _, err := docker(ctx, "start", node.ID); err != nil {
			return false
		}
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
