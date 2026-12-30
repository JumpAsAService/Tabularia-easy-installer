package install

import (
	"context"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/JumpAsAService/Tabularia-easy-installer/engine"
)

const gb = 1 << 30

// Level of a check: fine, worth knowing, or in the way.
type Level string

const (
	Fine    Level = "ok"
	Warning Level = "warn"
	Blocked Level = "fail"
)

// Check is one thing the installer looked at before touching anything.
type Check struct {
	ID      string          `json:"id"`
	Level   Level           `json:"level"`
	Found   engine.Msg      `json:"found"`             // what is there
	Problem *engine.Problem `json:"problem,omitempty"` // when it is not fine
	Size    string          `json:"size,omitempty"`    // of «samples»: the one advised here
}

// The needs, in numbers. Measured on a finished installation with nothing running in it:
// 1.8 GB of memory, 3 GB of images and 1 GB for the node. The flows and the data come on top.
const (
	needCPU, wantCPU   = 2, 4
	needMem, wantMem   = 7 * gb / 2, 8 * gb // a computer with 8 GB, of which Docker Desktop takes half
	freeMem            = 3 * gb
	needDisk, wantDisk = 8 * gb, 15 * gb

	// and this is one with 16
	wantMemDesktop = 7 * gb
)

// Checks looks at this computer. It changes nothing.
func Checks(ctx context.Context, o Options, h Home) []Check {
	info, p := askDocker(ctx)
	if p != nil {
		return []Check{{ID: "docker", Level: Blocked, Found: foundDocker(p), Problem: p}}
	}
	st, stErr := h.State()
	node, nodeErr := inspect(ctx, nodeName(o.Name))
	mine := false
	if nodeErr == nil && node != nil {
		mine, nodeErr = st.has(ctx, node)
	}
	// what an installation needed to be made it may not need to go on: the images and the
	// room they take are there, most likely, and what is really missing will say so
	there := mine && st.Making == 0 && !o.Upgrade
	needDisk, wantDisk, freeMem := int64(needDisk), int64(wantDisk), int64(freeMem)
	if o.Upgrade { // the new programs only: the rest is there, and running
		needDisk, wantDisk, freeMem = 4*gb, 6*gb, gb
	}
	if there { // so only what is new counts
		needDisk, wantDisk = gb, 4*gb
	}
	has, _ := h.Extras()
	for range o.Extras.made() - has.made() { // the ClickHouse servers to come
		needDisk, wantDisk, freeMem = needDisk+gb, wantDisk+2*gb, freeMem+gb
	}
	if o.Extras.has(Scripts) && !has.has(Scripts) { // the first images built take a few GB
		needDisk, wantDisk, freeMem = needDisk+3*gb, wantDisk+10*gb, freeMem+gb
	}
	if c, err := os.Stat(o.From); err == nil { // what is in the copy goes there too
		needDisk, wantDisk = needDisk+c.Size(), wantDisk+c.Size()
	}
	dir, worst := info.disk()
	disk, known := freeDisk(dir)
	room := int64(math.MaxInt64)
	if known {
		room = disk - wantDisk
	}
	best := advised(info.MemTotal, info.NCPU, room)
	if o.Samples == AdvisedSamples {
		o.Samples = best
	}
	size := o.size()
	if o.Upgrade || there && o.Samples == st.Samples {
		size = Size{}
	}
	out := []Check{{ID: "docker", Level: Fine, Found: engine.M("found.docker", "version", info.ServerVersion)}}
	add := func(id string, l Level, found engine.Msg, p *engine.Problem) {
		if l == Blocked && there && (id == "cpu" || id == "memory" || id == "disk" && o.Samples == st.Samples) {
			l = Warning
		}
		if l == Fine {
			p = nil
		}
		out = append(out, Check{ID: id, Level: l, Found: found, Problem: p})
	}

	add("cpu", level(int64(info.NCPU), needCPU, wantCPU), engine.M("found.cpu", "n", info.NCPU),
		engine.Fail("few_cpus", nil, "want", wantCPU))

	want := int64(wantMem)
	code := "little_memory"
	if info.desktop() {
		want = wantMemDesktop
		code = "little_memory_desktop"
	}
	mem := level(info.MemTotal, needMem, want*95/100) // the kernel keeps a part for itself
	if mem == Blocked {
		want = needMem
		code = "no_memory"
	}
	free, told := availableMemory()
	switch {
	case mem != Fine:
		add("memory", mem, engine.M("found.memory", "bytes", info.MemTotal), engine.Fail(code, nil, "want", want))
	case told && !info.desktop() && free < freeMem+size.Memory:
		add("memory", Warning, engine.M("found.memory_free", "bytes", info.MemTotal, "free", free),
			engine.Fail("busy_memory", nil, "want", freeMem+size.Memory))
	default:
		add("memory", Fine, engine.M("found.memory", "bytes", info.MemTotal), nil)
	}

	if all, said := o.memoryAsked(info.MemTotal); all > 0 {
		most := mostClickHouse(info.MemTotal)
		l := level(most, all, all)
		if was, _ := (Options{Extras: has}).memoryAsked(info.MemTotal); !said { // it was worked out here
			l = Fine
		} else if l == Blocked && was == all { // what is there goes on, also with a Docker that has less now
			l = Warning
		}
		add("clickhouse", l, engine.M("found.clickhouse", "bytes", all), engine.Fail("clickhouse_memory", nil, "most", most, "has", info.MemTotal))
	}
	if !o.Upgrade && (size.ID != "" || st == nil) {
		l, found, p := Fine, engine.M("found.samples", "size", best), (*engine.Problem)(nil)
		bears := advised(info.MemTotal, info.NCPU, math.MaxInt64) // the disk has a check of its own
		switch at := func(id string) int { return slices.IndexFunc(Sizes, func(s Size) bool { return s.ID == id }) }; {
		case size.ID == "massive":
			if o.Extras.Where() != Elsewhere {
				l, found, p = Warning, engine.M("found.samples_massive"), engine.Fail("samples_massive", nil, "size", best)
			}
		case size.ID != "" && at(size.ID) > at(bears):
			l, p = Warning, engine.Fail("samples_heavy", nil, "size", bears, "has", info.MemTotal, "n", info.NCPU)
		}
		add("samples", l, found, p)
		out[len(out)-1].Size = best
	}

	if !o.Upgrade && o.Extras.made() > has.made() { // it works, and is no faster than what is there
		add("engine", Warning, engine.M("found.clickhouse_here"), engine.Fail("clickhouse_here", nil))
	}

	if known {
		code := "little_disk"
		if size.ID != "" && disk >= needDisk {
			code = "little_disk_samples" // it is their size that does not fit
		}
		l := level(disk, needDisk+size.Disk, wantDisk+size.Disk)
		if l == Blocked {
			l = worst
		}
		add("disk", l, engine.M("found.disk", "bytes", disk), engine.Fail(code, nil, "want", wantDisk+size.Disk))
	}

	// the cluster and the port: ours are not in the way
	if stErr != nil {
		add("version", Blocked, engine.M("found.state_broken"), engine.AsProblem(stErr))
	}
	switch age := st.against(); {
	case nodeErr == nil && st.gone(node): // the version of nothing is in nobody's way
		if o.Upgrade {
			add("version", Blocked, engine.M("found.cluster_gone", "name", o.Name), engine.Fail("cluster_gone", nil))
		}
	case age > 0:
		add("version", Blocked, engine.M("found.version", "version", st.Version), engine.Fail("newer_here", nil, "here", st.Version, "version", Version))
	case age < 0 && !o.Upgrade:
		add("version", Blocked, engine.M("found.version", "version", st.Version), engine.Fail("older_here", nil, "here", st.Version, "version", Version))
	}
	switch {
	case nodeErr != nil:
		add("cluster", Blocked, engine.M("found.cluster_unknown"), trouble(ctx, nodeErr))
	case node != nil && !mine:
		add("cluster", Blocked, engine.M("found.cluster_taken", "name", o.Name), engine.AsProblem(notOurs(o.Name, node)))
	case mine:
		add("cluster", Fine, engine.M("found.cluster_mine", "name", o.Name), nil)
	default:
		add("cluster", Fine, engine.M("found.cluster_free", "name", o.Name), nil)
	}
	if (mine && node.door() == o.Port && node.State.Running) || portFree(o.Port) {
		add("port", Fine, engine.M("found.port", "port", o.Port), nil)
	} else {
		p := engine.Fail("port_taken", nil, "port", o.Port)
		if mine && st.Making == 0 { // it was made with that one, and has no other
			p = engine.Fail("port_busy", nil)
		}
		add("port", Blocked, engine.M("found.port_taken", "port", o.Port), p)
	}

	if err := reachRegistry(ctx); err != nil {
		// only worth knowing: it is Docker that downloads, and it may know a proxy we do not
		add("network", Warning, engine.M("found.network_none"), engine.Fail("no_network", err))
	} else {
		add("network", Fine, engine.M("found.network"), nil)
	}
	return out
}

func foundDocker(p *engine.Problem) engine.Msg {
	switch p.Code {
	case "docker_missing", "docker_restart", "docker_ask":
		return engine.M("found.docker_missing")
	case "docker_elsewhere":
		return engine.M("found.docker_elsewhere")
	case "docker_podman":
		return engine.M("found.docker_podman")
	}
	return engine.M("found.docker_none")
}

func level(have, need, want int64) Level {
	switch {
	case have < need:
		return Blocked
	case have < want:
		return Warning
	}
	return Fine
}

// reachRegistry: any answer will do, even «who are you?».
func reachRegistry(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "https://registry-1.docker.io/v2/", nil)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	return res.Body.Close()
}

// freeDisk of the nearest folder that exists and can be asked: Docker's own is often
// closed to its users, while the folders above it are not.
func freeDisk(dir string) (int64, bool) {
	for {
		if n, err := diskFree(dir); err == nil {
			return n, true
		}
		up := filepath.Dir(dir)
		if up == dir {
			return 0, false
		}
		dir = up
	}
}

func pause(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
