// Package install knows how to put Tabularia on this computer: a kind cluster of its
// own, what Tabularia needs next to it, and the released chart. It is made of engine
// steps, so that another program can reuse some of them and add its own.
package install

import (
	"cmp"
	"crypto/rand"
	"embed"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"math/big"
	"net"
	"net/mail"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/JumpAsAService/tabularia-installer/engine"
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
	Upgrade  bool   // from an older version: an installation is not taken to a new one unasked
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
	return bad
}

func EmailProblem(s string) *engine.Problem {
	a, err := mail.ParseAddress(s)
	if err != nil || a.Address != s || !strings.Contains(s[strings.LastIndex(s, "@")+1:], ".") {
		return engine.Fail("bad_email", nil)
	}
	return nil
}

// PasswordProblem accepts the empty password: it means «make one for me».
func PasswordProblem(s string) *engine.Problem {
	if s != "" && len([]rune(s)) < MinPassword {
		return engine.Fail("short_password", nil, "min", MinPassword)
	}
	return nil
}

// FreePort is the first port from 8080 nobody is using on this computer.
func FreePort() int {
	for p := firstPort; p < firstPort+100; p++ {
		if portFree(p) {
			return p
		}
	}
	return firstPort
}

func portFree(p int) bool {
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
	Lang    string    `json:"lang,omitempty"`   // chosen when installing, for the commands that come after
	Backup  string    `json:"backup,omitempty"` // the last copy of the database
	NodeID  string    `json:"nodeId,omitempty"` // of the container that is the cluster
	Making  bool      `json:"making,omitempty"` // the cluster was being created
	Since   time.Time `json:"since"`
}

// Settled returns the options of an installation already begun: its cluster has its port
// and its administrator, and going on means going on with those. The sample data can still
// be asked for, or given up.
func Settled(o Options, h Home) (Options, bool) {
	st, err := h.State()
	if err != nil || st == nil || st.NodeID == "" {
		return o, false
	}
	o.Port, o.Email = st.Port, st.Email
	o.Samples, o.Lang = cmp.Or(o.Samples, st.Samples), cmp.Or(o.Lang, st.Lang)
	return o, true
}

// Keys are the secrets of an installation, in a file only its owner can read.
type Keys struct {
	Fernet        string `json:"encryptionKey"`
	JWT           string `json:"sessionKey"`
	Database      string `json:"databasePassword"`
	Storage       string `json:"storagePassword"`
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

func (h Home) file(n string) string { return filepath.Join(string(h), n) }
func (h Home) Kubeconfig() string   { return h.file("kubeconfig") }
func (h Home) KeysFile() string     { return h.file("keys.json") }
func (h Home) ValuesFile() string   { return h.file("values.yaml") }

// State returns nil when there is no installation.
func (h Home) State() (*State, error) {
	var s State
	if err := h.read("state.json", &s); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	return &s, nil
}

func (h Home) Keys() (*Keys, error) {
	var k Keys
	if err := h.read("keys.json", &k); err != nil {
		return nil, err
	}
	return &k, nil
}

func (h Home) read(n string, into any) error {
	b, err := os.ReadFile(h.file(n))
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
	return os.Rename(tmp.Name(), h.file(n))
}

func random(n int) []byte {
	b := make([]byte, n)
	rand.Read(b) // never fails since Go 1.24
	return b
}

// NewKeys makes every secret, and the administrator's password when none was chosen.
func NewKeys(adminPassword string) *Keys {
	k := &Keys{
		Fernet:        base64.URLEncoding.EncodeToString(random(32)),
		JWT:           hex.EncodeToString(random(32)),
		Database:      hex.EncodeToString(random(24)),
		Storage:       hex.EncodeToString(random(24)),
		AdminPassword: adminPassword,
	}
	if adminPassword == "" {
		k.AdminPassword, k.AdminMade = NewPassword(), true
	}
	return k
}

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

// GuidesURL is where the public guides are, and the way to support.
const GuidesURL = "https://github.com/JumpAsAService/Tabularia/tree/main/docs"
