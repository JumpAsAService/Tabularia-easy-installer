package gui

import (
	"os/exec"
	"testing"
)

// What the page does by itself is in its script: testdata/page.mjs runs it on a document of its
// own and tells it a few stories.
func TestThePage(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("no node here")
	}
	_, c, at := serve(t)
	res, err := c.Get(at + "/api/state?lang=en")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	cmd := exec.Command(node, "testdata/page.mjs", t.TempDir())
	cmd.Stdin = res.Body
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Errorf("%v\n%s", err, out)
	}
}
