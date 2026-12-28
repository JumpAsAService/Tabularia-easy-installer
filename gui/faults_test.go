package gui

import (
	"archive/zip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/JumpAsAService/Tabularia-easy-installer/engine"
	"github.com/JumpAsAService/Tabularia-easy-installer/install"
)

// The address in the file a browser is started with.
func TestTheAddressGoodOnce(t *testing.T) {
	s, mine, _ := serve(t)
	open := func(at string) int {
		jar, _ := cookiejar.New(nil)
		c := &http.Client{Jar: jar}
		n := 0
		for range 2 { // the second is the same browser, from its history
			res, err := c.Get(at)
			if err != nil {
				t.Fatal(err)
			}
			res.Body.Close()
			n = res.StatusCode
		}
		return n
	}
	at, slow := s.Once(), s.Once()
	if s.Spent(at) || Spent(s.home, at) {
		t.Error("spent before it was opened")
	}
	if n := open(at); n != http.StatusOK {
		t.Errorf("the first opening: %d", n)
	}
	if !s.Spent(at) || !Spent(s.home, at) || s.Spent(slow) || Spent(s.home, slow) {
		t.Error("the one that was opened is spent, and no other")
	}
	if n := open(at); n != http.StatusForbidden {
		t.Errorf("somebody else opened it again: %d", n)
	}
	// a browser that comes from a file shows the cookie only to a page asked for by ours
	res := must(http.DefaultTransport.RoundTrip(must(http.NewRequest(http.MethodGet, s.Once(), nil))))
	b := must(io.ReadAll(res.Body))
	res.Body.Close()
	if res.StatusCode != http.StatusOK || len(res.Cookies()) != 1 || !strings.Contains(string(b), `content="0; url=/"`) || strings.Contains(string(b), "key") {
		t.Errorf("%d %s", res.StatusCode, b)
	}
	if n := open(slow); n != http.StatusOK { // opened twice, because the browser takes its time
		t.Errorf("the other address: %d", n)
	}
	mine.Get(s.Once()) // whoever is in already spends theirs too
	if len(s.good) > 0 {
		t.Error("an address can still be used")
	}
	for range 2 { // the terminal's is for its owner, in as many browsers as they like
		if n := open(s.Address()); n != http.StatusOK {
			t.Errorf("the address in the terminal: %d", n)
		}
	}
}

// The tab was closed and the program is opened again: the page is the one there was.
func TestOpenedAgain(t *testing.T) {
	s, err := Listen(install.Options{Name: "gui-test"}, install.Home(filepath.Join(t.TempDir(), "test")), "en", "1")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	over := make(chan error)
	go func() { over <- s.Serve(ctx) }()
	file := s.home.PageFile()
	for range 100 {
		if _, err := os.Stat(file); err == nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if i, err := os.Stat(file); err != nil || i.Mode().Perm() != 0o600 && runtime.GOOS != "windows" {
		t.Fatalf("the file holds the key: %v %v", i, err)
	}
	at, once := Already(s.home, "1")
	if at != s.Address() || once == at {
		t.Fatalf("%q %q", at, once)
	}
	jar, _ := cookiejar.New(nil)
	if res, err := (&http.Client{Jar: jar}).Get(once); err != nil || res.StatusCode != http.StatusOK {
		t.Errorf("%v %v", res, err)
	}
	if at, _ := Already(s.home, "2"); at != "" {
		t.Error("a newer program shows the page of the old one")
	}
	was, _ := os.ReadFile(file)
	cancel()
	<-over
	if _, err := os.Stat(file); err == nil {
		t.Error("closed, and still looked for")
	}

	// killed, and another program has its port: it hears the question, and does not know the key
	os.WriteFile(file, was, 0o600)
	if at, _ := Already(s.home, "1"); at != "" {
		t.Error("nobody is there")
	}
	l, err := net.Listen("tcp", s.l.Addr().String())
	if err != nil {
		t.Skip(err)
	}
	defer l.Close()
	go http.Serve(l, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(fmt.Sprint(r.URL, r.Header), s.key) {
			t.Error("it was told the key")
		}
		reply(w, http.StatusOK, map[string]string{"address": "http://" + r.Host + "/?key=guess", "once": "http://" + r.Host})
	}))
	if at, _ := Already(s.home, "1"); at != "" {
		t.Errorf("somebody else's page: %s", at)
	}
}

// The page and a terminal on one installation: the page says so, and does nothing.
func TestAnotherInstallerAtWork(t *testing.T) {
	s, c, at := serve(t)
	begun, over, out := make(chan struct{}), make(chan struct{}), make(chan struct{})
	go func() {
		defer close(out)
		install.Run(context.Background(), s.home, []engine.Step{{ID: "a", Do: func(context.Context, *engine.Reporter) (engine.Msg, error) {
			close(begun)
			<-over
			return engine.M("x"), nil
		}}}, func(engine.Event) {})
	}()
	<-begun
	defer func() { close(over); <-out }()
	if n, _ := post(t, c, at+"/api/run", at, `{"action":"start"}`); n != http.StatusAccepted {
		t.Fatal(n)
	}
	s.mu.Lock()
	end := s.over
	s.mu.Unlock()
	<-end
	s.mu.Lock()
	defer s.mu.Unlock()
	if p := s.events[len(s.events)-1].Problem; p == nil || p.Code != "busy_installer" {
		t.Errorf("%+v", p)
	}
}

// «Go on» after an interruption says nothing: the answers are those of the time before.
func TestGoingOnFromThePage(t *testing.T) {
	t.Setenv("PATH", t.TempDir()) // no Docker: the run ends at the checks
	s, c, at := serve(t)
	if n, b := post(t, c, at+"/api/run", at, `{"action":"install"}`); n != http.StatusUnprocessableEntity || !strings.Contains(b, "email") {
		t.Errorf("nothing to go on with: %d %s", n, b)
	}
	os.WriteFile(filepath.Join(string(s.home), "state.json"), []byte(`{"name":"gui-test","port":18099,"email":"ada@example.com","samples":"small"}`), 0o600)
	os.WriteFile(filepath.Join(string(s.home), "keys.json"), []byte(`{"encryptionKey":"x","administratorPassword":"chosen by a person"}`), 0o600)
	if n, b := post(t, c, at+"/api/run", at, `{"action":"install"}`); n != http.StatusAccepted {
		t.Fatal(n, b)
	}
	if o := s.options(); o.Email != "ada@example.com" || o.Samples != "small" || o.Password != "chosen by a person" {
		t.Errorf("the answers were lost: %+v", o)
	}
}

// The password of now, for what signs in to Tabularia, goes with the order also where Tabularia
// is there already.
func TestThePasswordOfNow(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	s, c, at := serve(t)
	os.WriteFile(filepath.Join(string(s.home), "state.json"), []byte(`{"name":"gui-test","port":18099,"email":"ada@example.com","nodeId":"abc"}`), 0o600)
	if n, b := post(t, c, at+"/api/run", at, `{"action":"install","password":"short"}`); n != http.StatusUnprocessableEntity || !strings.Contains(b, "short_password") {
		t.Errorf("%d %s", n, b)
	}
}

// The switch for the colleagues is an order like the others, and what went wrong comes back.
func TestTheSwitchForTheColleagues(t *testing.T) {
	t.Setenv("PATH", t.TempDir()) // no Docker
	s, c, at := serve(t)
	os.WriteFile(filepath.Join(string(s.home), "state.json"), []byte(`{"name":"gui-test","port":18099,"email":"ada@example.com","nodeId":"abc"}`), 0o600)
	for _, action := range []string{"share", "unshare"} {
		if n, b := post(t, c, at+"/api/run", at, `{"action":"`+action+`"}`); n != http.StatusAccepted {
			t.Fatal(action, n, b)
		}
		res, err := c.Get(at + "/api/events")
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(res.Body)
		res.Body.Close()
		if !strings.Contains(string(b), `"id":"`+action+`"`) || !strings.Contains(string(b), "docker_missing") {
			t.Errorf("%s:\n%s", action, b)
		}
	}
}

// «Try again» sends the answers of the form but not the components: with none said they
// are still those of before, and with an empty list there are none.
func TestTryingAgainKeepsTheComponents(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	for name, x := range map[string]struct {
		says string
		want bool
	}{"not said": {"", true}, "none": {`,"extras":{}`, false}} {
		s, c, at := serve(t)
		os.WriteFile(filepath.Join(string(s.home), "state.json"), []byte(`{"name":"gui-test","port":18099,"email":"ada@example.com"}`), 0o600)
		os.WriteFile(filepath.Join(string(s.home), "components.json"), []byte(`{"clickhouse":[{"where":"cluster"}]}`), 0o600)
		_, b := post(t, c, at+"/api/run", at, `{"action":"install","email":"ada@example.com","password":"chosen by a person","port":18099`+x.says+`}`)
		if !strings.Contains(b, "install") {
			t.Fatal(name, b)
		}
		s.mu.Lock()
		end := s.over
		s.mu.Unlock()
		<-end
		s.mu.Lock()
		has := slices.ContainsFunc(s.events[0].Steps, func(p engine.StepInfo) bool { return p.ID == install.ClickHouse })
		s.mu.Unlock()
		if has != x.want {
			t.Errorf("%s: the engine is in the plan: %v", name, has)
		}
	}
}

// It ended at the checks, before the installation remembered anything: a page opened again has
// to know which copy it was, or its form would install an empty Tabularia.
func TestThePageKnowsWhichCopy(t *testing.T) {
	t.Setenv("PATH", t.TempDir()) // no Docker
	s, c, at := serve(t)
	file := filepath.Join(t.TempDir(), "a.tabularia")
	f := must(os.Create(file))
	z := zip.NewWriter(f)
	for _, p := range [][2]string{{"keys.json", `{"encryptionKey":"` + strings.Repeat("A", 43) + `=","sessionKey":"s","databasePassword":"d","storagePassword":"s","administratorPassword":"chosen by a person"}`}, {"components.json", "{}"}, {"database.dump", "d"}, {"files.tar", "f"},
		{"copy.json", `{"format":1,"version":"` + install.Version + `","made":"2026-12-27T10:30:00Z","name":"x","email":"bob@example.com","port":18081}`}} {
		io.WriteString(must(z.Create(p[0])), p[1])
	}
	z.Close()
	f.Close()
	body, _ := json.Marshal(map[string]string{"action": "install", "from": file})
	if n, b := post(t, c, at+"/api/run", at, string(body)); n != http.StatusAccepted {
		t.Fatal(n, b)
	}
	s.mu.Lock()
	over := s.over
	s.mu.Unlock()
	<-over
	res := must(c.Get(at + "/api/state"))
	defer res.Body.Close()
	var got struct {
		Failed bool
		Copies struct{ From string }
		Status install.Status
	}
	if err := json.NewDecoder(res.Body).Decode(&got); err != nil || !got.Failed || got.Copies.From != file || got.Status.Phase != install.Absent {
		t.Errorf("%v %+v", err, got)
	}
}
