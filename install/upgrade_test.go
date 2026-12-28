package install

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"helm.sh/helm/v4/pkg/kube"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/JumpAsAService/Tabularia-easy-installer/engine"
)

func TestOlderAndNewer(t *testing.T) {
	for v, want := range map[string]int{"0.9.12": -1, Version: 0, Version + "-rc.1": -1, "99.10.0": 1, "?": 0} {
		if got := (&State{Version: v, NodeID: "n"}).against(); got != want {
			t.Errorf("%s: %d, not %d", v, got, want)
		}
	}
	if (&State{Version: "0.9.0"}).against() != 0 || (*State)(nil).against() != 0 {
		t.Error("what was never installed is not old")
	}
}

func TestTheUpgradeCopiesTheDatabaseBeforeItChanges(t *testing.T) {
	o := Options{Name: "x", Port: 18080, Samples: "small"}
	ids := func(steps []engine.Step) (out []string) {
		for _, s := range steps {
			out = append(out, s.ID)
		}
		return
	}
	if slices.Contains(ids(Steps(o, Home(t.TempDir()))), StepBackup) {
		t.Error("a new installation has nothing to copy")
	}
	o.Upgrade = true
	steps := Steps(o, Home(t.TempDir()))
	if slices.Contains(ids(steps), StepSamples) {
		t.Error("the upgrade loads the sample data again")
	}
	app := steps[slices.Index(ids(steps), StepApp)]
	if !slices.Contains(app.Needs, StepBackup) || slices.Index(ids(steps), StepBackup) > slices.Index(ids(steps), StepApp) {
		t.Errorf("Tabularia does not wait for the copy: %v", app.Needs)
	}
}

func TestTheFirstCopyIsKept(t *testing.T) {
	file := filepath.Join(t.TempDir(), "1.5.3-20261224-100000.dump")
	os.WriteFile(file, nil, 0o600)
	for _, c := range []struct {
		name, version, file, has string
		whole, want              bool
	}{
		{"stopped half way", "1.5.3", file, "", false, true},
		{"the new one is up, not yet written down", "1.5.3", file, "1.5.4", true, true},
		{"still in use since the copy", "1.5.3", file, "1.5.3", true, false},
		{"a copy of an earlier upgrade", "1.5.4", file, "", false, false},
		{"the file is gone", "1.5.3", file + "x", "", false, false},
		{"none", "1.5.3", "", "", false, false},
	} {
		if got := (&State{Version: c.version, Backup: c.file}).keepsBackup(c.has, c.whole); got != c.want {
			t.Errorf("%s: %v", c.name, got)
		}
	}
}

// Whoever tries again a week later should know what the copy is missing.
func TestTheCopyHasADate(t *testing.T) {
	for file, want := range map[string]string{"/a-b/1.5.3-20261224-100000.dump": "2026-12-24", "/a/mine.dump": "/a/mine.dump"} {
		if got := (&State{Backup: file}).backupDate(); got != want {
			t.Errorf("%s: %s", file, got)
		}
	}
}

func TestOnlyOurOldImagesGo(t *testing.T) {
	got := leftovers([]string{
		"docker.io/jumpasaservice/tabularia-gateway-go:1.5.3", "docker.io/jumpasaservice/tabularia-gateway-go:1.5.4",
		"docker.io/jumpasaservice/tabularia-gateway-go@sha256:00", "docker.io/library/postgres:16-alpine", "sha256:00",
	}, []string{"jumpasaservice/tabularia-gateway-go:1.5.4"})
	if !slices.Equal(got, []string{"docker.io/jumpasaservice/tabularia-gateway-go:1.5.3"}) {
		t.Error(got)
	}
}

func TestTheObjectsAreSignedWithOneName(t *testing.T) {
	if kube.ManagedFieldsManager != manager {
		t.Errorf("Helm signs as %q: an installer with another file name could not upgrade", kube.ManagedFieldsManager)
	}
}

func TestAnOldPodDoesNotAnswerForTheNewOne(t *testing.T) {
	d := func(replicas, updated, available int32) *appsv1.Deployment {
		return &appsv1.Deployment{Status: appsv1.DeploymentStatus{Replicas: replicas, UpdatedReplicas: updated, AvailableReplicas: available}}
	}
	for _, c := range []struct {
		name string
		d    *appsv1.Deployment
		want bool
	}{
		{"the new one is starting, the old one answers", d(2, 1, 1), false},
		{"both answer, the old one is leaving", d(2, 1, 2), false},
		{"only the old one", d(1, 0, 1), false},
		{"only the new one", d(1, 1, 1), true},
	} {
		if got := available(c.d); got != c.want {
			t.Errorf("%s: %v", c.name, got)
		}
	}
}

func TestWhatRanBeforeTheNodeIsOld(t *testing.T) {
	boot := time.Date(2026, 12, 23, 10, 0, 0, 5e8, time.UTC)
	pod := func(s corev1.ContainerState) *corev1.Pod {
		return &corev1.Pod{Status: corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{{State: s}}}}
	}
	since := func(d time.Duration) corev1.ContainerState {
		return corev1.ContainerState{Running: &corev1.ContainerStateRunning{StartedAt: metav1.NewTime(boot.Truncate(time.Second).Add(d))}}
	}
	if !stale(pod(since(-time.Hour)), boot) {
		t.Error("an hour before the node: it cannot be running")
	}
	if stale(pod(since(0)), boot) || stale(pod(since(20*time.Second)), boot) {
		t.Error("started with the node")
	}
	if stale(pod(corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{}}), boot) {
		t.Error("one that is starting is not old")
	}
}

func TestThePodsHaveTheLastWord(t *testing.T) {
	app := map[string]string{"app": "postgres"}
	d := &appsv1.Deployment{Spec: appsv1.DeploymentSpec{Selector: &metav1.LabelSelector{MatchLabels: app}}}
	pod := func(l map[string]string, ready ...bool) corev1.Pod {
		p := corev1.Pod{ObjectMeta: metav1.ObjectMeta{Labels: l}}
		for _, r := range ready {
			p.Status.ContainerStatuses = append(p.Status.ContainerStatuses, corev1.ContainerStatus{Ready: r})
		}
		return p
	}
	for _, c := range []struct {
		name string
		pods []corev1.Pod
		want bool
	}{
		{"none", nil, false},
		{"starting", []corev1.Pod{pod(app)}, false},
		{"one container of two", []corev1.Pod{pod(app, true, false)}, false},
		{"another's", []corev1.Pod{pod(map[string]string{"app": "minio"}, true)}, false},
		{"up", []corev1.Pod{pod(app, true, true)}, true},
	} {
		if got := answering(d, c.pods); got != c.want {
			t.Errorf("%s: %v", c.name, got)
		}
	}
}
