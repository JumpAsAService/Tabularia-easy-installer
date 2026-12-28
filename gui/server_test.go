package gui

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/JumpAsAService/Tabularia-easy-installer/engine"
	"github.com/JumpAsAService/Tabularia-easy-installer/install"
	"github.com/JumpAsAService/Tabularia-easy-installer/licenses"
)

// serve starts a real server on a folder of its own, and gives a browser that has
// already opened the address.
func serve(t *testing.T) (*Server, *http.Client, string) {
	t.Helper()
	t.Setenv("TABULARIA_INSTALLER_HOME", t.TempDir()) // where the copies are looked for
	s, err := Listen(install.Options{Name: "gui-test", Port: 18099}, install.Home(t.TempDir()), "en", "test")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	over := make(chan error, 1)
	go func() { over <- s.Serve(ctx) }()
	t.Cleanup(func() {
		cancel()
		if err := <-over; err != nil {
			t.Error(err)
		}
	})
	jar, _ := cookiejar.New(nil)
	c := &http.Client{Jar: jar, Timeout: 10 * time.Second}
	res, err := c.Get(s.Address())
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusOK || strings.Contains(res.Request.URL.String(), "key") {
		t.Fatalf("the address opened with %s at %s: the key must not stay there", res.Status, res.Request.URL)
	}
	return s, c, "http://" + s.l.Addr().String()
}

func post(t *testing.T, c *http.Client, url, origin, body string) (int, string) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, url, strings.NewReader(body))
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	res, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(b)
}

// The browser was closed and opened again. If it still has the cookie the page is there, if
// not it is told what to do, in its language.
func TestBackFromTheHistory(t *testing.T) {
	s, _, at := serve(t)
	res, err := http.DefaultTransport.RoundTrip(must(http.NewRequest(http.MethodGet, s.Address(), nil)))
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if c := res.Cookies(); len(c) != 1 || c[0].MaxAge <= 0 {
		t.Errorf("the browser forgets it when it closes: %v", c)
	}
	s.lang = ""
	req := must(http.NewRequest(http.MethodGet, at, nil))
	req.Header.Set("Accept-Language", "it")
	if res, err = http.DefaultClient.Do(req); err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if b, _ := io.ReadAll(res.Body); res.StatusCode != http.StatusForbidden || !strings.Contains(string(b), "Apri di nuovo il programma") {
		t.Errorf("%s\n%s", res.Status, b)
	}
}

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

func TestNobodyElseGetsIn(t *testing.T) {
	s, mine, at := serve(t)
	stranger := &http.Client{}
	for name, x := range map[string]struct {
		c    *http.Client
		path string
		host string
		want int
	}{
		"no cookie":                      {stranger, "/", "", 403},
		"no cookie, the keys":            {stranger, "/api/keys", "", 403},
		"no cookie, the state":           {stranger, "/api/state", "", 403},
		"no cookie, only the clothes":    {stranger, "/app.css", "", 200},
		"clothes, by a name that points": {mine, "/app.css", "evil.example", 403},
		"a wrong key":                    {stranger, "/?key=guess", "", 403},
		"a name that points here":        {mine, "/", "evil.example", 403},
		"a name that points here, keyed": {stranger, "/?key=" + s.key, "evil.example", 403},
		"the page itself":                {mine, "/", "", 200},
	} {
		req, _ := http.NewRequest(http.MethodGet, at+x.path, nil)
		if x.host != "" {
			req.Host = x.host
		}
		res, err := x.c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != x.want {
			t.Errorf("%s: %d, want %d", name, res.StatusCode, x.want)
		}
		if csp := res.Header.Get("Content-Security-Policy"); !strings.Contains(csp, "default-src 'none'") || strings.Contains(csp, "unsafe") {
			t.Errorf("%s: policy %q", name, csp)
		}
	}
	for _, origin := range []string{"", "https://evil.example", "null"} {
		if code, _ := post(t, mine, at+"/api/quit", origin, "{}"); code != 403 {
			t.Errorf("origin %q was accepted: %d", origin, code)
		}
	}
}

func TestTheLicences(t *testing.T) {
	_, c, at := serve(t)
	res, err := c.Get(at + "/licenses")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if b, _ := io.ReadAll(res.Body); string(b) != licenses.Text || !strings.HasPrefix(res.Header.Get("Content-Type"), "text/plain") {
		t.Errorf("%s, %d bytes of %s", res.Status, len(b), res.Header.Get("Content-Type"))
	}
}

// The password is shown to who forgot it, also when they chose it.
func TestThePasswordIsShown(t *testing.T) {
	s, c, at := serve(t)
	os.WriteFile(filepath.Join(string(s.home), "keys.json"), []byte(`{"encryptionKey":"x","administratorPassword":"chosen by a person"}`), 0o600)
	res, err := c.Get(at + "/api/keys")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if b, _ := io.ReadAll(res.Body); strings.TrimSpace(string(b)) != `{"password":"chosen by a person"}` {
		t.Errorf("%s", b)
	}
}

func TestRefusedOrders(t *testing.T) {
	s, c, at := serve(t)
	for body, want := range map[string]int{
		`{"action":"install","email":"ada","password":"short","port":80}`: 422,
		`{"action":"uninstall","name":"another"}`:                         422,
		`{"action":"dance"}`: 400,
		`nonsense`:           400,
	} {
		if code, _ := post(t, c, at+"/api/run", at, body); code != want {
			t.Errorf("%s: %d, want %d", body, code, want)
		}
	}
	_, answer := post(t, c, at+"/api/run", at, `{"action":"install","email":"ada","password":"short","port":80}`)
	var bad map[string]engine.Problem
	json.Unmarshal([]byte(answer), &bad)
	if len(bad) != 3 {
		t.Errorf("each field has its own problem: %v", bad)
	}
	if strings.Contains(answer, "short\"") && bad["password"].Code == "" {
		t.Error("the password came back")
	}
	if s.running {
		t.Error("a refused order started something")
	}
}

// A page opened in the middle of a run, and one opened after it, see the whole of it.
func TestThePageSeesTheRunFromTheBeginning(t *testing.T) {
	s, c, at := serve(t)
	half, goOn := make(chan struct{}), make(chan struct{})
	s.mu.Lock()
	s.begin("install", []engine.Step{
		{ID: "one", Do: func(ctx context.Context, r *engine.Reporter) (engine.Msg, error) {
			r.Log("a line\nof a tool")
			return engine.M("done.keys"), nil
		}},
		{ID: "two", Needs: []string{"one"}, Do: func(ctx context.Context, r *engine.Reporter) (engine.Msg, error) {
			close(half)
			<-goOn
			return engine.M("done.keys"), nil
		}},
	})
	s.mu.Unlock()
	<-half
	if code, _ := post(t, c, at+"/api/run", at, `{"action":"start"}`); code != 409 {
		t.Errorf("a second run began beside the first: %d", code)
	}
	read := func(then func()) []engine.Event {
		res, err := c.Get(at + "/api/events")
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		var all []engine.Event
		for lines := bufio.NewScanner(res.Body); lines.Scan(); {
			if j, ok := strings.CutPrefix(lines.Text(), "data: "); ok {
				var e engine.Event
				if err := json.Unmarshal([]byte(j), &e); err != nil {
					t.Fatal(err)
				}
				if all = append(all, e); len(all) == 1 && then != nil {
					then()
				}
			}
		}
		return all
	}
	for _, then := range []func(){func() { close(goOn) }, nil} {
		all := read(then)
		if len(all) == 0 || all[0].Kind != engine.Plan || all[len(all)-1].Kind != engine.Finish {
			t.Fatalf("not the whole run: %v", all)
		}
		for i, e := range all {
			if e.Seq != i+1 {
				t.Errorf("event %d has number %d", i+1, e.Seq)
			}
		}
	}
}

func TestClosingStopsTheRunFirst(t *testing.T) {
	s, err := Listen(install.Options{Name: "gui-test"}, install.Home(t.TempDir()), "en", "test")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	tidy, began := false, make(chan struct{})
	s.mu.Lock()
	s.begin("install", []engine.Step{{ID: "one", Do: func(ctx context.Context, r *engine.Reporter) (engine.Msg, error) {
		close(began)
		<-ctx.Done()
		time.Sleep(50 * time.Millisecond)
		tidy = true
		return engine.Msg{}, ctx.Err()
	}}})
	s.mu.Unlock()
	<-began
	cancel()
	if err := s.Serve(ctx); err != nil {
		t.Fatal(err)
	}
	if !tidy {
		t.Error("it left while a step was still at work")
	}
}

// The × of the page is not a way to break an installation off.
func TestThePageDoesNotCloseAtWork(t *testing.T) {
	s, c, at := serve(t)
	started, end := make(chan bool), make(chan bool)
	s.mu.Lock()
	s.begin("install", []engine.Step{{ID: "one", Do: func(context.Context, *engine.Reporter) (engine.Msg, error) {
		close(started)
		<-end
		return engine.Msg{}, nil
	}}})
	over := s.over
	s.mu.Unlock()
	<-started
	if code, _ := post(t, c, at+"/api/quit", at, "{}"); code != http.StatusConflict {
		t.Errorf("at work it answered %d", code)
	}
	close(end)
	<-over
	if code, _ := post(t, c, at+"/api/quit", at, "{}"); code != http.StatusNoContent {
		t.Errorf("at rest it answered %d", code)
	}
}

func TestState(t *testing.T) {
	_, c, at := serve(t)
	res, err := c.Get(at + "/api/state?lang=it")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var got struct {
		Lang   string
		Text   map[string]string
		Plan   []engine.StepInfo
		Status install.Status
	}
	if err := json.NewDecoder(res.Body).Decode(&got); err != nil {
		t.Fatal(err)
	}
	if got.Lang != "it" || got.Text["ui.install"] != "Installa" || got.Status.Phase != install.Absent {
		t.Errorf("%s, %q, %s", got.Lang, got.Text["ui.install"], got.Status.Phase)
	}
	for _, p := range got.Plan { // the page has a name, a story and a brief for every step
		for _, k := range []string{"step.", "about.", "brief."} {
			if got.Text[k+p.ID] == "" {
				t.Errorf("%s%s is not written", k, p.ID)
			}
		}
	}
}

// The port written in the form is the one that is looked at.
func TestThePortOfTheForm(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a shell script")
	}
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "docker"), []byte("#!/bin/sh\ncase \"$1\" in info) echo '{\"NCPU\":8,\"MemTotal\":33000000000,\"ServerVersion\":\"29.0\",\"DockerRootDir\":\"/\",\"OSType\":\"linux\"}';; *) echo \"Error: No such container: x\" >&2; exit 1;; esac\n"), 0o755)
	t.Setenv("PATH", dir)
	t.Setenv("DOCKER_HOST", "")
	_, c, at := serve(t)
	res, err := c.Get(at + "/api/checks?port=" + at[strings.LastIndex(at, ":")+1:]) // its own, which is taken
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var got []install.Check
	json.NewDecoder(res.Body).Decode(&got)
	if !slices.ContainsFunc(got, func(c install.Check) bool { return c.ID == "port" && c.Level == install.Blocked }) {
		t.Errorf("%+v", got)
	}
}

// Where neither the person nor the computer has said a language, as on many a server, the
// page has the browser's.
func TestTheLanguageOfTheBrowser(t *testing.T) {
	s, c, at := serve(t)
	for said, want := range map[string]string{"": "it", "en": "en"} {
		s.lang = said
		req, _ := http.NewRequest(http.MethodGet, at+"/api/state", nil)
		req.Header.Set("Accept-Language", "it-IT,it;q=0.9,en;q=0.8")
		res, err := c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		var got struct{ Lang string }
		json.NewDecoder(res.Body).Decode(&got)
		if res.Body.Close(); got.Lang != want {
			t.Errorf("said %q: the page speaks %q", said, got.Lang)
		}
	}
}

// The page draws its questions from what the server says, and each wrong answer comes back
// under its own question; a secret never comes back at all.
func TestTheOptionalComponents(t *testing.T) {
	s, c, at := serve(t)
	res, err := c.Get(at + "/api/state?lang=en")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var state struct {
		Text       map[string]string
		Components []install.Component
	}
	if err := json.NewDecoder(res.Body).Decode(&state); err != nil {
		t.Fatal(err)
	}
	if len(state.Components) != len(install.Components) {
		t.Fatalf("%d components reach the page, of %d", len(state.Components), len(install.Components))
	}
	for _, x := range state.Components {
		for _, k := range []string{"extra." + x.ID, "extra." + x.ID + ".about"} {
			if state.Text[k] == "" {
				t.Errorf("%s is not written", k)
			}
		}
		for _, f := range x.Fields {
			if state.Text["extra."+f.ID] == "" {
				t.Errorf("extra.%s is not written", f.ID)
			}
		}
	}

	const secret = "a-key-nobody-should-see"
	code, answer := post(t, c, at+"/api/run", at, `{"action":"install","email":"ada@example.com","port":18099,"extras":{
		"ai":[{"kind":"openai_compatible","apiKey":"`+secret+`"}],
		"clickhouse":[{"where":"cluster"}],
		"servers":[{"name":"night","where":"external","password":"`+secret+`"}]}}`)
	var bad map[string]engine.Problem
	json.Unmarshal([]byte(answer), &bad)
	if code != http.StatusUnprocessableEntity || bad["ai.baseUrl"].Code == "" || bad["servers.0.host"].Code == "" {
		t.Errorf("%d %s", code, answer)
	}
	if _, wrong := bad["ai.apiKey"]; wrong || strings.Contains(answer, secret) {
		t.Errorf("a good answer was refused, or a secret came back: %s", answer)
	}
	if s.running {
		t.Error("a refused order started something")
	}
}

func TestTheScriptsOfThePageAreWhole(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("no node here")
	}
	files, _ := filepath.Glob("web/*.js")
	if len(files) == 0 {
		t.Fatal("no scripts found")
	}
	for _, f := range files {
		src, err := os.Open(f)
		if err != nil {
			t.Fatal(err)
		}
		c := exec.Command(node, "--input-type=module", "--check")
		c.Stdin = src
		if out, err := c.CombinedOutput(); err != nil {
			t.Errorf("%s: %s", f, out)
		}
		src.Close()
	}
}

// Whoever is at the page starts from a copy with one click. The page only says which: it is
// read, and never written; and the one folder it can have opened is that of the copies.
func TestTheCopiesOnThePage(t *testing.T) {
	s, c, at := serve(t)
	state := func() (got struct {
		Copies struct {
			Dir   string
			Shows bool
			Files []install.Saved
		}
	}) {
		res, err := c.Get(at + "/api/state?lang=en")
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		if err := json.NewDecoder(res.Body).Decode(&got); err != nil {
			t.Fatal(err)
		}
		return got
	}
	dir := state().Copies.Dir
	if dir != must(install.CopiesDir()) || state().Copies.Shows {
		t.Errorf("%+v", state().Copies)
	}
	if code, _ := post(t, c, at+"/api/folder", at, "{}"); code != http.StatusNotFound {
		t.Errorf("no screen to open it on: %d", code)
	}
	opened := ""
	s.Show = func(d string) { opened = d }
	if code, _ := post(t, c, at+"/api/folder", at, `{"dir":"/etc"}`); code != http.StatusNoContent || opened != dir {
		t.Errorf("%d, %q was opened", code, opened)
	}
	if code, _ := post(t, c, at+"/api/folder", "http://example.com", "{}"); code != http.StatusForbidden {
		t.Errorf("another page opened it: %d", code)
	}
	bad := filepath.Join(dir, "x.tabularia")
	os.WriteFile(bad, []byte("not a copy"), 0o600)
	if all := state().Copies.Files; len(all) != 1 || all[0].File != bad || all[0].Problem == nil {
		t.Errorf("%+v", all)
	}
	for _, from := range []string{bad, filepath.Join(dir, "nothing"), "/etc/passwd"} {
		body, _ := json.Marshal(map[string]string{"action": "install", "from": from})
		code, answer := post(t, c, at+"/api/run", at, string(body))
		var no map[string]engine.Problem
		json.Unmarshal([]byte(answer), &no)
		if code != http.StatusUnprocessableEntity || !strings.HasPrefix(no["from"].Code, "copy_") || strings.Contains(answer, "root:") {
			t.Errorf("%s: %d %s", from, code, answer)
		}
	}
	if s.running {
		t.Error("something was begun")
	}
}

// What is missing is not installed unless it was accepted, nor when nothing is.
func TestNothingIsInstalledUnasked(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	_, c, at := serve(t)
	for _, body := range []string{`{"action":"needs"}`, `{"action":"needs","accept":true}`} { // no package manager either
		if code, _ := post(t, c, at+"/api/run", at, body); code != http.StatusUnprocessableEntity {
			t.Errorf("%s: %d", body, code)
		}
	}
}
