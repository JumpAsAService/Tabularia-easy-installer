package install

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	batchv1 "k8s.io/api/batch/v1"
	"k8s.io/apimachinery/pkg/runtime"

	"github.com/JumpAsAService/Tabularia-easy-installer/engine"
)

func stepIDs(o Options, h Home) (ids []string) {
	for _, s := range Steps(o, h) {
		ids = append(ids, s.ID)
	}
	return ids
}

func TestSampleDataIsAskedFor(t *testing.T) {
	h := Home(t.TempDir())
	for answer, want := range map[string]bool{"": false, NoSamples: false, "small": true, "massive": true} {
		o := opts()
		o.Samples = answer
		if bad := o.Validate(); len(bad) != 0 {
			t.Errorf("%q refused: %v", answer, bad)
		}
		if got := slices.Contains(stepIDs(o, h), StepSamples); got != want {
			t.Errorf("%q: the step is there: %v", answer, got)
		}
		if err := engine.Validate(Steps(o, h)); err != nil {
			t.Error(err)
		}
	}
	o := opts()
	o.Samples = "huge"
	if o.Validate()["samples"] == nil {
		t.Error("a size that does not exist was accepted")
	}
}

// Who said no can add them later, and who goes on without saying anything keeps the answer.
func TestSampleDataLater(t *testing.T) {
	pretend(t, by(goodInfo, noNode))
	h := Home(t.TempDir())
	if err := keysStep(t, opts(), h); err != nil {
		t.Fatal(err)
	}
	st, _ := h.State()
	st.NodeID = "abc"
	h.write("state.json", st)

	o := opts()
	o.Samples = "small"
	o, _ = Settled(o, h)
	if err := keysStep(t, o, h); err != nil {
		t.Fatal(err)
	}
	if again, _ := Settled(opts(), h); again.Samples != "small" {
		t.Errorf("going on lost the answer: %q", again.Samples)
	}
	o.Samples = NoSamples
	if again, _ := Settled(o, h); again.Samples != NoSamples {
		t.Errorf("they cannot be given up: %q", again.Samples)
	}
}

func TestTheJobIsOfThisVersion(t *testing.T) {
	b, err := assets.ReadFile("assets/samples-job.yaml")
	if err != nil {
		t.Fatal(err)
	}
	for _, word := range []string{"VERSION", "@scale@"} {
		if strings.Count(string(b), word) != 1 {
			t.Errorf("%s must be there once", word)
		}
	}
	all := must(manifests("samples-job.yaml", "VERSION", Version, "@scale@", "medium"))
	var job batchv1.Job
	if err := runtime.DefaultUnstructuredConverter.FromUnstructured(all[0].Object, &job); err != nil || len(all) != 1 {
		t.Fatal(len(all), err)
	}
	if got := scale(&job); got != "medium" {
		t.Errorf("the Job loads %q", got)
	}
}

// The lines are those the sample data of Tabularia 1.5.4 wrote on a real cluster.
// Their databases may not start: Tabularia works all the same, and that is what is said.
func TestWithoutTheirDatabases(t *testing.T) {
	for code, want := range map[string]string{"slow_start": "samples_failed", "pod_crash": "samples_failed", "docker_stopped": "docker_stopped"} {
		p := engine.AsProblem(onlySamples(engine.Fail(code, errors.New("sampledb-clickhouse"))))
		if p.Code != want || !strings.Contains(p.Detail, "sampledb-clickhouse") {
			t.Errorf("%s: %+v", code, p)
		}
	}
	if err := onlySamples(context.Canceled); err != context.Canceled {
		t.Error(err)
	}
}

func TestTheLogBecomesAStory(t *testing.T) {
	var last string
	var cur, tot int64
	s := &story{r: engine.NewReporter(StepSamples, func(e engine.Event) {
		if e.Msg != nil {
			last = e.Msg.Key
		} else {
			cur, tot = e.Current, e.Total
		}
	})}
	for _, x := range []struct {
		line, note string
		cur, tot   int64
	}{
		{"[   0s] setting up the sample data (scale «small»)", "", 0, 0},
		{"[   0s] empty databases: generating the data at scale «small» (small takes seconds, robust minutes, massive about an hour)", "note.samples_customers", 0, 0},
		{"[10:00:01] Generating orders, order lines and commercial costs (Postgres)…", "note.samples_orders", 0, 0},
		{"[10:00:02]     orders 250,000/1,000,000 · order lines 875,120", "note.samples_orders", 250_000, 1_000_000},
		{"[10:00:03] Generating the CRM activities (ClickHouse)…", "note.samples_activities", 0, 0},
		{"[10:00:03]     CRM activities 60,000/60,000", "note.samples_activities", 60_000, 60_000},
		{"[  20s] table imported: Orders ← vendite.ordini", "note.samples_table", 60_000, 60_000},
		{"[  21s] waiting for the tables to finish importing…", "note.samples_import", 0, 0},
		{"[  30s] flow created: Margin by Category and Month", "note.samples_import", 0, 0},
		{"[  30s] flow created: Agent Leaderboard", "note.samples_import", 0, 0},
		{"[  31s] running the flows once, so the tables they produce exist…", "note.samples_flows", 0, 2},
		{"[  40s] ran: Margin by Category and Month", "note.samples_flow", 1, 2},
		{"[  50s] FAILED: Agent Leaderboard — FAILURE out of memory", "note.samples_flow", 2, 2},
		{"[  51s] view saved: Margin watch — categories under 30%", "note.samples_pages", 0, 0},
	} {
		s.hear(x.line)
		if last != x.note || cur != x.cur || tot != x.tot {
			t.Errorf("%s\n  %s %d/%d, want %s %d/%d", x.line, last, cur, tot, x.note, x.cur, x.tot)
		}
	}
	if f := thingLine.FindStringSubmatch("[  50s] FAILED: Agent Leaderboard — FAILURE out of memory"); f[2] != "Agent Leaderboard" {
		t.Errorf("the flow is called %q", f[2])
	}
}

// The size advised follows the memory of Docker, the cores and the disk, and a billion rows
// are never for a PC.
func TestTheSizeAdvisedForAComputer(t *testing.T) {
	for _, c := range []struct {
		docker     int64
		cpus       int
		room       int64
		want, says string
	}{
		{4 * gb, 4, 500 * gb, "small", "half of a computer of 8 GB"},
		{8*gb - 300<<20, 8, 500 * gb, "medium", "8 GB, less what the kernel keeps"},
		{16 * gb, 16, 500 * gb, "medium", "half of a computer of 32 GB"},
		{24*gb - 600<<20, 16, 500 * gb, "robust", "24 GB of 32 given to Docker"},
		{24 * gb, 4, 500 * gb, "medium", "few cores"},
		{24 * gb, 16, 10 * gb, "medium", "a disk nearly full"},
		{24 * gb, 16, -gb, "small", "no room at all: the check of the disk says it"},
		{256 * gb, 64, 5000 * gb, "robust", "a server"},
	} {
		if got := advised(c.docker, c.cpus, c.room); got != c.want {
			t.Errorf("%s: %s, not %s", c.says, got, c.want)
		}
	}
	// what it was measured for: a run of the robust size wants 1.9 GB in each of two processes
	if each := workerMemory(8, 19*gb) * 3 / 4 / 2; each < 19*gb/10 {
		t.Errorf("a run has %d MB with the least memory robust is advised for", each>>20)
	}
}

func TestTheChecksAdviseASize(t *testing.T) {
	look := func(docker int64, samples string) Check {
		pretend(t, by(fmt.Sprintf(`info) echo '{"NCPU":8,"MemTotal":%d,"ServerVersion":"29.0","DockerRootDir":"/","OSType":"linux"}';; context) echo unix:///nowhere.sock;; `, docker)))
		o := opts()
		o.Samples = samples
		for _, c := range Checks(t.Context(), o, Home(t.TempDir())) {
			if c.ID == "samples" {
				return c
			}
		}
		t.Fatal("nothing is said of the sample data")
		return Check{}
	}
	for _, samples := range []string{"small", NoSamples, AdvisedSamples} {
		if c := look(4*gb, samples); c.Level != Fine || c.Size != "small" {
			t.Errorf("%s with 4 GB: %+v", samples, c)
		}
	}
	if c := look(4*gb, "robust"); c.Level != Warning || c.Problem.Code != "samples_heavy" || c.Problem.Args["size"] != "small" {
		t.Errorf("12 million orders with 4 GB: %+v", c)
	}
	o := opts()
	if o.Samples = AdvisedSamples; o.Validate()["samples"] == nil {
		t.Error("an installation is not told a size")
	}
}
