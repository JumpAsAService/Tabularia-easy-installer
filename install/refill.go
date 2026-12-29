package install

import (
	"archive/tar"
	"cmp"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/JumpAsAService/Tabularia-easy-installer/engine"
)

// Starting from a copy is installing with its keys, its components and its answers, and
// putting back what is in it before Tabularia starts.

// StepRefill puts back the database and the files.
const StepRefill = "refill"

// closeRuns ends what was at work when the copy was made: the queue it was in is not in the
// copy, and Tabularia would wait for it for an hour, with its table held. The orchestrations
// it takes up, or closes, by itself.
const closeRuns = `UPDATE runs SET status = 'FAILURE', finished_at = now() AT TIME ZONE 'utc',
	error = 'Stopped: it was at work when the copy this Tabularia started from was made. Run it again.'
	WHERE kind <> 'orchestration' AND status NOT IN ('SUCCESS', 'FAILURE')`

// FromCopy gives the options of an installation that starts from that copy. A port said by
// the person stays: the copy's may be somebody else's here. It never touches a Tabularia
// that is there, except to go on with the same copy.
func FromCopy(ctx context.Context, o Options, h Home, file string) (Options, *engine.Problem) {
	file, err := filepath.Abs(file)
	if err != nil {
		return o, engine.Fail("copy_missing", err, "file", file)
	}
	c, p := openCopy(file)
	if p != nil {
		return o, p
	}
	defer c.Close()
	st, err := h.State()
	if err != nil {
		return o, engine.AsProblem(err)
	}
	if st != nil && st.NodeID != "" {
		node, err := inspect(ctx, h.Node())
		if err != nil {
			return o, trouble(ctx, err)
		}
		if !st.gone(node) {
			if st.From == "" && st.Back.Equal(c.Made) {
				return o, engine.Fail("copy_back", nil)
			}
			if k, err := h.Keys(); st.From == "" || err != nil || k.Fernet != c.keys.Fernet {
				return o, engine.Fail("copy_live", nil)
			}
			o, _ = Settled(o, h)
			o.From = file // it may have been moved
			return o, nil
		}
	}
	if o.Port == 0 {
		if o.Port = c.Port; o.Port == 0 || !portFree(o.Port) {
			o.Port = FreePort()
		}
	}
	o.Email, o.Samples, o.Lang, o.Extras, o.From = c.Email, c.Samples, cmp.Or(o.Lang, c.Lang), c.extras, file
	return o, nil
}

// copiedKeys are those of the copy: its database has things locked with them. When what was
// here before had others, and left a copy of its database, they stay next to that one.
func (h Home) copiedKeys(file string, st *State) (*Keys, error) {
	c, p := openCopy(file)
	if p != nil {
		return nil, p
	}
	defer c.Close()
	if old, err := h.Keys(); err == nil && old.Fernet != c.keys.Fernet && st != nil && st.Backup != "" {
		if err := h.write(filepath.Join("backups", "keys-"+time.Now().Format(backupTime)+".json"), old); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, engine.Fail("cannot_write", err, "dir", h.backups())
		}
	}
	k := c.keys
	k.ClickHouse = cmp.Or(k.ClickHouse, hex.EncodeToString(random(24)))
	return &k, nil
}

// refillStep puts back what is in the copy. It begins again from nothing each time: until it
// is done, nobody has worked in there.
func refillStep(o Options, h Home, docker func() int64) engine.Step {
	needs := []string{StepDatabase, StepStorage}
	if o.Extras.has(Scripts) {
		needs = append(needs, Scripts)
	}
	return engine.Step{ID: StepRefill, Needs: needs, Do: func(ctx context.Context, r *engine.Reporter) (engine.Msg, error) {
		st, err := h.State()
		if err != nil {
			return engine.Msg{}, err
		}
		if st == nil || st.From == "" {
			return engine.M("done.refill"), nil
		}
		if err := refill(ctx, o, h, st, r, docker); ctx.Err() != nil {
			return engine.Msg{}, ctx.Err()
		} else if p := (*engine.Problem)(nil); errors.As(err, &p) {
			return engine.Msg{}, p
		} else if err != nil {
			return engine.Msg{}, engine.Fail("refill_failed", err)
		}
		st.From, st.Open = "", false // from here on it is a Tabularia with data in it
		if err := h.write("state.json", st); err != nil {
			return engine.Msg{}, engine.Fail("cannot_write", err, "dir", string(h))
		}
		return engine.M("done.refill"), nil
	}}
}

func refill(ctx context.Context, o Options, h Home, st *State, r *engine.Reporter, docker func() int64) error {
	c, p := openCopy(o.From)
	if p != nil {
		return p
	}
	defer c.Close()
	st.Back = c.Made
	k, err := connect(h)
	if err != nil {
		return err
	}
	m := &meter{ctx: ctx, r: r, total: c.size()}

	r.Note(engine.M("note.refill_database"))
	dump, err := c.open(databasePart)
	if err != nil {
		return err
	}
	defer dump.Close()
	for _, command := range [][]string{
		{"dropdb", "-U", "tabularia", "--if-exists", "--force", "tabularia"},
		{"createdb", "-U", "tabularia", "tabularia"},
	} {
		if err := k.inPod(ctx, "postgres", nil, io.Discard, command...); err != nil {
			return err
		}
	}
	if err := k.inPod(ctx, "postgres", io.TeeReader(dump, m), io.Discard, "pg_restore", "-U", "tabularia", "-d", "tabularia",
		"--no-owner", "--no-privileges", "--single-transaction", "--exit-on-error"); err != nil {
		return err
	}
	if err := k.inPod(ctx, "postgres", nil, io.Discard, "psql", "-U", "tabularia", "-d", "tabularia", "-c", closeRuns); err != nil {
		return err
	}

	r.Note(engine.M("note.refill_files"))
	for _, d := range []*holding{{part: filesPart, claim: "minio", under: storageBucket}, {part: imagesPart, claim: "registry"}} {
		if c.part(d.part) == nil || d.part == filesPart && o.Extras.has(Storage) || d.part == imagesPart && o.Extras.one(Scripts)["where"] != Here {
			continue
		}
		if err := d.find(ctx, k, h.Node()); err != nil {
			return err
		}
		in, err := c.open(d.part)
		if err != nil {
			return err
		}
		err = d.unpack(ctx, io.TeeReader(in, m))
		in.Close()
		if err != nil {
			return err
		}
		if err := k.restart(ctx, d.claim); err != nil {
			return err
		}
	}

	// Tabularia knows them already, with their password: they only have to be there again
	keys, err := h.Keys()
	if err != nil {
		return err
	}
	for _, a := range o.Extras[Servers] {
		if a["where"] == Here && a[outcome] == wentWell {
			if err := k.makeClickHouse(ctx, r, ClickHouse+"-"+a["name"], o.storage(keys), keys, o.clickhouseMemory(a, docker())); err != nil {
				return err
			}
		}
	}
	return nil
}

// unpack puts the files of a tar in the folder, in the place of what is there.
func (d *holding) unpack(ctx context.Context, in io.Reader) error {
	if _, err := docker(ctx, "exec", d.node, "sh", "-c", `mkdir -p "$1" && find "$1" -mindepth 1 -delete`, "sh", d.from); err != nil {
		return err
	}
	out, w := io.Pipe()
	sifted := make(chan error, 1)
	go func() {
		err := sift(in, w)
		w.CloseWithError(err)
		sifted <- err
	}()
	_, err := dockerGiven(ctx, out, "exec", "-i", d.node, "tar", "-C", d.from, "--numeric-owner", "-xpf", "-")
	out.Close()
	if why := <-sifted; why != nil && !errors.Is(why, io.ErrClosedPipe) { // tar only says that it ended early
		return why
	}
	return err
}

// sift lets through only the files and the folders of a tar, with a name below the folder it
// is unpacked in, and whole: one with holes in it may be larger than any disk, in a few bytes.
// A copy may have come from anywhere.
func sift(in io.Reader, out io.Writer) error {
	from, to := tar.NewReader(in), tar.NewWriter(out)
	for {
		f, err := from.Next()
		if errors.Is(err, io.EOF) {
			if _, err := io.Copy(io.Discard, in); err != nil { // to the end of the part, where its sum is
				return err
			}
			return to.Close()
		} else if err != nil {
			return err
		}
		name := path.Clean(f.Name)
		if !fs.ValidPath(name) || f.Typeflag != tar.TypeReg && f.Typeflag != tar.TypeDir || holed(f) {
			return fmt.Errorf("not a file of a copy: %q", f.Name)
		}
		if f.Typeflag == tar.TypeDir {
			name += "/"
		}
		if err := to.WriteHeader(&tar.Header{Typeflag: f.Typeflag, Name: name, Size: f.Size, Mode: f.Mode & 0o777, Uid: f.Uid, Gid: f.Gid, ModTime: f.ModTime}); err != nil {
			return err
		}
		if _, err := io.Copy(to, from); err != nil {
			return err
		}
	}
}

func holed(f *tar.Header) bool {
	for k := range f.PAXRecords {
		if strings.HasPrefix(k, "GNU.sparse.") {
			return true
		}
	}
	return false
}

// restart has a service look again at its files.
func (k *clients) restart(ctx context.Context, app string) error {
	of := metav1.ListOptions{LabelSelector: "app=" + app}
	old, err := k.CoreV1().Pods(depsNS).List(ctx, of)
	if err != nil {
		return err
	}
	if err := k.CoreV1().Pods(depsNS).DeleteCollection(ctx, metav1.DeleteOptions{}, of); err != nil {
		return err
	}
	for { // until they go they look up
		now, err := k.CoreV1().Pods(depsNS).List(ctx, of)
		if err == nil && !slices.ContainsFunc(now.Items, func(p corev1.Pod) bool {
			return slices.ContainsFunc(old.Items, func(o corev1.Pod) bool { return o.UID == p.UID })
		}) {
			break
		}
		if err := pause(ctx, time.Second); err != nil {
			return err
		}
	}
	return k.waitFor(ctx, depsNS, "app="+app, 5*time.Minute, func(int, int, []string) {})
}
