// Package install knows how to put Tabularia on this computer: a kind cluster of its
// own, what Tabularia needs next to it, and the released chart. It is made of engine
// steps, so that another program can reuse some of them and add its own.
package install

import (
	"cmp"
	"context"
	"crypto/rand"
	"embed"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"math/big"
	"net"
	"net/mail"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"sigs.k8s.io/yaml"

	"github.com/JumpAsAService/Tabularia-easy-installer/engine"
)

//go:embed assets
var assets embed.FS

// Version is the release of Tabularia this installer carries.
var Version = func() string {
	b, _ := assets.ReadFile("assets/VERSION")
	return strings.TrimSpace(string(b))
}()

// Options is what a person decides. Everything else is decided here.
type Options struct {
	Name     string // of the cluster
	Port     int    // on this computer
	Email    string // of the administrator
	Password string // empty: one is made
	Samples  string // how much sample data, a Size; empty: not said, which means none
	Lang     string // the person's; empty: not said
	Extras   Extras // the optional components; nil: not said
	Upgrade  bool   // from an older version: an installation is not taken to a new one unasked
	From     string // the copy to start from, until what is in it was put back
}

const (
	DefaultName = "tabularia"
	firstPort   = 8080
	MinPassword = 12
)

var nameOK = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,30}[a-z0-9])?$`)

// Validate checks the answers one by one, so that each field can show its own problem.
func (o Options) Validate() map[string]*engine.Problem {
	bad := map[string]*engine.Problem{}
	if !nameOK.MatchString(o.Name) {
		bad["name"] = engine.Fail("bad_name", nil)
	}
	if o.Port < 1024 || o.Port > 65535 {
		bad["port"] = engine.Fail("bad_port", nil)
	}
	if p := EmailProblem(o.Email); p != nil {
		bad["email"] = p
	}
	if p := PasswordProblem(o.Password); p != nil {
		bad["password"] = p
	}
	if o.Samples != "" && o.Samples != NoSamples && o.size().ID == "" {
		bad["samples"] = engine.Fail("bad_samples", nil)
	}
	maps.Copy(bad, o.Extras.Problems())
	return bad
}

func EmailProblem(s string) *engine.Problem {
	a, err := mail.ParseAddress(s)
	if err != nil || a.Address != s || !oneLine(s) || !visible(s) || !strings.Contains(s[strings.LastIndex(s, "@")+1:], ".") {
		return engine.Fail("bad_email", nil)
	}
	return nil
}

// PasswordProblem accepts the empty password: it means «make one for me».
func PasswordProblem(s string) *engine.Problem {
	switch {
	case s == "":
		return nil
	case len([]rune(s)) < MinPassword:
		return engine.Fail("short_password", nil, "min", MinPassword)
	case len(s) > maxPassword:
		return engine.Fail("long_password", nil, "max", maxPassword)
	case slices.Contains(knownPasswords, strings.ToLower(strings.TrimSpace(s))):
		return engine.Fail("known_password", nil)
	}
	return nil
}

// Tabularia refuses these too (gateway/app/core/passwords.py), but only when it starts: by
// then the cluster is there, with its keys.
const maxPassword = 72 // bytes, as many as bcrypt reads

var knownPasswords = []string{"administrator", "change-me-in-production", "change-me-2026", "123456789012"}

// FreePort is the first port from 8080 nobody is using on this computer.
func FreePort() int { return freeFrom(firstPort) }

func freeFrom(first int) int {
	for p := first; p < first+100; p++ {
		if portFree(p) {
			return p
		}
	}
	return first
}

func portFree(p int) bool {
	// Somebody may be listening only on the other localhost, ::1, which browsers try first;
	// and macOS lets two programs listen on one port. Whoever answers has it.
	for _, ip := range []string{"::1", "127.0.0.1"} {
		if c, err := net.DialTimeout("tcp", net.JoinHostPort(ip, strconv.Itoa(p)), 300*time.Millisecond); err == nil {
			c.Close()
			return false
		}
	}
	l, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(p)))
	if err != nil {
		return false
	}
	l.Close()
	return true
}

// State is what the installer remembers of an installation: enough to recognise its own
// cluster, never what was done (the cluster itself says that).
type State struct {
	Name    string    `json:"name"`
	Port    int       `json:"port"`
	Email   string    `json:"email"`
	Version string    `json:"version"`
	Samples string    `json:"samples,omitempty"`
	Lang    string    `json:"lang,omitempty"`    // chosen when installing, for the commands that come after
	Backup  string    `json:"backup,omitempty"`  // the last copy of the database
	NodeID  string    `json:"nodeId,omitempty"`  // of the container that is the cluster
	Open    bool      `json:"open,omitempty"`    // Tabularia was never installed in it: the components can still change
	Pending []string  `json:"pending,omitempty"` // components asked for later, that Tabularia was not given yet
	Making  int       `json:"making,omitempty"`  // the port of the cluster being created; 0: none is
	Begun   time.Time `json:"begun,omitzero"`    // when, by Docker's clock
	Network int       `json:"network,omitempty"` // the port the colleagues come in by, once they did
	Image   string    `json:"image,omitempty"`   // downloaded for them into this computer's Docker, which did not have it
	Base    string    `json:"base,omitempty"`    // the image of the node, when it was this program that downloaded it
	From    string    `json:"from,omitempty"`    // the copy it starts from, until all of it is back
	Back    time.Time `json:"back,omitzero"`     // when the copy its data came back from was made
	Copy    *Saved    `json:"copy,omitempty"`    // the last one saved
	Since   time.Time `json:"since"`
}

// gone: the cluster was finished once and is not there any more, and its data with it.
func (st *State) gone(node *container) bool {
	return st != nil && st.NodeID != "" && st.Making == 0 && node == nil
}

// owns: the node is this installation's. One whose creation was interrupted has no ID
// written yet, and is known by the port it was being made for and by its age: Docker makes it
// at once, or never. The port alone is not enough, as everybody is given the same one: the
// whole Tabularia of another user would be taken for our half of one, and deleted.
func (st *State) owns(node *container) bool {
	switch {
	case st == nil || node == nil:
		return false
	case st.Making != 0:
		age := node.Created.Sub(st.Begun)
		return node.door() == st.Making && age >= 0 && age < atOnce
	}
	return st.NodeID != "" && node.ID == st.NodeID
}

// has is owns, for who is about to delete the node: one left half made has no data in it yet.
// If there are, it is the whole Tabularia of another user, with the port everybody is given,
// installed in the minutes after ours was interrupted.
func (st *State) has(ctx context.Context, node *container) (bool, error) {
	if !st.owns(node) || st.Making == 0 {
		return st.owns(node), nil
	}
	data, err := hasData(ctx, node.ID)
	return err == nil && !data, err
}

// atOnce is longer than Docker ever takes from being asked for a node to having it.
const atOnce = 5 * time.Minute

// close says that Tabularia is about to have data here, and to be given its components:
// what it stands on is settled.
func (h Home) close() error {
	st, err := h.State()
	if err != nil || st == nil || !st.Open && st.Pending == nil {
		return err
	}
	st.Open, st.Pending = false, nil
	return h.write("state.json", st)
}

// Settled returns the options of an installation already begun: its cluster has its port
// and its administrator, and going on means going on with those. The sample data can still
// be asked for, or given up.
func Settled(o Options, h Home) (Options, bool) {
	st, err := h.State()
	if err != nil || st == nil || st.NodeID == "" {
		return o, false
	}
	o.Port, o.Email, o.From = st.Port, st.Email, st.From
	o.Samples, o.Lang = cmp.Or(o.Samples, st.Samples), cmp.Or(o.Lang, st.Lang)
	if has, err := h.Extras(); err == nil {
		o.Extras, _ = settle(has, o.Extras, st)
	}
	return o, true
}

// Refused says why what is asked cannot be done to the installation that is there.
func Refused(o Options, h Home) *engine.Problem {
	st, err := h.State()
	if err != nil || st == nil || st.NodeID == "" {
		return nil
	}
	has, err := h.Extras()
	if err != nil {
		return engine.AsProblem(err)
	}
	_, p := settle(has, o.Extras, st)
	return p
}

// Remembered fills what is not said now with what was said the last time, when that ended
// before there was a cluster: whoever goes on does not answer twice.
func Remembered(o Options, h Home) Options {
	st, err := h.State()
	if err != nil || st == nil || st.NodeID != "" {
		return o
	}
	if o.Email == "" || o.Email == st.Email { // another administrator is another Tabularia
		o.From = cmp.Or(o.From, st.From)
	}
	o.Email, o.Port = cmp.Or(o.Email, st.Email), cmp.Or(o.Port, st.Port)
	o.Samples, o.Lang = cmp.Or(o.Samples, st.Samples), cmp.Or(o.Lang, st.Lang)
	if has, err := h.Extras(); err == nil && o.Extras == nil {
		o.Extras = has
	}
	if k, err := h.Keys(); err == nil && !k.AdminMade {
		o.Password = cmp.Or(o.Password, k.AdminPassword)
	}
	return o
}

// Keys are the secrets of an installation, in a file only its owner can read.
type Keys struct {
	Fernet        string `json:"encryptionKey"`
	JWT           string `json:"sessionKey"`
	Database      string `json:"databasePassword"`
	Storage       string `json:"storagePassword"`
	ClickHouse    string `json:"clickhousePassword,omitempty"` // since 1.5.5: older installations get one when they ask for the server
	Registry      string `json:"registryPassword,omitempty"`   // of the scripts' images
	ScriptsRoot   string `json:"scriptsRootPassword,omitempty"`
	Scripts       string `json:"scriptsPassword,omitempty"`
	AdminPassword string `json:"administratorPassword"`
	AdminMade     bool   `json:"administratorPasswordGenerated"`
}

// Home is the folder of one installation.
type Home string

// HomeOf gives the folder of the installation with that cluster name.
func HomeOf(name string) (Home, error) {
	base := os.Getenv("TABULARIA_INSTALLER_HOME")
	if base == "" {
		c, err := os.UserConfigDir()
		if err != nil {
			return "", err
		}
		base = filepath.Join(c, "tabularia-installer")
	}
	return Home(filepath.Join(base, name)), nil
}

func (h Home) name() string         { return filepath.Base(string(h)) }
func (h Home) Node() string         { return nodeName(h.name()) } // the container that Docker shows
func (h Home) file(n string) string { return filepath.Join(string(h), n) }
func (h Home) Kubeconfig() string   { return h.file("kubeconfig") }
func (h Home) KeysFile() string     { return h.file("keys.json") }
func (h Home) ValuesFile() string   { return h.file("values.yaml") }

// State returns nil when there is no installation.
func (h Home) State() (*State, error) {
	var s State
	if err := h.read("state.json", &s); errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	} else if err != nil {
		return nil, h.unread("state.json", err)
	}
	return &s, nil
}

// shut: the file is there and cannot be opened. It may be as good as ever.
func shut(err error) bool {
	var opening *fs.PathError
	return errors.As(err, &opening) && !errors.Is(err, fs.ErrNotExist)
}

// unread says why a file that is there gave nothing. Only a damaged one is lost.
func (h Home) unread(n string, err error) *engine.Problem {
	switch {
	case !shut(err):
		return engine.Fail("state_broken", err, "file", h.file(n), "dir", string(h), "node", h.Node())
	case errors.Is(err, fs.ErrPermission):
		return engine.Fail("file_closed", err, "file", h.file(n))
	}
	return engine.Fail("file_busy", err, "file", h.file(n))
}

// Keys reads the keys, from the settings of the chart when their own file was lost: they
// are written there too.
func (h Home) Keys() (*Keys, error) {
	var k Keys
	err := h.read("keys.json", &k)
	if err == nil && k.Fernet != "" {
		return &k, nil
	}
	if shut(err) {
		return nil, h.unread("keys.json", err)
	}
	b, no := os.ReadFile(h.ValuesFile())
	if shut(no) {
		return nil, h.unread("values.yaml", no)
	}
	var v struct {
		Secrets struct{ FernetKey, JWTSecret, DBPassword, StorageSecretKey, ClickhousePassword, AdminPassword string }
	}
	if no == nil && yaml.Unmarshal(b, &v) == nil && v.Secrets.FernetKey != "" {
		s := v.Secrets
		return &Keys{Fernet: s.FernetKey, JWT: s.JWTSecret, Database: s.DBPassword, Storage: s.StorageSecretKey, ClickHouse: s.ClickhousePassword, AdminPassword: s.AdminPassword, AdminMade: madeHere.MatchString(s.AdminPassword)}, nil
	}
	return nil, engine.Fail("keys_lost", cmp.Or(err, errors.New("keys.json: no keys in it")), "file", h.KeysFile())
}

// unlessBusy waits a couple of seconds for a file: on Windows one that another program has
// just opened can be neither replaced nor, for a moment, read.
func unlessBusy(do func() error) error {
	for try := 1; ; try++ {
		err := do()
		never := errors.Is(err, fs.ErrNotExist) || errors.Is(err, fs.ErrPermission) && runtime.GOOS != "windows"
		if err == nil || never || try == 20 {
			return err
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// remove a file, if it is there.
func remove(file string) error {
	if err := unlessBusy(func() error { return os.Remove(file) }); !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

func (h Home) read(n string, into any) error {
	var b []byte
	err := unlessBusy(func() (err error) { b, err = os.ReadFile(h.file(n)); return })
	if err != nil {
		return err
	}
	return json.Unmarshal(b, into)
}

func (h Home) write(n string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return h.writeRaw(n, append(b, '\n'))
}

// writeRaw replaces the file in one move: a computer switched off half way leaves the
// old file or the new one, never half of the keys.
func (h Home) writeRaw(n string, b []byte) error {
	if err := os.MkdirAll(string(h), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(string(h), ".new-*") // 0600
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(b)
	err = errors.Join(err, tmp.Sync(), tmp.Close())
	if err != nil {
		return err
	}
	return unlessBusy(func() error { return os.Rename(tmp.Name(), h.file(n)) })
}

func random(n int) []byte {
	b := make([]byte, n)
	rand.Read(b) // never fails since Go 1.24
	return b
}

// again gives the keys of a cluster that never came to be, or is not there any more, to
// the next one. They locked nothing yet, or a copy of the database that is still here.
func (k *Keys) again(adminPassword string) *Keys {
	n := *k
	if adminPassword != "" {
		n.AdminPassword, n.AdminMade = adminPassword, false
	} else if !k.AdminMade { // there was one of the person's, and now they want none
		n.AdminPassword, n.AdminMade = NewPassword(), true
	}
	return &n
}

// NewKeys makes every secret, and the administrator's password when none was chosen.
func NewKeys(adminPassword string) *Keys {
	k := &Keys{
		Fernet:        base64.URLEncoding.EncodeToString(random(32)),
		JWT:           hex.EncodeToString(random(32)),
		Database:      hex.EncodeToString(random(24)),
		Storage:       hex.EncodeToString(random(24)),
		ClickHouse:    hex.EncodeToString(random(24)),
		AdminPassword: adminPassword,
	}
	k.scriptKeys()
	if adminPassword == "" {
		k.AdminPassword, k.AdminMade = NewPassword(), true
	}
	return k
}

var madeHere = regexp.MustCompile(`^([a-z2-9]{5}-){3}[a-z2-9]{5}$`)

// NewPassword is made to be read and typed: four groups, no letters that look alike.
func NewPassword() string {
	const letters = "abcdefghjkmnpqrstuvwxyz23456789"
	var b strings.Builder
	for i := range 20 {
		if i > 0 && i%5 == 0 {
			b.WriteByte('-')
		}
		n, _ := rand.Int(rand.Reader, big.NewInt(int64(len(letters))))
		b.WriteByte(letters[n.Int64()])
	}
	return b.String()
}

// HelpURL is where to ask for help, or to say that something does not work: in public.
const HelpURL = "https://github.com/JumpAsAService/Tabularia/issues/new/choose"

// GuidesURL is where the public guides are.
const GuidesURL = "https://github.com/JumpAsAService/Tabularia/tree/main/docs"

// RestoreURL is how to put back the copy an upgrade makes.
const RestoreURL = "https://github.com/JumpAsAService/Tabularia/blob/main/docs/deploy/upgrading.md#when-something-goes-wrong"
