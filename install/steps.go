package install

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/JumpAsAService/Tabularia-easy-installer/engine"
)

// The steps, by name: the graph both the CLI and the GUI draw.
const (
	StepChecks   = "checks"
	StepKeys     = "keys"
	StepCluster  = "cluster"
	StepImages   = "images"
	StepDatabase = "database"
	StepQueue    = "queue"
	StepStorage  = Storage // and the optional components have their own names
	StepDoor     = "door"
	StepApp      = "app"
	StepOpen     = "open"
	StepSamples  = "samples"
)

// URL of the installation, for this computer. For everybody it is Address.
func URL(port int) string { return fmt.Sprintf("http://localhost:%d", port) }

// Steps is the installation as a graph. What does not depend on each other goes on
// together: the database, the queue and the storage start at the same time.
func Steps(o Options, h Home) []engine.Step {
	node := nodeName(o.Name)
	var v vals       // the chart's values, known once the keys are
	var memory int64 // of ClickHouse
	steps := []engine.Step{
		{ID: StepChecks, Do: func(ctx context.Context, r *engine.Reporter) (engine.Msg, error) {
			r.Note(engine.M("note.checking"))
			warn := 0
			for _, c := range Checks(ctx, o, h) {
				switch c.Level {
				case Blocked:
					return engine.Msg{}, c.Problem
				case Warning:
					warn++
				}
			}
			if ctx.Err() != nil {
				return engine.Msg{}, ctx.Err()
			}
			if o.From != "" { // to its end, before anything is made
				c, p := openCopy(o.From)
				if p != nil {
					return engine.Msg{}, p
				}
				defer c.Close()
				r.Note(engine.M("note.copy_check"))
				if err := c.whole(ctx, r); err != nil {
					return engine.Msg{}, err
				}
			}
			if warn > 0 {
				return engine.M("done.checks_warn", "n", warn), nil
			}
			return engine.M("done.checks"), nil
		}},

		{ID: StepKeys, Needs: []string{StepChecks}, Do: func(ctx context.Context, r *engine.Reporter) (engine.Msg, error) {
			st, err := h.State()
			if err != nil {
				return engine.Msg{}, engine.Fail("cannot_write", err, "dir", string(h))
			}
			// keys are made once per cluster: new ones would lock its data out
			there := st != nil && st.NodeID != ""
			renew := false
			if there { // if the cluster is gone the next one is new, with the same way in
				if node, err := inspect(ctx, node); err == nil && st.gone(node) && o.From != "" {
					there = false // or with those of the copy
				} else if err == nil && st.gone(node) {
					st.Version, st.Since, st.Open, st.Pending, st.Back, renew = Version, time.Now(), true, nil, time.Time{}, true
					o.Extras = o.Extras.kept()
				}
			}
			var k *Keys
			if there {
				if k, err = h.Keys(); err != nil {
					return engine.Msg{}, err
				}
				lost := h.read("keys.json", &Keys{}) != nil // they came from values.yaml
				if k.ClickHouse == "" {
					k.ClickHouse, lost = hex.EncodeToString(random(24)), true
				}
				if lost {
					if err := h.write("keys.json", k); err != nil {
						return engine.Msg{}, engine.Fail("cannot_write", err, "dir", string(h))
					}
				}
				if st.Samples != o.Samples || st.Lang != o.Lang || st.From != o.From || renew {
					st.Samples, st.Lang, st.From = o.Samples, o.Lang, o.From
					if err := h.write("state.json", st); err != nil {
						return engine.Msg{}, engine.Fail("cannot_write", err, "dir", string(h))
					}
				}
			} else {
				if o.From != "" {
					if k, err = h.copiedKeys(o.From, st); err != nil {
						return engine.Msg{}, err
					}
				} else if k, err = h.Keys(); err == nil {
					k = k.again(o.Password)
				} else {
					k = NewKeys(o.Password)
				}
				now := State{Name: o.Name, Port: o.Port, Email: o.Email, Version: Version, Samples: o.Samples, Lang: o.Lang, Open: true, From: o.From, Since: time.Now()}
				if st != nil {
					now.Making, now.Begun, now.Backup, now.Network, now.Image, now.Base, now.Copy = st.Making, st.Begun, st.Backup, st.Network, st.Image, st.Base, st.Copy
				}
				st = &now
				if err := errors.Join(h.write("keys.json", k), h.write("state.json", st)); err != nil {
					return engine.Msg{}, engine.Fail("cannot_write", err, "dir", string(h))
				}
			}
			if k.scriptKeys() { // an installation made before there were
				if err := h.write("keys.json", k); err != nil {
					return engine.Msg{}, engine.Fail("cannot_write", err, "dir", string(h))
				}
			}
			if o.Extras, err = o.Extras.withCertificate(); err != nil {
				return engine.Msg{}, err
			}
			if has, err := h.Extras(); err == nil && !st.Open {
				if p := st.pending(has, o.Extras); !slices.Equal(p, st.Pending) {
					st.Pending = p
					if err := h.write("state.json", st); err != nil {
						return engine.Msg{}, engine.Fail("cannot_write", err, "dir", string(h))
					}
				}
			}
			if err := h.write(extrasFile, o.Extras); err != nil {
				return engine.Msg{}, engine.Fail("cannot_write", err, "dir", string(h))
			}
			info, p := askDocker(ctx)
			if p != nil {
				return engine.Msg{}, p
			}
			memory = o.clickhouseMemory(info.MemTotal)
			v = values(o, k, zone(), info.MemTotal)
			if a := o.Extras.one(Scripts); a != nil {
				v["extraEnv"] = vals{"SCRIPTS__BUILD_MEMORY": buildMemory(info.MemTotal)}
				if a["where"] != Here {
					v["networkPolicy"].(vals)["userCodePrivateCIDRs"] = private(ctx, a["repository"])
				}
			}
			b, err := valuesFile(v)
			if err == nil {
				err = h.writeRaw("values.yaml", b)
			}
			if err != nil {
				return engine.Msg{}, engine.Fail("cannot_write", err, "dir", string(h))
			}
			if there {
				return engine.M("done.keys_kept"), nil
			}
			if o.From != "" {
				return engine.M("done.keys_copy"), nil
			}
			return engine.M("done.keys"), nil
		}},

		{
			ID: StepCluster, Needs: []string{StepKeys},
			Ready: func(ctx context.Context) (engine.Msg, bool) {
				return engine.M("done.cluster", "name", o.Name), clusterThere(ctx, o, h) && base(ctx, h, o) == nil
			},
			Do: func(ctx context.Context, r *engine.Reporter) (engine.Msg, error) {
				if o.Upgrade { // there is one, with the data in it: it is only not answering
					return engine.Msg{}, engine.Fail("cluster_failed", errors.New("the cluster is there and does not answer"))
				}
				if err := makeCluster(ctx, o, h, r); err != nil {
					return engine.Msg{}, err
				}
				if err := base(ctx, h, o); err != nil {
					return engine.Msg{}, engine.Fail("cluster_failed", err)
				}
				return engine.M("done.cluster", "name", o.Name), nil
			},
		},

		{ID: StepImages, Needs: []string{StepCluster}, Do: func(ctx context.Context, r *engine.Reporter) (engine.Msg, error) {
			refs, err := o.images(v)
			if err != nil {
				return engine.Msg{}, err
			}
			miss, err := missingImages(ctx, node, refs)
			if err != nil {
				return engine.Msg{}, err
			}
			if len(miss) > 0 {
				info, p := askDocker(ctx)
				if p != nil {
					return engine.Msg{}, p
				}
				if err := pullImages(ctx, node, info.arch(), miss, r); err != nil {
					return engine.Msg{}, err
				}
			}
			return engine.M("done.images", "n", len(refs)), nil
		}},

		service(h, StepDatabase, "postgres", "PostgreSQL 16", func(k *Keys) (string, string, string) { return "postgres", "password", k.Database }),
		service(h, StepQueue, "valkey", "Valkey 8", nil),
		service(h, StepStorage, "minio", "S3", func(k *Keys) (string, string, string) { return "minio", "root-password", k.Storage }),
		service(h, StepDoor, "door", URL(o.Port), nil),

		{ID: StepApp, Needs: []string{StepDatabase, StepQueue, StepStorage},
			Do: func(ctx context.Context, r *engine.Reporter) (engine.Msg, error) {
				k, err := connect(h)
				if err != nil {
					return engine.Msg{}, err
				}
				if err := h.close(); err != nil {
					return engine.Msg{}, engine.Fail("cannot_write", err, "dir", string(h))
				}
				if has, given, err := inUse(h); err != nil || has != Version || !sameExtras(given, v) {
					r.Note(engine.M("note.chart"))
					if err := installChart(ctx, h, v); err != nil {
						return engine.Msg{}, engine.Fail("chart_failed", err)
					}
				}
				r.Note(engine.M("note.starting"))
				var before []string
				err = k.waitFor(ctx, appNS, "app.kubernetes.io/instance="+release, 15*time.Minute, func(ready, total int, waiting []string) {
					r.Progress(int64(ready), int64(total), "items")
					slices.Sort(waiting)
					if len(waiting) > 0 && !slices.Equal(waiting, before) {
						r.Log("waiting for " + strings.Join(waiting, ", "))
						before = waiting
					}
				})
				if err != nil {
					return engine.Msg{}, err
				}
				if err := k.apply(ctx, "metrics.yaml"); err != nil { // Tabularia does without
					r.Log(fmt.Sprintf("no figures of memory and processor: %v", err))
				}
				if a := o.Extras.one(Scripts); a != nil {
					keys, err := h.Keys()
					if err != nil {
						return engine.Msg{}, err
					}
					if err := letIn(ctx, h, a, keys); err != nil {
						return engine.Msg{}, engine.Fail("scripts_setup", err)
					}
					if a[outcome] != "" && a["password"] != "" { // it came with a copy
						if err := h.told(Scripts, a, a[outcome] == wentWell); err != nil {
							return engine.Msg{}, engine.Fail("cannot_write", err, "dir", string(h))
						}
					}
				}
				if st, err := h.State(); o.Upgrade && err == nil && st != nil {
					if err := st.version(Version, h); err != nil {
						return engine.Msg{}, engine.Fail("cannot_write", err, "dir", string(h))
					}
				}
				return engine.M("done.app", "version", Version), nil
			}},

		{ID: StepOpen, Needs: []string{StepApp, StepDoor}, Do: func(ctx context.Context, r *engine.Reporter) (engine.Msg, error) {
			r.Note(engine.M("note.answering"))
			if err := answers(ctx, o.Port, 2*time.Minute); err != nil {
				return engine.Msg{}, engine.Fail("no_answer", err, "url", URL(o.Port))
			}
			if refs, err := chartImages(v); o.Upgrade && err == nil {
				sweep(ctx, node, refs)
			}
			return engine.M("done.open", "url", URL(o.Port)), nil
		}},
	}
	if o.Extras.has(Storage) {
		i := slices.IndexFunc(steps, func(s engine.Step) bool { return s.ID == StepStorage })
		steps[i] = storageStep(o, h)
	}
	if o.Extras.has(ClickHouse) {
		i := slices.IndexFunc(steps, func(s engine.Step) bool { return s.ID == StepApp })
		steps[i].Needs = append(steps[i].Needs, ClickHouse)
		steps = slices.Insert(steps, i, clickhouseStep(o, h, func() int64 { return memory }))
	}
	if o.Extras.has(Scripts) {
		i := slices.IndexFunc(steps, func(s engine.Step) bool { return s.ID == StepApp })
		steps[i].Needs = append(steps[i].Needs, Scripts)
		if o.From != "" { // before what waits for the copy
			i = slices.IndexFunc(steps, func(s engine.Step) bool { return s.ID == ClickHouse || s.ID == StepApp })
		}
		steps = slices.Insert(steps, i, scriptsStep(&o, h))
	}
	if o.From != "" {
		i := slices.IndexFunc(steps, func(s engine.Step) bool { return s.ID == StepApp })
		steps[i].Needs = append(steps[i].Needs, StepRefill)
		i = slices.IndexFunc(steps, func(s engine.Step) bool { return s.ID == ClickHouse || s.ID == StepApp })
		steps = slices.Insert(steps, i, refillStep(o, h, func() int64 { return memory }))
	}
	steps = append(steps, connections(o, h, func() int64 { return memory })...)
	if o.Upgrade { // the sample data stays as it is
		if st, err := h.State(); err == nil && st != nil && st.Network != 0 {
			steps = append(steps, reshareStep(o, h))
		}
		if o.From != "" { // the copy is there still
			return steps
		}
		i := slices.IndexFunc(steps, func(s engine.Step) bool { return s.ID == StepApp })
		steps[i].Needs = append(steps[i].Needs, StepBackup)
		return slices.Insert(steps, i, backupStep(h))
	}
	if o.size().ID != "" {
		s := samplesStep(o, h)
		if len(o.Extras.due(Servers)) > 0 {
			s.Needs = append(s.Needs, Servers) // a new server restarts what loads the data
		}
		steps = append(steps, s)
	}
	return steps
}

func base(ctx context.Context, h Home, o Options) error {
	k, err := connect(h)
	if err != nil {
		return err
	}
	if o.Extras.has(Scripts) {
		if err := takesRegistries(ctx, h, nodeName(o.Name)); err != nil {
			return err
		}
	}
	return k.apply(ctx, "base.yaml")
}

// service is a step that brings up one of the things Tabularia needs next to it.
func service(h Home, id, app, what string, secret func(*Keys) (name, key, value string)) engine.Step {
	return engine.Step{ID: id, Needs: []string{StepImages}, Do: func(ctx context.Context, r *engine.Reporter) (engine.Msg, error) {
		k, err := connect(h)
		if err != nil {
			return engine.Msg{}, err
		}
		if secret != nil {
			keys, err := h.Keys()
			if err != nil {
				return engine.Msg{}, err
			}
			name, key, value := secret(keys)
			if err := k.secret(ctx, name, map[string]string{key: value}); err != nil {
				return engine.Msg{}, err
			}
		}
		r.Note(engine.M("note.service"))
		if err := k.apply(ctx, id+".yaml"); err != nil {
			return engine.Msg{}, err
		}
		if err := k.waitFor(ctx, depsNS, "app="+app, 15*time.Minute, func(int, int, []string) {}); err != nil {
			return engine.Msg{}, err
		}
		return engine.M("done.service", "what", what), nil
	}}
}

// answers: the page and the API, both through the door.
func answers(ctx context.Context, port int, limit time.Duration) error {
	return answersAt(ctx, http.DefaultClient, URL(port), limit)
}

func answersAt(ctx context.Context, c *http.Client, url string, limit time.Duration) error {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	for {
		err := errors.Join(get(ctx, c, url+"/api/health"), get(ctx, c, url+"/"))
		if err == nil {
			return nil
		}
		if pause(ctx, time.Second) != nil {
			return err
		}
	}
}

func get(ctx context.Context, c *http.Client, url string) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	res, err := c.Do(req)
	if err != nil {
		return err
	}
	res.Body.Close()
	if res.StatusCode >= 400 {
		return fmt.Errorf("%s: %s", url, res.Status)
	}
	return nil
}
