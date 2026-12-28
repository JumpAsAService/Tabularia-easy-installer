package install

import (
	"archive/tar"
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/JumpAsAService/Tabularia-easy-installer/engine"
)

// dockerInfo is the part of `docker info` that matters here.
type dockerInfo struct {
	NCPU            int
	MemTotal        int64
	ServerVersion   string
	DockerRootDir   string
	OperatingSystem string
	OSType          string
	Architecture    string
	CgroupVersion   string
	ServerErrors    []string
	SystemTime      time.Time // its clock, which in a virtual machine may not be this computer's
}

// desktop: Docker runs in a virtual machine, with a part of this computer's memory.
func (d dockerInfo) desktop() bool {
	return runtime.GOOS != "linux" || strings.Contains(d.OperatingSystem, "Docker Desktop")
}

// disk is where Docker keeps its things, and the worst that can be said when it is full.
// The disk of a virtual machine is a file, as a rule among the person's own: what is free
// there is the most it can grow, not what it has.
func (d dockerInfo) disk() (dir string, worst Level) {
	if !d.desktop() {
		return d.DockerRootDir, Blocked
	}
	home, _ := os.UserHomeDir()
	return home, Warning
}

func (d dockerInfo) arch() string {
	switch d.Architecture {
	case "aarch64", "arm64":
		return "arm64"
	case "x86_64", "amd64":
		return "amd64"
	}
	return d.Architecture
}

// DesktopURL is the file that installs Docker on this computer, from Docker itself. Empty on
// Linux, where each distribution has a way of its own.
func DesktopURL() string {
	switch runtime.GOOS {
	case "windows":
		return "https://desktop.docker.com/win/main/" + processor() + "/Docker%20Desktop%20Installer.exe"
	case "darwin":
		return "https://desktop.docker.com/mac/main/" + processor() + "/Docker.dmg"
	}
	return ""
}

// dockerDirs are where Docker's installers put the command.
var dockerDirs = func() []string {
	if runtime.GOOS == "windows" {
		bin := filepath.Join("resources", "bin")
		return []string{filepath.Join(os.Getenv("ProgramFiles"), "Docker", "Docker", bin), filepath.Join(os.Getenv("LocalAppData"), "Programs", "DockerDesktop", bin)}
	}
	home, _ := os.UserHomeDir()
	return []string{filepath.Join(home, ".docker", "bin"), "/usr/local/bin", "/Applications/Docker.app/Contents/Resources/bin"}
}

// findDocker looks for the command also where it was installed after this program was
// opened: the PATH is still the one of then. It is changed here for kind too, which calls
// docker by itself.
func findDocker() error {
	_, err := exec.LookPath("docker")
	if err == nil {
		return nil
	}
	for _, dir := range dockerDirs() {
		if _, no := exec.LookPath(filepath.Join(dir, "docker")); no == nil {
			return os.Setenv("PATH", os.Getenv("PATH")+string(os.PathListSeparator)+dir)
		}
	}
	return err
}

func docker(ctx context.Context, args ...string) (string, error) {
	return dockerGiven(ctx, nil, args...)
}

// dockerGiven gives the command something to read.
func dockerGiven(ctx context.Context, in io.Reader, args ...string) (string, error) {
	if err := findDocker(); err != nil {
		return "", err
	}
	cmd := exec.CommandContext(ctx, "docker", args...)
	var out, errs bytes.Buffer
	cmd.Stdin, cmd.Stdout, cmd.Stderr = in, &out, &errs
	cmd.WaitDelay = 2 * time.Second
	if err := cmd.Run(); err != nil {
		if said := strings.TrimSpace(errs.String()); said != "" {
			return out.String(), errors.New(said)
		}
		return out.String(), err
	}
	return out.String(), nil
}

// askDocker tells the ways Docker can be unusable apart: each has its own remedy.
func askDocker(ctx context.Context) (dockerInfo, *engine.Problem) {
	var d dockerInfo
	if findDocker() != nil {
		code := "docker_missing"
		if added, restarted := addedWSL(); added && !restarted {
			code = "docker_restart"
		} else if runtime.GOOS == "linux" && thisLinux().tool == "" {
			code = "docker_ask"
		}
		return d, engine.Fail(code, nil)
	}
	if host := dockerHost(ctx); !here(host) {
		return d, engine.Fail("docker_elsewhere", nil, "host", host)
	}
	asked, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	out, err := docker(asked, "info", "--format", "{{json .}}")
	if asked.Err() != nil && ctx.Err() == nil {
		err = errors.New("docker info: no answer in 20 seconds")
	}
	if json.Unmarshal([]byte(out), &d); err == nil && len(d.ServerErrors) > 0 {
		err = errors.New(strings.Join(d.ServerErrors, "\n"))
	}
	switch {
	case err == nil && d.ServerVersion == "" && strings.Contains(out, `"host"`): // its own shape
		return d, engine.Fail("docker_podman", nil)
	case err != nil && strings.Contains(err.Error(), "permission denied") && joined():
		return d, engine.Fail("docker_signout", err)
	case err != nil && strings.Contains(err.Error(), "permission denied"):
		return d, engine.Fail("docker_permission", err)
	case err != nil || d.ServerVersion == "":
		return d, engine.Fail("docker_stopped", err)
	case d.OSType != "linux":
		return d, engine.Fail("docker_windows_containers", nil)
	}
	return d, nil
}

// onHost says whether this computer's Docker has an image. A Docker that does not say is
// taken to have it: only what is surely not the person's is taken away later.
func onHost(ctx context.Context, ref string) bool {
	_, err := docker(ctx, "image", "inspect", "--format", "{{.Id}}", ref)
	return err == nil || !strings.Contains(strings.ToLower(err.Error()), "no such image")
}

// pullOnHost downloads an image into this computer's Docker, telling the bytes of its
// layers where Docker tells them.
func pullOnHost(ctx context.Context, ref string, tell func(*tally)) error {
	if _, err := docker(ctx, "image", "inspect", "--format", "{{.Id}}", ref); err == nil {
		return nil
	}
	sock := dockerSocket(ctx)
	if sock == "" { // a remote or Windows endpoint: the command knows how to reach it
		_, err := docker(ctx, "pull", "--quiet", ref)
		return err
	}
	api := &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", sock)
	}}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://docker/images/create?fromImage="+url.QueryEscape(ref), nil)
	if err != nil {
		return err
	}
	res, err := api.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	var layers tally
	lines := json.NewDecoder(bufio.NewReader(res.Body))
	for {
		var m struct {
			ID             string `json:"id"`
			Status         string `json:"status"`
			Error          string `json:"error"`
			Message        string `json:"message"`
			ProgressDetail struct{ Current, Total int64 }
		}
		if err := lines.Decode(&m); err != nil {
			break // the end; whether it worked is asked below
		}
		if said := m.Error + m.Message; said != "" {
			return errors.New(said)
		}
		switch m.Status {
		case "Downloading":
			layers.set(m.ID, m.ProgressDetail.Current, m.ProgressDetail.Total)
		case "Download complete", "Pull complete":
			layers.complete(m.ID)
		default:
			continue
		}
		tell(&layers)
	}
	_, err = docker(ctx, "image", "inspect", "--format", "{{.Id}}", ref)
	return err
}

// fetch has an image in this computer's Docker.
func fetch(ctx context.Context, ref string, r *engine.Reporter) error {
	return insist(ctx, ref, r, func() error {
		return pullOnHost(ctx, ref, func(layers *tally) {
			if cur, tot := layers.sum(); tot > 0 {
				r.Progress(cur, tot, "bytes")
			}
		})
	})
}

// handOver gives the node an image this computer's Docker has. Not with kind's own way: it
// asks for every platform of the image, and Docker Desktop has only downloaded one.
func handOver(ctx context.Context, node, ref string) error {
	save := exec.CommandContext(ctx, "docker", "save", ref)
	load := exec.CommandContext(ctx, "docker", "exec", "--interactive", node, "ctr", "--namespace", "k8s.io", "images", "import", "-")
	var saveSaid, loadSaid bytes.Buffer
	save.Stderr, load.Stderr = &saveSaid, &loadSaid
	save.WaitDelay, load.WaitDelay = 2*time.Second, 2*time.Second
	pipe, err := save.StdoutPipe()
	if err != nil {
		return err
	}
	load.Stdin = pipe
	if err := save.Start(); err != nil {
		return err
	}
	loaded := load.Run()
	pipe.Close() // the first must not wait for a second that has stopped reading
	saved := save.Wait()
	if loaded == nil && saved == nil {
		return nil
	}
	return fmt.Errorf("%w\n%s", errors.Join(saved, loaded), strings.TrimSpace(saveSaid.String()+loadSaid.String()))
}

func dockerSocket(ctx context.Context) string {
	path, unix := strings.CutPrefix(dockerHost(ctx), "unix://")
	if !unix {
		return ""
	}
	return path
}

// dockerHost is where the docker command finds Docker; empty when it cannot say.
func dockerHost(ctx context.Context) string {
	if host := os.Getenv("DOCKER_HOST"); host != "" {
		return host
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	out, err := docker(ctx, "context", "inspect", "--format", "{{.Endpoints.docker.Host}}")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}

// here: Docker is on this computer. On another one the cluster would be made there, and
// its address would answer there.
func here(host string) bool {
	u, err := url.Parse(host)
	if err != nil || (u.Scheme != "tcp" && u.Scheme != "ssh" && u.Scheme != "http" && u.Scheme != "https") {
		return true // a socket, a pipe, or something Docker itself will complain about
	}
	name := u.Hostname()
	ip := net.ParseIP(name)
	return name == "localhost" || ip != nil && ip.IsLoopback()
}

func pullProblem(ref string, err error) *engine.Problem {
	said := strings.ToLower(err.Error())
	switch {
	case strings.Contains(said, "toomanyrequests") || strings.Contains(said, "rate limit"):
		return engine.Fail("pull_limit", err, "image", ref)
	case strings.Contains(said, "no space left"):
		return engine.Fail("disk_full", err)
	case strings.Contains(said, "x509"): // the network answers in the place of Docker Hub
		return engine.Fail("pull_certificate", err)
	}
	return engine.Fail("pull_failed", err, "image", ref)
}

// insist tries a download again on its own: one of this size meets a bad moment now and
// then.
func insist(ctx context.Context, ref string, r *engine.Reporter, pull func() error) error {
	for try := 1; ; try++ {
		err := pull()
		if err == nil {
			return nil
		}
		p := pullProblem(ref, err)
		if ctx.Err() != nil || p.Code != "pull_failed" {
			return p
		}
		if try == 3 {
			if _, off := askDocker(ctx); off != nil { // it was not the network
				return off
			}
			return p
		}
		r.Log(fmt.Sprintf("%s: %v; trying again", short(ref), err))
		if err := pause(ctx, time.Duration(try)*between); err != nil {
			return err
		}
	}
}

// tally counts the bytes of the layers of one or more images. A layer that is done
// counts whole for good, so the total never goes back.
type tally struct {
	cur, tot map[string]int64
}

func (t *tally) set(id string, cur, tot int64) {
	if t.cur == nil {
		t.cur, t.tot = map[string]int64{}, map[string]int64{}
	}
	t.tot[id] = max(tot, t.tot[id])
	t.cur[id] = min(max(cur, t.cur[id]), t.tot[id])
}

func (t *tally) complete(id string) {
	if t.cur != nil {
		t.cur[id] = t.tot[id]
	}
}

func (t *tally) sum() (cur, tot int64) {
	for id := range t.tot {
		cur, tot = cur+t.cur[id], tot+t.tot[id]
	}
	return
}

// container is what docker says of the node, or of the one next to it; nil when there is none.
type container struct {
	ID      string
	Created time.Time
	State   struct {
		Running   bool
		StartedAt time.Time
	}
	HostConfig struct {
		PortBindings map[string][]struct{ HostIp, HostPort string }
	}
	Config struct {
		Image  string
		Env    []string
		Labels map[string]string
	}
	NetworkSettings struct{ Networks map[string]struct{} }
}

// port is the port of this computer that leads to one of the container's.
func (c *container) port(inside string) int {
	for _, b := range c.HostConfig.PortBindings[inside+"/tcp"] {
		if p, err := strconv.Atoi(b.HostPort); err == nil {
			return p
		}
	}
	return 0
}

// door is the port of this computer the node was made to answer on; 0 is a node that was
// not made here.
func (c *container) door() int {
	for _, b := range c.HostConfig.PortBindings[strconv.Itoa(doorPort)+"/tcp"] {
		if p, err := strconv.Atoi(b.HostPort); err == nil && b.HostIp == "127.0.0.1" {
			return p
		}
	}
	return 0
}

// trouble says why Docker did not answer a question: off is only one of the ways.
func trouble(ctx context.Context, err error) *engine.Problem {
	if _, p := askDocker(ctx); p != nil && ctx.Err() == nil {
		return p
	}
	return engine.Fail("docker_stopped", err)
}

// hasData looks for volumes of Kubernetes in a node, running or not.
func hasData(ctx context.Context, node string) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel() // it would go on with all that is in the volumes: the first name is enough
	cmd := exec.CommandContext(ctx, "docker", "cp", node+":/var/local-path-provisioner", "-")
	var said bytes.Buffer
	cmd.Stderr, cmd.WaitDelay = &said, 2*time.Second
	out, err := cmd.StdoutPipe()
	if err != nil {
		return false, err
	}
	if err := cmd.Start(); err != nil {
		return false, err
	}
	files := tar.NewReader(out)
	var f *tar.Header
	for err == nil {
		if f, err = files.Next(); err == nil && strings.Contains(f.Name, "/pvc-") {
			cancel()
			cmd.Wait()
			return true, nil
		}
	}
	io.Copy(io.Discard, out)
	if errors.Is(err, io.EOF) {
		err = nil
	}
	if err := errors.Join(cmd.Wait(), err); err != nil {
		low := strings.ToLower(said.String())
		if strings.Contains(low, "could not find the file") || strings.Contains(low, "no such container:path") {
			return false, nil // the folder comes with the first volume
		}
		return false, fmt.Errorf("docker cp: %w %s", err, strings.TrimSpace(said.String()))
	}
	return false, nil
}

func inspect(ctx context.Context, name string) (*container, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second) // a Docker that hangs
	defer cancel()
	out, err := docker(ctx, "inspect", "--type", "container", name)
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "no such container") {
			return nil, nil
		}
		return nil, fmt.Errorf("docker inspect: %w", err)
	}
	var cs []container
	if err := json.Unmarshal([]byte(out), &cs); err != nil || len(cs) == 0 {
		return nil, fmt.Errorf("docker inspect: unexpected answer")
	}
	return &cs[0], nil
}
