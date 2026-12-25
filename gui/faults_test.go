package gui

import (
	"context"
	"net/http"
	"net/http/cookiejar"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/JumpAsAService/tabularia-installer/engine"
	"github.com/JumpAsAService/tabularia-installer/install"
)

// The address a browser is started with can be read by everybody on this computer.
func TestTheAddressGoodOnce(t *testing.T) {
	s, _, _ := serve(t)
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
	if n := open(s.Once()); n != http.StatusOK {
		t.Errorf("the first opening: %d", n)
	}
	if n := open(s.Once()); n != http.StatusForbidden {
		t.Errorf("somebody else opened it again: %d", n)
	}
	for range 2 { // the terminal's is for its owner, in as many browsers as they like
		if n := open(s.Address()); n != http.StatusOK {
			t.Errorf("the address in the terminal: %d", n)
		}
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
