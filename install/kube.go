package install

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/util/yaml"
	"k8s.io/client-go/discovery"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/restmapper"
	"k8s.io/client-go/tools/clientcmd"

	"github.com/JumpAsAService/tabularia-installer/engine"
)

const (
	depsNS  = "tabularia-deps"
	appNS   = "tabularia"
	release = "tabularia"
	manager = "tabularia-installer"
)

type clients struct {
	kubernetes.Interface
	dyn dynamic.Interface
}

// connect reads the installation's own kubeconfig: the person's one is never opened.
func connect(h Home) (*clients, error) {
	cfg, err := clientcmd.BuildConfigFromFlags("", h.Kubeconfig())
	if err != nil {
		return nil, err
	}
	cfg.QPS, cfg.Burst, cfg.Timeout = 50, 100, 30*time.Second
	set, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		return nil, err
	}
	dyn, err := dynamic.NewForConfig(cfg)
	if err != nil {
		return nil, err
	}
	return &clients{set, dyn}, nil
}

func (k *clients) waitAPI(ctx context.Context, limit time.Duration) error {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	for {
		_, err := k.CoreV1().Namespaces().Get(ctx, "kube-system", metav1.GetOptions{})
		if err == nil {
			return nil
		}
		if pause(ctx, time.Second) != nil {
			return err
		}
	}
}

// waitNode waits for the one node to be able to take work.
func (k *clients) waitNode(ctx context.Context, limit time.Duration) error {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	for {
		nodes, err := k.CoreV1().Nodes().List(ctx, metav1.ListOptions{})
		if err == nil {
			err = errors.New("the node is not ready")
			for _, n := range nodes.Items {
				for _, c := range n.Status.Conditions {
					if c.Type == corev1.NodeReady && c.Status == corev1.ConditionTrue {
						return nil
					}
				}
			}
		}
		if pause(ctx, time.Second) != nil {
			return err
		}
	}
}

// apply sends a file of manifests, server-side: again and again, with the same result.
// The words given in pairs are replaced in it first.
func (k *clients) apply(ctx context.Context, asset string, words ...string) error {
	b, err := assets.ReadFile("assets/" + asset)
	if err != nil {
		return err
	}
	groups, err := restmapper.GetAPIGroupResources(k.Discovery())
	if err != nil && !discovery.IsGroupDiscoveryFailedError(err) {
		return err
	}
	kinds := restmapper.NewDiscoveryRESTMapper(groups)
	docs := yaml.NewYAMLOrJSONDecoder(strings.NewReader(strings.NewReplacer(words...).Replace(string(b))), 4096)
	for {
		var o unstructured.Unstructured
		if err := docs.Decode(&o); errors.Is(err, io.EOF) {
			return nil
		} else if err != nil {
			return err
		}
		if len(o.Object) == 0 {
			continue
		}
		gvk := o.GroupVersionKind()
		m, err := kinds.RESTMapping(gvk.GroupKind(), gvk.Version)
		if err != nil {
			return err
		}
		var to dynamic.ResourceInterface = k.dyn.Resource(m.Resource)
		if m.Scope.Name() == meta.RESTScopeNameNamespace {
			to = k.dyn.Resource(m.Resource).Namespace(o.GetNamespace())
		}
		if _, err := to.Apply(ctx, o.GetName(), &o, metav1.ApplyOptions{FieldManager: manager, Force: true}); err != nil {
			return fmt.Errorf("%s %s: %w", o.GetKind(), o.GetName(), err)
		}
	}
}

// secret makes a Secret once. The value of an existing one stays: the volume next to it
// was made with that password.
func (k *clients) secret(ctx context.Context, name string, values map[string]string) error {
	_, err := k.CoreV1().Secrets(depsNS).Create(ctx, &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: name},
		StringData: values,
	}, metav1.CreateOptions{FieldManager: manager})
	if err != nil && !strings.Contains(err.Error(), "already exists") {
		return err
	}
	return nil
}

func available(d *appsv1.Deployment) bool {
	want := int32(1)
	if d.Spec.Replicas != nil {
		want = *d.Spec.Replicas
	}
	return d.Status.ObservedGeneration >= d.Generation && d.Status.UpdatedReplicas >= want && d.Status.AvailableReplicas >= want
}

// waitFor waits until the Deployments of a namespace that match are available, telling
// tick how many are. A pod that cannot start ends the wait at once, with its reason.
func (k *clients) waitFor(ctx context.Context, ns, selector string, limit time.Duration, tick func(ready, total int, waiting []string)) error {
	ctx, cancel := context.WithTimeoutCause(ctx, limit, errSlow)
	defer cancel()
	var last error
	for {
		ds, err := k.AppsV1().Deployments(ns).List(ctx, metav1.ListOptions{LabelSelector: selector})
		if err == nil && len(ds.Items) > 0 {
			ready, waiting := 0, []string{}
			for i := range ds.Items {
				if available(&ds.Items[i]) {
					ready++
				} else {
					waiting = append(waiting, component(&ds.Items[i]))
				}
			}
			tick(ready, len(ds.Items), waiting)
			if ready == len(ds.Items) {
				return nil
			}
			if p := k.stuck(ctx, ns, selector); p != nil {
				return p
			}
		}
		if err != nil {
			last = err
		}
		if pause(ctx, time.Second) != nil {
			if errors.Is(context.Cause(ctx), errSlow) {
				return engine.Fail("slow_start", errors.Join(last, k.story(ns, selector)), "minutes", int(limit.Minutes()))
			}
			return ctx.Err()
		}
	}
}

var errSlow = errors.New("slow")

func component(d *appsv1.Deployment) string {
	if c := d.Labels["app.kubernetes.io/component"]; c != "" {
		return c
	}
	return d.Name
}

// stuck finds a pod that will not start by waiting longer.
func (k *clients) stuck(ctx context.Context, ns, selector string) *engine.Problem {
	pods, err := k.CoreV1().Pods(ns).List(ctx, metav1.ListOptions{LabelSelector: selector})
	if err != nil {
		return nil
	}
	for i := range pods.Items {
		p := &pods.Items[i]
		for _, c := range p.Status.Conditions {
			if c.Type == corev1.PodScheduled && c.Status == corev1.ConditionFalse && c.Reason == corev1.PodReasonUnschedulable &&
				time.Since(c.LastTransitionTime.Time) > 45*time.Second {
				return engine.Fail("no_room", errors.New(c.Message), "pod", p.Name)
			}
		}
		for _, c := range append(p.Status.InitContainerStatuses, p.Status.ContainerStatuses...) {
			w := c.State.Waiting
			if w == nil {
				continue
			}
			switch w.Reason {
			case "ImagePullBackOff", "InvalidImageName":
				var pp *engine.Problem
				if errors.As(pullProblem(c.Image, errors.New(w.Message)), &pp) {
					return pp
				}
			case "CrashLoopBackOff":
				// services that wait for each other may fall once or twice at the start
				if c.RestartCount >= 5 {
					return engine.Fail("pod_crash", errors.New(k.lastWords(ctx, ns, p.Name, c.Name)), "pod", p.Name)
				}
			case "CreateContainerConfigError", "CreateContainerError":
				return engine.Fail("pod_crash", errors.New(w.Message), "pod", p.Name)
			}
		}
	}
	return nil
}

func (k *clients) lastWords(ctx context.Context, ns, pod, container string) string {
	n := int64(20)
	b, err := k.CoreV1().Pods(ns).GetLogs(pod, &corev1.PodLogOptions{Container: container, Previous: true, TailLines: &n}).DoRaw(ctx)
	if err != nil {
		return err.Error()
	}
	return strings.TrimSpace(string(b))
}

// story sums up the pods that are not ready, for a wait that ran out.
func (k *clients) story(ns, selector string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	pods, err := k.CoreV1().Pods(ns).List(ctx, metav1.ListOptions{LabelSelector: selector})
	if err != nil {
		return err
	}
	var lines []string
	for _, p := range pods.Items {
		for _, c := range append(p.Status.InitContainerStatuses, p.Status.ContainerStatuses...) {
			if c.Ready || (c.State.Terminated != nil && c.State.Terminated.ExitCode == 0) {
				continue
			}
			why := "not ready"
			if c.State.Waiting != nil {
				why = strings.TrimSpace(c.State.Waiting.Reason + " " + c.State.Waiting.Message)
			}
			lines = append(lines, fmt.Sprintf("%s/%s: %s", p.Name, c.Name, why))
		}
	}
	return errors.New(strings.Join(lines, "\n"))
}
