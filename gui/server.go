// Package gui is the installer in a browser: a page served to this computer alone, over
// the same engine as the CLI.
package gui

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"embed"
	"encoding/json"
	"errors"
	"html/template"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/JumpAsAService/Tabularia-easy-installer/engine"
	"github.com/JumpAsAService/Tabularia-easy-installer/i18n"
	"github.com/JumpAsAService/Tabularia-easy-installer/install"
	"github.com/JumpAsAService/Tabularia-easy-installer/licenses"
)

//go:embed web
var web embed.FS

// Server holds one installation and the run in progress, if any. The run belongs to the
// server and not to the page: closing the browser does not stop it.
type Server struct {
	Program string           // how the terminal calls this one: the page writes the same commands
	Show    func(dir string) // opens a folder on this screen; nil: there is none

	opts  install.Options // under mu: a run settles them
	home  install.Home
	lang  string // empty: the browser says it
	given string // the administrator's password, when the program was started with one
	build string
	l     net.Listener
	key   string // in the address the terminal shows
	pass  string // in the cookie, after
	quit  chan struct{}
	once  sync.Once

	mu      sync.Mutex
	good    map[string]bool // for one opening: in the files a browser is started with
	action  string          // of the last run: install, needs, save, start, stop, share, uninstall
	copied  string          // and the copy it installed from
	events  []engine.Event
	news    chan struct{} // closed and made again at each event
	running bool
	cancel  context.CancelFunc
	over    chan struct{}
}

// Listen takes a free port of this computer.
func Listen(o install.Options, h install.Home, lang, build string) (*Server, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	return &Server{Program: "tabularia-installer", opts: o, home: h, lang: lang, given: o.Password, build: build, l: l, key: rand.Text(), pass: rand.Text(), good: map[string]bool{},
		quit: make(chan struct{}), news: make(chan struct{})}, nil
}

// Address to open: it carries the key, which the page trades for a cookie.
func (s *Server) Address() string { return "http://" + s.l.Addr().String() + "/?key=" + s.key }

// Port of this computer the page is at.
func (s *Server) Port() int { return s.l.Addr().(*net.TCPAddr).Port }

// Once is an address good for one opening, for the file a browser is started with.
func (s *Server) Once() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := rand.Text()
	s.good[k] = true
	return "http://" + s.l.Addr().String() + "/?key=" + k
}

// Spent says whether an address of Once was opened.
func (s *Server) Spent(once string) bool {
	at, err := url.Parse(once)
	if err != nil {
		return true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return !s.good[at.Query().Get("key")]
}

// spend says whether a key is one of those good once, which it is no more.
func (s *Server) spend(k string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	was := s.good[k]
	delete(s.good, k)
	return was
}

func (s *Server) options() install.Options {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.opts
}

// Serve answers until ctx ends or the page asks to close. A run in progress is stopped
// in good order first.
func (s *Server) Serve(ctx context.Context) error {
	base, end := context.WithCancel(context.Background())
	defer end()
	srv := &http.Server{Handler: s.handler(), ReadHeaderTimeout: 10 * time.Second,
		BaseContext: func(net.Listener) context.Context { return base }}
	fail := make(chan error, 1)
	go func() { fail <- srv.Serve(s.l) }()
	defer s.leave()()
	select {
	case err := <-fail:
		return err
	case <-ctx.Done():
	case <-s.quit:
	}
	s.mu.Lock()
	cancel, over := s.cancel, s.over
	s.mu.Unlock()
	if cancel != nil {
		cancel()
		<-over
	}
	end() // the open event streams
	// long enough for the last answer; browsers keep spare connections, not worth a wait
	bye, done := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer done()
	if srv.Shutdown(bye) != nil {
		srv.Close()
	}
	return nil
}

func (s *Server) handler() http.Handler {
	files, _ := fs.Sub(web, "web")
	m := http.NewServeMux()
	m.Handle("GET /", http.FileServerFS(files))
	m.HandleFunc("GET /licenses", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		io.WriteString(w, licenses.Text)
	})
	m.HandleFunc("GET /api/state", s.state)
	m.HandleFunc("GET /api/checks", s.checks)
	m.HandleFunc("GET /api/events", s.stream)
	m.HandleFunc("GET /api/keys", s.keys)
	m.HandleFunc("GET /api/again", s.again)
	m.HandleFunc("GET /api/spent", s.spent)
	m.HandleFunc("POST /api/run", s.run)
	m.HandleFunc("POST /api/folder", s.folder)
	m.HandleFunc("POST /api/stop", s.stop)
	m.HandleFunc("POST /api/quit", s.leaves)
	return s.guard(m)
}

// guard keeps everybody else out. Other pages of the browser can send requests here too,
// and a name of the internet can be made to point here: so the Host must be this address,
// what changes something must come from this very page, and all of it needs the key.
func (s *Server) guard(next http.Handler) http.Handler {
	host := s.l.Addr().String()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; font-src 'self'; img-src 'self' data:; connect-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cache-Control", "no-store")
		h.Set("Cross-Origin-Resource-Policy", "same-origin")
		if r.Host != host {
			http.Error(w, "wrong host", http.StatusForbidden)
			return
		}
		if slices.Contains(clothes, r.URL.Path) {
			next.ServeHTTP(w, r)
			return
		}
		if k := r.URL.Query().Get("key"); r.URL.Path == "/" && k != "" {
			if c, err := r.Cookie(cookie(host)); err == nil && same(c.Value, s.pass) {
				s.spend(k)                                    // all the same
				http.Redirect(w, r, "/", http.StatusSeeOther) // opened again from the history
				return
			}
			once := s.spend(k)
			if !once && !same(k, s.key) {
				s.shut(w, r)
				return
			}
			// it outlives a browser that is closed while the work goes on; the pass itself ends with
			// this program
			http.SetCookie(w, &http.Cookie{Name: cookie(host), Value: s.pass, Path: "/", MaxAge: 7 * 24 * 60 * 60, HttpOnly: true, SameSite: http.SameSiteStrictMode})
			if once {
				// it comes from a file, which for a browser is another site: sent on from here it would
				// not show the cookie. The page after this one is asked for by a page of ours
				h.Set("Content-Type", "text/html; charset=utf-8")
				io.WriteString(w, `<!doctype html><title>Tabularia</title><meta http-equiv="refresh" content="0; url=/">`)
				return
			}
			http.Redirect(w, r, "/", http.StatusSeeOther)
			return
		}
		if c, err := r.Cookie(cookie(host)); err != nil || !same(c.Value, s.pass) {
			s.shut(w, r)
			return
		}
		if r.Method != http.MethodGet && r.Header.Get("Origin") != "http://"+host {
			http.Error(w, "wrong origin", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// clothes are what the page wears, also the one for who is kept out: there is nothing of
// anybody's in them.
var clothes = []string{"/app.css", "/plex.woff2", "/favicon.svg"}

var outside = template.Must(template.New("").Parse(`<!doctype html>
<html lang="{{.Lang}}"><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<title>{{index .Text "ui.title"}}</title><link rel="icon" href="/favicon.svg"><link rel="stylesheet" href="/app.css">
<main class="outside"><h1>{{index .Text "ui.outside"}}</h1><p>{{index .Text "ui.outside_fix"}}</p></main></html>
`))

// shut keeps out who has no key, and says how to have one: most often it is the person
// themselves, who came back from the history of the browser.
func (s *Server) shut(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusForbidden)
	outside.Execute(w, s.words(r))
}

// cookie has the port in its name: the browser gives the cookies of 127.0.0.1 to every
// port, and two installers can be open together.
func cookie(host string) string {
	_, port, _ := net.SplitHostPort(host)
	return "tabularia_installer_" + port
}

func same(a, b string) bool { return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1 }

func reply(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}

// words are in the language chosen on the page, or else said to the program, or else the
// browser's.
func (s *Server) words(r *http.Request) *i18n.Catalog {
	return i18n.Load(cmp.Or(r.URL.Query().Get("lang"), s.lang, i18n.First(r.Header.Get("Accept-Language"))))
}

// state is all the page needs to draw itself, at the start and after a run.
func (s *Server) state(w http.ResponseWriter, r *http.Request) {
	cat := s.words(r)
	o, _ := install.Settled(s.options(), s.home)
	st, err := install.StatusOf(r.Context(), o.Name, s.home)
	var problem *engine.Problem
	if err != nil {
		problem = engine.AsProblem(err)
	}
	var languages []map[string]string
	for _, l := range i18n.Languages {
		languages = append(languages, map[string]string{"id": l, "name": i18n.Load(l).T("ui.language_name")})
	}
	var plan []engine.StepInfo
	whole := o
	if whole.Samples == "" || whole.Samples == install.NoSamples {
		whole.Samples = install.Sizes[0].ID // the page hides that step until it is asked for
	}
	whole.Extras = install.Whole() // and these
	whole.From = st.From
	copies := map[string]any{"shows": s.Show != nil}
	copies["dir"], _ = install.CopiesDir()
	if st.Phase == install.Absent || st.Phase == install.Gone || st.Begun || st.From != "" { // where one can be started from
		copies["files"] = install.Copies()
	}
	for _, x := range install.Steps(whole, s.home) {
		plan = append(plan, engine.StepInfo{ID: x.ID, Needs: x.Needs})
	}
	s.mu.Lock()
	running, action := s.running, s.action
	copies["from"] = s.copied
	failed := !running && len(s.events) > 0 && s.events[len(s.events)-1].Problem != nil
	s.mu.Unlock()
	https := map[string]string{"kind": install.InClear}
	if is, err := s.home.HTTPS(); err == nil && is != nil {
		https["kind"], https["name"] = is.Kind, is.Name
	}
	reply(w, http.StatusOK, map[string]any{
		"lang": cat.Lang, "languages": languages, "text": cat.Text,
		"sizes": install.Sizes, "components": install.Components, "version": install.Version, "build": s.build, "program": s.Program, "guides": install.GuidesURL, "news": install.ReleaseURL(install.Version),
		"options": map[string]any{"name": o.Name, "port": o.Port, "email": o.Email, "samples": o.Samples, "extras": o.Extras.Shown(), "https": https, "minPassword": install.MinPassword},
		"needs":   install.Missing(r.Context()), "help": install.HelpURL,
		"status": st, "problem": problem, "plan": plan, "running": running, "action": action, "failed": failed, "node": s.home.Node(), "restore": install.RestoreURL, "copies": copies, "desktop": install.DesktopURL(),
	})
}

func (s *Server) checks(w http.ResponseWriter, r *http.Request) {
	o := s.options()
	o.Samples = r.URL.Query().Get("samples") // chosen on the page and not yet ordered
	if port, err := strconv.Atoi(r.URL.Query().Get("port")); err == nil {
		o.Port = port
	}
	if said := r.URL.Query().Get("extras"); said != "" {
		var x install.Extras // only what is to be made here: it is what takes memory and disk
		if json.Unmarshal([]byte(said), &x) == nil {
			o.Extras = x.Clean()
		}
	}
	o, _ = install.Settled(o, s.home)
	reply(w, http.StatusOK, install.Checks(r.Context(), o, s.home))
}

// keys gives the administrator's password, made here or chosen: whoever is at this page can
// open the file it is in, and who forgot it has nowhere else to look.
func (s *Server) keys(w http.ResponseWriter, _ *http.Request) {
	k, err := s.home.Keys()
	if err != nil {
		reply(w, http.StatusNotFound, nil)
		return
	}
	reply(w, http.StatusOK, map[string]string{"password": k.AdminPassword})
}

// folder opens the one of the copies, and no other: a page does not choose what is opened.
func (s *Server) folder(w http.ResponseWriter, _ *http.Request) {
	dir, err := install.CopiesDir()
	if err == nil {
		err = os.MkdirAll(dir, 0o700)
	}
	if err != nil || s.Show == nil {
		reply(w, http.StatusNotFound, nil)
		return
	}
	s.Show(dir)
	w.WriteHeader(http.StatusNoContent)
}

type order struct {
	Action   string         `json:"action"`
	From     string         `json:"from"` // the copy to install from: the rest is in it
	Email    string         `json:"email"`
	Password string         `json:"password"`
	Port     int            `json:"port"`
	Samples  string         `json:"samples"`
	Extras   install.Extras `json:"extras"` // null: not said
	Lang     string         `json:"lang"`
	Name     string         `json:"name"` // typed again, to uninstall
	HTTPS    struct {
		Kind        string `json:"kind"`
		Certificate string `json:"certificate"` // what is in the file, as in the next
		Key         string `json:"key"`
		Address     string `json:"address"`
	} `json:"https"` // of the colleagues; empty: as it was
	Accept bool `json:"accept"` // of what is missing: the list was read, and may be installed
}

func (s *Server) run(w http.ResponseWriter, r *http.Request) {
	var ask order
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<18)).Decode(&ask); err != nil {
		reply(w, http.StatusBadRequest, nil)
		return
	}
	var copied *install.Options
	if ask.Action == "install" && ask.From != "" {
		was := s.options()
		o, p := install.FromCopy(r.Context(), install.Options{Name: was.Name, Port: ask.Port, Password: cmp.Or(ask.Password, s.given), Lang: i18n.Load(cmp.Or(ask.Lang, was.Lang)).Lang}, s.home, ask.From)
		if p != nil {
			reply(w, http.StatusUnprocessableEntity, map[string]*engine.Problem{"from": p})
			return
		}
		copied = &o
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.running {
		reply(w, http.StatusConflict, nil)
		return
	}
	var steps []engine.Step
	from := ""
	switch ask.Action {
	case "install":
		if copied != nil {
			if bad := copied.Validate(); len(bad) > 0 {
				reply(w, http.StatusUnprocessableEntity, bad)
				return
			}
			steps = install.Steps(*copied, s.home)
			from, copied.Extras, copied.From = copied.From, nil, "" // the installation's, from here on
			s.opts = *copied
			break
		}
		o := s.opts
		if ask.Samples != "" {
			o.Samples = ask.Samples
		}
		if ask.Extras != nil {
			o.Extras = ask.Extras.Clean()
		}
		if p := install.Refused(o, s.home); p != nil {
			reply(w, http.StatusUnprocessableEntity, map[string]*engine.Problem{"extras": p})
			return
		}
		if ask.Lang != "" {
			o.Lang = i18n.Load(ask.Lang).Lang
		}
		o, goingOn := install.Settled(o, s.home)
		if !goingOn {
			// a password left empty in the form is one to make, unless the program was given one
			o.Email, o.Password, o.Port = strings.TrimSpace(ask.Email), cmp.Or(ask.Password, s.given), ask.Port
			if o.Email == "" { // «go on» says nothing again
				o = install.Remembered(o, s.home)
			} else if o.Extras == nil { // «try again» says the rest and not the components, the form always all
				o.Extras, _ = s.home.Extras()
			}
		} else {
			o.Password = cmp.Or(ask.Password, s.given) // the one of now, for what signs in to Tabularia
		}
		if bad := o.Validate(); len(bad) > 0 {
			reply(w, http.StatusUnprocessableEntity, bad)
			return
		}
		steps, from = install.Steps(o, s.home), o.From
		o.Extras, o.From = nil, "" // from here on they are the installation's, which writes how each went
		s.opts = o
	case "upgrade":
		o, there := install.Settled(s.opts, s.home)
		if !there {
			reply(w, http.StatusUnprocessableEntity, nil)
			return
		}
		o.Upgrade = true
		steps = install.Steps(o, s.home)
	case "save":
		steps = install.SaveSteps(s.opts.Name, s.home, "")
	case "needs":
		needs := install.Missing(r.Context())
		if !ask.Accept || len(needs) == 0 {
			reply(w, http.StatusUnprocessableEntity, nil)
			return
		}
		steps = install.NeedSteps(needs, false)
	case "start":
		steps = install.StartSteps(s.opts.Name, s.home)
	case "stop":
		steps = install.StopSteps(s.opts.Name, s.home)
	case "share":
		how, p := s.home.HTTPSOf(ask.HTTPS.Kind, ask.HTTPS.Certificate, ask.HTTPS.Key, ask.HTTPS.Address)
		if p != nil {
			reply(w, http.StatusUnprocessableEntity, map[string]*engine.Problem{"https": p})
			return
		}
		steps = install.ShareSteps(s.opts.Name, s.home, how)
	case "unshare":
		steps = install.UnshareSteps(s.opts.Name, s.home)
	case "uninstall":
		if ask.Name != s.opts.Name {
			reply(w, http.StatusUnprocessableEntity, nil)
			return
		}
		steps = install.RemoveSteps(s.opts.Name, s.home)
	default:
		reply(w, http.StatusBadRequest, nil)
		return
	}
	s.copied = from
	s.begin(ask.Action, steps)
	reply(w, http.StatusAccepted, map[string]string{"action": ask.Action})
}

// begin starts a run; the caller holds the lock.
func (s *Server) begin(action string, steps []engine.Step) {
	ctx, cancel := context.WithCancel(context.Background())
	over := make(chan struct{})
	s.action, s.events, s.running, s.cancel, s.over = action, nil, true, cancel, over
	go func() {
		defer close(over)
		defer cancel()
		install.Run(ctx, s.home, steps, func(e engine.Event) {
			s.mu.Lock()
			defer s.mu.Unlock()
			s.events = append(s.events, e)
			if e.Kind == engine.Finish {
				s.running, s.cancel = false, nil
			}
			close(s.news)
			s.news = make(chan struct{})
		})
	}()
}

func (s *Server) stop(w http.ResponseWriter, _ *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cancel != nil {
		s.cancel()
	}
	w.WriteHeader(http.StatusNoContent)
}

// leaves closes the program, unless it is at work: that is stopped with the button that says so.
func (s *Server) leaves(w http.ResponseWriter, _ *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.running {
		w.WriteHeader(http.StatusConflict)
		return
	}
	w.WriteHeader(http.StatusNoContent)
	s.once.Do(func() { close(s.quit) })
}

// stream tells the run from its beginning, then as it goes on: a page opened late, or
// opened again, sees the same run. It ends with the run.
func (s *Server) stream(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	out := http.NewResponseController(w)
	for sent := 0; ; {
		s.mu.Lock()
		batch, news, running := s.events[min(sent, len(s.events)):], s.news, s.running
		s.mu.Unlock()
		var b bytes.Buffer
		for _, e := range batch {
			j, _ := json.Marshal(e)
			b.WriteString("data: ")
			b.Write(j)
			b.WriteString("\n\n")
		}
		sent += len(batch)
		if _, err := w.Write(b.Bytes()); err != nil {
			return
		}
		if err := out.Flush(); err != nil && !errors.Is(err, http.ErrNotSupported) {
			return
		}
		if !running && len(batch) == 0 {
			return
		}
		if !running {
			continue
		}
		select {
		case <-news:
		case <-r.Context().Done():
			return
		case <-time.After(2 * time.Second):
			// Making the cluster changes this computer's networks, and a browser then closes
			// the connections that have been silent for some seconds
			if _, err := w.Write([]byte(": here\n\n")); err != nil {
				return
			}
		}
	}
}
