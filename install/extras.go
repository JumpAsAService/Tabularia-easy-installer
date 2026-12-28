package install

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"net"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"sigs.k8s.io/yaml"

	"github.com/JumpAsAService/Tabularia-easy-installer/engine"
)

// The optional components, by name. One description of each (Components) is what the page
// and the terminal draw their questions from, and what the answers are checked against.
const (
	Storage    = "storage"    // an object storage of the person's, in the place of the one made here
	ClickHouse = "clickhouse" // one more engine
	Servers    = "servers"    // more ClickHouse servers next to it
	Scripts    = "scripts"    // Python, R, notebooks and statistics: images Tabularia builds, and a registry for them
	AI         = "ai"
	Git        = "git"
	Registry   = "registry" // images of the person's own, for the Container nodes
)

// Where a ClickHouse server is, or the registry of the scripts.
const (
	Here      = "cluster"  // made here. Its address, password and storage are ours: they cannot be wrong
	Elsewhere = "external" // the person's own
)

// Field is one question of a component.
type Field struct {
	ID       string   `json:"id"`
	Kind     string   `json:"kind"` // text, secret, number, yes, choice
	Choices  []string `json:"choices,omitempty"`
	Default  string   `json:"default,omitempty"`
	Example  string   `json:"example,omitempty"`
	Optional bool     `json:"optional,omitempty"`
	Only     string   `json:"only,omitempty"`  // asked only when «where» is this
	Extra    bool     `json:"extra,omitempty"` // few need it: shown apart
}

// Component is something Tabularia can use besides what the installer makes.
type Component struct {
	ID     string  `json:"id"`
	Fields []Field `json:"fields"`
	Many   int     `json:"many,omitempty"`  // how many there can be; 0 is one
	First  bool    `json:"first,omitempty"` // chosen before Tabularia has data, never after
}

var where = Field{ID: "where", Kind: "choice", Choices: []string{Here, Elsewhere}, Default: Here}

// server is what a ClickHouse server of the person's is made of.
var server = []Field{
	{ID: "host", Kind: "text", Example: "clickhouse.example.com", Only: Elsewhere},
	{ID: "port", Kind: "number", Default: "8443", Only: Elsewhere},
	{ID: "secure", Kind: "yes", Default: "true", Only: Elsewhere},
	{ID: "database", Kind: "text", Default: "default", Only: Elsewhere},
	{ID: "username", Kind: "text", Default: "default", Only: Elsewhere},
	{ID: "password", Kind: "secret", Only: Elsewhere},
	{ID: "memory", Kind: "number", Example: "16", Optional: true, Only: Elsewhere},
	{ID: "collection", Kind: "text", Example: "tabularia_s3", Optional: true, Only: Elsewhere, Extra: true},
	{ID: "s3Endpoint", Kind: "text", Optional: true, Only: Elsewhere, Extra: true},
}

// Components in the order they are asked about and connected.
var Components = []Component{
	{ID: Storage, First: true, Fields: []Field{
		{ID: "endpoint", Kind: "text", Example: "https://s3.eu-west-1.amazonaws.com"},
		{ID: "bucket", Kind: "text", Example: "tabularia"},
		{ID: "region", Kind: "text", Default: "us-east-1"},
		{ID: "accessKey", Kind: "text"},
		{ID: "secretKey", Kind: "secret"},
	}},
	{ID: ClickHouse, Fields: append([]Field{where}, server...)},
	{ID: Servers, Many: 7, Fields: append([]Field{{ID: "name", Kind: "text", Example: "night"}, where}, server...)},
	{ID: Scripts, Fields: []Field{
		where,
		{ID: "repository", Kind: "text", Example: "registry.example.com/tabularia", Only: Elsewhere},
		{ID: "username", Kind: "text", Optional: true, Only: Elsewhere},
		{ID: "password", Kind: "secret", Optional: true, Only: Elsewhere},
		{ID: "ca", Kind: "text", Optional: true, Only: Elsewhere, Extra: true},
	}},
	{ID: AI, Fields: []Field{
		{ID: "kind", Kind: "choice", Choices: []string{"openai_compatible", "anthropic"}, Default: "openai_compatible"},
		{ID: "baseUrl", Kind: "text", Example: "https://api.example.com/v1", Only: "openai_compatible"},
		{ID: "apiKey", Kind: "secret"},
	}},
	{ID: Git, Fields: []Field{
		{ID: "url", Kind: "text", Example: "https://git.example.com/data/flows.git"},
		{ID: "token", Kind: "secret"},
		{ID: "mode", Kind: "choice", Choices: []string{"write", "follow"}, Default: "write"},
		{ID: "branch", Kind: "text", Default: "main", Extra: true},
		{ID: "folder", Kind: "text", Default: "tabularia"},
		{ID: "username", Kind: "text", Default: "git", Extra: true},
	}},
	{ID: Registry, Fields: []Field{
		{ID: "host", Kind: "text", Example: "registry.example.com"},
		{ID: "username", Kind: "text", Optional: true},
		{ID: "password", Kind: "secret", Optional: true},
	}},
}

func known(id string) *Component {
	for i := range Components {
		if Components[i].ID == id {
			return &Components[i]
		}
	}
	return nil
}

func (c *Component) field(id string) *Field {
	for i := range c.Fields {
		if c.Fields[i].ID == id {
			return &c.Fields[i]
		}
	}
	return nil
}

// Answers of one component, by field. Numbers and yes/no are text here too.
type Answers map[string]string

// Asked: the field has a sense with the other answers.
func (f *Field) Asked(a Answers) bool {
	return f.Only == "" || a["where"] == f.Only || a["kind"] == f.Only
}

// Extras are the components asked for. A component that is not in it was not.
type Extras map[string][]Answers

func (x Extras) one(id string) Answers {
	if len(x[id]) == 0 {
		return nil
	}
	return x[id][0]
}

// Where says where ClickHouse is: Here, Elsewhere, or "" when there is none.
func (x Extras) Where() string { return x.one(ClickHouse)["where"] }

func (x Extras) has(id string) bool { return len(x[id]) > 0 }

// outcome is written among the answers once a component was connected, or could not be: it
// is not tried again unasked, and its secrets are Tabularia's from then on.
const (
	outcome   = "done"
	wentWell  = "yes"
	wentBadly = "no"
)

// due are the answers of a component still to be connected.
func (x Extras) due(id string) []Answers {
	return slices.DeleteFunc(slices.Clone(x[id]), func(a Answers) bool { return a[outcome] != "" })
}

// Clean fills the defaults in, and takes out what was not asked.
func (x Extras) Clean() Extras {
	out := Extras{}
	for id, list := range x {
		c := known(id)
		if c == nil {
			out[id] = list // Problems says so
			continue
		}
		for _, a := range list {
			b := Answers{}
			for _, f := range c.Fields { // «where» and «kind» come before what depends on them
				if !f.Asked(b) {
					continue
				}
				v := a[f.ID]
				if f.Kind != "secret" {
					v = strings.TrimSpace(v)
				}
				if v == "" {
					v = f.Default
				}
				if v != "" {
					b[f.ID] = v
				}
			}
			for k, v := range a {
				if k != outcome && c.field(k) == nil {
					b[k] = v
				}
			}
			out[id] = append(out[id], b)
		}
	}
	return out
}

// Problems checks the answers one by one. The keys say where: «ai.apiKey», «servers.1.host».
func (x Extras) Problems() map[string]*engine.Problem {
	bad := map[string]*engine.Problem{}
	for id, list := range x {
		c := known(id)
		if c == nil {
			bad[id] = engine.Fail("extra_unknown", nil, "name", id)
			continue
		}
		if len(list) > max(1, c.Many) {
			bad[id] = engine.Fail("extra_many", nil, "name", id, "max", max(1, c.Many))
		}
		names := map[string]bool{}
		for i, a := range list {
			at := id + "."
			if c.Many > 0 {
				at += strconv.Itoa(i) + "."
			}
			done := a[outcome]
			if done != "" && done != wentWell && done != wentBadly {
				bad[at+outcome] = engine.Fail("extra_choice", nil)
			}
			for k, v := range a {
				if k == outcome {
					continue
				}
				if f := c.field(k); f == nil {
					bad[at+k] = engine.Fail("extra_unknown", nil, "name", at+k)
				} else if p := f.problem(c.ID, v); p != nil {
					bad[at+k] = p
				}
			}
			for _, f := range c.Fields {
				if a[f.ID] == "" && !f.Optional && f.Asked(a) && (done == "" || f.Kind != "secret") { // told forgot the secrets
					bad[at+f.ID] = engine.Fail("extra_missing", nil, "name", at+f.ID)
				}
			}
			if c.Many > 0 {
				if names[a["name"]] {
					bad[at+"name"] = engine.Fail("extra_twice", nil, "name", a["name"])
				}
				names[a["name"]] = true
			}
			if a["username"] == "" && a["password"] != "" && (id == Registry || id == Scripts) {
				bad[at+"username"] = engine.Fail("extra_missing", nil, "name", at+"username")
			}
		}
	}
	// a server outside does not see the storage inside: its queries would find no data
	for i, a := range x[Servers] {
		if a["where"] == Elsewhere && !x.has(Storage) {
			bad[Servers+"."+strconv.Itoa(i)+".where"] = engine.Fail("storage_unseen", nil)
		}
	}
	if x.Where() == Elsewhere && !x.has(Storage) {
		bad[ClickHouse+".where"] = engine.Fail("storage_unseen", nil)
	}
	if len(x.due(Servers)) > 0 && !x.has(ClickHouse) {
		bad[Servers] = engine.Fail("servers_first", nil)
	}
	return bad
}

// FirstProblem gives one of the Problems, always the same one.
func (x Extras) FirstProblem() *engine.Problem {
	bad := x.Problems()
	if len(bad) == 0 {
		return nil
	}
	at := slices.Min(slices.Collect(maps.Keys(bad)))
	if bad[at].Detail == "" {
		bad[at].Detail = at
	}
	return bad[at]
}

var (
	serverName = regexp.MustCompile(`^[a-z][a-z0-9-]{0,22}[a-z0-9]$`)
	bucketName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{1,61}[a-zA-Z0-9]$`)
	hostName   = regexp.MustCompile(`^[a-zA-Z0-9]([a-zA-Z0-9.-]*[a-zA-Z0-9])?$`)
	word       = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

	// in an address: also the names a company gives inside, and those of other alphabets
	addressName = regexp.MustCompile(`^[\p{L}\p{N}_]([\p{L}\p{M}\p{N}._-]*[\p{L}\p{M}\p{N}])?\.?$`)
)

func portOK(s string) bool {
	n, err := strconv.ParseUint(s, 10, 16)
	return err == nil && n > 0
}

// problem of one answer; the empty one is judged by who knows whether it is needed.
func (f *Field) problem(of, v string) *engine.Problem {
	if v == "" {
		return nil
	}
	if f.ID == "ca" {
		if _, err := certificate(v); err != nil {
			return engine.Fail("extra_certificate", err)
		}
		return nil
	}
	if !oneLine(v) || f.Kind != "secret" && !visible(v) {
		return engine.Fail("extra_text", nil)
	}
	wrong := func(ok bool, code string) *engine.Problem {
		if ok {
			return nil
		}
		return engine.Fail(code, nil, "example", f.Example)
	}
	switch f.Kind {
	case "choice":
		return wrong(slices.Contains(f.Choices, v), "extra_choice")
	case "yes":
		return wrong(v == "true" || v == "false", "extra_choice")
	case "number":
		n, err := strconv.Atoi(v)
		return wrong(err == nil && n > 0 && n < 65536, "extra_number")
	}
	switch f.ID {
	case "endpoint", "s3Endpoint", "baseUrl", "url":
		u, err := url.Parse(v)
		if err != nil || u.Host == "" || u.Scheme != "http" && u.Scheme != "https" || strings.ContainsAny(v, "?#") ||
			net.ParseIP(u.Hostname()) == nil && !addressName.MatchString(u.Hostname()) || strings.HasSuffix(u.Host, ":") || u.Port() != "" && !portOK(u.Port()) {
			return engine.Fail("extra_url", nil, "example", f.Example)
		}
		if u.User != nil {
			return engine.Fail("extra_url_secret", nil)
		}
		if of == Git && u.Scheme != "https" {
			return engine.Fail("extra_https", nil)
		}
		return outside(u.Hostname())
	case "host":
		if of == Registry { // host[:port]
			h, port, err := net.SplitHostPort(v)
			if err != nil {
				h, port = v, "443"
			}
			if !portOK(port) || !hostName.MatchString(h) {
				return engine.Fail("extra_host", nil, "example", f.Example)
			}
			return outside(h)
		}
		if !hostName.MatchString(v) {
			return engine.Fail("extra_host", nil, "example", f.Example)
		}
		return outside(v)
	case "repository":
		return repositoryProblem(v, f.Example)
	case "name":
		return wrong(serverName.MatchString(v), "extra_name")
	case "bucket":
		return wrong(bucketName.MatchString(v), "extra_bucket")
	case "collection", "database":
		return wrong(word.MatchString(v), "extra_word")
	}
	return nil
}

// oneLine: a text of a reasonable length, with nothing in it that ends a line or is not seen.
func oneLine(s string) bool {
	return len(s) <= 4000 && !strings.ContainsFunc(s, func(r rune) bool { return unicode.IsControl(r) || r == '\u2028' || r == '\u2029' })
}

// visible: what is read is all there is in it.
func visible(s string) bool {
	return !strings.ContainsFunc(s, func(r rune) bool { return !unicode.IsPrint(r) })
}

// outside refuses this computer's own names: in the cluster they are the pod itself.
func outside(host string) *engine.Problem {
	if ip := net.ParseIP(host); host == "localhost" || strings.HasSuffix(host, ".localhost") || ip != nil && (ip.IsLoopback() || ip.IsUnspecified()) {
		return engine.Fail("extra_localhost", nil, "host", host)
	}
	return nil
}

// ── the file ──

// ReadExtras reads the components from a YAML file: for each its answers, or a list of
// them. ${NAME} is the environment variable with that name, so that the secrets need not
// be in the file.
func ReadExtras(file string) (Extras, error) {
	b, err := os.ReadFile(file)
	if err != nil {
		return nil, engine.Fail("extras_file", err, "file", file)
	}
	var raw map[string]any
	if err := yaml.UnmarshalStrict(b, &raw); err != nil {
		return nil, engine.Fail("extras_file", err, "file", file)
	}
	x := Extras{}
	for id, v := range raw {
		list, many := v.([]any)
		if !many {
			list = []any{v}
		}
		for _, item := range list {
			fields, ok := item.(map[string]any)
			if !ok {
				return nil, engine.Fail("extras_file", fmt.Errorf("%s: not a list of answers", id), "file", file)
			}
			a := Answers{}
			for k, v := range fields {
				switch v.(type) {
				case nil:
					continue
				case map[string]any, []any:
					return nil, engine.Fail("extras_file", fmt.Errorf("%s.%s: not one value", id, k), "file", file)
				}
				s, missing := expand(plainly(v))
				if missing != "" {
					return nil, engine.Fail("extras_env", nil, "name", missing, "field", id+"."+k)
				}
				a[k] = s
			}
			x[id] = append(x[id], a)
		}
	}
	return x.Clean(), nil
}

func plainly(v any) string {
	if f, ok := v.(float64); ok {
		return strconv.FormatFloat(f, 'f', -1, 64)
	}
	return fmt.Sprint(v)
}

var variable = regexp.MustCompile(`^\$\{([A-Za-z_][A-Za-z0-9_]*)\}$`)

// expand only a value that is a variable and nothing else: a password may well have a $ in it.
func expand(s string) (value, missing string) {
	m := variable.FindStringSubmatch(s)
	if m == nil {
		return s, ""
	}
	v, ok := os.LookupEnv(m[1])
	if !ok || v == "" {
		return "", m[1]
	}
	return v, ""
}

// Shown is what may be told of the components: no secret, and how each went.
func (x Extras) Shown() Extras {
	out := Extras{}
	for id, list := range x {
		c := known(id)
		if c == nil {
			continue
		}
		for _, a := range list {
			b := maps.Clone(a)
			for _, f := range c.Fields {
				if f.Kind == "secret" {
					delete(b, f.ID)
				}
			}
			out[id] = append(out[id], b)
		}
	}
	return out
}

// Whole is every component at once, for the plan of whoever draws one.
func Whole() Extras {
	x := Extras{}
	for _, c := range Components {
		if c.ID != Storage {
			x[c.ID] = []Answers{{"where": Here}}
		}
	}
	return x
}

// ── what the installation remembers ──

// The file has secrets: like the keys, only its owner can read it.
const extrasFile = "components.json"

func (h Home) Extras() (Extras, error) {
	x := Extras{}
	if err := h.read(extrasFile, &x); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, h.unread(extrasFile, err)
	}
	return x, nil
}

// merge puts what is asked now over what is there. The servers add up by name; of the rest
// there is one, and the new answers take the place of the old.
func (x Extras) merge(now Extras) Extras {
	out := maps.Clone(x)
	if out == nil {
		out = Extras{}
	}
	for id, list := range now {
		if c := known(id); c == nil || c.Many == 0 {
			out[id] = list
			continue
		}
		all := slices.Clone(out[id])
		for _, a := range list {
			if i := slices.IndexFunc(all, func(b Answers) bool { return b["name"] == a["name"] }); i >= 0 {
				all[i] = a
			} else {
				all = append(all, a)
			}
		}
		out[id] = all
	}
	return out
}

// settle puts together what an installation has and what is asked of it now. Once
// Tabularia has data in a storage, that is its storage; and the ClickHouse made here
// stays, because there may be flows that run on it. What is not in use yet is not settled,
// and when it is not asked again it is not wanted any more.
func settle(has, now Extras, st *State) (Extras, *engine.Problem) {
	if st.Open && st.From == "" && now != nil { // a copy comes with its own
		return now, nil
	}
	if now != nil {
		has = maps.Clone(has)
		for _, id := range st.Pending {
			delete(has, id)
		}
	}
	if a, b := has.one(Storage), now.one(Storage); b != nil && (a == nil || a["endpoint"] != b["endpoint"] || a["bucket"] != b["bucket"]) {
		return has, engine.Fail("storage_settled", nil)
	}
	if has.Where() == Here && now.Where() == Elsewhere || has.Where() == Elsewhere && now.Where() == Here {
		return has, engine.Fail("clickhouse_settled", nil)
	}
	// the images built so far are in the registry it has
	if a, b := has.one(Scripts), now.one(Scripts); a != nil && b != nil && (a["where"] != b["where"] || a["repository"] != b["repository"]) {
		return has, engine.Fail("scripts_settled", nil)
	}
	return has.merge(now), nil
}

// pending are the components that Tabularia is given with its chart and does not have yet:
// one that was refused must not be what the installation is left with.
func (st *State) pending(has, now Extras) (out []string) {
	for _, id := range []string{ClickHouse, Scripts} {
		if now.has(id) && (!has.has(id) || slices.Contains(st.Pending, id)) {
			out = append(out, id)
		}
	}
	return out
}

// given are the components without those that Tabularia does not have yet. The other servers
// come after the first.
func (st *State) given(x Extras) Extras {
	x = maps.Clone(x)
	for _, id := range st.Pending {
		delete(x, id)
	}
	if !x.has(ClickHouse) {
		delete(x, Servers)
	}
	return x
}

// kept are the components a new cluster gets again: what was connected in the one before
// is gone with it, and its secrets were forgotten.
func (x Extras) kept() Extras {
	out := Extras{}
	for id := range x {
		if list := x.due(id); len(list) > 0 {
			out[id] = list
		}
	}
	return out
}

// told marks how the connection of one went, and forgets its secrets.
func (h Home) told(id string, which Answers, well bool) error {
	x, err := h.Extras()
	if err != nil {
		return err
	}
	c := known(id)
	for _, a := range x[id] {
		if a["name"] != which["name"] {
			continue
		}
		for _, f := range c.Fields {
			if f.Kind == "secret" {
				delete(a, f.ID)
			}
		}
		a[outcome] = map[bool]string{true: wentWell, false: wentBadly}[well]
	}
	return h.write(extrasFile, x)
}

// Example is a file for --components, with every component switched off.
func Example(say func(key string) string) string {
	var b strings.Builder
	line := func(format string, args ...any) { fmt.Fprintf(&b, format+"\n", args...) }
	for _, l := range strings.Split(say("cli.example_head"), "\n") {
		line("# %s", l)
	}
	for _, c := range Components {
		line("\n# %s", say("extra."+c.ID+".about"))
		line("# %s:", c.ID)
		for i, f := range c.Fields {
			lead := "    "
			if c.Many > 0 {
				lead = map[bool]string{true: "  - ", false: "    "}[i == 0]
			}
			v := f.Default
			if v == "" {
				v = f.Example
			}
			if v == "" && f.Extra {
				v = `""`
			} else if v == "" {
				v = "${" + strings.ToUpper(c.ID+"_"+f.ID) + "}"
			}
			what := say("extra." + f.ID)
			if c.ID == Scripts && f.ID == "where" {
				what = say("extra.scripts.where")
			}
			if len(f.Choices) > 0 {
				what += ": " + strings.Join(f.Choices, ", ")
			}
			if f.Only != "" {
				what += " (" + f.Only + ")"
			}
			line("#%s%s: %-40s # %s", lead, f.ID, v, what)
		}
	}
	return b.String()
}
