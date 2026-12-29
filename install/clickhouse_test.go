package install

import (
	"slices"
	"strings"
	"testing"

	"github.com/JumpAsAService/Tabularia-easy-installer/engine"
)

func withClickHouse() Options {
	o := opts()
	o.Extras = Extras{ClickHouse: {{"where": Here}}}
	return o
}

func TestTheChartIsToldOfClickHouse(t *testing.T) {
	k := NewKeys("")
	m, err := render(values(withClickHouse(), k, "UTC", 16*gb))
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{
		`CLICKHOUSE_EXTERNAL__HOST: "clickhouse.tabularia-deps.svc.cluster.local"`,
		`CLICKHOUSE_EXTERNAL__TRANSPORT: "s3"`,
		`CLICKHOUSE_EXTERNAL__S3_ENDPOINT: "` + storageURL + `"`,
		`CLICKHOUSE_EXTERNAL__S3_NAMED_COLLECTION: "` + collection + `"`,
		`CLICKHOUSE_EXTERNAL__MAX_MEMORY_USAGE: "2863136768"`, // not 2.863136768e+09
		k.ClickHouse,
	} {
		if !strings.Contains(m, s) {
			t.Errorf("no %s in the chart", s)
		}
	}
	if m, _ := render(values(opts(), k, "UTC", 0)); strings.Contains(m, k.ClickHouse) {
		t.Error("ClickHouse without having been asked for")
	}
}

func TestClickHouseComesBeforeTabularia(t *testing.T) {
	for _, upgrade := range []bool{false, true} {
		o := withClickHouse()
		o.Upgrade = upgrade
		steps := Steps(o, Home(t.TempDir()))
		if err := engine.Validate(steps); err != nil {
			t.Fatal(err)
		}
		app := steps[slices.IndexFunc(steps, func(s engine.Step) bool { return s.ID == StepApp })]
		if !slices.Contains(app.Needs, ClickHouse) || upgrade != slices.Contains(app.Needs, StepBackup) {
			t.Errorf("upgrade %v: Tabularia waits for %v", upgrade, app.Needs)
		}
	}
}

// The manifest and the code name the same user, collection and database, and the file has
// no password in it.
func TestClickHouseIsSetUpAsTheChartIsTold(t *testing.T) {
	b, err := assets.ReadFile("assets/clickhouse.yaml")
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	for _, want := range []string{
		"<" + clickhouseUser + ">", "<" + collection + ">", "GRANT NAMED COLLECTION ON " + collection + "<",
		" ON " + clickhouseDB + ".*<", `<access_key_id from_env=`, `<secret_access_key from_env=`, `<password from_env=`,
		`memory: "@memory@"`,
	} {
		if !strings.Contains(s, want) {
			t.Errorf("no %s", want)
		}
	}
}

func TestClickHouseMemory(t *testing.T) {
	for docker, want := range map[int64]int64{4 * gb: 2 * gb, 15 * gb: 5 * gb, 256 * gb: 16 * gb} {
		o := withClickHouse()
		if got := o.clickhouseMemory(o.Extras.one(ClickHouse), docker); got != want {
			t.Errorf("of %d: %d, want %d", docker, got, want)
		}
	}
	// what the person says counts, in the server and in what Tabularia is told of it
	o := withClickHouse()
	o.Extras[ClickHouse] = []Answers{{"where": Here, "memory": "10"}}
	if got := o.clickhouseMemory(o.Extras.one(ClickHouse), 15*gb); got != 10*gb {
		t.Errorf("10 GB were asked for: %d", got)
	}
	told := values(o, NewKeys(""), "UTC", 15*gb)["externalServices"].(vals)["clickhouse"].(vals)
	if told["maxMemoryUsage"] != int64(5*gb) {
		t.Errorf("a query is given %v", told["maxMemoryUsage"])
	}
	o.Extras[Servers] = []Answers{{"name": "night", "where": Here}, {"name": "far", "where": Elsewhere, "memory": "64"}}
	if all, said := o.memoryAsked(20 * gb); all != 14*gb || !said {
		t.Errorf("together: %d %v", all, said)
	}
}

// Too much memory for ClickHouse is refused before anything is made, and not to an
// installation that has it already. A billion rows on a PC, and a new server on the same
// one, are only advised against.
func TestTheChecksOfClickHouse(t *testing.T) {
	pretend(t, by(`info) echo '{"NCPU":8,"MemTotal":16000000000,"ServerVersion":"29.0","DockerRootDir":"/","OSType":"linux"}';; context) echo unix:///nowhere.sock;; `, node("abc", "18080")))
	h := remember(t, State{NodeID: "abc"})
	look := func(memory, samples, where string) map[string]Check {
		o := opts()
		o.Samples, o.Extras = samples, Extras{ClickHouse: {{"where": where, "memory": memory}}}
		out := map[string]Check{}
		for _, c := range Checks(t.Context(), o, h) {
			out[c.ID] = c
		}
		return out
	}
	for memory, want := range map[string]Level{"": Fine, "11": Fine, "12": Blocked} {
		if c := look(memory, "small", Here)["clickhouse"]; c.Level != want || (want == Blocked) != (c.Problem != nil) {
			t.Errorf("%q GB of 15: %+v", memory, c)
		}
	}
	if c := look("", "small", Here)["engine"]; c.Level != Warning || c.Problem.Code != "clickhouse_here" {
		t.Errorf("one more engine on the same computer: %+v", c)
	}
	if _, there := look("", "small", Elsewhere)["engine"]; there {
		t.Error("a server elsewhere is advised against")
	}
	if err := h.write(extrasFile, Extras{ClickHouse: {{"where": Here, "memory": "12"}}}); err != nil {
		t.Fatal(err)
	}
	if c := look("12", "small", Here)["clickhouse"]; c.Level != Warning {
		t.Errorf("it is there with 12: %+v", c)
	}
	if _, there := look("12", "small", Here)["engine"]; there {
		t.Error("the one that is there is advised against")
	}
	if c := look("", "massive", Here)["samples"]; c.Level != Warning || c.Problem.Code != "samples_massive" {
		t.Errorf("a billion rows: %+v", c)
	}
	for _, c := range []map[string]Check{look("", "robust", Here), look("", "massive", Elsewhere)} {
		if _, there := c["samples"]; there {
			t.Error("advised against without a reason")
		}
	}
}

func TestClickHouseCanComeLaterAndStays(t *testing.T) {
	h := Home(t.TempDir())
	old := NewKeys("")
	old.ClickHouse = "" // made by an installer that did not know it
	st := State{Name: "test", Port: 18080, Email: "ada@example.com", Version: Version, NodeID: "x"}
	if err := h.write("keys.json", old); err != nil {
		t.Fatal(err)
	}
	h.write("state.json", st)
	if o, _ := Settled(withClickHouse(), h); o.Extras.Where() != Here {
		t.Error("asked for later, and not made")
	}
	h.write(extrasFile, withClickHouse().Extras)
	if o, _ := Settled(opts(), h); o.Extras.Where() != Here {
		t.Error("the engine of flows that are there was taken away")
	}
	theirs := opts()
	theirs.Extras = Extras{ClickHouse: {{"where": Elsewhere, "host": "ch.example.com"}}}
	if o, _ := Settled(theirs, h); o.Extras.Where() != Here || Refused(theirs, h).Code != "clickhouse_settled" {
		t.Error("another took its place")
	}

	a, b := values(opts(), old, "UTC", 0), values(withClickHouse(), old, "UTC", 16*gb)
	asRead := vals{"externalServices": vals{"clickhouse": vals{}, "storage": b["externalServices"].(vals)["storage"]}, "secrets": b["secrets"]}
	for k, v := range b["externalServices"].(vals)["clickhouse"].(vals) {
		if n, ok := v.(int64); ok {
			v = float64(n) // as Helm gives it back
		}
		asRead["externalServices"].(vals)["clickhouse"].(vals)[k] = v
	}
	if sameExtras(a, b) || !sameExtras(asRead, b) || !sameExtras(a, a) {
		t.Error("the chart is installed again when it must not, or not when it must")
	}
}
