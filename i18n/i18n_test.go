package i18n

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/JumpAsAService/Tabularia-easy-installer/engine"
)

func slots(s string) []string {
	l := slot.FindAllString(s, -1)
	slices.Sort(l)
	return l
}

func TestTheLanguagesSayTheSameThings(t *testing.T) {
	en := load("en", "")
	for _, lang := range Languages[1:] {
		other := load(lang, "")
		for k, v := range en.Text {
			w, ok := other.Text[k]
			if !ok {
				t.Errorf("%s: %s is missing", lang, k)
			} else if !slices.Equal(slots(v), slots(w)) {
				t.Errorf("%s: %s has slots %v, not %v", lang, k, slots(w), slots(v))
			}
		}
		for k := range other.Text {
			if _, ok := en.Text[k]; !ok {
				t.Errorf("%s: %s is not in English", lang, k)
			}
		}
	}
}

// Every key the code names exists, and every sentence is said by someone.
func TestKeysAndCodeMatch(t *testing.T) {
	en := Load("en")
	literal := regexp.MustCompile(`["'\x60]((?:step|about|found|note|done|ui|cli|problem)\.[a-z_.]+)["'\x60]`)
	code := regexp.MustCompile(`\bFail\("([a-z0-9_]+)"|code :?= "([a-z_]+)"|wrong\(.+, "(extra_[a-z]+)"\)`)
	used := map[string]bool{}
	filepath.WalkDir("..", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || strings.HasSuffix(p, "_test.go") || !slices.Contains([]string{".go", ".js", ".html"}, filepath.Ext(p)) {
			return nil
		}
		b, _ := os.ReadFile(p)
		for _, f := range literal.FindAllStringSubmatch(string(b), -1) {
			used[f[1]] = true
		}
		for _, f := range code.FindAllStringSubmatch(string(b), -1) {
			used["problem."+f[1]+f[2]+f[3]+".title"], used["problem."+f[1]+f[2]+f[3]+".fix"] = true, true
		}
		return nil
	})
	for k := range used {
		if _, ok := en.Text[k]; !ok && !strings.HasSuffix(k, ".") {
			t.Errorf("%s is used and not written", k)
		}
	}
	for k := range en.Text {
		if group, _, _ := strings.Cut(k, "."); used[k] || slices.Contains([]string{"step", "about", "brief", "doing", "size", "samples", "extra", "need"}, group) {
			continue // named by the ID of a step, a size or a need, or by a state
		}
		t.Errorf("%s is written and never used", k)
	}
}

// Whoever installs Tabularia may never have opened a terminal. What it is made of has its
// names in the details, in the log and in the optional components, not on the way.
func TestPlainWordsOnTheWay(t *testing.T) {
	hard := regexp.MustCompile(`(?i)\b(clusters?|kind (cluster|node)|nod[eoi]s?|charts?|registry|S3|TLS|Valkey|containers?|contenitor[ei]|Kubernetes|PostgreSQL)\b`)
	parts := regexp.MustCompile(`^(extra|cli)\.|^(step|about|brief|found|note|done|problem)\.(clickhouse|servers?|scripts|scripting|ai|git|registry|storage_\w+|extras?_\w+)\b|^problem\.(clickhouse|scripts|registry)_|^note\.registry_`)
	said := []string{"ui.company", "problem.docker_windows_containers.fix"} // for who has one, and what a menu of Docker says
	for i, lang := range append(Languages, Languages...) {
		for k, v := range load(lang, []string{"linux", "windows"}[i/len(Languages)]).Text {
			v = regexp.MustCompile(`\{\w+\}`).ReplaceAllString(v, "")
			if w := hard.FindString(v); w != "" && !parts.MatchString(k) && !slices.Contains(said, k) {
				t.Errorf("%s: %s says «%s»: %s", lang, k, w, v)
			}
		}
	}
}

func TestWhichLanguage(t *testing.T) {
	for list, want := range map[string]string{
		"it-IT,it;q=0.9,en-US;q=0.8,en;q=0.7": "it", "fr-FR, fr;q=0.9, it;q=0.8, en;q=0.7": "it", "it_IT.UTF-8": "it", "C.UTF-8": "", "fr-FR": "", "": "",
	} {
		if got := First(list); got != want {
			t.Errorf("%q: %q, want %q", list, got, want)
		}
	}
	for _, v := range []string{"LC_ALL", "LC_MESSAGES"} {
		t.Setenv(v, "")
	}
	if t.Setenv("LANG", "C"); Detect() != "" {
		t.Error("a computer that does not say it was taken for an English one")
	}
}

func TestOnAServer(t *testing.T) {
	for _, lang := range Languages {
		for _, code := range []string{"docker_missing", "docker_stopped", "docker_podman"} {
			for system, want := range map[string]bool{"linux": true, "windows": false, "darwin": false} {
				if _, fix := load(lang, system).Problem(engine.Fail(code, nil)); strings.Contains(fix, "systemctl") != want {
					t.Errorf("%s, %s: %s", lang, system, fix)
				}
			}
		}
	}
}

func TestSentences(t *testing.T) {
	it := Load("it")
	for m, want := range map[*engine.Msg]string{
		{Key: "found.memory", Args: map[string]any{"bytes": int64(16494182400)}}: "15 GB di memoria",
		{Key: "found.disk", Args: map[string]any{"bytes": float64(5 << 29)}}:     "2,5 GB di disco libero",
		{Key: "found.port", Args: map[string]any{"port": 8080}}:                  "La porta 8080 è libera",
	} {
		if got := it.Msg(*m); got != want {
			t.Errorf("%q, want %q", got, want)
		}
	}
	for n, want := range map[int64]string{7: "7", 1000: "1.000", 60_000: "60.000", 1_000_000_000: "1.000.000.000"} {
		if got := it.Count(n); got != want {
			t.Errorf("%q, want %q", got, want)
		}
	}
	if Load("xx").Lang != "en" {
		t.Error("an unknown language falls back to English")
	}
}
