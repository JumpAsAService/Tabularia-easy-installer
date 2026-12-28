package install

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/util/yaml"
	"k8s.io/client-go/discovery"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/restmapper"
	"k8s.io/client-go/tools/clientcmd"

	"github.com/JumpAsAService/Tabularia-easy-installer/engine"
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
	cfg *rest.Config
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
	return &clients{set, dyn, cfg}, nil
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

// waitFresh waits until nothing is told any more of what ran before the node started. Until
// then everything looks up, as it was when the node was stopped. What does not change in
// time is left to the steps, which know what to say.
func (k *clients) waitFresh(ctx context.Context, boot time.Time, limit time.Duration) {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	for {
		old := false
		for _, ns := range []string{depsNS, appNS} {
			pods, err := k.CoreV1().Pods(ns).List(ctx, metav1.ListOptions{})
			old = old || err != nil || slices.ContainsFunc(pods.Items, func(p corev1.Pod) bool { return stale(&p, boot) })
		}
		if !old || pause(ctx, time.Second) != nil {
			return
		}
	}
}

// stale: a container is said to run since before its node.
func stale(p *corev1.Pod, boot time.Time) bool {
	return slices.ContainsFunc(p.Status.ContainerStatuses, func(c corev1.ContainerStatus) bool {
		return c.State.Running != nil && c.State.Running.StartedAt.Time.Before(boot.Truncate(time.Second))
	})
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

// manifests reads a file of manifests. The words given in pairs are replaced in the strings
// of what was read, never in its text: whatever is in a value, it stays one value.
func manifests(asset string, words ...string) (all []*unstructured.Unstructured, err error) {
	b, err := assets.ReadFile("assets/" + asset)
	if err != nil {
		return nil, err
	}
	put := strings.NewReplacer(words...)
	docs := yaml.NewYAMLOrJSONDecoder(bytes.NewReader(b), 4096)
	for {
		o := &unstructured.Unstructured{}
		if err := docs.Decode(o); errors.Is(err, io.EOF) {
			return all, nil
		} else if err != nil {
			return nil, err
		}
		if len(o.Object) > 0 {
			replaced(o.Object, put)
			all = append(all, o)
		}
	}
}

// replaced puts the words in every string of v, and gives it back.
func replaced(v any, put *strings.Replacer) any {
	switch v := v.(type) {
	case string:
		return put.Replace(v)
	case map[string]any:
		for k, x := range v {
			v[k] = replaced(x, put)
		}
	case []any:
		for i, x := range v {
			v[i] = replaced(x, put)
		}
	}
	return v
}

// apply sends a file of manifests, server-side: again and again, with the same result.
// The words are those of manifests.
func (k *clients) apply(ctx context.Context, asset string, words ...string) error {
	all, err := manifests(asset, words...)
	if err != nil {
		return err
	}
	groups, err := restmapper.GetAPIGroupResources(k.Discovery())
	if err != nil && !discovery.IsGroupDiscoveryFailedError(err) {
		return err
	}
	kinds := restmapper.NewDiscoveryRESTMapper(groups)
	for _, o := range all {
		gvk := o.GroupVersionKind()
		m, err := kinds.RESTMapping(gvk.GroupKind(), gvk.Version)
		if err != nil {
			return err
		}
		var to dynamic.ResourceInterface = k.dyn.Resource(m.Resource)
		if m.Scope.Name() == meta.RESTScopeNameNamespace {
			to = k.dyn.Resource(m.Resource).Namespace(o.GetNamespace())
		}
		if _, err := to.Apply(ctx, o.GetName(), o, metav1.ApplyOptions{FieldManager: manager, Force: true}); err != nil {
			return fmt.Errorf("%s %s: %w", o.GetKind(), o.GetName(), err)
		}
	}
	return nil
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

// setSecret makes a Secret, or gives the one that is there these values.
func (k *clients) setSecret(ctx context.Context, name string, values map[string]string) error {
	s := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: name}, StringData: values}
	_, err := k.CoreV1().Secrets(depsNS).Create(ctx, s, metav1.CreateOptions{FieldManager: manager})
	if apierrors.IsAlreadyExists(err) {
		_, err = k.CoreV1().Secrets(depsNS).Update(ctx, s, metav1.UpdateOptions{FieldManager: manager})
	}
	return err
}

// available: the pods asked for are the new ones, they answer, and no old one is left to
// answer in their place.
func available(d *appsv1.Deployment) bool {
	want := int32(1)
	if d.Spec.Replicas != nil {
		want = *d.Spec.Replicas
	}
	s := d.Status
	return s.ObservedGeneration >= d.Generation && s.UpdatedReplicas >= want && s.Replicas <= s.UpdatedReplicas && s.AvailableReplicas >= want
}

// answering: the pods say so too. After the node was stopped a Deployment goes on telling
// how it was before, until whoever writes it is up again.
func answering(d *appsv1.Deployment, pods []corev1.Pod) bool {
	of, err := metav1.LabelSelectorAsSelector(d.Spec.Selector)
	if err != nil {
		return false
	}
	ready := int32(0)
	for _, p := range pods {
		cs := p.Status.ContainerStatuses
		if of.Matches(labels.Set(p.Labels)) && len(cs) > 0 && !slices.ContainsFunc(cs, func(c corev1.ContainerStatus) bool { return !c.Ready }) {
			ready++
		}
	}
	return d.Spec.Replicas == nil && ready > 0 || d.Spec.Replicas != nil && ready >= *d.Spec.Replicas
}

// waitFor waits until the Deployments of a namespace that match are available, telling
// tick how many are. A pod that cannot start ends the wait at once, with its reason.
func (k *clients) waitFor(ctx context.Context, ns, selector string, limit time.Duration, tick func(ready, total int, waiting []string)) error {
	ctx, cancel := context.WithTimeoutCause(ctx, limit, errSlow)
	defer cancel()
	var last error
	silent := 0
	k.again(ctx, ns, selector)
	for {
		ds, err := k.AppsV1().Deployments(ns).List(ctx, metav1.ListOptions{LabelSelector: selector})
		var pods *corev1.PodList
		if err == nil {
			pods, err = k.CoreV1().Pods(ns).List(ctx, metav1.ListOptions{LabelSelector: selector})
		}
		if err == nil && len(ds.Items) > 0 {
			ready, waiting := 0, []string{}
			for i := range ds.Items {
				if available(&ds.Items[i]) && answering(&ds.Items[i], pods.Items) {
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
		if err == nil {
			silent = 0
		} else if last, silent = err, silent+1; silent%patience == 0 {
			if _, p := askDocker(ctx); p != nil && ctx.Err() == nil {
				return p
			}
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

// patience is how many times in a row the cluster may give no answer before it is asked
// why: about a minute, as much as a Docker that updates itself is away. Not the time on the
// clock, which on Windows goes on while the computer sleeps.
var patience = 60

func component(d *appsv1.Deployment) string {
	if c := d.Labels["app.kubernetes.io/component"]; c != "" {
		return c
	}
	return d.Name
}

// again takes away the pods that gave up before this run: what stopped them may be put
// right by now, and they would only look after minutes. New ones come in their place.
func (k *clients) again(ctx context.Context, ns, selector string) {
	pods, err := k.CoreV1().Pods(ns).List(ctx, metav1.ListOptions{LabelSelector: selector})
	if err != nil {
		return // the wait after this meets the same error, and tells it
	}
	for i := range pods.Items {
		if k.gaveUp(ctx, &pods.Items[i]) != nil {
			k.CoreV1().Pods(ns).Delete(ctx, pods.Items[i].Name, metav1.DeleteOptions{})
		}
	}
}

// stuck finds a pod that will not start by waiting longer.
func (k *clients) stuck(ctx context.Context, ns, selector string) *engine.Problem {
	pods, err := k.CoreV1().Pods(ns).List(ctx, metav1.ListOptions{LabelSelector: selector})
	if err != nil {
		return nil
	}
	for i := range pods.Items {
		if p := k.gaveUp(ctx, &pods.Items[i]); p != nil {
			return p
		}
	}
	return nil
}

func (k *clients) gaveUp(ctx context.Context, p *corev1.Pod) *engine.Problem {
	if p.DeletionTimestamp != nil { // another is on its way
		return nil
	}
	for _, c := range p.Status.Conditions {
		if c.Type == corev1.PodScheduled && c.Status == corev1.ConditionFalse && c.Reason == corev1.PodReasonUnschedulable &&
			time.Since(c.LastTransitionTime.Time) > 45*time.Second {
			return engine.Fail("no_room", errors.New(p.Name+": "+c.Message))
		}
	}
	for _, c := range append(p.Status.InitContainerStatuses, p.Status.ContainerStatuses...) {
		w := c.State.Waiting
		if w == nil {
			continue
		}
		switch w.Reason {
		case "ImagePullBackOff", "InvalidImageName":
			return pullProblem(c.Image, errors.New(w.Message))
		case "CrashLoopBackOff":
			// services that wait for each other may fall once or twice at the start
			if c.RestartCount >= 5 {
				return engine.Fail("pod_crash", errors.New(p.Name+": "+k.lastWords(ctx, p.Namespace, p.Name, c.Name)))
			}
		case "CreateContainerConfigError", "CreateContainerError":
			return engine.Fail("pod_crash", errors.New(p.Name+": "+w.Message))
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
