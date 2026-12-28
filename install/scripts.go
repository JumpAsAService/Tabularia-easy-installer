package install

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/netip"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/google/go-containerregistry/pkg/authn"
	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"golang.org/x/crypto/bcrypt"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/JumpAsAService/Tabularia-easy-installer/engine"
)

// The Python and R scripts, the notebooks and the statistical models run in images that
// Tabularia builds. For that it wants a registry to keep them in, made here or the
// person's, and a storage for the files of a run. That one is always made here: only
// Tabularia and the scripts use it, never a ClickHouse server, so it need not be asked.

const (
	registryHost    = "registry." + depsNS + ".svc.cluster.local:5000"
	registryUser    = "tabularia"
	registrySecret  = "registry" // with the way into it, in the namespaces of the scripts
	scriptsURL      = "http://scripts-storage." + depsNS + ".svc.cluster.local:9000"
	scriptsBucket   = "tabularia-scripts"
	scriptsUser     = "scripts"
	notebooksHost   = "notebooks.localhost" // the browsers take every .localhost to this computer
	certificates    = "/etc/containerd/certs.d"
	trustsRegistry  = "[plugins.\"io.containerd.grpc.v1.cri\".registry]\n  config_path = \"" + certificates + "\"\n"
	StepScripting   = "scripting" // what is left of Scripts to do when Tabularia answers
	littleForBuilds = 12 * gb
)

// the namespaces the chart makes for them; the builds push, the others pull
var scriptSpaces = []string{appNS + "-script-builds", appNS + "-scripts", appNS + "-scripts-dev"}

// scriptValues are the chart's settings for the scripts.
func scriptValues(a Answers, port int) vals {
	registry := vals{"repository": registryHost + "/tabularia", "insecure": true, "pushSecret": registrySecret, "pullSecret": registrySecret}
	if a["where"] != Here {
		registry = vals{"repository": a["repository"]}
		if a["username"] != "" {
			registry["pushSecret"], registry["pullSecret"] = registrySecret, registrySecret
		}
		if a["ca"] != "" {
			registry["caCert"] = a["ca"]
		}
	}
	return vals{
		"enabled": true, "registry": registry,
		"noInternet": vals{"allowNamespaces": []any{depsNS}, "proxy": vals{"replicas": 1}},
		"notebooks":  vals{"host": notebooksHost, "origin": fmt.Sprintf("http://%s:%d", notebooksHost, port)},
	}
}

// ── the person's registry ──

var repositoryName = regexp.MustCompile(`^[a-z0-9]([a-z0-9.:_/-]*[a-z0-9])?$`)

// repositoryProblem: host[:port]/path, and the host always said.
func repositoryProblem(v, example string) *engine.Problem {
	host, _, _ := strings.Cut(v, "/")
	_, err := name.NewRepository(v + "/x")
	if err != nil || !repositoryName.MatchString(v) || !strings.ContainsAny(host, ".:") || strings.Contains(v, "//") || strings.Contains(v, "..") {
		return engine.Fail("extra_repository", nil, "example", example)
	}
	if h, port, err := net.SplitHostPort(host); err == nil {
		if !portOK(port) {
			return engine.Fail("extra_repository", nil, "example", example)
		}
		host = h
	}
	return outside(host)
}

const pemHead = "-----BEGIN CERTIFICATE-----"

// certificate gives an authority's certificate: the answer is it, or the file with it. Only
// the certificates are taken, written anew, and not what else is around them.
func certificate(v string) (string, error) {
	if !strings.Contains(v, pemHead) { // some have a few words before it
		b, err := os.ReadFile(v)
		if err != nil {
			return "", err
		}
		v = string(b)
	}
	var out strings.Builder
	for b, rest := pem.Decode([]byte(v)); b != nil; b, rest = pem.Decode(rest) {
		if b.Type != "CERTIFICATE" {
			continue
		}
		if _, err := x509.ParseCertificate(b.Bytes); err == nil {
			pem.Encode(&out, &pem.Block{Type: b.Type, Bytes: b.Bytes})
		}
	}
	if out.Len() == 0 {
		return "", errors.New("no certificate in it")
	}
	return out.String(), nil
}

// withCertificate keeps the certificate in the place of its file, which may go away.
func (x Extras) withCertificate() (Extras, error) {
	a := x.one(Scripts)
	if a["ca"] == "" {
		return x, nil
	}
	ca, err := certificate(a["ca"])
	if err != nil {
		return nil, engine.Fail("extra_certificate", err)
	}
	a = maps.Clone(a)
	a["ca"] = ca
	x = maps.Clone(x)
	x[Scripts] = []Answers{a}
	return x, nil
}

// bound has every request end with a context, which the library's own check does not take,
// and go encrypted: to a private address the library would try without, password and all.
type bound struct {
	ctx context.Context
	by  http.RoundTripper
}

func (b bound) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Scheme != "https" {
		return nil, errors.New("the registry does not speak https")
	}
	return b.by.RoundTrip(r.WithContext(b.ctx))
}

// tryPush asks the registry whether these credentials may push there. It begins an upload,
// as a build will, and gives it up: nothing is left in it.
func tryPush(ctx context.Context, a Answers) error {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	ref, err := name.ParseReference(a["repository"] + "/tabularia-env-0:v0")
	if err != nil {
		return err
	}
	by := http.DefaultTransport.(*http.Transport).Clone()
	if a["ca"] != "" {
		pool, err := x509.SystemCertPool()
		if err != nil {
			pool = x509.NewCertPool()
		}
		pool.AppendCertsFromPEM([]byte(a["ca"]))
		by.TLSClientConfig = &tls.Config{RootCAs: pool}
	}
	return remote.CheckPushPermission(ref, only{a}, bound{ctx, by})
}

// notTaken tells a certificate this computer does not trust from a user who may not push.
func notTaken(err error, a Answers) error {
	text := errors.New(hidden(err.Error(), []string{a["password"]}))
	if strings.Contains(err.Error(), "x509: ") { // the library joins its attempts as text
		return engine.Fail("scripts_certificate", text)
	}
	return engine.Fail("scripts_registry", text, "repository", a["repository"])
}

// only the credentials given: never the ones Docker keeps on this computer.
type only struct{ a Answers }

func (o only) Resolve(authn.Resource) (authn.Authenticator, error) {
	if o.a["username"] == "" {
		return authn.Anonymous, nil
	}
	return &authn.Basic{Username: o.a["username"], Password: o.a["password"]}, nil
}

// the addresses of kind's own pods and Services
var inCluster = []netip.Prefix{netip.MustParsePrefix("10.244.0.0/16"), netip.MustParsePrefix("10.96.0.0/16")}

// private gives the registry's addresses when they are of a company's network: the builds
// are kept out of those, all but this one.
func private(ctx context.Context, repository string) (out []any) {
	host, _, _ := strings.Cut(repository, "/")
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	found, _ := net.DefaultResolver.LookupNetIP(ctx, "ip4", host) // no answer: the attempt tells
	for _, ip := range found {
		ip = ip.Unmap()
		if ip.IsPrivate() && !inCluster[0].Contains(ip) && !inCluster[1].Contains(ip) {
			out = append(out, ip.String()+"/32")
		}
	}
	return out
}

// dockerConfig is how Kubernetes and the builds are given a registry's credentials.
func dockerConfig(host, user, password string) string {
	if host == "docker.io" || host == "index.docker.io" {
		host = "https://index.docker.io/v1/" // how Docker Hub is called there
	}
	b, _ := json.Marshal(vals{"auths": vals{host: vals{"username": user, "password": password,
		"auth": base64.StdEncoding.EncodeToString([]byte(user + ":" + password))}}})
	return string(b)
}

// ── the steps ──

// scriptsStep has the registry and the storage there, and the node able to take images
// from that registry, before Tabularia is told of them.
func scriptsStep(o *Options, h Home) engine.Step {
	return engine.Step{ID: Scripts, Needs: []string{StepImages}, Do: func(ctx context.Context, r *engine.Reporter) (engine.Msg, error) {
		a := o.Extras.one(Scripts)
		if a == nil { // they were in a cluster that is gone, like all that was connected there
			return engine.M("done.scripts_gone"), nil
		}
		k, err := connect(h)
		if err != nil {
			return engine.Msg{}, err
		}
		keys, err := h.Keys()
		if err != nil {
			return engine.Msg{}, err
		}
		if a["where"] != Here && a[outcome] == "" { // first what can be wrong
			r.Note(engine.M("note.registry_try"))
			if err := tryPush(ctx, a); ctx.Err() != nil {
				return engine.Msg{}, ctx.Err()
			} else if err != nil {
				return engine.Msg{}, notTaken(err, a)
			}
		}
		r.Note(engine.M("note.scripts_storage"))
		if err := k.makeScriptsStorage(ctx, keys); err != nil {
			return engine.Msg{}, err
		}
		if a["where"] != Here {
			if a["ca"] != "" {
				host, _, _ := strings.Cut(a["repository"], "/")
				if err := trust(ctx, nodeName(o.Name), host, "https://"+host, a["ca"]); err != nil {
					return engine.Msg{}, engine.Fail("scripts_setup", err)
				}
			}
			return engine.M("done.scripts_theirs", "repository", a["repository"]), nil
		}
		r.Note(engine.M("note.registry_make"))
		if err := k.makeRegistry(ctx, nodeName(o.Name), keys); err != nil {
			return engine.Msg{}, err
		}
		return engine.M("done.scripts"), nil
	}}
}

// makeScriptsStorage brings it up, with the bucket and the scripts' own key in it.
func (k *clients) makeScriptsStorage(ctx context.Context, keys *Keys) error {
	if err := k.setSecret(ctx, "scripts-storage", map[string]string{"root-password": keys.ScriptsRoot}); err != nil {
		return err
	}
	if err := k.apply(ctx, "scripts-storage.yaml"); err != nil {
		return err
	}
	if err := k.waitFor(ctx, depsNS, "app=scripts-storage", 15*time.Minute, func(int, int, []string) {}); err != nil {
		return err
	}
	// again and again, with the same result. The keys come in from the standard input
	const setup = `set -e
read -r root; read -r key
export MC_CONFIG_DIR=/tmp/mc
mc alias set local http://127.0.0.1:9000 root "$root"
mc mb -p "local/$1"
printf '{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":["s3:GetObject","s3:PutObject","s3:DeleteObject"],"Resource":"arn:aws:s3:::%s/*"}]}' "$1" > /tmp/policy.json
mc admin policy create local "$1" /tmp/policy.json
mc admin user add local "$2" "$key"
mc admin policy attach local "$1" --user "$2" || mc admin user info local "$2" | grep -q "$1"
mc ilm rule ls "local/$1" >/dev/null 2>&1 || mc ilm rule add --expire-days 1 "local/$1"
rm -rf /tmp/mc /tmp/policy.json`
	in := strings.NewReader(keys.ScriptsRoot + "\n" + keys.Scripts + "\n")
	if err := k.exec(ctx, "scripts-storage", "minio", in, io.Discard, "sh", "-c", setup, "sh", scriptsBucket, scriptsUser); err != nil {
		return engine.Fail("scripts_setup", errors.New(hidden(err.Error(), []string{keys.ScriptsRoot, keys.Scripts})))
	}
	return nil
}

func (k *clients) makeRegistry(ctx context.Context, node string, keys *Keys) error {
	hash, err := bcrypt.GenerateFromPassword([]byte(keys.Registry), bcrypt.DefaultCost)
	if err != nil {
		return err
	}
	if err := k.setSecret(ctx, registrySecret, map[string]string{"htpasswd": registryUser + ":" + string(hash)}); err != nil {
		return err
	}
	print := sha256.Sum256([]byte(keys.Registry)) // another password starts it again
	if err := k.apply(ctx, "scripts-registry.yaml", "@keys@", hex.EncodeToString(print[:8])); err != nil {
		return err
	}
	if err := k.waitFor(ctx, depsNS, "app=registry", 15*time.Minute, func(int, int, []string) {}); err != nil {
		return err
	}
	s, err := k.CoreV1().Services(depsNS).Get(ctx, "registry", metav1.GetOptions{})
	if err != nil {
		return err
	}
	// the node does not know the names of the cluster: it is told the address
	at := "http://" + s.Spec.ClusterIP + ":5000"
	if err := trust(ctx, node, registryHost, at, ""); err != nil {
		return engine.Fail("scripts_setup", err)
	}
	return nil
}

// trust has the node's containerd take the images of host from that address, with that
// certificate.
func trust(ctx context.Context, node, host, address, ca string) error {
	hosts := fmt.Sprintf("server = %q\n\n[host.%q]\n  capabilities = [\"pull\", \"resolve\"]\n", address, address)
	if ca != "" {
		hosts += fmt.Sprintf("  ca = %q\n", certificates+"/"+host+"/ca.crt")
	}
	const script = `set -e
mkdir -p "$1/$2"
printf %s "$3" > "$1/$2/hosts.toml"
if [ -n "$4" ]; then printf %s "$4" > "$1/$2/ca.crt"; fi`
	_, err := docker(ctx, "exec", node, "sh", "-c", script, "sh", certificates, host, hosts, ca)
	return err
}

// takesRegistries has the node look at what trust writes. Those made from now on are born
// that way (makeCluster); an older one starts its containerd again, once, before anything
// is downloaded: what runs in it goes on.
func takesRegistries(ctx context.Context, h Home, node string) error {
	const script = `set -e
if grep -qF "$1" /etc/containerd/config.toml; then exit 0; fi
printf '\n%s' "$2" >> /etc/containerd/config.toml
systemctl restart containerd
echo again`
	said, err := docker(ctx, "exec", node, "sh", "-c", script, "sh", certificates, trustsRegistry)
	if err != nil || strings.TrimSpace(said) == "" {
		return err
	}
	k, err := connect(h)
	if err != nil {
		return err
	}
	if err := k.waitAPI(ctx, 90*time.Second); err != nil {
		return err
	}
	return k.waitNode(ctx, 90*time.Second)
}

// connectScripts gives the scripts' namespaces, there since Tabularia is, the way into the
// registry, and Tabularia the storage of the runs.
func connectScripts(h Home) connector {
	return func(ctx context.Context, r *engine.Reporter, t *tabularia, a Answers) (engine.Msg, error) {
		keys, err := h.Keys()
		if err != nil {
			return engine.Msg{}, err
		}
		if err := t.call(ctx, "PUT", "/admin/scripting/storage", vals{"endpoint": scriptsURL, "region": "us-east-1", "bucket": scriptsBucket,
			"access_key": scriptsUser, "secret_key": keys.Scripts}, nil); err != nil {
			return engine.Msg{}, engine.Fail("scripts_refused", err)
		}
		var try struct {
			OK      bool
			Message string
		}
		r.Note(engine.M("note.scripts_try"))
		err = t.patiently(ctx, "POST", "/admin/scripting/storage/test", vals{}, &try)
		if err == nil && !try.OK {
			err = errors.New(try.Message)
		}
		if err != nil {
			return engine.Msg{}, engine.Fail("scripts_refused", err)
		}
		return engine.M("done.scripting"), nil
	}
}

// letIn puts the credentials of the registry in the scripts' namespaces.
func letIn(ctx context.Context, h Home, a Answers, keys *Keys) error {
	host, user, password := registryHost, registryUser, keys.Registry
	if a["where"] != Here {
		host, _, _ = strings.Cut(a["repository"], "/")
		user, password = a["username"], a["password"]
	}
	if user == "" || a["where"] != Here && a[outcome] != "" && password == "" { // it takes anybody, or they are there and we forgot them
		return nil
	}
	k, err := connect(h)
	if err != nil {
		return err
	}
	for _, ns := range scriptSpaces {
		s := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: registrySecret}, Type: corev1.SecretTypeDockerConfigJson,
			StringData: map[string]string{corev1.DockerConfigJsonKey: dockerConfig(host, user, password)}}
		_, err := k.CoreV1().Secrets(ns).Create(ctx, s, metav1.CreateOptions{FieldManager: manager})
		if apierrors.IsAlreadyExists(err) {
			_, err = k.CoreV1().Secrets(ns).Update(ctx, s, metav1.UpdateOptions{FieldManager: manager})
		}
		if err != nil {
			return fmt.Errorf("%s: %w", ns, err)
		}
	}
	return nil
}

// buildMemory is what an image's build may take: Tabularia's own 4 GB would not find room
// next to the rest on a small computer.
func buildMemory(docker int64) string {
	if docker < littleForBuilds {
		return "2Gi"
	}
	return "4Gi"
}

// scriptKeys makes the secrets an installation made before them has not.
func (k *Keys) scriptKeys() (made bool) {
	for _, at := range []*string{&k.Registry, &k.ScriptsRoot, &k.Scripts} {
		if *at == "" {
			*at, made = hex.EncodeToString(random(24)), true
		}
	}
	return made
}
