package licenses

import (
	"os"
	"strings"
	"testing"
)

// A library added or updated without its licence would go out without it.
func TestEveryLibraryIsNamed(t *testing.T) {
	used, err := Used()
	if err != nil {
		t.Fatal(err)
	}
	if len(used) < 100 {
		t.Fatalf("only %d packages: the question to Go is wrong", len(used))
	}
	missing := map[string]bool{}
	for _, p := range used {
		if !strings.Contains(Text, "\n  "+p.Name()+"\n") {
			missing[p.Name()] = true
		}
	}
	if len(missing) > 0 {
		t.Errorf("run «go run ./scripts/licenses»: not in LICENSES.txt: %v", missing)
	}
}

func TestOwnLicence(t *testing.T) {
	own, err := os.ReadFile("../LICENSE")
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{string(own), "SIL OPEN FONT LICENSE", "Lucide Contributors", "metrics-server v0.9.2", "The Go Authors"} {
		if !strings.Contains(Text, s) {
			t.Errorf("LICENSES.txt lacks %.40q", s)
		}
	}
}
