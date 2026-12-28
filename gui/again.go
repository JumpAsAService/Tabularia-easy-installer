package gui

import (
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"time"

	"github.com/JumpAsAService/Tabularia-easy-installer/install"
)

// page is what a server leaves in a file of the person's, for the program opened after it:
// who opens the installer again wants the page there was, with its work in it.
type page struct {
	Address string `json:"address"` // with the key
	Pass    string `json:"pass"`    // in the cookie
	Of      string `json:"of"`      // another version has a page of its own
}

func (s *Server) page() page {
	return page{Address: s.Address(), Pass: s.pass, Of: install.Version + " " + s.build}
}

// leave writes the file and gives what takes it away, unless it is another's by then.
// Without it a second program only has a page of its own.
func (s *Server) leave() (away func()) {
	file := s.home.PageFile()
	b, _ := json.Marshal(s.page())
	os.MkdirAll(filepath.Dir(file), 0o700)
	os.Remove(file) // one that is there would keep who may read it
	os.WriteFile(file, b, 0o600)
	return func() {
		if now, err := os.ReadFile(file); err == nil && string(now) == string(b) {
			os.Remove(file)
		}
	}
}

func (s *Server) again(w http.ResponseWriter, _ *http.Request) {
	reply(w, http.StatusOK, map[string]string{"address": s.Address(), "once": s.Once()})
}

func (s *Server) spent(w http.ResponseWriter, r *http.Request) {
	reply(w, http.StatusOK, s.Spent(r.URL.Query().Get("once")))
}

// Already gives the address of the page that is open on this installation, and one good for
// one opening. Both are empty when there is none. The file may be of a program that was
// killed, and somebody else may answer at its port now: only the real one can say the key,
// which is not in the question.
func Already(h install.Home, build string) (address, once string) {
	p, err := pageOf(h)
	if err != nil || p.Of != install.Version+" "+build {
		return "", ""
	}
	var got struct{ Address, Once string }
	if p.ask("/api/again", &got) != nil || !same(got.Address, p.Address) {
		return "", ""
	}
	return got.Address, got.Once
}

// Spent says whether the address that Already gave was opened, or nobody is there any more to
// open it to.
func Spent(h install.Home, once string) bool {
	p, err := pageOf(h)
	if err != nil {
		return true
	}
	var is bool
	return p.ask("/api/spent?once="+url.QueryEscape(once), &is) != nil || is
}

func pageOf(h install.Home) (p page, err error) {
	b, err := os.ReadFile(h.PageFile())
	if err == nil {
		err = json.Unmarshal(b, &p)
	}
	return p, err
}

func (p page) ask(path string, into any) error {
	at, err := url.Parse(p.Address)
	if err != nil {
		return err
	}
	ask, err := http.NewRequest(http.MethodGet, "http://"+at.Host+path, nil)
	if err != nil {
		return err
	}
	ask.AddCookie(&http.Cookie{Name: cookie(at.Host), Value: p.Pass})
	res, err := (&http.Client{Timeout: 3 * time.Second}).Do(ask)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	return json.NewDecoder(res.Body).Decode(into)
}
