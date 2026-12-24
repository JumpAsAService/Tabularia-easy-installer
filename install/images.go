package install

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/go-containerregistry/pkg/name"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/remote"

	"github.com/JumpAsAService/tabularia-installer/engine"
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

// quiet is how long nothing may arrive before it is told.
const quiet = 30 * time.Second

// pullInNode downloads the images straight into the node (not in this computer's Docker
// first: that would keep every image twice), two at a time, counting real bytes: the
// sizes come from the registry, what has arrived from the node's own store.
func pullInNode(ctx context.Context, node, arch string, refs []string, r *engine.Reporter) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	var mu sync.Mutex
	var bytes tally
	layersOf := map[string][]v1.Descriptor{}
	r.Note(engine.M("note.image_sizes"))
	for _, ref := range refs {
		ls, err := layers(ctx, ref, arch)
		if err != nil {
			return pullProblem(ref, err)
		}
		layersOf[ref] = ls
		for _, l := range ls {
			bytes.set(l.Digest.String(), 0, l.Size)
		}
	}
	tell := func() {
		cur, tot := bytes.sum()
		r.Progress(cur, tot, "bytes")
	}
	tell()

	watch := make(chan struct{})
	go func() {
		defer close(watch)
		moved, before := time.Now(), int64(0)
		for pause(ctx, 400*time.Millisecond) == nil {
			got := arrived(ctx, node)
			mu.Lock()
			for digest, n := range got {
				if tot, ours := bytes.tot[digest]; ours {
					bytes.set(digest, n, tot)
				}
			}
			tell()
			// the node gives a silent connection minutes before it tries another: meanwhile
			// somebody should know that it is the network
			if now, _ := bytes.sum(); now != before {
				moved, before = time.Now(), now
			} else if time.Since(moved) > quiet {
				r.Note(engine.M("note.image_quiet"))
				moved = time.Now()
			}
			mu.Unlock()
		}
	}()

	queue := make(chan string)
	fails := make(chan error, 2)
	var workers sync.WaitGroup
	for range 2 {
		workers.Go(func() {
			for ref := range queue {
				r.Note(engine.M("note.image", "image", short(ref)))
				if err := pullOne(ctx, node, ref, r); err != nil {
					fails <- err
					cancel()
					return
				}
				mu.Lock()
				for _, l := range layersOf[ref] {
					bytes.complete(l.Digest.String())
				}
				tell()
				mu.Unlock()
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

// pullOne tries again on its own: a download of this size meets a bad moment now and then.
func pullOne(ctx context.Context, node, ref string, r *engine.Reporter) error {
	for try := 1; ; try++ {
		_, err := docker(ctx, "exec", node, "crictl", "pull", fullName(ref))
		if err == nil {
			r.Log(short(ref) + " downloaded")
			return nil
		}
		p := pullProblem(ref, err)
		if ctx.Err() != nil || try == 3 || engine.AsProblem(p).Code != "pull_failed" {
			return p
		}
		r.Log(fmt.Sprintf("%s: %v; trying again", short(ref), err))
		if err := pause(ctx, time.Duration(try*3)*time.Second); err != nil {
			return err
		}
	}
}

func short(ref string) string { return ref[strings.LastIndex(ref, "/")+1:] }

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
