package install

import (
	"slices"
	"strings"
	"testing"

	"github.com/JumpAsAService/tabularia-installer/engine"
)

func withClickHouse() Options {
	o := opts()
	o.Extras = Extras{ClickHouse: {{"where": Here}}}
	return o
}

func TestTheChartIsToldOfClickHouse(t *testing.T) {
	k := NewKeys("")
	m, err := render(values(withClickHouse(), k, "UTC", 4*gb))
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{
		`CLICKHOUSE_EXTERNAL__HOST: "clickhouse.tabularia-deps.svc.cluster.local"`,
		`CLICKHOUSE_EXTERNAL__TRANSPORT: "s3"`,
		`CLICKHOUSE_EXTERNAL__S3_ENDPOINT: "` + storageURL + `"`,
		`CLICKHOUSE_EXTERNAL__S3_NAMED_COLLECTION: "` + collection + `"`,
		`CLICKHOUSE_EXTERNAL__MAX_MEMORY_USAGE: "1431655765"`, // not 1.431655765e+09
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
		"image: " + clickhouseImage + "\n", `memory: "@memory@"`,
	} {
		if !strings.Contains(s, want) {
			t.Errorf("no %s", want)
		}
	}
}

func TestClickHouseMemory(t *testing.T) {
	for docker, want := range map[int64]int64{4 * gb: 2 * gb, 16 * gb: 4 * gb, 256 * gb: 16 * gb} {
		if got := clickhouseMemory(docker, 1); got != want {
			t.Errorf("of %d: %d, want %d", docker, got, want)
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

	a, b := values(opts(), old, "UTC", 0), values(withClickHouse(), old, "UTC", 4*gb)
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
