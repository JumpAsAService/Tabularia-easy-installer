package install

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/go-containerregistry/pkg/name"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/remote"

	"github.com/JumpAsAService/Tabularia-easy-installer/engine"
)

// imagesInNode lists what the node already has, with their full names.
func imagesInNode(ctx context.Context, node string) (map[string]bool, error) {
	out, err := docker(ctx, "exec", node, "crictl", "images", "-o", "json")
	if err != nil {
		return nil, err
	}
	var l struct {
		Images []struct {
			RepoTags []string `json:"repoTags"`
		} `json:"images"`
	}
	if err := json.Unmarshal([]byte(out), &l); err != nil {
		return nil, err
	}
	have := map[string]bool{}
	for _, i := range l.Images {
		for _, t := range i.RepoTags {
			have[t] = true
		}
	}
	return have, nil
}

func fullName(ref string) string {
	r, err := name.ParseReference(ref, name.WithDefaultRegistry("docker.io"))
	if err != nil {
		return ref
	}
	// go-containerregistry knows Docker Hub by the address of its API
	return strings.Replace(r.Name(), "index.docker.io/", "docker.io/", 1)
}

func missingImages(ctx context.Context, node string, refs []string) ([]string, error) {
	have, err := imagesInNode(ctx, node)
	if err != nil {
		return nil, err
	}
	var miss []string
	for _, r := range refs {
		if !have[fullName(r)] {
			miss = append(miss, r)
		}
	}
	return miss, nil
}

// images are all those of an installation with these answers, each found where it is used.
// Kubernetes would download the ones of the services by itself, without a word, and give up
// where bring does not.
func (o Options) images(v vals) ([]string, error) {
	refs, err := chartImages(v)
	if err != nil {
		return nil, err
	}
	files := []string{"database", "queue", "door"}
	if !o.Extras.has(Storage) {
		files = append(files, "storage")
	}
	if o.Extras.made() > 0 {
		files = append(files, "clickhouse")
	}
	if a := o.Extras.one(Scripts); a != nil {
		files = append(files, "scripts-storage")
		if a["where"] == Here {
			files = append(files, "scripts-registry")
		}
	}
	if o.size().ID != "" && !o.Upgrade { // an upgrade leaves the sample data as it is
		files = append(files, "samples", "samples-job")
	}
	for _, f := range files {
		b, err := assets.ReadFile("assets/" + f + ".yaml")
		if err != nil {
			return nil, err
		}
		refs = append(refs, imagesOf(strings.ReplaceAll(string(b), ":VERSION", ":"+Version))...)
	}
	slices.Sort(refs)
	return slices.Compact(refs), nil
}

// quiet is how long nothing may arrive before it is told, with NoteQuiet.
const (
	quiet     = 30 * time.Second
	NoteQuiet = "note.image_quiet"
)

// download is a run of the images step. The node takes them itself: through this computer's
// Docker each would be on the disk twice.
type download struct {
	node string
	r    *engine.Reporter
	host atomic.Bool // the node cannot, and this computer's Docker does it

	mu    sync.Mutex
	bytes tally // of every layer; empty when the registry did not say the sizes
	done  int   // images
	all   int
}

// tell says how much has arrived: bytes, or images when that is all there is to count.
// With d.mu taken.
func (d *download) tell() {
	if cur, tot := d.bytes.sum(); tot > 0 {
		d.r.Progress(cur, tot, "bytes")
	} else {
		d.r.Progress(int64(d.done), int64(d.all), "items")
	}
}

// hear takes in what this computer's Docker says of its layers. It names them by the first
// letters of their digest.
func (d *download) hear(layers *tally) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for digest, tot := range d.bytes.tot {
		if cur, ours := layers.cur[strings.TrimPrefix(digest, "sha256:")[:12]]; ours {
			d.bytes.set(digest, cur, tot)
		}
	}
	d.tell()
}

// pullImages has the images in the node, two at a time, counting real bytes: the sizes come
// from the registry, what has arrived from the node's own store.
func pullImages(ctx context.Context, node, arch string, refs []string, r *engine.Reporter) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	d := &download{node: node, r: r, all: len(refs)}
	r.Note(engine.M("note.image_sizes"))
	layersOf, err := sizes(ctx, refs, arch)
	if err != nil { // this program has no way out: Docker may have one, the node most likely not
		r.Log(fmt.Sprintf("no sizes: %v", err))
		d.host.Store(true)
	}
	for _, ls := range layersOf {
		for _, l := range ls {
			d.bytes.set(l.Digest.String(), 0, l.Size)
		}
	}
	d.tell()

	watch := make(chan struct{})
	go func() {
		defer close(watch)
		moved, before, told := time.Now(), int64(0), false
		for pause(ctx, 400*time.Millisecond) == nil {
			got, now := arrived(ctx, node), int64(0)
			d.mu.Lock()
			for digest, n := range got {
				now += n
				if tot, ours := d.bytes.tot[digest]; ours {
					d.bytes.set(digest, n, tot)
				}
			}
			d.tell()
			d.mu.Unlock()
			// the node gives a silent connection minutes before it tries another: meanwhile
			// somebody should know that it is the network
			if now != before || d.host.Load() {
				if moved, before = time.Now(), now; told {
					r.Note(engine.M("note.image"))
				}
				told = false
			} else if time.Since(moved) > quiet {
				r.Note(engine.M(NoteQuiet))
				moved, told = time.Now(), true
			}
		}
	}()

	queue := make(chan string)
	fails := make(chan error, 2)
	var workers sync.WaitGroup
	for range 2 {
		workers.Go(func() {
			for ref := range queue {
				r.Note(engine.M("note.image"))
				if err := d.bring(ctx, ref); err != nil {
					fails <- err
					cancel()
					return
				}
				r.Log(short(ref) + " downloaded")
				d.mu.Lock()
				for _, l := range layersOf[ref] {
					d.bytes.complete(l.Digest.String())
				}
				d.done++
				d.tell()
				d.mu.Unlock()
			}
		})
	}
	for _, ref := range refs {
		select {
		case queue <- ref:
		case <-ctx.Done():
		}
	}
	close(queue)
	workers.Wait()
	stopped := ctx.Err()
	cancel()
	<-watch
	select {
	case err := <-fails:
		return err
	default:
		return stopped
	}
}

// bring has one image in the node. On a company's network Docker often gets where the node
// does not: it knows the proxy, and the certificates of who inspects the traffic. What
// stops one image stops them all, so from then on it is Docker that downloads.
func (d *download) bring(ctx context.Context, ref string) error {
	if !d.host.Load() {
		err := insist(ctx, ref, d.r, func() error {
			_, err := docker(ctx, "exec", d.node, "crictl", "pull", fullName(ref))
			return err
		})
		if err == nil || ctx.Err() != nil {
			return err
		}
		if p := engine.AsProblem(err); p.Code != "pull_failed" && p.Code != "pull_certificate" {
			return p
		}
		d.r.Log(fmt.Sprintf("%s: %v; this computer's Docker tries", short(ref), err))
		d.host.Store(true)
	}
	return d.throughHost(ctx, ref)
}

// throughHost downloads with this computer's Docker and hands the image over. It does not
// stay in both, unless it was there before.
func (d *download) throughHost(ctx context.Context, ref string) error {
	if !onHost(ctx, ref) {
		defer func() {
			ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
			defer cancel()
			docker(ctx, "image", "rm", ref)
		}()
	}
	return insist(ctx, ref, d.r, func() error {
		if err := pullOnHost(ctx, ref, d.hear); err != nil {
			return err
		}
		return handOver(ctx, d.node, ref)
	})
}

func short(ref string) string { return ref[strings.LastIndex(ref, "/")+1:] }

// sizes asks the registry for the layers of all the images, or for none: a part of the
// total would not be a total.
var sizes = func(ctx context.Context, refs []string, arch string) (map[string][]v1.Descriptor, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	of := map[string][]v1.Descriptor{}
	for _, ref := range refs {
		ls, err := layers(ctx, ref, arch)
		if err != nil {
			return nil, err
		}
		of[ref] = ls
	}
	return of, nil
}

func layers(ctx context.Context, ref, arch string) ([]v1.Descriptor, error) {
	n, err := name.ParseReference(ref)
	if err != nil {
		return nil, err
	}
	img, err := remote.Image(n, remote.WithContext(ctx), remote.WithPlatform(v1.Platform{OS: "linux", Architecture: arch}))
	if err != nil {
		return nil, err
	}
	m, err := img.Manifest()
	if err != nil {
		return nil, err
	}
	return append(m.Layers, m.Config), nil
}

// what the node's store holds: whole blobs («B digest size») and the ones on their way
// («I reference size», the reference ending in the digest)
const storeScript = `cd /var/lib/containerd/io.containerd.content.v1.content || exit 0
for f in blobs/sha256/*; do s=$(stat -c %s "$f" 2>/dev/null) && echo "B ${f##*/} $s"; done
for d in ingest/*; do s=$(stat -c %s "$d/data" 2>/dev/null) && echo "I $(cat "$d/ref") $s"; done
exit 0`

func arrived(ctx context.Context, node string) map[string]int64 {
	out, err := docker(ctx, "exec", node, "sh", "-c", storeScript)
	if err != nil {
		return nil // the next look will do
	}
	return parseStore(out)
}

func parseStore(out string) map[string]int64 {
	got := map[string]int64{}
	for line := range strings.Lines(out) {
		f := strings.Fields(line)
		if len(f) != 3 {
			continue
		}
		n, err := strconv.ParseInt(f[2], 10, 64)
		if err != nil {
			continue
		}
		digest := f[1]
		if i := strings.LastIndex(digest, "sha256:"); i >= 0 {
			digest = digest[i+len("sha256:"):]
		}
		got["sha256:"+digest] = n
	}
	return got
}
