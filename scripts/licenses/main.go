// Writes licenses/LICENSES.txt: the licence of the installer, then those of what is in it, each
// text once with the names of all it covers. To run after every change of go.mod:
//
//	go run ./scripts/licenses
package main

import (
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/JumpAsAService/Tabularia-easy-installer/licenses"
)

var isLicence = regexp.MustCompile(`(?i)^(licen[cs]e|copying|notice|copyright|patents|unlicense)([-._].*)?$`)

const rule = "================================================================================"

type text struct {
	body string
	of   []string
}

func main() {
	log.SetFlags(0)
	used, err := licenses.Used()
	check(err)
	var texts []*text
	seen := map[string]*text{}
	add := func(name, body string) {
		body = strings.TrimSpace(strings.ReplaceAll(body, "\r\n", "\n"))
		key := strings.Join(strings.Fields(body), " ")
		if seen[key] == nil {
			seen[key] = &text{body: body}
			texts = append(texts, seen[key])
		}
		if t := seen[key]; !slices.Contains(t.of, name) {
			t.of = append(t.of, name)
		}
	}
	add("Go standard library "+strings.TrimPrefix(run("go", "env", "GOVERSION"), "go"), read(filepath.Join(run("go", "env", "GOROOT"), "LICENSE")))
	add("IBM Plex Sans (the letters of the page)", read("gui/web/plex-OFL.txt"))
	add("Lucide (the icons of the page)", read("scripts/licenses/lucide.txt"))
	add("metrics-server v0.9.2 (its manifest, changed)", read("scripts/licenses/metrics-server.txt"))

	found := map[string]bool{}
	for _, p := range used {
		// a package may have a licence of its own, besides the one of its module
		for dir := p.Dir; ; dir = filepath.Dir(dir) {
			files, err := os.ReadDir(dir)
			check(err)
			for _, f := range files {
				if f.IsDir() || !isLicence.MatchString(f.Name()) || strings.HasSuffix(f.Name(), ".go") {
					continue
				}
				found[p.Name()] = true
				add(p.Name(), read(filepath.Join(dir, f.Name())))
			}
			if dir == p.Root {
				break
			}
		}
		if !found[p.Name()] && !slices.ContainsFunc(used, func(q licenses.Package) bool { return q.Name() == p.Name() && q.Dir > p.Dir }) {
			log.Fatalf("%s has no licence file: look at it by hand", p.Name())
		}
	}

	var b strings.Builder
	fmt.Fprintf(&b, "tabularia-installer is free software under the GNU Affero General Public License,\nversion 3: its text comes first. After it, the licences of the software it contains.\nThe source of each library is at https://pkg.go.dev/, followed by its name.\n\n%s\n\n%s", rule, read("LICENSE"))
	for _, t := range texts {
		fmt.Fprintf(&b, "\n%s\n\n  %s\n\n%s\n", rule, strings.Join(t.of, "\n  "), t.body)
	}
	check(os.WriteFile("licenses/LICENSES.txt", []byte(b.String()), 0o644))
	fmt.Printf("%d libraries, %d texts, %d KB\n", len(found), len(texts), b.Len()>>10)
}

func read(path string) string {
	b, err := os.ReadFile(path)
	check(err)
	return string(b)
}

func run(name string, args ...string) string {
	b, err := exec.Command(name, args...).Output()
	check(err)
	return strings.TrimSpace(string(b))
}

func check(err error) {
	if err != nil {
		log.Fatal(err)
	}
}
