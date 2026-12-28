package install

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Masterminds/semver/v3"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/tools/remotecommand"

	"github.com/JumpAsAService/Tabularia-easy-installer/engine"
)

// StepBackup copies the database, before a newer version changes it.
const StepBackup = "backup"

// ReleaseURL tells what is new in a version of Tabularia.
func ReleaseURL(version string) string {
	return "https://github.com/JumpAsAService/Tabularia/releases/tag/v" + version
}

// against compares the installation with the Tabularia this installer carries: negative
// when it is older, 0 also when there is none.
func (st *State) against() int {
	if st == nil || st.NodeID == "" {
		return 0
	}
	age, _ := compared(st.Version)
	return age
}

// compared is a version next to the one this installer carries: negative when it is older.
func compared(version string) (int, error) {
	is, err := semver.NewVersion(version)
	if err != nil {
		return 0, err
	}
	ours, err := semver.NewVersion(Version)
	if err != nil {
		return 0, err
	}
	return is.Compare(ours), nil
}

// Upgradable says whether the installation is older than what this installer carries.
func Upgradable(h Home) bool {
	st, err := h.State()
	return err == nil && st.against() < 0
}

func (st *State) version(v string, h Home) error {
	st.Version = v
	return h.write("state.json", st)
}

// backupStep copies the database into the installation's folder and reads the copy again.
// Going on after an interruption keeps the first copy: by then the database may be half way
// between the two versions.
func backupStep(h Home) engine.Step {
	return engine.Step{ID: StepBackup, Needs: []string{StepDatabase}, Do: func(ctx context.Context, r *engine.Reporter) (engine.Msg, error) {
		st, err := h.State()
		if err != nil || st == nil {
			return engine.Msg{}, engine.Fail("cannot_write", err, "dir", string(h))
		}
		if st.keepsBackup(deployed(h)) {
			return engine.M("done.backup_kept", "date", st.backupDate()), nil
		}
		fail := func(err error) (engine.Msg, error) {
			if ctx.Err() != nil {
				return engine.Msg{}, ctx.Err()
			}
			return engine.Msg{}, engine.Fail("backup_failed", err, "dir", h.backups())
		}
		k, err := connect(h)
		if err != nil {
			return fail(err)
		}
		r.Note(engine.M("note.backup"))
		if err := os.MkdirAll(h.backups(), 0o700); err != nil {
			return fail(err)
		}
		tmp, err := os.CreateTemp(h.backups(), ".new-*") // 0600
		if err != nil {
			return fail(err)
		}
		defer os.Remove(tmp.Name())
		defer tmp.Close()
		if err := k.inPod(ctx, "postgres", nil, tmp, "pg_dump", "-U", "tabularia", "-Fc", "tabularia"); err != nil {
			return fail(err)
		}
		if err := tmp.Sync(); err != nil {
			return fail(err)
		}
		r.Note(engine.M("note.backup_check"))
		if _, err := tmp.Seek(0, io.SeekStart); err != nil {
			return fail(err)
		}
		if err := k.inPod(ctx, "postgres", tmp, io.Discard, "pg_restore", "--file=/dev/null"); err != nil { // to its last row
			return fail(err)
		}
		info, err := tmp.Stat()
		if err != nil {
			return fail(err)
		}
		if err := tmp.Close(); err != nil {
			return fail(err)
		}
		file := filepath.Join(h.backups(), st.Version+"-"+time.Now().Format(backupTime)+".dump")
		if err := os.Rename(tmp.Name(), file); err != nil {
			return fail(err)
		}
		st.Backup = file
		if err := h.write("state.json", st); err != nil {
			return fail(err)
		}
		return engine.M("done.backup", "size", max(1, info.Size()>>20)), nil
	}}
}

// keepsBackup: there is a copy of this version, and the version is no longer whole. While
// it is whole it is still in use, and a copy made before would miss what was done since.
func (st *State) keepsBackup(has string, whole bool) bool {
	if whole && has == st.Version || !strings.HasPrefix(filepath.Base(st.Backup), st.Version+"-") {
		return false
	}
	_, err := os.Stat(st.Backup)
	return err == nil
}

const backupTime = "20060102-150405" // in the name of the copy

// backupDate is the day of the copy: whoever tries again a week later should know that what
// was done since is not in it.
func (st *State) backupDate() string {
	_, stamp, _ := strings.Cut(strings.TrimSuffix(filepath.Base(st.Backup), ".dump"), "-")
	t, err := time.Parse(backupTime, stamp)
	if err != nil {
		return st.Backup
	}
	return t.Format(time.DateOnly)
}

func (h Home) backups() string { return h.file("backups") }

// inPod runs a command in the one pod of a service, whose container has the same name.
func (k *clients) inPod(ctx context.Context, app string, in io.Reader, out io.Writer, command ...string) error {
	return k.exec(ctx, app, app, in, out, command...)
}

func (k *clients) exec(ctx context.Context, app, container string, in io.Reader, out io.Writer, command ...string) error {
	pods, err := k.CoreV1().Pods(depsNS).List(ctx, metav1.ListOptions{LabelSelector: "app=" + app, FieldSelector: "status.phase=Running"})
	if err != nil {
		return err
	}
	if len(pods.Items) == 0 {
		return errors.New(app + " is not running")
	}
	req := k.CoreV1().RESTClient().Post().Resource("pods").Namespace(depsNS).Name(pods.Items[0].Name).SubResource("exec").
		VersionedParams(&corev1.PodExecOptions{Container: container, Command: command, Stdin: in != nil, Stdout: true, Stderr: true}, scheme.ParameterCodec)
	run, err := remotecommand.NewSPDYExecutor(k.cfg, "POST", req.URL())
	if err != nil {
		return err
	}
	var said strings.Builder
	if err := run.StreamWithContext(ctx, remotecommand.StreamOptions{Stdin: in, Stdout: out, Stderr: &said}); err != nil {
		return fmt.Errorf("%s: %w\n%s", command[0], err, strings.TrimSpace(said.String()))
	}
	return nil
}

// sweep takes the images of the version before out of the node, which never does it by
// itself. What is still in use stays, and nothing is lost if this fails.
func sweep(ctx context.Context, node string, keep []string) {
	out, err := docker(ctx, "exec", node, "ctr", "-n", "k8s.io", "images", "ls", "-q")
	if err != nil {
		return
	}
	if old := leftovers(strings.Fields(out), keep); len(old) > 0 {
		docker(ctx, append([]string{"exec", node, "crictl", "rmi"}, old...)...)
	}
}

// leftovers are Tabularia's images with a version none of those to keep has.
func leftovers(there, keep []string) []string {
	var old []string
	for _, ref := range there {
		if !strings.HasPrefix(ref, "docker.io/jumpasaservice/tabularia-") || strings.Contains(ref, "@") {
			continue
		}
		if !slices.Contains(keep, strings.TrimPrefix(ref, "docker.io/")) && !slices.Contains(keep, ref) {
			old = append(old, ref)
		}
	}
	return old
}
