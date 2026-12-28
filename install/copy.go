package install

import (
	"archive/zip"
	"bytes"
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/JumpAsAService/Tabularia-easy-installer/engine"
	"github.com/JumpAsAService/Tabularia-easy-installer/i18n"
)

// A copy is all there is in an installation, in one file: a zip with the parts below. The
// last one says what it is a copy of, and the index of a zip is at its end: a file cut short
// is never taken for a whole one. Nothing is ever taken out of it by the name it has inside.

// StepCopy saves a copy.
const StepCopy = "copy"

const (
	copyFormat   = 1
	copyEnd      = ".tabularia"
	keysPart     = "keys.json"
	databasePart = "database.dump"
	filesPart    = "files.tar"  // the bucket of the storage made here
	imagesPart   = "images.tar" // the registry of the scripts made here
	notePart     = "copy.json"
)

// Copy is what a copy says of itself.
type Copy struct {
	Format  int       `json:"format"`
	Version string    `json:"version"` // of Tabularia
	Made    time.Time `json:"made"`
	Name    string    `json:"name"`
	Email   string    `json:"email"`
	Port    int       `json:"port"`
	Samples string    `json:"samples,omitempty"`
	Lang    string    `json:"lang,omitempty"`
}

// Saved is a copy as it is told to a person.
type Saved struct {
	File    string          `json:"file"`
	Bytes   int64           `json:"bytes"`
	Made    time.Time       `json:"made"`
	Version string          `json:"version,omitempty"`
	Email   string          `json:"email,omitempty"`
	Bucket  string          `json:"bucket,omitempty"`  // of the person's: its files are not in the copy
	Problem *engine.Problem `json:"problem,omitempty"` // it cannot be used
}

// CopiesDir is where the copies go, unless somebody says otherwise: a folder a person can
// find, and not the installation's, which goes away with it.
func CopiesDir() (string, error) {
	base := os.Getenv("TABULARIA_INSTALLER_HOME")
	if base == "" {
		var err error
		if base, err = os.UserHomeDir(); err != nil {
			return "", err
		}
	}
	return filepath.Join(base, "Tabularia-copies"), nil
}

// Copies are those in that folder, the newest first, and after them the files that look like
// one and cannot be used.
func Copies() []Saved {
	dir, err := CopiesDir()
	if err != nil {
		return nil
	}
	files, _ := filepath.Glob(filepath.Join(dir, "*"+copyEnd))
	var all []Saved
	for _, f := range files {
		c, p := openCopy(f)
		if p != nil {
			all = append(all, Saved{File: f, Problem: p})
			continue
		}
		all = append(all, c.saved())
		c.Close()
	}
	slices.SortStableFunc(all, func(a, b Saved) int { return b.Made.Compare(a.Made) })
	return all
}

// ── reading one ──

// archive is a copy that was opened and looked at.
type archive struct {
	Copy
	*os.File
	zip    *zip.Reader
	bytes  int64
	keys   Keys
	extras Extras
}

func (c *archive) saved() Saved {
	return Saved{File: c.File.Name(), Bytes: c.bytes, Made: c.Made, Version: c.Version, Email: c.Email, Bucket: c.extras.one(Storage)["bucket"]}
}

func (c *archive) part(name string) *zip.File {
	i := slices.IndexFunc(c.zip.File, func(f *zip.File) bool { return f.Name == name })
	if i < 0 {
		return nil
	}
	return c.zip.File[i]
}

// open gives a part to read.
func (c *archive) open(name string) (io.ReadCloser, error) {
	f := c.part(name)
	if f == nil {
		return nil, fmt.Errorf("%s: %w", name, fs.ErrNotExist)
	}
	return f.Open()
}

func (c *archive) read(name string, into any) error {
	r, err := c.open(name)
	if err != nil {
		return err
	}
	defer r.Close()
	b, err := io.ReadAll(io.LimitReader(r, 4<<20))
	if err != nil {
		return err
	}
	return json.Unmarshal(b, into)
}

// size of its parts, as they come out.
func (c *archive) size() (n int64) {
	for _, f := range c.zip.File {
		n += int64(f.UncompressedSize64)
	}
	return n
}

// swollen gives the part with which there is more in the file than its own size. In a copy
// nothing is compressed a second time (writeCopy), and the room it takes is known from the
// file (Checks).
func (c *archive) swollen() (part string, is bool) {
	left := uint64(c.bytes)
	for _, f := range c.zip.File {
		if f.UncompressedSize64 > left {
			return f.Name, true
		}
		left -= f.UncompressedSize64
	}
	return "", false
}

// openCopy opens a copy and says whether this installer can start from it. What is in it is
// read to the end later (whole): it takes minutes.
func openCopy(file string) (_ *archive, p *engine.Problem) {
	i, err := os.Stat(file)
	if err == nil && !i.Mode().IsRegular() {
		return nil, engine.Fail("copy_foreign", errors.New("not a file"), "file", file)
	}
	var f *os.File
	if err == nil {
		f, err = os.Open(file)
	}
	if err != nil {
		return nil, engine.Fail("copy_missing", err, "file", file)
	}
	defer func() {
		if p != nil {
			f.Close()
		}
	}()
	c := &archive{File: f, bytes: i.Size()}
	if c.zip, err = zip.NewReader(f, i.Size()); err != nil {
		if begins(f) { // as ours do
			return nil, engine.Fail("copy_broken", err, "file", file)
		}
		return nil, engine.Fail("copy_foreign", err, "file", file)
	}
	if c.part(notePart) == nil {
		return nil, engine.Fail("copy_foreign", nil, "file", file)
	}
	if name, is := c.swollen(); is {
		return nil, engine.Fail("copy_wrong", errors.New("larger than its file"), "file", file, "field", legible(name))
	}
	broken := func(err error) (*archive, *engine.Problem) {
		return nil, engine.Fail("copy_broken", err, "file", file)
	}
	if err := c.read(notePart, &c.Copy); err != nil {
		return broken(err)
	}
	age, err := compared(c.Version)
	switch {
	case c.Format < 1 || err != nil:
		return nil, engine.Fail("copy_foreign", err, "file", file)
	case c.Format > copyFormat || age > 0:
		return nil, engine.Fail("copy_newer", nil, "here", c.Version, "version", Version)
	}
	if err := errors.Join(c.read(keysPart, &c.keys), c.read(extrasFile, &c.extras)); err != nil {
		return broken(err)
	}
	if c.keys.Fernet == "" || c.part(databasePart) == nil || c.part(filesPart) == nil && !c.extras.has(Storage) {
		return broken(errors.New("a part is missing"))
	}
	if at, p := c.wrong(); p != nil {
		return nil, engine.Fail("copy_wrong", fmt.Errorf("%s: %s", at, p.Code), "file", file, "field", at)
	}
	return c, nil
}

// wrong gives the first answer or key of a copy that no installation would have written, and
// what is the matter with it. A copy may have come from anywhere: what it says is used only
// after this.
func (c *archive) wrong() (at string, p *engine.Problem) {
	bad := map[string]*engine.Problem{}
	unless := func(ok bool, at, code string) {
		if !ok {
			bad[at] = &engine.Problem{Code: code}
		}
	}
	unless(c.Copy.Name == "" || nameOK.MatchString(c.Copy.Name), "name", "bad_name")
	unless(EmailProblem(c.Email) == nil, "email", "bad_email")
	unless(c.Port >= 1024 && c.Port <= 65535, "port", "bad_port")
	unless(c.Samples == "" || c.Samples == NoSamples || (Options{Samples: c.Samples}).size().ID != "", "samples", "bad_samples")
	unless(c.Lang == "" || slices.Contains(i18n.Languages, c.Lang), "lang", "extra_choice")

	k := c.keys
	fernet, err := base64.URLEncoding.DecodeString(k.Fernet)
	unless(err == nil && len(fernet) == 32 && oneLine(k.Fernet), "encryptionKey", "extra_text") // the decoder passes over the ends of a line
	// some may be the person's: of a storage or a server of theirs (Home.Keys)
	for at, v := range map[string]string{"sessionKey": k.JWT, "databasePassword": k.Database, "storagePassword": k.Storage, "clickhousePassword": k.ClickHouse} {
		needed := at == "sessionKey" || at == "databasePassword" || at == "storagePassword" && !c.extras.has(Storage)
		unless(oneLine(v) && (v != "" || !needed), at, "extra_text")
	}
	for at, v := range map[string]string{"registryPassword": k.Registry, "scriptsRootPassword": k.ScriptsRoot, "scriptsPassword": k.Scripts} {
		unless(v == "" || secretMade.MatchString(v), at, "extra_text")
	}
	// what a person chose is only ever given to who asks for a password, whatever is in it;
	// one made here is also shown
	unless(k.AdminPassword != "" && len(k.AdminPassword) <= maxPassword && (!k.AdminMade || oneLine(k.AdminPassword)), "administratorPassword", "extra_text")

	for _, a := range c.extras[Scripts] { // the certificate itself: the name of a file would be of one here
		if a["ca"] != "" && !strings.Contains(a["ca"], pemHead) {
			bad[Scripts+".ca"] = engine.Fail("extra_certificate", nil)
		}
	}
	if len(bad) == 0 {
		bad = c.extras.Problems()
	}
	if len(bad) == 0 {
		return "", nil
	}
	at = slices.Min(slices.Collect(maps.Keys(bad)))
	return legible(at), bad[at]
}

// secretMade is a secret made here (Keys.scriptKeys), which goes through a shell of a pod.
var secretMade = regexp.MustCompile(`^[0-9a-f]{16,72}$`)

// legible is a name out of a file as it can be shown.
func legible(s string) string {
	r := []rune(strings.Map(func(r rune) rune {
		if !unicode.IsPrint(r) {
			return -1
		}
		return r
	}, s))
	return string(r[:min(len(r), 60)])
}

// begins: the file starts as a copy does, whatever came of the rest.
func begins(f io.ReaderAt) bool {
	b := make([]byte, 30+len(keysPart)) // the header of the first file in a zip, and its name
	_, err := f.ReadAt(b, 0)
	return err == nil && bytes.HasPrefix(b, []byte("PK\x03\x04")) && string(b[30:]) == keysPart
}

// whole reads every part to the end: each carries the sum of what was put in it.
func (c *archive) whole(ctx context.Context, r *engine.Reporter) error {
	m := &meter{ctx: ctx, r: r, total: c.size()}
	for _, f := range c.zip.File {
		in, err := f.Open()
		if err == nil {
			_, err = io.Copy(m, in)
			in.Close()
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			return engine.Fail("copy_broken", fmt.Errorf("%q: %w", f.Name, err), "file", c.File.Name())
		}
	}
	return nil
}

// meter counts the bytes that pass and tells them now and then: each telling is kept for
// whoever opens the page later. It is also where a long copy hears that it has to stop.
type meter struct {
	ctx      context.Context
	r        *engine.Reporter
	n, total int64
	told     time.Time
}

func (m *meter) Write(b []byte) (int, error) {
	if err := m.ctx.Err(); err != nil {
		return 0, err
	}
	m.n += int64(len(b))
	if m.total > 0 && time.Since(m.told) > time.Second {
		m.told = time.Now()
		m.r.Progress(min(m.n, m.total), m.total, "bytes")
	}
	return len(b), nil
}

// ── making one ──

// piece is a part to be written: whoever makes it writes it straight into the file.
type piece struct {
	name  string
	write func(io.Writer) error
}

func written(v any) func(io.Writer) error {
	return func(w io.Writer) error {
		e := json.NewEncoder(w)
		e.SetIndent("", "  ")
		return e.Encode(v)
	}
}

// writeCopy makes the file in one move: until it was read again, check included, it has
// another name, and if anything goes wrong it goes away. It never takes the place of another.
func writeCopy(ctx context.Context, unfinished, file string, pieces []piece, r *engine.Reporter, check func(dump io.Reader) error) (size int64, err error) {
	tmp, err := os.CreateTemp(filepath.Dir(file), unfinished) // 0600
	if err != nil {
		return 0, engine.Fail("copy_closed", err, "dir", filepath.Dir(file))
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	z := zip.NewWriter(tmp)
	for _, p := range pieces {
		// what is large in it is compressed already
		w, err := z.CreateHeader(&zip.FileHeader{Name: p.name, Method: zip.Store, Modified: time.Now()})
		if err == nil {
			err = p.write(w)
		}
		if err != nil {
			return 0, fmt.Errorf("%s: %w", p.name, err)
		}
	}
	if err := errors.Join(z.Close(), tmp.Sync()); err != nil {
		return 0, err
	}
	r.Note(engine.M("note.copy_check"))
	r.Progress(0, 0, "") // the count before was of something else
	i, err := tmp.Stat()
	if err != nil {
		return 0, err
	}
	c := &archive{File: tmp, bytes: i.Size()}
	if c.zip, err = zip.NewReader(tmp, i.Size()); err != nil {
		return 0, err
	}
	if err := c.whole(ctx, r); err != nil {
		return 0, err
	}
	dump, err := c.open(databasePart)
	if err != nil {
		return 0, err
	}
	defer dump.Close()
	if err := check(dump); err != nil {
		return 0, err
	}
	if err := tmp.Close(); err != nil {
		return 0, err
	}
	if _, err := os.Lstat(file); err == nil {
		return 0, engine.Fail("copy_exists", nil, "file", file)
	}
	return i.Size(), unlessBusy(func() error { return os.Rename(tmp.Name(), file) })
}

// unfinished is how a copy is called while it is made. Two installations may save in the same
// folder, also of two computers and with the same name: it is of this one alone.
func (st *State) unfinished() string {
	return ".new-" + st.Name + "." + st.NodeID[:min(12, len(st.NodeID))] + ".*"
}

// copyFile is where a copy goes: the file somebody said, or in the folder they said, or in
// the usual one.
func (h Home) copyFile(said string, now time.Time) (string, error) {
	dir := said
	if said == "" {
		var err error
		if dir, err = CopiesDir(); err != nil {
			return "", engine.Fail("copy_closed", err, "dir", "~")
		}
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return "", engine.Fail("copy_closed", err, "dir", dir)
		}
	} else if i, err := os.Stat(said); err != nil || !i.IsDir() {
		if err == nil {
			return "", engine.Fail("copy_exists", nil, "file", said)
		}
		return filepath.Abs(said)
	}
	name := h.name() + "-" + now.Format("2006-01-02-1504")
	for n := 1; ; n++ {
		file := filepath.Join(dir, name+copyEnd)
		if n > 1 { // twice in a minute
			file = filepath.Join(dir, name+"-"+strconv.Itoa(n)+copyEnd)
		}
		if _, err := os.Lstat(file); err != nil {
			return filepath.Abs(file)
		}
	}
}

// SaveSteps saves a copy while people go on working. file is empty for the usual folder.
func SaveSteps(name string, h Home, file string) []engine.Step {
	return []engine.Step{{ID: StepCopy, Do: func(ctx context.Context, r *engine.Reporter) (engine.Msg, error) {
		st, node, err := ours(ctx, name, h)
		switch {
		case err != nil:
			return engine.Msg{}, err
		case st.gone(node):
			return engine.Msg{}, engine.Fail("cluster_gone", nil)
		case node == nil || st.Making != 0 || st.Open:
			return engine.Msg{}, engine.Fail("not_finished", nil)
		case !node.State.Running:
			return engine.Msg{}, engine.Fail("copy_asleep", nil)
		}
		to, err := h.copyFile(file, time.Now())
		if err != nil {
			return engine.Msg{}, err
		}
		saved, err := h.save(ctx, st, node.ID, to, r)
		if err != nil && ctx.Err() != nil { // stopped later than that, the copy is there
			return engine.Msg{}, ctx.Err()
		}
		if p := (*engine.Problem)(nil); errors.As(err, &p) {
			return engine.Msg{}, p
		} else if err != nil {
			if free, ok := freeDisk(filepath.Dir(to)); ok && free < 64<<20 { // whoever was writing says it in its own way
				return engine.Msg{}, engine.Fail("copy_space", err, "dir", filepath.Dir(to), "free", free, "want", int64(gb))
			}
			return engine.Msg{}, engine.Fail("copy_failed", err)
		}
		st.Copy = saved
		if err := h.write("state.json", st); err != nil {
			return engine.Msg{}, engine.Fail("cannot_write", err, "dir", string(h))
		}
		return engine.M("done.copy", "file", saved.File, "size", max(1, (saved.Bytes+5e5)/1e6)), nil
	}}}
}

func (h Home) save(ctx context.Context, st *State, node, to string, r *engine.Reporter) (*Saved, error) {
	r.Note(engine.M("note.copy_look"))
	k, err := connect(h)
	if err != nil {
		return nil, err
	}
	if err := k.waitAPI(ctx, time.Minute); err != nil {
		return nil, err
	}
	version, _, err := inUse(h)
	if errors.Is(err, errNotWhole) {
		return nil, engine.Fail("not_finished", err)
	} else if err != nil {
		return nil, err
	}
	keys, err := h.Keys()
	if err != nil {
		return nil, err
	}
	extras, err := h.Extras()
	if err != nil {
		return nil, err
	}
	if extras, err = k.withPassword(ctx, st.given(extras)); err != nil {
		return nil, err
	}

	// what is in the node, first as it is and then as it is held for the copy
	var held []*holding
	if !extras.has(Storage) {
		held = append(held, &holding{part: filesPart, claim: "minio", under: storageBucket})
	}
	if extras.one(Scripts)["where"] == Here {
		held = append(held, &holding{part: imagesPart, claim: "registry", without: "_uploads"}) // of builds still at work
	}
	want, err := k.databaseSize(ctx)
	if err != nil {
		return nil, err
	}
	for _, d := range held {
		if err := d.find(ctx, k, node); err != nil {
			return nil, err
		}
		n, err := d.size(ctx, d.from)
		if err != nil {
			return nil, err
		}
		want += n
	}
	dir := filepath.Dir(to)
	takeAway(dir, st.unfinished()) // of a program that was killed: this one has the lock
	if err := room(dir, want); err != nil {
		return nil, err
	}

	if len(held) > 0 {
		all := path.Dir(held[0].to)
		if err := letGo(ctx, node, all); err != nil { // what is left of a program that was killed
			return nil, err
		}
		defer letGo(context.WithoutCancel(ctx), node, all)
	}
	for _, d := range held {
		if err := d.hold(ctx); err != nil {
			return nil, err
		}
	}
	m := &meter{ctx: ctx, r: r}
	pieces := []piece{{keysPart, written(keys)}, {extrasFile, written(extras)}, {databasePart, func(w io.Writer) error {
		r.Note(engine.M("note.copy_database"))
		if err := k.inPod(ctx, "postgres", nil, w, "pg_dump", "-U", "tabularia", "-Fc", "tabularia"); err != nil {
			return err
		}
		// The database names files made after the first look, which may be gone by now, and
		// others that came since: the two looks together have all it names
		for _, d := range held {
			if err := d.hold(ctx); err != nil {
				return err
			}
			n, err := d.size(ctx, d.to)
			if err != nil {
				return err
			}
			m.total += n
		}
		r.Note(engine.M("note.copy_files"))
		return nil
	}}}
	for _, d := range held {
		pieces = append(pieces, piece{d.part, func(w io.Writer) error { return d.pack(ctx, io.MultiWriter(w, m)) }})
	}
	made := Copy{Format: copyFormat, Version: version, Made: time.Now().Truncate(time.Second), Name: st.Name, Email: st.Email, Port: st.Port, Samples: st.Samples, Lang: st.Lang}
	pieces = append(pieces, piece{notePart, written(made)})
	size, err := writeCopy(ctx, st.unfinished(), to, pieces, r, func(dump io.Reader) error {
		return k.inPod(ctx, "postgres", dump, io.Discard, "pg_restore", "--file=/dev/null") // to its last row
	})
	if err != nil {
		return nil, err
	}
	return &Saved{File: to, Bytes: size, Made: made.Made, Version: version, Email: st.Email, Bucket: extras.one(Storage)["bucket"]}, nil
}

// room says so when a copy of that size does not fit.
func room(dir string, want int64) error {
	want += 64 << 20
	if free, ok := freeDisk(dir); ok && free < want {
		return engine.Fail("copy_space", nil, "dir", dir, "free", free, "want", want)
	}
	return nil
}

func (k *clients) databaseSize(ctx context.Context) (int64, error) {
	var out bytes.Buffer
	if err := k.inPod(ctx, "postgres", nil, &out, "psql", "-U", "tabularia", "-Atc", "SELECT pg_database_size('tabularia')", "tabularia"); err != nil {
		return 0, err
	}
	return strconv.ParseInt(strings.TrimSpace(out.String()), 10, 64)
}

// withPassword puts back the password of a registry of the person's. It was forgotten here
// once it was in the cluster (told), and the next cluster will want it.
func (k *clients) withPassword(ctx context.Context, x Extras) (Extras, error) {
	a := x.one(Scripts)
	if a == nil || a["where"] == Here || a["username"] == "" || a["password"] != "" {
		return x, nil
	}
	s, err := k.CoreV1().Secrets(scriptSpaces[0]).Get(ctx, registrySecret, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return x, nil
	} else if err != nil {
		return nil, err
	}
	var is struct {
		Auths map[string]struct{ Password, Auth string }
	}
	if err := json.Unmarshal(s.Data[".dockerconfigjson"], &is); err != nil {
		return nil, err
	}
	a, x = maps.Clone(a), maps.Clone(x)
	for _, way := range is.Auths {
		both, _ := base64.StdEncoding.DecodeString(way.Auth)
		_, second, _ := strings.Cut(string(both), ":")
		a["password"] = cmp.Or(way.Password, second)
	}
	x[Scripts] = []Answers{a}
	return x, nil
}

// ── the folders of the node ──

// holding keeps the files of a folder of the node as they are now, with a second name for
// each (a hard link): at once, and in no more room. Whoever writes there always makes a new
// file and gives it the name of the old one, so what is held does not change.
type holding struct {
	part    string // of the copy
	claim   string // whose folder it is
	under   string // the part of it that counts
	without string // names to leave out
	node    string
	from    string
	to      string
}

func (d *holding) find(ctx context.Context, k *clients, node string) (err error) {
	d.node = node
	d.from, err = k.folder(ctx, d.claim)
	d.to = path.Join(path.Dir(d.from), ".tabularia-copy", d.claim) // on the same disk, or there is no second name
	d.from = path.Join(d.from, d.under)
	return err
}

// folder asks Kubernetes where on the node a claim has its files.
func (k *clients) folder(ctx context.Context, claim string) (string, error) {
	c, err := k.CoreV1().PersistentVolumeClaims(depsNS).Get(ctx, claim, metav1.GetOptions{})
	if err != nil {
		return "", err
	}
	v, err := k.CoreV1().PersistentVolumes().Get(ctx, c.Spec.VolumeName, metav1.GetOptions{})
	if err != nil {
		return "", err
	}
	dir := ""
	if v.Spec.HostPath != nil {
		dir = v.Spec.HostPath.Path
	} else if v.Spec.Local != nil {
		dir = v.Spec.Local.Path
	}
	if !path.IsAbs(dir) || path.Dir(path.Clean(dir)) == "/" {
		return "", fmt.Errorf("%s: no folder of the node, but %q", claim, dir)
	}
	return path.Clean(dir), nil
}

func (d *holding) hold(ctx context.Context) error {
	if _, err := docker(ctx, "exec", d.node, "mkdir", "-p", d.to); err != nil {
		return err
	}
	_, err := docker(ctx, "exec", "--env", "LC_ALL=C", d.node, "cp", "-al", "--update=none", d.from+"/.", d.to+"/")
	return unlessVanished(err)
}

// unlessVanished: a file that went away while the others were being held is no error.
func unlessVanished(err error) error {
	if err == nil {
		return nil
	}
	for l := range strings.Lines(err.Error()) {
		if !strings.HasSuffix(strings.TrimSpace(l), "No such file or directory") {
			return err
		}
	}
	return nil
}

// letGo takes away all that is held.
func letGo(ctx context.Context, node, all string) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	docker(ctx, "exec", node, "pkill", "-f", all) // interrupted, what reads there goes on by itself
	_, err := docker(ctx, "exec", node, "rm", "-rf", all)
	return err
}

// size of a folder once it is packed.
func (d *holding) size(ctx context.Context, dir string) (int64, error) {
	const script = `cd "$1" && find . -name "$2" -prune -o -type f -printf '%s\n' -o -printf '0\n' 2>/dev/null | awk '{ n += 512 + int(($1 + 511) / 512) * 512 } END { printf "%.0f", n }'`
	out, err := docker(ctx, "exec", d.node, "sh", "-c", script, "sh", dir, cmp.Or(d.without, "."+d.claim))
	if err != nil {
		return 0, err
	}
	return strconv.ParseInt(strings.TrimSpace(out), 10, 64)
}

// pack writes the files that are held as a tar. Losing its first name changes a file in the
// eyes of tar, which says so and ends with 1: what is in it is the same. The last word is for
// a docker that ends early, with the same number.
func (d *holding) pack(ctx context.Context, out io.Writer) error {
	const script = `tar -C "$1" --exclude="$2" --numeric-owner --hard-dereference -cf - .; s=$?; [ $s -gt 1 ] || echo whole >&2; exit $s`
	cmd := exec.CommandContext(ctx, "docker", "exec", "--env", "LC_ALL=C", d.node, "sh", "-c", script, "sh", d.to, cmp.Or(d.without, "."+d.claim))
	var said bytes.Buffer
	to := &keeper{w: out}
	cmd.Stdout, cmd.Stderr, cmd.WaitDelay = to, &said, 2*time.Second
	err := cmd.Run()
	if to.err != nil {
		return to.err
	}
	text := strings.TrimSpace(said.String())
	if strings.HasSuffix(text, "whole") && !strings.Contains(text, "shrank") {
		return nil
	}
	return fmt.Errorf("tar: %w\n%s", cmp.Or(err, errors.New("it did not get to the end")), text)
}

// keeper remembers why a write failed: the program that was writing only says that it did.
type keeper struct {
	w   io.Writer
	err error
}

func (k *keeper) Write(b []byte) (int, error) {
	n, err := k.w.Write(b)
	k.err = cmp.Or(k.err, err)
	return n, err
}
