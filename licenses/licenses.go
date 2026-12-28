// Package licenses holds, inside the program, the licence of the installer and those of everything
// it is made of: most ask that their text goes along with every copy, and a copy is one file.
package licenses

import (
	_ "embed"
	"os/exec"
	"slices"
	"strings"
)

// Text is written by «go run ./scripts/licenses».
//
//go:embed LICENSES.txt
var Text string

// The systems the installer is built for: each one has libraries of its own.
var systems = []string{"linux/amd64", "linux/arm64", "darwin/amd64", "darwin/arm64", "windows/amd64"}

// A Package is one that ends up in the program, with the module it comes from.
type Package struct{ Module, Version, Dir, Root string }

func (p Package) Name() string { return p.Module + " " + p.Version }

// Used asks Go which packages of others are in the program, on any of its systems.
func Used() ([]Package, error) {
	var all []Package
	for _, s := range systems {
		goos, arch, _ := strings.Cut(s, "/")
		cmd := exec.Command("go", "list", "-deps", "-f",
			"{{with .Module}}{{if not .Main}}{{.Path}}\t{{.Version}}\t{{$.Dir}}\t{{.Dir}}{{end}}{{end}}",
			"github.com/JumpAsAService/Tabularia-easy-installer/cmd/tabularia-installer")
		cmd.Env = append(cmd.Environ(), "GOOS="+goos, "GOARCH="+arch, "CGO_ENABLED=0")
		out, err := cmd.Output()
		if err != nil {
			return nil, err
		}
		for line := range strings.Lines(string(out)) {
			if f := strings.Split(strings.TrimSpace(line), "\t"); len(f) == 4 {
				all = append(all, Package{f[0], f[1], f[2], f[3]})
			}
		}
	}
	slices.SortFunc(all, func(a, b Package) int { return strings.Compare(a.Name()+a.Dir, b.Name()+b.Dir) })
	return slices.Compact(all), nil
}
