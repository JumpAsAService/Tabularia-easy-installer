package install

import (
	"context"
	"net/http"
	"path/filepath"
	"time"

	"github.com/JumpAsAService/tabularia-installer/engine"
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
}

// The needs, in numbers. Measured on a finished installation with nothing running in it:
// 1.8 GB of memory, 3 GB of images and 1 GB for the node. The flows and the data come on top.
const (
	needCPU, wantCPU   = 2, 4
	needMem, wantMem   = 4 * gb, 8 * gb
	freeMem            = 3 * gb
	needDisk, wantDisk = 8 * gb, 15 * gb
)

// Checks looks at this computer. It changes nothing.
func Checks(ctx context.Context, o Options, h Home) []Check {
	info, p := askDocker(ctx)
	if p != nil {
		return []Check{{ID: "docker", Level: Blocked, Found: engine.M("found.docker_none"), Problem: p}}
	}
	size, needDisk, wantDisk, freeMem := o.size(), int64(needDisk), int64(wantDisk), int64(freeMem)
	if o.Upgrade { // the new programs only: the rest is there, and running
		size, needDisk, wantDisk, freeMem = Size{}, 4*gb, 6*gb, gb
	}
	out := []Check{{ID: "docker", Level: Fine, Found: engine.M("found.docker", "version", info.ServerVersion)}}
	add := func(id string, l Level, found engine.Msg, p *engine.Problem) {
		if l == Fine {
			p = nil
		}
		out = append(out, Check{ID: id, Level: l, Found: found, Problem: p})
	}

	add("cpu", level(int64(info.NCPU), needCPU, wantCPU), engine.M("found.cpu", "n", info.NCPU),
		engine.Fail("few_cpus", nil, "want", wantCPU))

	mem := level(info.MemTotal, needMem*95/100, wantMem*95/100) // the kernel keeps a part for itself
	free, known := availableMemory()
	switch {
	case mem != Fine:
		code := "little_memory"
		if info.desktop() {
			code = "little_memory_desktop"
		}
		add("memory", mem, engine.M("found.memory", "bytes", info.MemTotal), engine.Fail(code, nil, "want", int64(wantMem)))
	case known && !info.desktop() && free < freeMem+size.Memory:
		add("memory", Warning, engine.M("found.memory_free", "bytes", info.MemTotal, "free", free),
			engine.Fail("busy_memory", nil, "want", freeMem+size.Memory))
	default:
		add("memory", Fine, engine.M("found.memory", "bytes", info.MemTotal), nil)
	}

	if !info.desktop() {
		if disk, ok := freeDisk(info.DockerRootDir); ok {
			code := "little_disk"
			if size.ID != "" && disk >= needDisk {
				code = "little_disk_samples" // it is their size that does not fit
			}
			add("disk", level(disk, needDisk+size.Disk, wantDisk+size.Disk), engine.M("found.disk", "bytes", disk),
				engine.Fail(code, nil, "want", wantDisk+size.Disk))
		}
	}

	// the cluster and the port: ours are not in the way
	st, _ := h.State()
	switch age := st.against(); {
	case age > 0:
		add("version", Blocked, engine.M("found.version", "version", st.Version), engine.Fail("newer_here", nil, "here", st.Version, "version", Version))
	case age < 0 && !o.Upgrade:
		add("version", Blocked, engine.M("found.version", "version", st.Version), engine.Fail("older_here", nil, "here", st.Version, "version", Version))
	}
	node, err := inspect(ctx, nodeName(o.Name))
	mine := node != nil && st != nil && (st.NodeID == node.ID || st.Making)
	switch {
	case err != nil:
		add("cluster", Blocked, engine.M("found.cluster_unknown"), engine.Fail("docker_stopped", err))
	case node != nil && !mine:
		add("cluster", Blocked, engine.M("found.cluster_taken", "name", o.Name), engine.Fail("cluster_not_ours", nil, "name", o.Name))
	case mine:
		add("cluster", Fine, engine.M("found.cluster_mine", "name", o.Name), nil)
	default:
		add("cluster", Fine, engine.M("found.cluster_free", "name", o.Name), nil)
	}
	if (mine && st.Port == o.Port && !st.Making) || portFree(o.Port) {
		add("port", Fine, engine.M("found.port", "port", o.Port), nil)
	} else {
		add("port", Blocked, engine.M("found.port_taken", "port", o.Port), engine.Fail("port_taken", nil, "port", o.Port))
	}

	if err := reachRegistry(ctx); err != nil {
		add("network", Blocked, engine.M("found.network_none"), engine.Fail("no_network", err))
	} else {
		add("network", Fine, engine.M("found.network"), nil)
	}
	return out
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
