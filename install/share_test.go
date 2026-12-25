package install

import (
	"strings"
	"testing"
)

// The container adds the address of who comes in, and the door has to believe it: without,
// the wrong passwords of one keep everybody out.
func TestTheDoorBelievesTheContainer(t *testing.T) {
	b, _ := assets.ReadFile("assets/door.yaml")
	for _, want := range []string{"trusted_proxies static private_ranges", `config: "3"`} {
		if !strings.Contains(string(b), want) {
			t.Errorf("without %s", want)
		}
	}
}
