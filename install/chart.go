package install

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"helm.sh/helm/v4/pkg/action"
	"helm.sh/helm/v4/pkg/chart"
	"helm.sh/helm/v4/pkg/chart/loader"
	"helm.sh/helm/v4/pkg/kube"
	helmrelease "helm.sh/helm/v4/pkg/release"
	"helm.sh/helm/v4/pkg/release/common"
	releasev1 "helm.sh/helm/v4/pkg/release/v1"
	"helm.sh/helm/v4/pkg/storage/driver"
	"k8s.io/cli-runtime/pkg/genericclioptions"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/yaml"
)

// Helm signs what it applies with the name of the program's file, unless told: a new
// installer downloaded under another name would be refused the fields of the old one.
func init() { kube.ManagedFieldsManager = manager }

func loadChart() (chart.Charter, error) {
	b, err := assets.ReadFile("assets/chart.tgz")
	if err != nil {
		return nil, err
	}
	return loader.LoadArchive(bytes.NewReader(b))
}

type vals = map[string]any

// workerMemory is the limit of one of the three workers, given the chart's own in GiB. Those
// (18 GB in all) are for a cluster: here, with everybody at work, they would take the
// computer down. All together they get three quarters of what Docker has. Each process of
// theirs keeps to its part of the limit, and what does not fit goes to the disk.
func workerMemory(chart, docker int64) int64 {
	return min(max(docker/18*3/4*chart, gb), chart*gb)
}

// restMemory is what Tabularia at rest and its services use, about.
const restMemory = 2 * gb

// values are the chart's settings for one computer: one copy of everything, and small
// requests, which here would only keep pods waiting for a core, or for memory, that is free.
// The chart's own do not fit in the half of 8 GB that Docker Desktop takes. docker is the
// memory it has.
func values(o Options, k *Keys, zone string, docker int64) vals {
	asks := func(cpu string) vals { return vals{"requests": vals{"cpu": cpu, "memory": "64Mi"}} }
	mib := func(n int64) string { return strconv.FormatInt(n>>20, 10) + "Mi" }
	worker := func(cpu string, chart int64) vals {
		r, own := asks(cpu), workerMemory(chart, docker)
		r["limits"] = vals{"memory": mib(own)}
		w := vals{"replicaCount": 1, "resources": r}
		if docker > 0 { // the most Administration → Workers gives one: what the rest can do without
			w["panelMaxMemory"] = mib(max(docker-restMemory, own))
		}
		return w
	}
	s3 := o.storage(k)
	v := vals{
		"externalServices": vals{
			"postgres": vals{"host": "postgres." + depsNS + ".svc.cluster.local"},
			"redis":    vals{"host": "valkey." + depsNS + ".svc.cluster.local"},
			"storage":  vals{"endpoint": s3["endpoint"], "bucket": s3["bucket"], "region": s3["region"]},
		},
		"secrets": vals{
			"fernetKey": k.Fernet, "jwtSecret": k.JWT, "dbPassword": k.Database,
			"storageAccessKey": s3["accessKey"], "storageSecretKey": s3["secretKey"], "adminPassword": k.AdminPassword,
		},
		"auth": vals{"adminEmail": o.Email},
		"app":  vals{"timezone": zone},
		"gateway": vals{
			"replicas":     1,
			"resources":    asks("50m"),
			"orchestrator": vals{"replicas": 1, "resources": asks("50m")},
		},
		"engineApi":         vals{"replicaCount": 1, "resources": asks("50m")},
		"aiService":         vals{"resources": asks("50m")},
		"worker":            worker("100m", 8),
		"documentsWorker":   worker("50m", 6),
		"previewWorker":     worker("50m", 4),
		"maintenanceWorker": vals{"resources": asks("25m")},
		"beat":              vals{"resources": asks("25m")},
		"frontend":          vals{"replicaCount": 1, "resources": asks("50m")},
		"ingress":           vals{"enabled": false}, // assets/door.yaml does its work
		"networkPolicy":     vals{"enabled": true, "egressCIDRs": []any{"0.0.0.0/0"}},
		// the Monitoring page: one more pod, which keeps the last 30 days
		"monitoring": vals{"enabled": true, "extraNamespaces": []any{depsNS}},
	}
	// Administration → Workers changes how many workers there are and the memory of each
	scaling := vals{"enabled": true}
	if docker > 0 {
		scaling["machineMemory"] = mib(docker)
	}
	v["adminScaling"] = scaling
	if a := o.Extras.one(ClickHouse); a != nil {
		s := serverOf(a, ClickHouse, s3, k, o.clickhouseMemory(a, docker))
		v["externalServices"].(vals)["clickhouse"] = vals{
			"enabled": true, "host": s.host, "port": s.port, "secure": s.secure, "database": s.database, "username": s.username,
			"transport": "s3", "s3Endpoint": s.s3, "s3NamedCollection": s.collection,
			"maxMemoryUsage": s.query, "maxMemoryUsageForUser": s.user,
		}
		v["secrets"].(vals)["clickhousePassword"] = s.password
	}
	if a := o.Extras.one(Scripts); a != nil {
		v["scripts"] = scriptValues(a, o.Port)
	}
	if o.Extras.has(Registry) { // its images are run by the Container nodes
		v["containers"] = vals{"enabled": true}
	}
	return v
}

// zone is this computer's time zone by name, for the schedules of the flows.
func zone() string {
	if z := os.Getenv("TZ"); z != "" && !strings.HasPrefix(z, ":") {
		if _, err := time.LoadLocation(z); err == nil {
			return z
		}
	}
	if p, err := os.Readlink("/etc/localtime"); err == nil {
		if _, z, ok := strings.Cut(p, "zoneinfo/"); ok {
			if _, err := time.LoadLocation(z); err == nil {
				return z
			}
		}
	}
	if z := systemZone(); z != "" {
		if _, err := time.LoadLocation(z); err == nil {
			return z
		}
	}
	return "UTC"
}

func valuesFile(v vals) ([]byte, error) {
	b, err := yaml.Marshal(v)
	if err != nil {
		return nil, err
	}
	head := "# Tabularia on this computer, as tabularia-installer set it. An ordinary values file:\n" +
		"# `helm upgrade` takes it. It holds passwords and keys: keep it to yourself.\n"
	return append([]byte(head), b...), nil
}

// helmFor opens Helm on the installation's cluster (nil Home: no cluster, only rendering).
func helmFor(h Home) (*action.Configuration, error) {
	cfg := action.NewConfiguration()
	cfg.SetLogger(slog.DiscardHandler)
	if h == "" {
		return cfg, nil
	}
	return cfg, cfg.Init(h.helmCluster(), appNS, "secret")
}

func (h Home) cache() string { return h.file("cache") }

// helmCluster is the installation's cluster, and only that. Helm's own settings would also
// read HELM_KUBEAPISERVER, HELM_KUBETOKEN and the like: for whoever has them set for a
// cluster at work, that is where Tabularia and its passwords would go.
func (h Home) helmCluster() *genericclioptions.ConfigFlags {
	f, file, ns, cache := genericclioptions.NewConfigFlags(false), h.Kubeconfig(), appNS, h.cache()
	f.KubeConfig, f.Namespace, f.CacheDir = &file, &ns, &cache // which would be in the person's ~/.kube
	return f.WithWrapConfigFn(func(c *rest.Config) *rest.Config {
		c.QPS, c.Burst = 50, 100
		return c
	})
}

// render gives the manifests the chart would make, without a cluster.
func render(v vals) (string, error) {
	c, err := loadChart()
	if err != nil {
		return "", err
	}
	cfg, err := helmFor("")
	if err != nil {
		return "", err
	}
	in := action.NewInstall(cfg)
	in.DryRunStrategy, in.ReleaseName, in.Namespace = action.DryRunClient, release, appNS
	rel, err := in.Run(c, v)
	if err != nil {
		return "", err
	}
	a, err := helmrelease.NewAccessor(rel)
	if err != nil {
		return "", err
	}
	return a.Manifest(), nil
}

var imageLine = regexp.MustCompile(`(?m)^\s*(?:- )?image:\s*"?([^"\s]+)"?\s*$`)

// chartImages are the images the chart will ask for, found where they are used.
func chartImages(v vals) ([]string, error) {
	m, err := render(v)
	if err != nil {
		return nil, err
	}
	return imagesOf(m), nil
}

func imagesOf(manifests string) (refs []string) {
	for _, f := range imageLine.FindAllStringSubmatch(manifests, -1) {
		refs = append(refs, f[1])
	}
	slices.Sort(refs)
	return slices.Compact(refs)
}

// deployed says whether the release is there and whole, and with which version.
func deployed(h Home) (string, bool) {
	v, _, err := inUse(h)
	return v, err == nil
}

// errNotWhole: Kubernetes answers, and the release is not there or was left half way.
var errNotWhole = errors.New("the release is not whole")

// inUse gives the version of the release and the settings it was given.
func inUse(h Home) (string, vals, error) {
	cfg, err := helmFor(h)
	if err != nil {
		return "", nil, err
	}
	rel, err := action.NewGet(cfg).Run(release)
	if errors.Is(err, driver.ErrReleaseNotFound) {
		return "", nil, errNotWhole
	} else if err != nil {
		return "", nil, err
	}
	a, err := helmrelease.NewAccessor(rel)
	if err != nil || a.Status() != "deployed" {
		return "", nil, errNotWhole
	}
	ca, err := chart.NewAccessor(a.Chart())
	if err != nil {
		return "", nil, err
	}
	v, _ := ca.MetadataAsMap()["AppVersion"].(string)
	var given vals
	if r, ok := rel.(*releasev1.Release); ok {
		given = r.Config
	}
	return v, given, nil
}

// sameExtras: the release already has the components these settings ask for. Only this is
// compared: a setting somebody changed by hand is not put back unasked.
func sameExtras(has, want vals) bool {
	of := func(v vals) string {
		services, _ := v["externalServices"].(vals)
		secrets, _ := v["secrets"].(vals)
		b, _ := json.Marshal([]any{services["clickhouse"], services["storage"], secrets["clickhousePassword"], secrets["storageAccessKey"], secrets["storageSecretKey"], v["containers"], v["scripts"]})
		return string(b)
	}
	return of(has) == of(want)
}

// installChart installs the release, or completes one an interruption left half way.
func installChart(ctx context.Context, h Home, v vals) error {
	c, err := loadChart()
	if err != nil {
		return err
	}
	cfg, err := helmFor(h)
	if err != nil {
		return err
	}
	if rel, err := action.NewGet(cfg).Run(release); err == nil {
		if a, err := helmrelease.NewAccessor(rel); err == nil && a.Status() != "deployed" && a.Version() == 1 {
			// never got to the end once: nothing to keep in it, the data is elsewhere
			un := action.NewUninstall(cfg)
			un.WaitStrategy, un.Timeout = kube.LegacyStrategy, 2*time.Minute
			if _, err := un.Run(release); err != nil {
				return err
			}
		} else {
			if old, ok := rel.(*releasev1.Release); ok && old.Info.Status.IsPending() {
				// whoever was at it is gone, and Helm would wait for them for ever
				old.SetStatus(common.StatusFailed, "interrupted")
				if err := cfg.Releases.Update(old); err != nil {
					return err
				}
			}
			up := action.NewUpgrade(cfg)
			up.Namespace, up.WaitStrategy, up.Timeout = appNS, kube.HookOnlyStrategy, 5*time.Minute
			up.ForceConflicts = true // `helm upgrade` by hand signs as "helm"
			_, err := up.RunWithContext(ctx, release, c, v)
			return err
		}
	}
	in := action.NewInstall(cfg)
	in.ReleaseName, in.Namespace = release, appNS
	in.WaitStrategy, in.Timeout = kube.HookOnlyStrategy, 5*time.Minute
	_, err = in.RunWithContext(ctx, c, v)
	return err
}
