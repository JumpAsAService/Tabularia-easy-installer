package install

import (
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	v1 "github.com/google/go-containerregistry/pkg/v1"

	"github.com/JumpAsAService/Tabularia-easy-installer/engine"
)

// What Kubernetes downloads by itself is not counted, not tried again and not sent another
// way: every image goes through the step that does.
func TestEveryImageIsInTheStep(t *testing.T) {
	o := opts()
	o.Samples = "small"
	o.Extras = Extras{ClickHouse: {{"where": Here}}, Scripts: {{"where": Here}}}
	refs, err := o.images(values(o, NewKeys(""), "UTC", 16*gb))
	if err != nil {
		t.Fatal(err)
	}
	files, _ := assets.ReadDir("assets")
	for _, f := range files {
		if f.Name() == "metrics.yaml" { // from another registry, which a company may close: nothing waits for it
			continue
		}
		b, _ := assets.ReadFile("assets/" + f.Name())
		for _, i := range imagesOf(strings.ReplaceAll(string(b), ":VERSION", ":"+Version)) {
			if filepath.Ext(f.Name()) == ".yaml" && !slices.Contains(refs, i) {
				t.Errorf("%s: %s is not downloaded first", f.Name(), i)
			}
		}
	}
	// who installs next month gets what was tried
	for _, i := range refs {
		if _, tag, _ := strings.Cut(i, ":"); regexp.MustCompile(`^\d+(\.\d+)?(-alpine)?$|^latest$|^$`).MatchString(tag) {
			t.Errorf("%s changes under its name", i)
		}
	}

	o.Upgrade = true
	refs, _ = o.images(values(o, NewKeys(""), "UTC", 16*gb))
	if slices.ContainsFunc(refs, func(i string) bool { return strings.Contains(i, "sampledb") }) {
		t.Error("an upgrade does not touch the sample data")
	}
	o.Extras = Extras{Storage: {ownStorage}}
	refs, _ = o.images(values(o, NewKeys(""), "UTC", 16*gb))
	if slices.ContainsFunc(refs, func(i string) bool { return strings.Contains(i, "minio") || strings.Contains(i, "clickhouse") }) {
		t.Errorf("not asked for: %v", refs)
	}
	for _, s := range Steps(opts(), Home(t.TempDir())) {
		if slices.Contains([]string{StepDatabase, StepQueue, StepStorage, StepDoor}, s.ID) && !slices.Contains(s.Needs, StepImages) {
			t.Errorf("%s does not wait for its image", s.ID)
		}
	}
}

func at(digit string) v1.Hash { return v1.Hash{Algorithm: "sha256", Hex: strings.Repeat(digit, 64)} }

// weighed has the registry say the sizes: two images of 100 bytes, or why it does not.
func weighed(t *testing.T, err error) {
	t.Helper()
	was, wait := sizes, between
	t.Cleanup(func() { sizes, between = was, wait })
	between = time.Millisecond
	sizes = func(context.Context, []string, string) (map[string][]v1.Descriptor, error) {
		if err != nil {
			return nil, err
		}
		return map[string][]v1.Descriptor{"x/a:1.0": {{Digest: at("a"), Size: 100}}, "x/b:1.0": {{Digest: at("b"), Size: 100}}}, nil
	}
}

const noCertificate = `failed to do request: Head https://registry-1.docker.io/v2/x: tls: failed to verify certificate: x509: certificate signed by unknown authority`

// On a company's network the node often cannot download, and this computer's Docker can.
func TestTheImagesOnADifficultNetwork(t *testing.T) {
	pull := func(said string) string {
		return `*"crictl pull"*) echo "` + said + `" >&2; exit 1;; `
	}
	host := func(pull, image string) string {
		return `pull) ` + pull + `;; save) echo "image $2";; image) case "$2" in inspect) ` + image + `;; esac;; context) echo npipe:////./pipe/x;; `
	}
	const no = `echo "No such image: x" >&2; exit 1`
	const twice = `*"crictl pull"*) echo . >>"$0.tries"; [ $(wc -l <"$0.tries") -gt 4 ] || { echo "no route to host" >&2; exit 1; };; `
	for name, c := range map[string]struct {
		sizes             error
		node              string
		pull, image       string
		code, unit        string
		host, gone, asked bool
	}{
		"the node can":                    {nil, "", "exit 1", no, "", "bytes", false, false, true},
		"a bad moment":                    {nil, twice, "exit 1", no, "", "bytes", false, false, true},
		"somebody inspects the traffic":   {nil, pull(noCertificate), ":", no, "", "bytes", true, true, true},
		"the node does not get out":       {nil, pull("i/o timeout"), ":", no, "", "bytes", true, true, true},
		"nor do we":                       {errors.New("i/o timeout"), pull("i/o timeout"), ":", no, "", "items", true, true, false},
		"it was on this computer already": {nil, pull("i/o timeout"), ":", ":", "", "bytes", true, false, true},
		"Docker does not say if it was":   {nil, pull("i/o timeout"), ":", `[ -f "$0.said" ] || { touch "$0.said"; echo timeout >&2; exit 1; }`, "", "bytes", true, false, true},
		"Docker does not trust it either": {nil, pull(noCertificate), `echo "` + noCertificate + `" >&2; exit 1`, no, "pull_certificate", "bytes", false, true, true},
		"Docker does not get out either":  {nil, pull("i/o timeout"), `echo "i/o timeout" >&2; exit 1`, no, "pull_failed", "bytes", false, true, true},
		"Docker Hub has had enough of us": {nil, pull("toomanyrequests"), ":", no, "pull_limit", "bytes", false, false, true},
	} {
		t.Run(name, func(t *testing.T) {
			weighed(t, c.sizes)
			log := pretend(t, by(goodInfo[:strings.Index(goodInfo, "context)")], `exec) case "$*" in `+c.node+`*import*) cat >>"$0.node";; esac;; `, host(c.pull, c.image)))
			unit, cur, tot := "", int64(0), int64(0)
			err := pullImages(t.Context(), "test-control-plane", "amd64", []string{"x/a:1.0", "x/b:1.0"}, engine.NewReporter(StepImages, func(e engine.Event) {
				if e.Kind == engine.Progress {
					unit, cur, tot = e.Unit, e.Current, e.Total
				}
			}))
			if codeOf(err) != c.code || unit != c.unit || (err == nil && (cur != tot || tot == 0)) {
				t.Errorf("%v, %d of %d %s", err, cur, tot, unit)
			}
			b, _ := os.ReadFile(log)
			did := string(b)
			node, _ := os.ReadFile(filepath.Join(filepath.Dir(log), "docker.node"))
			got := string(node)
			if c.host != (strings.Contains(got, "image x/a:1.0") && strings.Contains(got, "image x/b:1.0")) {
				t.Errorf("the node was given %q", got)
			}
			if c.gone != strings.Contains(did, "image rm x/") {
				t.Errorf("left on this computer, or taken from it:\n%s", did)
			}
			if c.asked != strings.Contains(did, "crictl pull docker.io/x/") {
				t.Errorf("the node was asked, or not:\n%s", did)
			}
		})
	}
}

// What is handed over again is not downloaded again, and goes away once. Who stops before
// Docker said anything loses nothing.
func TestTheImageGoesOnlyThroughHere(t *testing.T) {
	weighed(t, nil)
	run := func(ctx context.Context) string {
		log := pretend(t, by(`exec) cat >/dev/null; [ -f "$0.tried" ] || { touch "$0.tried"; echo "unexpected EOF" >&2; exit 1; };; `, `save) echo x;; `, `context) echo npipe:////./pipe/x;; `, `pull) touch "$0.image";; `,
			`image) [ -f "$0.image" ] || { echo "No such image: x" >&2; exit 1; }; [ "$2" = inspect ] || rm "$0.image";; `))
		d := &download{node: "x", r: engine.NewReporter("x", func(engine.Event) {})}
		d.host.Store(true)
		if err := d.bring(ctx, "x/a:1.0"); (err == nil) != (ctx.Err() == nil) {
			t.Error(err)
		}
		b, _ := os.ReadFile(log)
		return string(b)
	}
	if did := run(t.Context()); strings.Count(did, "pull ") != 1 || strings.Count(did, "image rm ") != 1 || strings.Count(did, "exec ") != 2 {
		t.Errorf("%s", did)
	}
	over, stop := context.WithCancel(t.Context())
	stop()
	if did := run(over); strings.Contains(did, "image rm ") {
		t.Errorf("%s", did)
	}
}

// Docker names the layers by the first letters of their digest: they are counted with the
// rest, and what is not told at all is not made up.
func TestTheBytesThatComeThroughDocker(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "s")
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Skip(err)
	}
	defer l.Close()
	go http.Serve(l, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("fromImage") != "x/a:1.0" {
			http.Error(w, `{"message":"no such image"}`, http.StatusNotFound)
			return
		}
		w.Write([]byte(`{"status":"Pulling from x/a","id":"1.0"}
{"status":"Downloading","progressDetail":{"current":40,"total":100},"id":"aaaaaaaaaaaa"}
{"status":"Download complete","progressDetail":{},"id":"cccccccccccc"}
`))
	}))
	pretend(t, by(`context) echo unix://`+sock+`;; `, `image) if [ -f "$0.asked" ]; then :; else touch "$0.asked"; exit 1; fi;; `))
	var seen []int64
	d := &download{r: engine.NewReporter("x", func(e engine.Event) { seen = append(seen, e.Current) })}
	d.bytes.set(at("a").String(), 0, 100)
	d.bytes.set(at("b").String(), 0, 100)
	if err := pullOnHost(t.Context(), "x/a:1.0", d.hear); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(seen, []int64{40, 40}) {
		t.Errorf("%v", seen)
	}
}
