package install

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/JumpAsAService/Tabularia-easy-installer/engine"
)

var ownStorage = Answers{"endpoint": "https://s3.example.com", "bucket": "data", "region": "eu", "accessKey": "AKIA", "secretKey": "very-secret"}

func TestAnswersAreChecked(t *testing.T) {
	for name, c := range map[string]struct {
		x    Extras
		want map[string]string
	}{
		"nothing":           {Extras{}, nil},
		"storage":           {Extras{Storage: {ownStorage}}, nil},
		"unknown":           {Extras{"mail": {{}}}, map[string]string{"mail": "extra_unknown"}},
		"unknown field":     {Extras{AI: {{"kind": "anthropic", "apiKey": "k", "color": "x"}}}, map[string]string{"ai.color": "extra_unknown"}},
		"missing":           {Extras{AI: {{}}}, map[string]string{"ai.baseUrl": "extra_missing", "ai.apiKey": "extra_missing"}},
		"anthropic, no url": {Extras{AI: {{"kind": "anthropic", "apiKey": "k"}}}, nil},
		"this computer":     {Extras{Storage: {{"endpoint": "http://localhost:9000", "bucket": "data", "accessKey": "a", "secretKey": "b"}}}, map[string]string{"storage.endpoint": "extra_localhost"}},
		"key in the url":    {Extras{Git: {{"url": "https://me:token@git.example.com/x.git", "token": "t"}}}, map[string]string{"git.url": "extra_url_secret"}},
		"git without tls":   {Extras{Git: {{"url": "http://git.example.com/x.git", "token": "t"}}}, map[string]string{"git.url": "extra_https"}},
		"registry":          {Extras{Registry: {{"host": "registry.example.com:5000"}}}, nil},
		"registry with url": {Extras{Registry: {{"host": "https://registry.example.com"}}}, map[string]string{"registry.host": "extra_host"}},
		"password alone":    {Extras{Registry: {{"host": "r.example.com", "password": "x"}}}, map[string]string{"registry.username": "extra_missing"}},
		// the mistake to spare: a server in the cloud, and a storage it cannot see
		"cloud server, storage here": {Extras{ClickHouse: {{"where": Elsewhere, "host": "ch.example.com", "password": "p"}}}, map[string]string{"clickhouse.where": "storage_unseen"}},
		"cloud server and storage":   {Extras{Storage: {ownStorage}, ClickHouse: {{"where": Elsewhere, "host": "ch.example.com", "password": "p"}}}, nil},
		"one here":                   {Extras{ClickHouse: {{}}}, nil},
		"more without the first":     {Extras{Servers: {{"name": "night"}}}, map[string]string{"servers": "servers_first"}},
		"twice":                      {Extras{ClickHouse: {{}}, Servers: {{"name": "night"}, {"name": "night"}}}, map[string]string{"servers.1.name": "extra_twice"}},
		"name":                       {Extras{ClickHouse: {{}}, Servers: {{"name": "Night 1"}}}, map[string]string{"servers.0.name": "extra_name"}},
		"two storages":               {Extras{Storage: {ownStorage, ownStorage}}, map[string]string{"storage": "extra_many"}},
	} {
		got := map[string]string{}
		for k, p := range c.x.Clean().Problems() {
			got[k] = p.Code
		}
		if len(got) != len(c.want) {
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
		for k, v := range c.want {
			if got[k] != v {
				t.Errorf("%s: %v, want %v", name, got, c.want)
			}
		}
	}
}

// Every field without a default is asked for or optional, and every example is a good answer.
func TestTheDescriptionsAreWhole(t *testing.T) {
	for _, c := range Components {
		for _, f := range c.Fields {
			for _, v := range append([]string{f.Default, f.Example}, f.Choices...) {
				if p := f.problem(c.ID, v); p != nil {
					t.Errorf("%s.%s: its own %q is refused: %s", c.ID, f.ID, v, p.Code)
				}
			}
			if f.Kind == "choice" && f.Default == "" || f.Kind == "secret" && f.Default+f.Example != "" {
				t.Errorf("%s.%s", c.ID, f.ID)
			}
		}
	}
}

func TestTheFileOfComponents(t *testing.T) {
	file := filepath.Join(t.TempDir(), "c.yaml")
	write := func(s string) { os.WriteFile(file, []byte(s), 0o600) }
	t.Setenv("AI_KEY", "from the environment")
	write("ai:\n  baseUrl: https://ai.example.com/v1\n  apiKey: ${AI_KEY}\nclickhouse: {where: external, host: ch, port: 9440, secure: false, password: a$b}\nservers:\n  - name: night\n  - name: day\n")
	x, err := ReadExtras(file)
	if err != nil {
		t.Fatal(err)
	}
	if a := x.one(AI); a["apiKey"] != "from the environment" || a["kind"] != "openai_compatible" {
		t.Error(a)
	}
	if a := x.one(ClickHouse); a["port"] != "9440" || a["secure"] != "false" || a["password"] != "a$b" || a["database"] != "default" {
		t.Error(a)
	}
	if len(x[Servers]) != 2 || x[Servers][1]["where"] != Here {
		t.Error(x[Servers])
	}
	for s, code := range map[string]string{
		"ai: {apiKey: \"${NOT_THERE_AT_ALL}\"}": "extras_env", "ai: yes please": "extras_file", "ai: [": "extras_file", "ai: {apiKey: {a: b}}": "extras_file",
	} {
		write(s)
		if _, err := ReadExtras(file); err == nil || engine.AsProblem(err).Code != code {
			t.Errorf("%s: %v, want %s", s, err, code)
		}
	}
	// the example is a file that can be read, once its lines are switched on
	var lines []string
	for _, l := range strings.Split(Example(func(k string) string { return k }), "\n") {
		if f := strings.TrimPrefix(l, "#"); strings.HasPrefix(f, "    ") || strings.HasPrefix(f, "  - ") || strings.HasSuffix(f, ":") && !strings.Contains(f, ".") {
			lines = append(lines, strings.TrimPrefix(f, " "))
		}
	}
	for _, c := range Components {
		for _, f := range c.Fields {
			if f.Default+f.Example == "" {
				t.Setenv(strings.ToUpper(c.ID+"_"+f.ID), "x")
			}
		}
	}
	write(strings.ReplaceAll(strings.Join(lines, "\n"), "\n   ", "\n   "))
	x, err = ReadExtras(file)
	if err != nil {
		t.Fatalf("%v\n%s", err, strings.Join(lines, "\n"))
	}
	if len(x) != len(Components) || x.FirstProblem() != nil {
		t.Errorf("%v %v", x, x.FirstProblem())
	}
}

func TestTheStorageOfThePersonTakesThePlaceOfOurs(t *testing.T) {
	o, k := opts(), NewKeys("")
	o.Extras = Extras{Storage: {ownStorage}, Registry: {{"host": "r.example.com"}}, ClickHouse: {{"where": Elsewhere, "host": "ch.example.com", "port": "8443", "secure": "true",
		"database": "lake", "username": "me", "password": "ch-secret", "memory": "16"}}}
	m, err := render(values(o, k, "UTC", 0))
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{`STORAGE__ENDPOINT: "https://s3.example.com"`, `STORAGE__BUCKET: "data"`, "very-secret", `CONTAINERS__ENABLED: "true"`,
		`CLICKHOUSE_EXTERNAL__HOST: "ch.example.com"`, `CLICKHOUSE_EXTERNAL__S3_ENDPOINT: "https://s3.example.com"`, `CLICKHOUSE_EXTERNAL__SECURE: "true"`,
		`CLICKHOUSE_EXTERNAL__TRANSPORT: "s3"`, `CLICKHOUSE_EXTERNAL__MAX_MEMORY_USAGE: "5726623061"`, "ch-secret"} {
		if !strings.Contains(m, s) {
			t.Errorf("no %s in the chart", s)
		}
	}
	if strings.Contains(m, k.Storage) {
		t.Error("the keys of a storage that is not there")
	}
	steps := Steps(o, Home(t.TempDir()))
	if err := engine.Validate(steps); err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(steps, func(s engine.Step) bool { return s.ID == StepStorage })
	if !slices.Equal(steps[i].Needs, []string{StepImages}) {
		t.Error("the storage is tried with Tabularia's own image: it must be there")
	}
}

func TestWhatIsSettledStays(t *testing.T) {
	h := Home(t.TempDir())
	st := State{Name: "test", Port: 18080, NodeID: "x", Open: true}
	h.write("state.json", st)
	h.write(extrasFile, Extras{Storage: {ownStorage}})
	o := opts()
	o.Extras = Extras{}
	if got, _ := Settled(o, h); got.Extras.has(Storage) {
		t.Error("before Tabularia is there, a wrong storage can be given up")
	}
	if err := h.close(); err != nil {
		t.Fatal(err)
	}
	if got, _ := Settled(o, h); !got.Extras.has(Storage) || Refused(o, h) != nil {
		t.Error("the storage with the data in it was given up")
	}
	o.Extras = Extras{Storage: {{"endpoint": "https://other.example.com", "bucket": "data"}}}
	if p := Refused(o, h); p == nil || p.Code != "storage_settled" {
		t.Error(p)
	}
	h.write(extrasFile, Extras{Servers: {{"name": "a", outcome: "yes"}}})
	o.Extras = Extras{Servers: {{"name": "b"}}}
	if got, _ := Settled(o, h); len(got.Extras[Servers]) != 2 || len(got.Extras.due(Servers)) != 1 {
		t.Error(got.Extras)
	}
}

func TestWhatTheTrySays(t *testing.T) {
	s := &connection{host: "ch.example.com", s3: "https://s3.example.com"}
	for said, want := range map[string]string{
		`{"ok": true, "version": "24.8"}`: "",
		`{"ok": false, "step": "storage", "detail": "write: AccessDenied for very-secret"}`: "storage_refused",
		`{"ok": false, "step": "storage_used", "detail": "exports/2025.csv"}`:               "storage_used",
		`{"ok": false, "step": "clickhouse_used", "detail": "_mv_sales"}`:                   "clickhouse_used",
		`{"ok": false, "step": "clickhouse_storage", "detail": "storage: no"}`:              "clickhouse_blind",
		`{"ok": false, "step": "clickhouse_server", "detail": "server: no"}`:                "clickhouse_refused",
		`Traceback with very-secret in it`:                                                  "pod_crash",
	} {
		v, err := tryResult("a warning\n"+said+"\n", s, []string{"very-secret"})
		if want == "" {
			if err != nil || v != "24.8" {
				t.Errorf("%s: %q %v", said, v, err)
			}
			continue
		}
		p := engine.AsProblem(err)
		if p.Code != want || strings.Contains(p.Detail, "very-secret") {
			t.Errorf("%s: %s %s", said, p.Code, p.Detail)
		}
	}
}

// pretended is a Tabularia that takes note of what it is asked.
type pretended struct {
	asked  []string
	bodies map[string]map[string]any
	answer map[string]string // by method and path
}

func (f *pretended) serve(t *testing.T) int {
	f.bodies = map[string]map[string]any{}
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		what := r.Method + " " + strings.TrimPrefix(r.URL.Path, "/api")
		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body)
		if what == "POST /auth/login" {
			if body["password"] != "right" {
				http.Error(w, `{"detail":"no"}`, 401)
				return
			}
			w.Write([]byte(`{"access_token":"tok"}`))
			return
		}
		if r.Header.Get("Authorization") != "Bearer tok" {
			t.Errorf("%s without having signed in", what)
		}
		f.asked, f.bodies[what] = append(f.asked, what), body
		a, ok := f.answer[what]
		if !ok {
			a = "{}"
		}
		if next, ok := f.answer["then "+what]; ok { // from the second time on
			f.answer[what] = next
		}
		if code, rest, no := strings.Cut(a, "!"); no {
			n, _ := strconv.Atoi(code)
			w.WriteHeader(n)
			a = rest
		}
		w.Write([]byte(a))
	}))
	t.Cleanup(s.Close)
	_, port, _ := net.SplitHostPort(s.Listener.Addr().String())
	n, _ := strconv.Atoi(port)
	return n
}

func TestConnecting(t *testing.T) {
	defer func(d time.Duration) { between = d }(between)
	between = time.Millisecond
	for name, c := range map[string]struct {
		id     string
		a      Answers
		answer map[string]string
		asked  []string
		code   string // of the problem
	}{
		"ai": {AI, Answers{"kind": "openai_compatible", "baseUrl": "https://ai.example.com/v1", "apiKey": "s3cret"},
			map[string]string{"POST /ai/providers/test": `{"ok":true,"models":3}`, "GET /ai/providers": `[]`},
			[]string{"POST /ai/providers/test", "GET /ai/providers", "POST /ai/providers"}, ""},
		"ai, there already": {AI, Answers{"kind": "anthropic", "apiKey": "s3cret"},
			map[string]string{"POST /ai/providers/test": `{"ok":true}`, "GET /ai/providers": `[{"id":7,"kind":"anthropic","base_url":""}]`},
			[]string{"POST /ai/providers/test", "GET /ai/providers", "PATCH /ai/providers/7"}, ""},
		"ai, wrong key": {AI, Answers{"kind": "anthropic", "apiKey": "s3cret"},
			map[string]string{"POST /ai/providers/test": `{"ok":false,"code":"key","message":"s3cret is not a key"}`},
			[]string{"POST /ai/providers/test"}, "ai_refused"},
		"git": {Git, Answers{"url": "https://git.example.com/x.git", "token": "s3cret", "branch": "main", "mode": "follow"},
			map[string]string{"POST /admin/git/check": `{"ok":true}`}, []string{"POST /admin/git/check", "PUT /admin/git"}, ""},
		"git, refused": {Git, Answers{"url": "https://git.example.com/x.git", "token": "s3cret", "mode": "write"},
			map[string]string{"POST /admin/git/check": `{"ok":false,"detail":"401 with s3cret"}`}, []string{"POST /admin/git/check"}, "git_refused"},
		"registry": {Registry, Answers{"host": "r.example.com"},
			map[string]string{"GET /admin/registries": `{"registries":[]}`, "POST /admin/registries": `{"id":4}`, "POST /admin/registries/4/test": `{"ok":true}`},
			[]string{"GET /admin/registries", "POST /admin/registries", "POST /admin/registries/4/test"}, ""},
		"registry, there already": {Registry, Answers{"host": "r.example.com", "username": "me", "password": "s3cret"},
			map[string]string{"GET /admin/registries": `{"registries":[{"id":9,"host":"r.example.com","username":"me"}]}`, "POST /admin/registries/9/test": `{"ok":true}`},
			[]string{"GET /admin/registries", "PUT /admin/registries/9", "POST /admin/registries/9/test"}, ""},
		"registry, refused": {Registry, Answers{"host": "r.example.com", "username": "me", "password": "s3cret"},
			map[string]string{"GET /admin/registries": `{"registries":[]}`, "POST /admin/registries": `{"id":4}`, "POST /admin/registries/4/test": `{"ok":false,"message":"no"}`},
			[]string{"GET /admin/registries", "POST /admin/registries", "POST /admin/registries/4/test", "DELETE /admin/registries/4"}, "registry_refused"},
		"server": {Servers, Answers{"name": "night", "where": Elsewhere, "host": "ch.example.com", "port": "8443", "password": "s3cret"},
			map[string]string{"POST /admin/clickhouse-servers/night/check": `{"ok":true}`, "GET /admin/clickhouse-servers": `{"servers":[{"name":"night","ready":true}]}`,
				"GET /admin/settings-rollout":      `{"components":[{"component":"engine","pending":true,"pods":1,"ready":1},{"component":"gateway","pods":1,"ready":1}]}`,
				"then GET /admin/settings-rollout": `{"components":[{"component":"engine","pods":1,"ready":1}]}`},
			[]string{"POST /admin/clickhouse-servers/night/check", "PUT /admin/clickhouse-servers/night",
				"GET /admin/settings-rollout", "POST /admin/settings-rollout", "GET /admin/settings-rollout", "GET /admin/clickhouse-servers"}, ""},
		"server, refused": {Servers, Answers{"name": "night", "where": Elsewhere, "host": "ch.example.com", "port": "8443", "password": "s3cret"},
			map[string]string{"POST /admin/clickhouse-servers/night/check": `{"ok":false,"steps":[{"step":"server","ok":false,"detail":"no s3cret"}]}`},
			[]string{"POST /admin/clickhouse-servers/night/check"}, "server_refused"},
		"scripts": {Scripts, Answers{"where": Elsewhere, "repository": "r.example.com/x", "username": "me", "password": "s3cret"},
			map[string]string{"POST /admin/scripting/storage/test": `{"ok":true}`}, []string{"PUT /admin/scripting/storage", "POST /admin/scripting/storage/test"}, ""},
		"scripts, refused": {Scripts, Answers{"where": Here},
			map[string]string{"POST /admin/scripting/storage/test": `{"ok":false,"message":"Could not write"}`}, []string{"PUT /admin/scripting/storage", "POST /admin/scripting/storage/test"}, "scripts_refused"},
	} {
		t.Run(name, func(t *testing.T) {
			f := &pretended{answer: c.answer}
			h, o := Home(t.TempDir()), opts()
			o.Port, o.Password, o.Extras = f.serve(t), "right", Extras{c.id: {c.a}}
			h.write("keys.json", NewKeys(""))
			h.write(extrasFile, o.Extras)
			steps := connections(o, h, func() int64 { return 2 * gb })
			if len(steps) != 1 || !steps[0].Optional {
				t.Fatal(steps)
			}
			_, err := steps[0].Do(t.Context(), engine.NewReporter(c.id, func(engine.Event) {}))
			if !slices.Equal(f.asked, c.asked) {
				t.Errorf("asked %v, want %v", f.asked, c.asked)
			}
			if code := ""; err != nil {
				p := engine.AsProblem(err)
				if code = p.Code; code != c.code || strings.Contains(p.Detail, "s3cret") {
					t.Errorf("%s %s", code, p.Detail)
				}
			} else if c.code != "" {
				t.Error("it went well")
			}
			b, _ := os.ReadFile(h.file(extrasFile))
			if x, _ := h.Extras(); strings.Contains(string(b), "s3cret") || len(x.due(c.id)) != 0 || x.one(c.id)[outcome] != map[bool]string{true: "yes", false: "no"}[c.code == ""] {
				t.Errorf("left in the file: %s", b)
			}
		})
	}
}

func TestAChangedPasswordLeavesTheComponentToDo(t *testing.T) {
	f := &pretended{}
	h, o := Home(t.TempDir()), opts()
	o.Port, o.Password, o.Extras = f.serve(t), "an old one", Extras{AI: {{"kind": "anthropic", "apiKey": "k"}}}
	h.write("keys.json", NewKeys(""))
	h.write(extrasFile, o.Extras)
	steps := connections(o, h, nil)
	var end engine.Event
	if err := engine.Run(context.Background(), []engine.Step{{ID: StepOpen, Do: func(context.Context, *engine.Reporter) (engine.Msg, error) { return engine.Msg{}, nil }}, steps[0]},
		func(e engine.Event) { end = e }); err != nil {
		t.Error("the installation is good also without the AI:", err)
	}
	if !slices.Equal(end.Without, []string{AI}) || end.Problem != nil {
		t.Error(end)
	}
	if x, _ := h.Extras(); len(x.due(AI)) != 1 || len(f.asked) != 0 {
		t.Error("it is not to be done any more")
	}
}

// Refused before Tabularia had it, a component is not what the installation is left with.
func TestWhatWasRefusedCanChange(t *testing.T) {
	theirs, here := Answers{"where": Elsewhere, "repository": "a.example.com/x", "host": "ch.example.com"}, Answers{"where": Here}
	for _, id := range []string{Scripts, ClickHouse} {
		h := Home(t.TempDir())
		st := State{Name: "test", Port: 18080, NodeID: "x"}
		if p := st.pending(Extras{}, Extras{id: {theirs}, AI: {{}}}); !slices.Equal(p, []string{id}) {
			t.Fatalf("%s: pending %v", id, p)
		}
		st.Pending = []string{id}
		h.write("state.json", st)
		h.write(extrasFile, Extras{id: {theirs}, Servers: {{"name": "a", outcome: "yes"}}})

		if o, _ := Settled(Options{}, h); o.Extras.one(id)["where"] != Elsewhere {
			t.Errorf("%s: going on forgot it", id)
		}
		if o := (Options{Extras: Extras{id: {here}}}); Refused(o, h) != nil {
			t.Errorf("%s: it cannot be asked another way", id)
		} else if o, _ = Settled(o, h); o.Extras.one(id)["where"] != Here || !o.Extras.has(Servers) {
			t.Errorf("%s: %v", id, o.Extras)
		} else if p := st.pending(o.Extras, o.Extras); !slices.Equal(p, st.Pending) {
			t.Errorf("%s: settled before Tabularia had it", id)
		}
		if o, _ := Settled(Options{Extras: Extras{AI: {{}}}}, h); o.Extras.has(id) || !o.Extras.has(AI) || !o.Extras.has(Servers) {
			t.Errorf("%s: still in the way of another component: %v", id, o.Extras)
		}

		h.close() // Tabularia is given it
		if Refused(Options{Extras: Extras{id: {here}}}, h) == nil {
			t.Errorf("%s: it was changed after", id)
		}
		has, _ := h.Extras()
		if now, _ := h.State(); now.pending(has, has) != nil {
			t.Errorf("%s: pending again", id)
		}
	}
}

// The name of an address may be of a company's network or of another alphabet; it is a name.
func TestTheNameInAnAddress(t *testing.T) {
	f := known(Storage).field("endpoint")
	for v, fine := range map[string]bool{
		"https://s3.eu-west-1.amazonaws.com": true, "http://my_minio:9000": true, "https://10.0.0.7:9000/": true, "https://[2001:db8::1]:9000": true, "https://магазин.example": true,
		"https://minio.data.svc.cluster.local.:9000/a": true,
		`https://a"b.com`: false, "https://a$(b).com": false, "https://*.svc": false, "https://a:99999": false, "https://a:0": false, "https://a:": false, "https://a?": false, "https://a/#": false,
		"https://[fe80::1%25eth0]/": false,
	} {
		if p := f.problem(Storage, v); (p == nil) != fine {
			t.Errorf("%s: %+v", v, p)
		}
	}
	for v, fine := range map[string]bool{"r.example.com:5000/a/b": true, "docker.io/me": true, "r.example.com/../x": false, "r.example.com:70000/x": false} {
		if p := repositoryProblem(v, ""); (p == nil) != fine {
			t.Errorf("%s: %+v", v, p)
		}
	}
}
