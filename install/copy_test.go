package install

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"

	"github.com/JumpAsAService/Tabularia-easy-installer/engine"
)

func silent() *engine.Reporter { return engine.NewReporter("x", func(engine.Event) {}) }

func text(s string) func(io.Writer) error {
	return func(w io.Writer) error { _, err := io.WriteString(w, s); return err }
}

// of is a copy of a Tabularia with some answers, and its parts to change.
func of(c Copy, k *Keys, x Extras) []piece {
	return []piece{{keysPart, written(k)}, {extrasFile, written(x)}, {databasePart, text("the database")}, {filesPart, text("the files")}, {notePart, written(c)}}
}

var theCopy = Copy{Format: copyFormat, Version: Version, Made: time.Date(2026, 12, 27, 10, 30, 0, 0, time.UTC), Name: "other", Email: "bob@example.com", Port: 18081, Samples: "small", Lang: "it"}

// saveIt makes a file of those parts, whether or not they are what a copy has.
func saveIt(t *testing.T, pieces []piece) string {
	t.Helper()
	file := filepath.Join(t.TempDir(), "one"+copyEnd)
	f := must(os.Create(file))
	defer f.Close()
	z := zip.NewWriter(f)
	for _, p := range pieces {
		if err := p.write(must(z.CreateHeader(&zip.FileHeader{Name: p.name}))); err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return file
}

func TestACopyIsWrittenWholeOrNotAtAll(t *testing.T) {
	t.Setenv("TABULARIA_INSTALLER_HOME", t.TempDir())
	h, now := Home(filepath.Join(t.TempDir(), "test")), time.Date(2026, 12, 27, 10, 30, 0, 0, time.Local)
	file := must(h.copyFile("", now))
	dir := must(CopiesDir())
	if file != filepath.Join(dir, "test-2026-12-27-1030.tabularia") {
		t.Fatal(file)
	}
	read := ""
	size, err := writeCopy(t.Context(), ".new-test.*", file, of(theCopy, NewKeys(""), Extras{}), silent(), func(dump io.Reader) error {
		read = string(must(io.ReadAll(dump)))
		return nil
	})
	if err != nil || read != "the database" {
		t.Fatalf("%v, %q was read again", err, read)
	}
	i := must(os.Stat(file))
	if i.Size() != size || runtime.GOOS != "windows" && (i.Mode().Perm() != 0o600 || must(os.Stat(dir)).Mode().Perm() != 0o700) {
		t.Errorf("%d bytes, %v", size, i.Mode())
	}
	if all := Copies(); len(all) != 1 || all[0].Email != "bob@example.com" || all[0].Bytes != size || all[0].Problem != nil {
		t.Errorf("%+v", all)
	}
	if second := must(h.copyFile("", now)); second != filepath.Join(dir, "test-2026-12-27-1030-2.tabularia") {
		t.Error(second)
	}
	if _, err := h.copyFile(file, now); codeOf(err) != "copy_exists" {
		t.Errorf("over another: %v", err)
	}

	stopped, stop := context.WithCancel(t.Context())
	stop()
	fine, no := func(io.Reader) error { return nil }, errors.New("no")
	for name, c := range map[string]struct {
		ctx   context.Context
		file  string
		parts []piece
		check func(io.Reader) error
		code  string
	}{
		"half way":     {t.Context(), "a", []piece{{keysPart, text("{}")}, {databasePart, func(io.Writer) error { return no }}}, fine, "unexpected"},
		"not readable": {t.Context(), "a", of(theCopy, NewKeys(""), Extras{}), func(io.Reader) error { return no }, "unexpected"},
		"interrupted":  {stopped, "a", of(theCopy, NewKeys(""), Extras{}), fine, "stopped"},
		"there is one": {t.Context(), filepath.Base(file), of(theCopy, NewKeys(""), Extras{}), fine, "copy_exists"},
		"no folder":    {t.Context(), "nowhere/a", of(theCopy, NewKeys(""), Extras{}), fine, "copy_closed"},
	} {
		if _, err := writeCopy(c.ctx, ".new-test.*", filepath.Join(dir, c.file), c.parts, silent(), c.check); err == nil || c.code != "stopped" && codeOf(err) != c.code || c.code == "stopped" && !errors.Is(err, context.Canceled) {
			t.Errorf("%s: %v", name, err)
		}
		if left := must(os.ReadDir(dir)); len(left) != 1 || must(os.Stat(file)).Size() != size {
			t.Errorf("%s: %v are left", name, left)
		}
	}
	if err := room(dir, 1<<60); codeOf(err) != "copy_space" {
		t.Errorf("a copy larger than any disk: %v", err)
	}
	if err := room(dir, 0); err != nil {
		t.Error(err)
	}
}

func TestWhatIsNotACopy(t *testing.T) {
	good := saveIt(t, of(theCopy, NewKeys(""), Extras{}))
	b := must(os.ReadFile(good))
	put := func(b []byte) string {
		f := filepath.Join(t.TempDir(), "x"+copyEnd)
		os.WriteFile(f, b, 0o600)
		return f
	}
	with := func(change func(*Copy)) string {
		c := theCopy
		change(&c)
		return saveIt(t, of(c, NewKeys(""), Extras{}))
	}
	touched := bytes.Replace(b, []byte("the files"), []byte("the fires"), 1)
	theirs := of(theCopy, NewKeys(""), Extras{})
	for name, c := range map[string]struct{ file, open, whole string }{
		"a good one":        {good, "", ""},
		"cut short":         {put(b[:len(b)*2/3]), "copy_broken", ""},
		"cut at the index":  {put(b[:len(b)-5]), "copy_broken", ""},
		"a byte is another": {put(touched), "", "copy_broken"},
		"empty":             {put(nil), "copy_foreign", ""},
		"not a zip":         {put([]byte(strings.Repeat("a letter\n", 50))), "copy_foreign", ""},
		"another zip":       {saveIt(t, []piece{{databasePart, text("x")}, {"readme.txt", text("x")}}), "copy_foreign", ""},
		"names of ours":     {saveIt(t, []piece{{"../" + keysPart, text("{}")}, {"/" + notePart, text("{}")}, {databasePart, text("x")}}), "copy_foreign", ""},
		"no database":       {saveIt(t, slices.Delete(slices.Clone(theirs), 2, 3)), "copy_broken", ""},
		"no files":          {saveIt(t, slices.Delete(slices.Clone(theirs), 3, 4)), "copy_broken", ""},
		"their storage":     {saveIt(t, slices.Delete(of(theCopy, NewKeys(""), Extras{Storage: {ownStorage}}), 3, 4)), "", ""},
		"no keys":           {saveIt(t, of(theCopy, &Keys{}, Extras{})), "copy_broken", ""},
		"older":             {with(func(c *Copy) { c.Version = "1.0.0" }), "", ""},
		"newer":             {with(func(c *Copy) { c.Version = "99.0.0" }), "copy_newer", ""},
		"another format":    {with(func(c *Copy) { c.Format = 2 }), "copy_newer", ""},
		"no version":        {with(func(c *Copy) { c.Version = "" }), "copy_foreign", ""},
		"a folder":          {t.TempDir(), "copy_foreign", ""},
		"nothing":           {filepath.Join(t.TempDir(), "x"), "copy_missing", ""},
	} {
		a, p := openCopy(c.file)
		if p != nil {
			if p.Code != c.open {
				t.Errorf("%s: %v", name, p)
			}
			continue
		}
		if err := a.whole(t.Context(), silent()); c.open != "" || codeOf(err) != c.whole {
			t.Errorf("%s: it was opened, and then %v", name, err)
		}
		a.Close()
	}
}

// A copy may come from anywhere: what no installation would have written in it is refused when
// it is opened, before any of it is used.
func TestWhatACopySaysIsChecked(t *testing.T) {
	theirs := Answers{"where": Elsewhere, "repository": "r.example.com/x", "username": "me", "password": "p:w+/=", outcome: "yes"}
	with := func(a Answers, kv ...string) Answers {
		a = maps.Clone(a)
		for i := 0; i < len(kv); i += 2 {
			a[kv[i]] = kv[i+1]
		}
		return a
	}
	night := Answers{"name": "night", "where": Here, outcome: "yes"}
	servers := func(a ...Answers) Extras { return Extras{ClickHouse: {{"where": Here}}, Servers: a} }
	secret := filepath.Join(t.TempDir(), "a file of this computer.pem")
	_, ca, _ := signed(t, nil)
	os.WriteFile(secret, []byte(ca), 0o600)

	type changed struct {
		say    func(*Copy)
		keys   func(*Keys)
		extras Extras
	}
	open := func(c changed) (*archive, *engine.Problem) {
		is, k := theCopy, NewKeys("")
		if c.say != nil {
			c.say(&is)
		}
		if c.keys != nil {
			c.keys(k)
		}
		return openCopy(saveIt(t, of(is, k, c.extras)))
	}
	for field, c := range map[string]changed{
		"name":                  {say: func(c *Copy) { c.Name = "a b" }},
		"email":                 {say: func(c *Copy) { c.Email = "bob@example.com\nx: y" }},
		"email ":                {say: func(c *Copy) { c.Email = "bob\u202e@example.com" }},
		"port":                  {say: func(c *Copy) { c.Port = 80 }},
		"samples":               {say: func(c *Copy) { c.Samples = "small }" }},
		"lang":                  {say: func(c *Copy) { c.Lang = "../en" }},
		"encryptionKey":         {keys: func(k *Keys) { k.Fernet = "short" }},
		"encryptionKey ":        {keys: func(k *Keys) { k.Fernet = k.Fernet[:9] + "\n" + k.Fernet[9:] }},
		"sessionKey":            {keys: func(k *Keys) { k.JWT = "" }},
		"databasePassword":      {keys: func(k *Keys) { k.Database = "a\nb" }},
		"storagePassword":       {keys: func(k *Keys) { k.Storage = "a\u2028b" }},
		"clickhousePassword":    {keys: func(k *Keys) { k.ClickHouse = "a\rb" }},
		"registryPassword":      {keys: func(k *Keys) { k.Registry = "not of ours" }},
		"scriptsRootPassword":   {keys: func(k *Keys) { k.ScriptsRoot = "--help" }},
		"scriptsPassword":       {keys: func(k *Keys) { k.Scripts = "a\nb" }},
		"administratorPassword": {keys: func(k *Keys) { k.AdminPassword = "\x1b[2Jhello" }},
		"servers.0.name":        {extras: servers(with(night, "name", "night\"\nkind: x"))},
		"servers.1.name":        {extras: servers(night, night)},
		"servers.0.done":        {extras: servers(with(night, outcome, "maybe"))},
		"servers.0.where":       {extras: servers(with(night, "where", ""))},
		"servers.0.color":       {extras: servers(with(night, "color", "red"))},
		"scripts.repository":    {extras: Extras{Scripts: {with(theirs, "repository", "r.example.com/$(x)")}}},
		"scripts.ca":            {extras: Extras{Scripts: {with(theirs, "ca", secret)}}},
		"storage.endpoint":      {extras: Extras{Storage: {with(ownStorage, "endpoint", "nowhere", outcome, "yes")}}},
		"storage.endpoint ":     {extras: Extras{Storage: {with(ownStorage, "endpoint", "https://a.\"b.svc")}}},
		"storage.region":        {extras: Extras{Storage: {with(ownStorage, "region", "eu\u200b")}}},
		"mail":                  {extras: Extras{"mail": {{}}}},
	} {
		field = strings.TrimSpace(field)
		if _, p := open(c); p == nil || p.Code != "copy_wrong" || p.Args["field"] != field {
			t.Errorf("%s: %+v", field, p)
		}
	}
	if _, p := open(changed{extras: Extras{"a\x1b[2J" + strings.Repeat("b", 500): {{}}}}); p == nil || len(fmt.Sprint(p.Args["field"])) != 60 || strings.Contains(p.Detail, "\x1b") {
		t.Errorf("a name that is not one is shown as it is: %+v", p)
	}

	for name, c := range map[string]changed{
		"as it is":     {},
		"an older one": {keys: func(k *Keys) { k.ClickHouse, k.Registry, k.ScriptsRoot, k.Scripts = "", "", "", "" }, say: func(c *Copy) { c.Samples, c.Lang = "", "" }},
		"no samples":   {say: func(c *Copy) { c.Samples = NoSamples }},
		// what the keys are when their own file was lost (Home.Keys)
		"keys of theirs": {keys: func(k *Keys) { k.Storage, k.ClickHouse = "wJalr/K7+bPx=", `it's "one": {x} # y` }, extras: Extras{Storage: {ownStorage}}},
		"a password":     {keys: func(k *Keys) { k.AdminPassword, k.AdminMade = "it's: \"mine\" # {ü}\n", false }},
		// they were connected, or refused: their secrets are forgotten by now
		"connected": {extras: Extras{AI: {{"kind": "anthropic", outcome: "yes"}}, Git: {{"url": "https://git.example.com/x.git", "mode": "write", "branch": "main", "folder": "tabularia", "username": "git", outcome: "no"}},
			Registry: {{"host": "registry.example.com", "username": "me", outcome: "no"}}, Scripts: {with(theirs, "ca", ca)}}},
		"a certificate with words": {extras: Extras{Scripts: {with(theirs, "ca", "# of the company\n"+ca)}}},
		"to be connected":          {extras: servers(night, with(night, "name", "day", outcome, "no"), Answers{"name": "noon", "where": Here})},
	} {
		a, p := open(c)
		if p != nil {
			t.Errorf("%s: %v %v", name, p, p.Args)
			continue
		}
		o := opts()
		var err error
		if o.Extras, err = a.extras.withCertificate(); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		if bad := o.Validate(); len(bad) > 0 {
			t.Errorf("%s: it was opened, and cannot be installed: %v", name, bad)
		}
		a.Close()
	}

	// one that was refused can be answered again
	has := Extras{AI: {{"kind": "anthropic", outcome: "no"}}}
	if x := has.merge(Extras{AI: {{"kind": "anthropic", "apiKey": "k"}}}); len(x.Problems()) > 0 || len(x.due(AI)) != 1 {
		t.Errorf("%v %v", x, x.Problems())
	}
}

func TestStartingFromACopy(t *testing.T) {
	keys, extras := NewKeys(""), Extras{AI: {{"kind": "anthropic", outcome: "yes"}}, Servers: {{"name": "night", "where": Here, outcome: "yes"}}, ClickHouse: {{"where": Here}}}
	file := saveIt(t, of(theCopy, keys, extras))
	ask := Options{Name: "test", Lang: "en"}

	pretend(t, by(goodInfo, noNode))
	o, p := FromCopy(t.Context(), ask, nobody(t), file)
	if p != nil || o.Email != "bob@example.com" || o.Port != 18081 || o.Samples != "small" || o.Lang != "en" || o.Name != "test" || o.From != file || len(o.Validate()) > 0 {
		t.Fatalf("%v %+v", p, o)
	}
	l := must(net.Listen("tcp", "127.0.0.1:0"))
	defer l.Close()
	busy := theCopy
	busy.Port = l.Addr().(*net.TCPAddr).Port
	if o, _ := FromCopy(t.Context(), ask, nobody(t), saveIt(t, of(busy, keys, extras))); o.Port == busy.Port || o.Port == 0 {
		t.Errorf("a port in use was taken: %d", o.Port)
	}
	ask.Port = 18082
	if o, _ := FromCopy(t.Context(), ask, nobody(t), file); o.Port != 18082 {
		t.Errorf("the port that was said: %d", o.Port)
	}

	// what is there is never touched, unless it is the same copy, begun and not finished
	pretend(t, by(goodInfo, node("abc", "18080")))
	for name, st := range map[string]State{"finished": {NodeID: "abc"}, "begun": {NodeID: "abc", Open: true}, "from another": {NodeID: "abc", Open: true, From: "x"}} {
		h := remember(t, st)
		was := string(must(os.ReadFile(h.KeysFile()))) + string(must(os.ReadFile(h.file("state.json"))))
		if _, p := FromCopy(t.Context(), ask, h, file); p == nil || p.Code != "copy_live" {
			t.Errorf("%s: %v", name, p)
		}
		if now := string(must(os.ReadFile(h.KeysFile()))) + string(must(os.ReadFile(h.file("state.json")))); now != was {
			t.Errorf("%s: something changed", name)
		}
	}
	h := remember(t, State{NodeID: "abc", Open: true, From: "where it was"})
	h.write("keys.json", keys)
	h.write(extrasFile, extras)
	if o, p := FromCopy(t.Context(), ask, h, file); p != nil || o.Port != 18080 || o.From != file {
		t.Errorf("going on: %v %+v", p, o)
	} else if err := keysStep(t, o, h); err != nil || must(h.State()).From != file {
		t.Errorf("it was moved: %v", err)
	}
	if o, _ := Settled(Options{Name: "test", Extras: Extras{}}, h); o.From != file || !o.Extras.has(AI) {
		t.Errorf("going on without a word: %+v", o)
	}
	pretend(t, `echo "Cannot connect to the Docker daemon" >&2; exit 1`)
	if _, p := FromCopy(t.Context(), ask, h, file); p == nil || p.Code != "docker_stopped" {
		t.Errorf("without Docker: %v", p)
	}
}

func TestTheKeysAreThoseOfTheCopy(t *testing.T) {
	keys := NewKeys("the one of then")
	extras := Extras{AI: {{"kind": "anthropic", outcome: "yes"}}}
	file := saveIt(t, of(theCopy, keys, extras))
	pretend(t, by(goodInfo, noNode))
	for name, h := range map[string]Home{"nobody": nobody(t), "never got to a cluster": remember(t, State{}), "gone": remember(t, State{NodeID: "abc", Backup: "x", Copy: &Saved{File: "y"}})} {
		old, _ := h.Keys()
		os.MkdirAll(h.backups(), 0o700)
		o, p := FromCopy(t.Context(), Options{Name: "test"}, h, file)
		if p != nil {
			t.Fatal(p)
		}
		if err := keysStep(t, o, h); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		st, k, x := must(h.State()), must(h.Keys()), must(h.Extras())
		if *k != *keys || st.From != file || !st.Open || st.NodeID != "" || st.Email != "bob@example.com" || x.one(AI)[outcome] != "yes" {
			t.Errorf("%s: %+v %+v", name, st, x)
		}
		left, _ := filepath.Glob(filepath.Join(h.backups(), "keys-*.json"))
		if name == "gone" {
			var kept Keys
			if len(left) != 1 || h.read(filepath.Join("backups", filepath.Base(left[0])), &kept) != nil || kept != *old || st.Copy == nil {
				t.Errorf("the keys of the copies of the database were lost: %v", left)
			}
		}
		if again := Remembered(Options{Name: "test"}, h); again.From != file || again.Email != st.Email { // it never came to a cluster
			t.Errorf("%s, going on: %+v", name, again)
		}
		if other := Remembered(Options{Name: "test", Email: "eve@example.com"}, h); other.From != "" {
			t.Errorf("%s: somebody else gets the data of the copy", name)
		}
	}
	os.Remove(file)
	h := remember(t, State{NodeID: "abc", Open: true, From: file})
	pretend(t, by(goodInfo, node("abc", "18080")))
	o, _ := Settled(Options{Name: "test"}, h)
	if err := Run(t.Context(), h, Steps(o, h), func(engine.Event) {}); codeOf(err) != "copy_missing" {
		t.Errorf("the file went away: %v", err)
	}
}

func TestTheDataIsBackBeforeTabularia(t *testing.T) {
	o := opts()
	o.From, o.Extras = "x", Extras{ClickHouse: {{"where": Here}}, Scripts: {{"where": Here}}}
	h := Home(t.TempDir())
	needs := func(id string) []string {
		steps := Steps(o, h)
		if err := engine.Validate(steps); err != nil {
			t.Fatal(err)
		}
		i := slices.IndexFunc(steps, func(s engine.Step) bool { return s.ID == id })
		if i < 0 {
			return nil
		}
		for _, n := range steps[i].Needs { // the page places them in this order
			if !slices.ContainsFunc(steps[:i], func(s engine.Step) bool { return s.ID == n }) {
				t.Errorf("%s comes before %s", id, n)
			}
		}
		return steps[i].Needs
	}
	if got := needs(StepRefill); !slices.Equal(got, []string{StepDatabase, StepStorage, Scripts}) {
		t.Error(got)
	}
	if !slices.Contains(needs(StepApp), StepRefill) || !slices.Contains(needs(ClickHouse), StepRefill) {
		t.Error("something starts before the data is back")
	}
	if o.Upgrade = true; needs(StepBackup) != nil || needs(StepRefill) == nil {
		t.Error("a newer installer goes on with the copy, and copies nothing")
	}
	if o.From = ""; needs(StepRefill) != nil {
		t.Error("it was put back already")
	}

	// done once, it is never done again: there is work in there by now
	o.Upgrade, o.From = false, "x"
	h = remember(t, State{NodeID: "abc"})
	pretend(t, "exit 1")
	for _, s := range Steps(o, h) {
		if s.ID == StepRefill {
			if _, err := s.Do(t.Context(), silent()); err != nil {
				t.Error(err)
			}
		}
	}
}

func TestNothingToSave(t *testing.T) {
	asleep := strings.Replace(node("abc", "18080"), `"Running":true`, `"Running":false`, 1)
	for want, c := range map[string]struct {
		st     *State
		docker string
	}{
		"not_installed": {nil, noNode}, "cluster_gone": {&State{NodeID: "abc"}, noNode}, "copy_asleep": {&State{NodeID: "abc"}, asleep},
		"not_finished": {&State{NodeID: "abc", Open: true}, node("abc", "18080")}, "cluster_not_ours": {&State{NodeID: "abc"}, `inspect) echo '[{"Id":"other"}]';; `},
	} {
		dir := t.TempDir()
		t.Setenv("TABULARIA_INSTALLER_HOME", dir)
		pretend(t, by(goodInfo, c.docker))
		h := nobody(t)
		if c.st != nil {
			h = remember(t, *c.st)
		}
		if err := Run(t.Context(), h, SaveSteps("test", h, ""), func(engine.Event) {}); codeOf(err) != want {
			t.Errorf("%v, want %s", err, want)
		}
		if left := must(os.ReadDir(dir)); len(left) > 0 {
			t.Errorf("%s: %v", want, left)
		}
	}
}

// A copy may come from anywhere: only plain files, below the folder they are unpacked in.
func TestTheTarIsSifted(t *testing.T) {
	pack := func(all ...*tar.Header) io.Reader {
		var b bytes.Buffer
		w := tar.NewWriter(&b)
		for _, f := range all {
			if f.Typeflag == tar.TypeReg {
				f.Size = 1
			}
			if err := w.WriteHeader(f); err != nil {
				t.Fatal(err)
			}
			if f.Size > 0 {
				w.Write([]byte("x"))
			}
		}
		w.Close()
		return &b
	}
	var out bytes.Buffer
	if err := sift(pack(&tar.Header{Typeflag: tar.TypeDir, Name: "./", Mode: 0o755}, &tar.Header{Typeflag: tar.TypeReg, Name: "./a/xl.meta", Mode: 0o4755, Uid: 7}), &out); err != nil {
		t.Fatal(err)
	}
	r := tar.NewReader(&out)
	if f := must(r.Next()); f.Name != "./" && f.Name != "." {
		t.Error(f.Name)
	}
	if f := must(r.Next()); f.Name != "a/xl.meta" || f.Mode != 0o755 || f.Uid != 7 || string(must(io.ReadAll(r))) != "x" {
		t.Errorf("%+v", f)
	}
	for _, f := range []*tar.Header{
		{Typeflag: tar.TypeReg, Name: "../x"}, {Typeflag: tar.TypeReg, Name: "a/../../x"}, {Typeflag: tar.TypeReg, Name: "/etc/x"},
		{Typeflag: tar.TypeSymlink, Name: "a", Linkname: "/etc"}, {Typeflag: tar.TypeLink, Name: "a", Linkname: "b"}, {Typeflag: tar.TypeChar, Name: "a"},
	} {
		if err := sift(pack(f), io.Discard); err == nil || !strings.Contains(err.Error(), f.Name) {
			t.Errorf("%s (%c): %v", f.Name, f.Typeflag, err)
		}
	}
}

// A tar can say that a file is large without having it: its holes would be written as zeros.
func TestAFileWithHolesIsNotOfACopy(t *testing.T) {
	record := func(k, v string) string {
		n := len(k) + len(v) + 3
		for len(strconv.Itoa(n))+len(k)+len(v)+3 != n {
			n++
		}
		return fmt.Sprintf("%d %s=%s\n", n, k, v)
	}
	var b bytes.Buffer
	add := func(kind byte, name, body string) {
		h := make([]byte, 512)
		for at, s := range map[int]string{0: name, 100: "0000644", 108: "0000000", 116: "0000000", 124: fmt.Sprintf("%011o", len(body)), 136: "00000000000", 148: "        ", 156: string(kind), 257: "ustar\x0000"} {
			copy(h[at:], s)
		}
		sum := 0
		for _, c := range h {
			sum += int(c)
		}
		copy(h[148:], fmt.Sprintf("%06o\x00 ", sum))
		b.Write(h)
		b.WriteString(body + strings.Repeat("\x00", -len(body)&511))
	}
	add('x', "x", record("GNU.sparse.major", "1")+record("GNU.sparse.minor", "0")+record("GNU.sparse.name", "large")+record("GNU.sparse.realsize", "9000000"))
	add('0', "large", "1\n9000000\n0\n"+strings.Repeat("\x00", 500))
	b.Write(make([]byte, 1024))
	var out bytes.Buffer
	if err := sift(&b, &out); err == nil || !strings.Contains(err.Error(), "large") || out.Len() > 0 {
		t.Errorf("%v, and %d bytes were let through", err, out.Len())
	}
}

// What a copy has in it takes the room of its file and no more: that is how much is looked for
// before anything is made.
func TestNothingInACopyIsLargerThanItsFile(t *testing.T) {
	file := filepath.Join(t.TempDir(), "one"+copyEnd)
	f := must(os.Create(file))
	z := zip.NewWriter(f)
	for _, p := range of(theCopy, NewKeys(""), Extras{}) {
		if p.name == databasePart {
			p.write = text(strings.Repeat("0", 1<<20))
		}
		p.write(must(z.Create(p.name))) // compressed
	}
	z.Close()
	f.Close()
	if _, p := openCopy(file); p == nil || p.Code != "copy_wrong" || p.Args["field"] != databasePart {
		t.Errorf("%+v", p)
	}
}

// The folders of the node, with a docker that runs the commands here.
func TestTheFoldersOfTheNode(t *testing.T) {
	copiesAsTheNode(t)
	asked := pretend(t, `[ "$1" = exec ] || exit 1; shift
while :; do case "$1" in -i) shift;; --env) export "$2"; shift 2;; *) break;; esac; done; shift
[ "$1" = pkill ] && exit 1
exec "$@"
`)
	root := t.TempDir()
	put := func(name, what string) {
		os.MkdirAll(filepath.Dir(filepath.Join(root, name)), 0o755)
		os.WriteFile(filepath.Join(root, name), []byte(what), 0o644)
	}
	put("pvc-1/tabularia/first", "the first")
	put("pvc-1/tabularia/dir with space/goes away", "gone since")
	put("pvc-1/tabularia/_uploads/half", "of a build")
	d := &holding{claim: "minio", node: "n", without: "_uploads", from: filepath.Join(root, "pvc-1/tabularia"), to: filepath.Join(root, ".tabularia-copy/minio")}
	if err := d.hold(t.Context()); err != nil {
		t.Fatal(err)
	}
	os.RemoveAll(filepath.Join(root, "pvc-1/tabularia/dir with space")) // while the database is copied
	put("pvc-1/tabularia/second", strings.Repeat("s", 5000))
	if err := d.hold(t.Context()); err != nil {
		t.Fatal(err)
	}
	var b bytes.Buffer
	if err := d.pack(t.Context(), &b); err != nil {
		t.Fatal(err)
	}
	if n, err := d.size(t.Context(), d.to); err != nil || n > int64(b.Len()) || int64(b.Len()) > n+20480 {
		t.Errorf("%d bytes were said to be %d: %v", b.Len(), n, err)
	}
	if err := d.pack(t.Context(), full{}); !errors.Is(err, errFull) {
		t.Errorf("the disk was full: %v", err)
	}

	into := &holding{claim: "minio", node: "n", from: filepath.Join(root, "pvc-2/tabularia")}
	put("pvc-2/tabularia/of an attempt before", "x")
	if err := into.unpack(t.Context(), bytes.NewReader(b.Bytes())); err != nil {
		t.Fatal(err)
	}
	var got []string
	filepath.WalkDir(into.from, func(p string, e os.DirEntry, _ error) error {
		if !e.IsDir() {
			got = append(got, strings.TrimPrefix(p, into.from+"/")+"="+strconv.Itoa(len(must(os.ReadFile(p)))))
		}
		return nil
	})
	if !slices.Equal(got, []string{"dir with space/goes away=10", "first=9", "second=5000"}) {
		t.Error(got)
	}
	if err := into.unpack(t.Context(), bytes.NewReader(b.Bytes()[:3000])); err == nil {
		t.Error("half of the files were taken for all")
	}

	if err := letGo(t.Context(), "n", filepath.Join(root, ".tabularia-copy")); err != nil {
		t.Fatal(err)
	}
	if left, _ := filepath.Glob(filepath.Join(root, ".*")); len(left) > 0 || string(must(os.ReadFile(filepath.Join(d.from, "first")))) != "the first" {
		t.Errorf("%v is left", left)
	}
	if all := string(must(os.ReadFile(asked))); strings.Contains(all, " prune") {
		t.Error(all)
	}
}

var errFull = errors.New("no space left on device")

type full struct{}

func (full) Write([]byte) (int, error) { return 0, errFull }

func TestWhatVanishedIsNoError(t *testing.T) {
	const gone = "cp: cannot stat '/a/b': No such file or directory"
	for said, fine := range map[string]bool{gone: true, gone + "\n" + gone: true, gone + "\ncp: cannot create hard link '/x' to '/y': No space left on device": false, "Error: No such container: x": false} {
		if err := unlessVanished(errors.New(said)); (err == nil) != fine {
			t.Errorf("%q: %v", said, err)
		}
	}
}

func TestWhatTheClusterKnows(t *testing.T) {
	claim := &corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Name: "minio", Namespace: depsNS}, Spec: corev1.PersistentVolumeClaimSpec{VolumeName: "v"}}
	volume := func(at string) *corev1.PersistentVolume {
		return &corev1.PersistentVolume{ObjectMeta: metav1.ObjectMeta{Name: "v"}, Spec: corev1.PersistentVolumeSpec{PersistentVolumeSource: corev1.PersistentVolumeSource{HostPath: &corev1.HostPathVolumeSource{Path: at}}}}
	}
	for at, fine := range map[string]bool{"/var/local-path-provisioner/pvc-1": true, "/": false, "/var": false, "": false, "pvc-1": false} {
		k := &clients{Interface: fake.NewClientset(claim, volume(at))}
		if got, err := k.folder(t.Context(), "minio"); (err == nil) != fine || fine && got != at {
			t.Errorf("%q: %q %v", at, got, err)
		}
	}

	// the password of the person's registry is only there, by now
	theirs := Extras{Scripts: {{"where": Elsewhere, "repository": "r.example.com/x", "username": "me", outcome: "yes"}}}
	s := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: registrySecret, Namespace: scriptSpaces[0]}, Data: map[string][]byte{corev1.DockerConfigJsonKey: []byte(dockerConfig("r.example.com", "me", "p:w"))}}
	k := &clients{Interface: fake.NewClientset(s)}
	if x, err := k.withPassword(t.Context(), theirs); err != nil || x.one(Scripts)["password"] != "p:w" || theirs.one(Scripts)["password"] != "" {
		t.Errorf("%v %v", x, err)
	}
	k = &clients{Interface: fake.NewClientset()}
	if x, err := k.withPassword(t.Context(), theirs); err != nil || x.one(Scripts)["password"] != "" {
		t.Errorf("without it: %v %v", x, err)
	}
}

// What is read by whoever keeps the file for years.
func TestTheFormatStays(t *testing.T) {
	file := saveIt(t, of(theCopy, NewKeys(""), Extras{}))
	z := must(zip.OpenReader(file))
	defer z.Close()
	var names []string
	for _, f := range z.File {
		names = append(names, f.Name)
	}
	if want := []string{"keys.json", "components.json", "database.dump", "files.tar", "copy.json"}; !slices.Equal(names, want) {
		t.Errorf("%v, want %v", names, want)
	}
	got := map[string]any{}
	json.NewDecoder(must(z.Open("copy.json"))).Decode(&got)
	for k, want := range map[string]any{"format": 1.0, "version": Version, "made": "2026-12-27T10:30:00Z", "name": "other", "email": "bob@example.com", "port": 18081.0, "samples": "small", "lang": "it"} {
		if got[k] != want {
			t.Errorf("%s is %v, want %v", k, got[k], want)
		}
	}
}
