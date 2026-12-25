package install

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/JumpAsAService/tabularia-installer/engine"
)

// What is connected when Tabularia answers, through its own API: from then on it is in its
// panel, where it can be changed, and this program does not touch it unasked. Each is tried
// first. One that does not work is told, and Tabularia is there without it.

// between is how long to wait before asking Tabularia, or for a download, again.
var between = 3 * time.Second

type connector func(ctx context.Context, r *engine.Reporter, t *tabularia, a Answers) (engine.Msg, error)

// connections are the steps for the components still to be connected.
func connections(o Options, h Home, memory func() int64) []engine.Step {
	var steps []engine.Step
	for _, c := range []struct {
		id    string
		do    connector
		after func(ctx context.Context, r *engine.Reporter, t *tabularia, a []Answers) error // once, for those that went well
	}{
		{Servers, connectServer(o, h, memory), serversKnown}, {Scripts, connectScripts(h), nil}, {AI, connectAI, nil}, {Git, connectGit, nil}, {Registry, connectRegistry, nil},
	} {
		due := o.Extras.due(c.id)
		if len(due) == 0 {
			continue
		}
		step := c.id
		if step == Scripts { // which is the name of what comes before Tabularia
			step = StepScripting
		}
		steps = append(steps, engine.Step{ID: step, Needs: []string{StepOpen}, Optional: true, Do: func(ctx context.Context, r *engine.Reporter) (engine.Msg, error) {
			r.Note(engine.M("note.connect"))
			t, err := signIn(ctx, o, h)
			if err != nil {
				return engine.Msg{}, err // nothing was tried: it stays to be done
			}
			var done engine.Msg
			var first error
			var well []Answers
			for _, a := range due {
				m, err := c.do(ctx, r, t, a)
				if ctx.Err() != nil {
					return engine.Msg{}, ctx.Err()
				}
				if err != nil {
					p := engine.AsProblem(err)
					p.Detail = hidden(p.Detail, secretsOf(c.id, a))
					first = cmp.Or(first, error(p))
				} else {
					well = append(well, a)
				}
				if err := h.told(c.id, a, err == nil); err != nil {
					return engine.Msg{}, engine.Fail("cannot_write", err, "dir", string(h))
				}
				done = m
			}
			if len(due) > 1 {
				done = engine.M("done.servers", "n", len(due))
			}
			if c.after != nil && len(well) > 0 {
				if err := c.after(ctx, r, t, well); err != nil {
					return engine.Msg{}, cmp.Or(first, err)
				}
			}
			return done, first
		}})
	}
	return steps
}

func secretsOf(id string, a Answers) (out []string) {
	for _, f := range known(id).Fields {
		if f.Kind == "secret" {
			out = append(out, a[f.ID])
		}
	}
	return out
}

func connectAI(ctx context.Context, r *engine.Reporter, t *tabularia, a Answers) (engine.Msg, error) {
	ask := vals{"kind": a["kind"], "base_url": a["baseUrl"], "api_key": a["apiKey"]}
	var try struct {
		OK            bool
		Models        int
		Code, Message string
	}
	r.Note(engine.M("note.ai_try"))
	if err := t.call(ctx, "POST", "/ai/providers/test", ask, &try); err != nil {
		return engine.Msg{}, engine.Fail("ai_refused", err)
	}
	if !try.OK {
		return engine.Msg{}, engine.Fail("ai_refused", errors.New(strings.TrimSpace(try.Code+" "+try.Message)))
	}
	var there []struct {
		ID      *int
		Kind    string
		BaseURL string `json:"base_url"`
	}
	if err := t.call(ctx, "GET", "/ai/providers", nil, &there); err != nil {
		return engine.Msg{}, engine.Fail("ai_refused", err)
	}
	for _, p := range there {
		if p.ID != nil && p.Kind == a["kind"] && (a["baseUrl"] == "" || strings.TrimRight(p.BaseURL, "/") == strings.TrimRight(a["baseUrl"], "/")) {
			if err := t.call(ctx, "PATCH", "/ai/providers/"+strconv.Itoa(*p.ID), vals{"api_key": a["apiKey"], "active": true}, nil); err != nil {
				return engine.Msg{}, engine.Fail("ai_refused", err)
			}
			return engine.M("done.ai", "n", try.Models), nil
		}
	}
	ask["name"] = "Anthropic"
	if u, err := url.Parse(a["baseUrl"]); err == nil && u.Host != "" {
		ask["name"] = u.Hostname()[:min(80, len(u.Hostname()))]
	}
	if err := t.call(ctx, "POST", "/ai/providers", ask, nil); err != nil {
		return engine.Msg{}, engine.Fail("ai_refused", err)
	}
	return engine.M("done.ai", "n", try.Models), nil
}

func connectGit(ctx context.Context, r *engine.Reporter, t *tabularia, a Answers) (engine.Msg, error) {
	ask := vals{"enabled": true, "url": a["url"], "branch": a["branch"], "username": a["username"], "token": a["token"], "folder": a["folder"], "mode": a["mode"]}
	var try struct {
		OK     bool
		Detail string
	}
	if err := t.call(ctx, "POST", "/admin/git/check", ask, &try); err != nil {
		return engine.Msg{}, engine.Fail("git_refused", err)
	}
	if !try.OK {
		return engine.Msg{}, engine.Fail("git_refused", errors.New(try.Detail))
	}
	if err := t.call(ctx, "PUT", "/admin/git", ask, nil); err != nil {
		return engine.Msg{}, engine.Fail("git_refused", err)
	}
	if a["mode"] == "follow" {
		return engine.M("done.git_follow", "branch", a["branch"]), nil
	}
	return engine.M("done.git_write", "branch", a["branch"]), nil
}

func connectRegistry(ctx context.Context, r *engine.Reporter, t *tabularia, a Answers) (engine.Msg, error) {
	type entry struct {
		ID         int
		Name, Host string
		Username   string
	}
	var has struct{ Registries []entry }
	if err := t.call(ctx, "GET", "/admin/registries", nil, &has); err != nil {
		return engine.Msg{}, engine.Fail("registry_refused", err)
	}
	ask := vals{"name": a["host"], "host": a["host"], "username": a["username"], "password": a["password"], "enabled": true}
	var it entry
	i := slices.IndexFunc(has.Registries, func(e entry) bool { return e.Host == a["host"] && e.Username == a["username"] })
	if i >= 0 {
		it = has.Registries[i]
		if err := t.call(ctx, "PUT", "/admin/registries/"+strconv.Itoa(it.ID), vals{"password": a["password"], "enabled": true}, nil); err != nil {
			return engine.Msg{}, engine.Fail("registry_refused", err)
		}
	} else if err := t.call(ctx, "POST", "/admin/registries", ask, &it); err != nil {
		return engine.Msg{}, engine.Fail("registry_refused", err)
	}
	var try struct {
		OK      bool
		Message string
	}
	at := "/admin/registries/" + strconv.Itoa(it.ID)
	err := t.call(ctx, "POST", at+"/test", vals{}, &try)
	if err == nil && !try.OK {
		err = errors.New(try.Message)
	}
	if err != nil {
		if i < 0 { // one that does not work is not left there
			t.call(context.WithoutCancel(ctx), "DELETE", at, nil, nil)
		}
		return engine.Msg{}, engine.Fail("registry_refused", err)
	}
	return engine.M("done.registry", "host", a["host"]), nil
}

// connectServer adds a ClickHouse server next to the first, making it if it is to be here.
func connectServer(o Options, h Home, memory func() int64) connector {
	return func(ctx context.Context, r *engine.Reporter, t *tabularia, a Answers) (engine.Msg, error) {
		keys, err := h.Keys()
		if err != nil {
			return engine.Msg{}, engine.Fail("keys_lost", err, "file", h.KeysFile())
		}
		name, s3 := a["name"], o.storage(keys)
		s := serverOf(a, ClickHouse+"-"+name, s3, keys, memory())
		if a["where"] == Here {
			k, err := connect(h)
			if err != nil {
				return engine.Msg{}, err
			}
			if err := k.makeClickHouse(ctx, r, ClickHouse+"-"+name, s3, keys, memory()); err != nil {
				return engine.Msg{}, err
			}
		}
		ask := vals{"values": vals{
			"label": name, "host": s.host, "port": s.port, "secure": s.secure, "database": s.database, "username": s.username, "password": s.password,
			"transport": "s3", "s3_endpoint": s.s3, "s3_named_collection": s.collection, "max_memory_usage": s.query, "max_memory_usage_for_user": s.user,
		}}
		var try struct {
			OK    bool
			Steps []struct {
				Step, Detail string
				OK           bool
			}
		}
		at := "/admin/clickhouse-servers/" + name
		r.Note(engine.M("note.server_try", "name", name))
		// the engine may be starting again for the server before this one
		if err := t.patiently(ctx, "POST", at+"/check", ask, &try); err != nil {
			return engine.Msg{}, engine.Fail("server_refused", err, "name", name)
		}
		if !try.OK {
			why := "no answer"
			if len(try.Steps) > 0 {
				last := try.Steps[len(try.Steps)-1]
				why = last.Step + ": " + last.Detail
			}
			return engine.Msg{}, engine.Fail("server_refused", errors.New(hidden(why, []string{s.password})), "name", name)
		}
		if err := t.patiently(ctx, "PUT", at, ask, nil); err != nil {
			return engine.Msg{}, engine.Fail("server_refused", err, "name", name)
		}
		return engine.M("done.server", "name", name), nil
	}
}

// ── Tabularia's API ──

type tabularia struct{ url, token string }

// refusal is an answer that is not a yes.
type refusal struct {
	status int
	why    string
}

func (e *refusal) Error() string { return fmt.Sprintf("%d: %s", e.status, e.why) }

// signIn as the administrator: with the password given now, or the one of the installation.
func signIn(ctx context.Context, o Options, h Home) (*tabularia, error) {
	keys, err := h.Keys()
	if err != nil {
		return nil, engine.Fail("keys_lost", err, "file", h.KeysFile())
	}
	t := &tabularia{url: URL(o.Port) + "/api"}
	var in struct {
		Token string `json:"access_token"`
	}
	err = t.call(ctx, "POST", "/auth/login", vals{"email": o.Email, "password": cmp.Or(o.Password, keys.AdminPassword)}, &in)
	if no := (*refusal)(nil); errors.As(err, &no) && no.status < 500 || err == nil && in.Token == "" {
		return nil, engine.Fail("sign_in_changed", err, "email", o.Email)
	} else if err != nil {
		return nil, engine.Fail("no_answer", err, "url", URL(o.Port))
	}
	t.token = in.Token
	return t, nil
}

func (t *tabularia) call(ctx context.Context, method, path string, ask, into any) error {
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	var body io.Reader
	if ask != nil {
		b, err := json.Marshal(ask)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, t.url+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if t.token != "" {
		req.Header.Set("Authorization", "Bearer "+t.token)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, 4<<20))
	if err != nil {
		return err
	}
	if res.StatusCode >= 300 {
		var said struct{ Detail any }
		why := strings.TrimSpace(string(b[:min(len(b), 600)]))
		if json.Unmarshal(b, &said) == nil && said.Detail != nil {
			if s, ok := said.Detail.(string); ok {
				why = s
			} else if j, err := json.Marshal(said.Detail); err == nil {
				why = string(j)
			}
		}
		return &refusal{res.StatusCode, why}
	}
	if into == nil {
		return nil
	}
	return json.Unmarshal(b, into)
}

// patiently asks again while the engine starts again.
func (t *tabularia) patiently(ctx context.Context, method, path string, ask, into any) error {
	for until := time.Now().Add(4 * time.Minute); ; {
		err := t.call(ctx, method, path, ask, into)
		no := (*refusal)(nil)
		busy := errors.As(err, &no) && (no.status >= 500 || no.status == 409 && strings.Contains(no.why, "in progress"))
		if !busy || time.Now().After(until) {
			return err
		}
		if err := pause(ctx, between); err != nil {
			return err
		}
	}
}

// serversKnown has Tabularia restart its parts, one at a time, and waits: they read the
// servers only when they start. It is the «Roll out» of Administration → Settings.
func serversKnown(ctx context.Context, r *engine.Reporter, t *tabularia, servers []Answers) error {
	r.Note(engine.M("note.server_restart"))
	name := servers[0]["name"]
	asked := false
	for until := time.Now().Add(10 * time.Minute); ; {
		var roll struct {
			Components []struct {
				Component   string
				Pending     bool
				Pods, Ready int
			}
		}
		err := t.call(ctx, "GET", "/admin/settings-rollout", nil, &roll)
		var old []string
		up := true
		for _, c := range roll.Components {
			if c.Pending {
				old = append(old, c.Component)
			}
			up = up && c.Ready == c.Pods
		}
		if err == nil && len(old) > 0 && !asked {
			err = t.call(ctx, "POST", "/admin/settings-rollout", vals{"components": old}, nil)
			asked = err == nil
		} else if err == nil && len(old) == 0 && up {
			type known struct {
				Name  string
				Ready bool
			}
			var out struct{ Servers []known }
			err = t.call(ctx, "GET", "/admin/clickhouse-servers", nil, &out)
			i := slices.IndexFunc(servers, func(a Answers) bool {
				return !slices.Contains(out.Servers, known{a["name"], true})
			})
			if err == nil && i < 0 {
				return nil
			}
			name = servers[max(i, 0)]["name"]
		}
		if time.Now().After(until) {
			return engine.Fail("server_slow", err, "name", name)
		}
		if err := pause(ctx, between); err != nil {
			return err
		}
	}
}
