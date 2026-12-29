package install

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/JumpAsAService/Tabularia-easy-installer/engine"
)

// Phase is where an installation stands.
type Phase string

const (
	Absent  Phase = "absent"  // nothing here
	Partial Phase = "partial" // begun and not finished: installing again completes it
	Gone    Phase = "gone"    // it was finished, and somebody took its cluster away
	Asleep  Phase = "stopped"
	Waking  Phase = "starting" // running, not answering yet
	Silent  Phase = "silent"   // running for a while, and not answering
	Running Phase = "running"
	Unknown Phase = "unknown" // Docker does not say
)

// Status of an installation, as it really is now.
type Status struct {
	Phase   Phase     `json:"phase"`
	Name    string    `json:"name"`
	URL     string    `json:"url,omitempty"`
	Shared  *Shared   `json:"shared,omitempty"` // the colleagues can come in, and how; nil: they cannot
	Email   string    `json:"email,omitempty"`
	Version string    `json:"version,omitempty"`
	Since   time.Time `json:"since,omitzero"`
	Memory  int64     `json:"memory,omitempty"` // bytes in use now
	Files   string    `json:"files,omitempty"`
	Upgrade string    `json:"upgrade,omitempty"` // the newer version this installer carries
	Backup  string    `json:"backup,omitempty"`  // the last copy of the database
	Begun   bool      `json:"begun,omitempty"`   // stopped before there was a cluster: the answers may still change
	Open    bool      `json:"open,omitempty"`    // Tabularia was never in it: the components may still change
	Pending []string  `json:"pending,omitempty"` // components it was not given yet: they may still change
	Samples string    `json:"samples,omitempty"` // loading, ready or failed; empty: none here
	From    string    `json:"from,omitempty"`    // the copy it is starting from
	Copy    *Saved    `json:"copy,omitempty"`    // the last one saved
}

func StatusOf(ctx context.Context, name string, h Home) (Status, error) {
	s := Status{Phase: Absent, Name: name}
	st, err := h.State()
	if err != nil {
		return s, err
	}
	if st == nil {
		return s, others(ctx, name)
	}
	s.URL, s.Email, s.Version, s.Since, s.Files = URL(st.Port), st.Email, st.Version, st.Since, string(h)
	s.Backup, s.Begun, s.Open, s.Pending = st.Backup, st.NodeID == "", st.Open, st.Pending
	s.From, s.Copy = st.From, st.Copy
	if st.against() < 0 {
		s.Upgrade = Version
	}
	node, err := inspect(ctx, nodeName(name))
	if err != nil {
		s.Phase, s.Upgrade = Unknown, ""
		return s, trouble(ctx, err)
	}
	switch {
	case st.gone(node):
		s.Phase, s.Upgrade = Gone, ""
		return s, nil
	case st.Making != 0 || !st.owns(node):
		s.Phase = Partial
		return s, nil
	}
	s.Shared = shared(ctx, name)
	s.URL = cmp.Or(s.Shared.opens(), s.URL)
	if !node.State.Running {
		s.Phase = Asleep
		return s, nil
	}
	if out, err := docker(ctx, "stats", "--no-stream", "--format", "{{.MemUsage}}", node.ID); err == nil {
		used, _, _ := strings.Cut(out, "/")
		s.Memory = bytesOf(strings.TrimSpace(used))
	}
	late, wait := !st.Open && time.Since(node.State.StartedAt) > slowest, moment
	if late { // it was there: being busy is not being silent
		wait *= 3
	}
	if answers(ctx, st.Port, wait) == nil {
		s.Phase = Running
		if st.Samples != "" && st.Samples != NoSamples {
			s.Samples = samplesState(ctx, h)
		}
		return s, nil
	}
	// after a restart Kubernetes itself takes a while to answer: Tabularia was there, and is
	// on its way
	if _, _, err := inUse(h); errors.Is(err, errNotWhole) || err != nil && st.Open {
		s.Phase = Partial
	} else if late {
		s.Phase = Silent
	} else {
		s.Phase = Waking
	}
	return s, nil
}

// Lost says that the cluster of an installation is gone, and its data with it.
func Lost(ctx context.Context, name string, h Home) bool {
	st, err := h.State()
	if err != nil {
		return false
	}
	node, err := inspect(ctx, nodeName(name))
	return err == nil && st.gone(node)
}

// slowest is how long a start takes on a slow computer. After it, waiting does not help.
const slowest = 10 * time.Minute

// moment is how long Tabularia has to answer, when all that is asked is how it is.
var moment = 2 * time.Second

// bytesOf reads a size as Docker writes it: «1.763GiB». 0 is one it cannot read.
func bytesOf(s string) int64 {
	for i, unit := range []string{"KiB", "MiB", "GiB", "TiB"} {
		if n, ok := strings.CutSuffix(s, unit); ok {
			f, _ := strconv.ParseFloat(n, 64)
			return int64(f * float64(int64(1)<<(10*(i+1))))
		}
	}
	return 0
}

// ours gives the installation's node, or the reason it cannot be touched.
func ours(ctx context.Context, name string, h Home) (*State, *container, error) {
	st, err := h.State()
	if err != nil {
		return nil, nil, err
	}
	if st == nil {
		return nil, nil, cmp.Or(others(ctx, name), error(engine.Fail("not_installed", nil)))
	}
	node, err := inspect(ctx, nodeName(name))
	if err != nil {
		return nil, nil, trouble(ctx, err)
	}
	if node == nil {
		return st, nil, nil
	}
	if mine, err := st.has(ctx, node); err != nil {
		return nil, nil, trouble(ctx, err)
	} else if !mine {
		return nil, nil, notOurs(name, node)
	}
	return st, node, nil
}

// notOurs says of whom a node is, as far as it can be seen: one with Tabularia's door was
// made by this program, for another user of this computer or with sudo.
func notOurs(name string, node *container) error {
	if node.door() != 0 {
		return engine.Fail("installed_by_other", nil)
	}
	return engine.Fail("cluster_not_ours", nil, "name", name)
}

// others is said to who has no installation where somebody else has one. When Docker does
// not answer there is nothing to say.
func others(ctx context.Context, name string) error {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if node, err := inspect(ctx, nodeName(name)); err == nil && node != nil && node.door() != 0 {
		return notOurs(name, node)
	}
	return nil
}

// StopSteps frees the memory; the data stays in the node's disk.
func StopSteps(name string, h Home) []engine.Step {
	return []engine.Step{{ID: "stop", Do: func(ctx context.Context, r *engine.Reporter) (engine.Msg, error) {
		st, node, err := ours(ctx, name, h)
		if err != nil {
			return engine.Msg{}, err
		}
		if st.gone(node) {
			return engine.Msg{}, engine.Fail("cluster_gone", nil)
		}
		if node == nil {
			return engine.Msg{}, engine.Fail("not_finished", nil)
		}
		stays(ctx, node.ID) // one made by an older installer would be up again at the next restart
		// The containers first, all together, so that the database closes its files well:
		// a node that is only stopped leaves them running until its own patience ends.
		docker(ctx, "exec", node.ID, "sh", "-c", "systemctl stop kubelet; crictl ps -q | xargs -r crictl stop --timeout 25")
		if _, err := docker(ctx, "stop", "--time", "60", node.ID); err != nil {
			if ctx.Err() != nil { // changed their mind: what was put to rest is woken up
				docker(context.WithoutCancel(ctx), "exec", node.ID, "systemctl", "start", "kubelet")
				return engine.Msg{}, ctx.Err()
			}
			return engine.Msg{}, engine.Fail("unexpected", err)
		}
		return engine.M("done.stop"), nil
	}}}
}

func StartSteps(name string, h Home) []engine.Step {
	return []engine.Step{
		{ID: "wake", Do: func(ctx context.Context, r *engine.Reporter) (engine.Msg, error) {
			st, node, err := ours(ctx, name, h)
			if err != nil {
				return engine.Msg{}, err
			}
			if st.gone(node) {
				return engine.Msg{}, engine.Fail("cluster_gone", nil)
			}
			if node == nil || st.Making != 0 {
				return engine.Msg{}, engine.Fail("not_finished", nil)
			}
			if !node.State.Running && !portFree(st.Port) {
				return engine.Msg{}, engine.Fail("port_busy", fmt.Errorf("port %d", st.Port))
			}
			if err := wake(ctx, name, node, h); err != nil {
				p := kindProblem(err, st.Port)
				if p.Code == "port_taken" { // which would have them choose another
					p = engine.Fail("port_busy", err)
				}
				return engine.Msg{}, p
			}
			k, err := connect(h)
			if err != nil {
				return engine.Msg{}, err
			}
			if err := k.waitAPI(ctx, 2*time.Minute); err != nil {
				return engine.Msg{}, engine.Fail("cluster_failed", err)
			}
			return engine.M("done.wake"), nil
		}},
		{ID: StepOpen, Needs: []string{"wake"}, Do: func(ctx context.Context, r *engine.Reporter) (engine.Msg, error) {
			st, err := h.State()
			if err != nil {
				return engine.Msg{}, err
			}
			r.Note(engine.M("note.answering"))
			if err := answers(ctx, st.Port, 6*time.Minute); err != nil {
				return engine.Msg{}, engine.Fail("no_answer", err, "url", URL(st.Port))
			}
			return engine.M("done.open", "url", URL(st.Port)), nil
		}},
	}
}

// RemoveSteps takes away the cluster, with everything in it, and the installer's files.
// Never a cluster it did not make.
func RemoveSteps(name string, h Home) []engine.Step {
	return []engine.Step{
		{ID: "remove", Do: func(ctx context.Context, r *engine.Reporter) (engine.Msg, error) {
			st, node, err := ours(ctx, name, h)
			never := err == nil && node == nil && st.NodeID == ""
			if is, _ := h.State(); err != nil && is != nil && is.NodeID == "" && slices.Contains([]string{"cluster_not_ours", "installed_by_other"}, engine.AsProblem(err).Code) {
				err, never = nil, true // ours never came to be: only its files are left, and that cluster stays
				if is.Base != "" {
					docker(ctx, "image", "rm", is.Base) // Docker refuses if that one uses it
				}
			}
			if err != nil {
				return engine.Msg{}, err
			}
			if st != nil { // first: nobody comes in to something that is going away
				if err := unshare(ctx, r, name); err != nil {
					return engine.Msg{}, err
				}
				if st.Image != "" {
					docker(ctx, "image", "rm", st.Image)
				}
			}
			if st != nil && node != nil {
				r.Note(engine.M("note.remove"))
				if err := takeDown(ctx, r, node.ID); err != nil {
					return engine.Msg{}, err
				}
			}
			if st != nil && st.Base != "" { // almost 1 GB: Docker refuses if another cluster uses it
				docker(ctx, "image", "rm", st.Base)
			}
			if never {
				return engine.M("done.remove_nothing"), nil
			}
			if x, _ := h.Extras(); x.has(Storage) {
				return engine.M("done.remove_storage", "name", name, "bucket", x.one(Storage)["bucket"]), nil
			}
			return engine.M("done.remove", "name", name), nil
		}},
		{ID: "files", Needs: []string{"remove"}, Do: func(context.Context, *engine.Reporter) (engine.Msg, error) {
			if st, _ := h.State(); st != nil && st.NodeID != "" { // a copy that was being made when a program was killed
				if dir, err := CopiesDir(); err == nil {
					takeAway(dir, st.unfinished())
				}
			}
			// what Helm noted for itself may stay behind: there are no data and no keys in it
			for _, d := range []string{"discovery", "http"} {
				unlessBusy(func() error { return os.RemoveAll(filepath.Join(h.cache(), d)) })
			}
			// the copies made before the upgrades are of no use without the keys. Not a copy of
			// everything, or another file, that the person put there. The state is the last to go:
			// whoever tries again still has an installation to remove
			err := takeAway(h.backups(), "[0-9]*-????????-??????.dump", "keys-????????-??????.json")
			for _, f := range []string{"kubeconfig", "kubeconfig.lock", "keys.json", "values.yaml", extrasFile, httpsFile} {
				err = errors.Join(err, remove(h.file(f)))
			}
			if err == nil {
				err = remove(h.file("state.json"))
			}
			if err != nil {
				return engine.Msg{}, engine.Fail("cannot_remove", err, "dir", string(h))
			}
			h.tidy()
			os.Remove(h.cache())
			os.Remove(h.backups())
			os.Remove(string(h)) // only if nothing else was put there
			return engine.M("done.files"), nil
		}},
	}
}

// takeDown removes a node with all that is in it. Docker may refuse at first, with a lot to
// delete or a computer that is busy, and finish by itself a moment later: what counts is
// whether the node is still there.
func takeDown(ctx context.Context, r *engine.Reporter, node string) error {
	for begun := time.Now(); ; {
		_, said := docker(ctx, "rm", "--force", "--volumes", node)
		left, err := inspect(ctx, node)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err == nil && left == nil {
			return nil
		}
		if err != nil {
			if _, p := askDocker(ctx); p != nil {
				return p
			}
		}
		if time.Since(begun) > stubborn {
			return engine.Fail("remove_refused", cmp.Or(said, err))
		}
		r.Log(fmt.Sprintf("docker rm: %v", cmp.Or(said, err, errors.New("it is still there"))))
		if err := pause(ctx, min(3*time.Second, stubborn/10)); err != nil {
			return err
		}
	}
}

// stubborn is for how long a node that does not go away is asked again.
var stubborn = 2 * time.Minute
