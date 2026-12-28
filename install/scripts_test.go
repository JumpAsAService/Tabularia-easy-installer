package install

import (
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/JumpAsAService/Tabularia-easy-installer/engine"
)

// registry is one that lets a single user push, as a company's does.
func registry(t *testing.T) (repository, ca string) {
	s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, password, _ := r.BasicAuth()
		switch {
		case user != "builder" || password != "s3cret":
			w.Header().Set("WWW-Authenticate", `Basic realm="r"`)
			w.WriteHeader(http.StatusUnauthorized)
		case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/v2/team/"):
			w.Header().Set("Location", "/v2/up/1")
			w.WriteHeader(http.StatusAccepted)
		case r.Method == http.MethodPost:
			w.WriteHeader(http.StatusForbidden)
		}
	}))
	t.Cleanup(s.Close)
	ca = string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: s.Certificate().Raw}))
	return strings.TrimPrefix(s.URL, "https://"), ca
}

func TestTheRegistryIsTriedWithAPush(t *testing.T) {
	t.Setenv("DOCKER_CONFIG", t.TempDir())
	at, ca := registry(t)
	for name, c := range map[string]struct {
		a    Answers
		want string
	}{
		"right":             {Answers{"repository": at + "/team", "username": "builder", "password": "s3cret", "ca": ca}, ""},
		"wrong password":    {Answers{"repository": at + "/team", "username": "builder", "password": "no", "ca": ca}, "scripts_registry"},
		"no user":           {Answers{"repository": at + "/team", "ca": ca}, "scripts_registry"},
		"may not push here": {Answers{"repository": at + "/others", "username": "builder", "password": "s3cret", "ca": ca}, "scripts_registry"},
		"unknown authority": {Answers{"repository": at + "/team", "username": "builder", "password": "s3cret"}, "scripts_certificate"},
	} {
		got := ""
		err := tryPush(t.Context(), c.a)
		if err != nil {
			got = notTaken(err, c.a).(*engine.Problem).Code
		}
		if got != c.want {
			t.Errorf("%s: %q, %v", name, got, err)
		}
	}
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("asked without encryption")
	}))
	defer plain.Close()
	if err := tryPush(t.Context(), Answers{"repository": strings.TrimPrefix(plain.URL, "http://") + "/team", "username": "builder", "password": "s3cret"}); err == nil {
		t.Error("a registry in plain http was taken")
	}
}

func TestTheAnswersOfTheScripts(t *testing.T) {
	_, ca := registry(t)
	file := filepath.Join(t.TempDir(), "ca.pem")
	os.WriteFile(file, []byte(ca), 0o600)
	for name, c := range map[string]struct {
		a    Answers
		want string
	}{
		"here":             {Answers{}, ""},
		"theirs":           {Answers{"where": Elsewhere, "repository": "registry.example.com:5000/team/x", "username": "me", "password": "p"}, ""},
		"Docker Hub":       {Answers{"where": Elsewhere, "repository": "docker.io/ada"}, ""},
		"no host":          {Answers{"where": Elsewhere, "repository": "ada/images"}, "scripts.repository extra_repository"},
		"with https":       {Answers{"where": Elsewhere, "repository": "https://registry.example.com/x"}, "scripts.repository extra_repository"},
		"capitals":         {Answers{"where": Elsewhere, "repository": "registry.example.com/Team"}, "scripts.repository extra_repository"},
		"this computer":    {Answers{"where": Elsewhere, "repository": "localhost:5000/x"}, "scripts.repository extra_localhost"},
		"nothing":          {Answers{"where": Elsewhere}, "scripts.repository extra_missing"},
		"password alone":   {Answers{"where": Elsewhere, "repository": "r.example.com/x", "password": "p"}, "scripts.username extra_missing"},
		"a certificate":    {Answers{"where": Elsewhere, "repository": "r.example.com/x", "ca": file}, ""},
		"no file there":    {Answers{"where": Elsewhere, "repository": "r.example.com/x", "ca": file + ".no"}, "scripts.ca extra_certificate"},
		"not for ours":     {Answers{"repository": "r.example.com/x", "ca": "whatever"}, ""},
		"something else":   {Answers{"where": Elsewhere, "repository": "r.example.com/x", "ca": os.Args[0]}, "scripts.ca extra_certificate"},
		"what we kept":     {Answers{"where": Elsewhere, "repository": "r.example.com/x", "ca": ca}, ""},
		"a spoiled answer": {Answers{"where": "moon"}, "scripts.where extra_choice"},
	} {
		x := Extras{Scripts: {c.a}}.Clean()
		var got []string
		for k, p := range x.Problems() {
			got = append(got, k+" "+p.Code)
		}
		slices.Sort(got)
		if !slices.Contains(append(got, ""), c.want) || c.want == "" && len(got) > 0 {
			t.Errorf("%s: %v, want %q", name, got, c.want)
		}
	}
	// the file may go away: what it held is kept
	x, err := Extras{Scripts: {{"where": Elsewhere, "repository": "r.example.com/x", "ca": file}}}.withCertificate()
	os.Remove(file)
	if err != nil || strings.TrimSpace(x.one(Scripts)["ca"]) != strings.TrimSpace(ca) || x.FirstProblem() != nil {
		t.Error(err, x)
	}
}

func TestTheChartWithTheScripts(t *testing.T) {
	_, ca := registry(t)
	k := NewKeys("")
	for name, c := range map[string]struct {
		a        Answers
		has, not []string
	}{
		"here": {Answers{"where": Here}, []string{`value: "` + registryHost + `/tabularia"`, "name: SCRIPTS__REGISTRY_INSECURE\n          value: \"true\"",
			"name: SCRIPTS__REGISTRY_PUSH_SECRET\n          value: \"registry\"", `value: "http://notebooks.localhost:18080"`, "name: tabularia-script-builds"}, []string{"BEGIN CERTIFICATE"}},
		"theirs": {Answers{"where": Elsewhere, "repository": "r.example.com/x", "username": "me", "password": "s3cret", "ca": ca},
			[]string{`value: "r.example.com/x"`, "name: SCRIPTS__REGISTRY_INSECURE\n          value: \"false\"", "BEGIN CERTIFICATE", "name: SCRIPTS__REGISTRY_CA_CONFIGMAP"}, []string{"s3cret"}},
		"theirs, for anybody": {Answers{"where": Elsewhere, "repository": "r.example.com/x"}, []string{"name: SCRIPTS__REGISTRY_PUSH_SECRET\n          value: \"\""}, nil},
	} {
		o := opts()
		o.Extras = Extras{Scripts: {c.a}}
		o.Port = 18080
		v := values(o, k, "UTC", 0)
		m, err := render(v)
		if err != nil {
			t.Fatal(name, err)
		}
		flat := strings.Join(strings.Fields(m), " ")
		for _, s := range c.has {
			if !strings.Contains(flat, strings.Join(strings.Fields(s), " ")) {
				t.Errorf("%s: no %s in the chart", name, s)
			}
		}
		for _, s := range c.not {
			if strings.Contains(m, s) {
				t.Errorf("%s: %s is in the chart", name, s)
			}
		}
		o.Extras = nil
		if sameExtras(values(o, k, "UTC", 0), v) {
			t.Errorf("%s: an installation without the scripts would not be given them", name)
		}
		if err := engine.Validate(Steps(Options{Name: "x", Extras: Extras{Scripts: {c.a}}}, Home(t.TempDir()))); err != nil {
			t.Error(name, err)
		}
	}
}

func TestTheRegistryStays(t *testing.T) {
	theirs := func(repository string) Extras {
		return Extras{Scripts: {{"where": Elsewhere, "repository": repository, "password": "new"}}}
	}
	ours := Extras{Scripts: {{"where": Here}}}
	for name, c := range map[string]struct {
		has, now Extras
		ok       bool
	}{
		"another":      {theirs("a.example.com/x"), theirs("b.example.com/x"), false},
		"away from us": {ours, theirs("a.example.com/x"), false},
		"to us":        {theirs("a.example.com/x"), ours, false},
		"new password": {theirs("a.example.com/x"), theirs("a.example.com/x"), true},
		"the first":    {Extras{}, ours, true},
	} {
		if _, p := settle(c.has, c.now, &State{}); (p == nil) != c.ok || p != nil && p.Code != "scripts_settled" {
			t.Errorf("%s: %v", name, p)
		}
	}
}

func TestTheCredentialsOfTheRegistry(t *testing.T) {
	for host, want := range map[string]string{"r.example.com:5000": "r.example.com:5000", "docker.io": "https://index.docker.io/v1/"} {
		var got struct {
			Auths map[string]struct{ Username, Password, Auth string }
		}
		if err := json.Unmarshal([]byte(dockerConfig(host, "me", "p:w")), &got); err != nil || got.Auths[want].Auth != "bWU6cDp3" {
			t.Errorf("%s: %v %v", host, err, got)
		}
	}
	if got := private(t.Context(), "10.20.0.7:5000/x"); !slices.Equal(got, []any{"10.20.0.7/32"}) {
		t.Error(got)
	}
	for _, r := range []string{"8.8.8.8/x", "10.96.0.12:5000/x"} { // anybody's, or the cluster's own
		if got := private(t.Context(), r); got != nil {
			t.Error(r, got)
		}
	}
	k := &Keys{Registry: "kept"}
	if !k.scriptKeys() || k.Registry != "kept" || k.Scripts == "" || k.ScriptsRoot == "" || k.scriptKeys() {
		t.Error("the secrets of an older installation")
	}
}
