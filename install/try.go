package install

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/JumpAsAService/Tabularia-easy-installer/engine"
)

// storageStep takes the place of the storage made here when the person has one: it tries it.
func storageStep(o Options, h Home) engine.Step {
	return engine.Step{ID: StepStorage, Needs: []string{StepImages}, Do: func(ctx context.Context, r *engine.Reporter) (engine.Msg, error) {
		k, err := connect(h)
		if err != nil {
			return engine.Msg{}, err
		}
		s3 := o.Extras.one(Storage)
		r.Note(engine.M("note.storage_try"))
		st, err := h.State()
		if err != nil {
			return engine.Msg{}, err
		}
		// Tabularia clears its own folders by age, «exports» and «cache» among them: files of others
		// in there would go too. Later, and with a copy, what is in the bucket is Tabularia's
		if _, err := k.try(ctx, s3, nil, st != nil && st.Open && st.From == ""); err != nil {
			return engine.Msg{}, err
		}
		return engine.M("done.storage", "bucket", s3["bucket"]), nil
	}}
}

const tryName = "installer-try"

// try has a Pod with Tabularia's engine in it write to the storage, read, list and delete;
// and, given a ClickHouse server, sign in there and have it read the storage. It gives the
// server's version. empty: there must be nothing in the bucket yet.
func (k *clients) try(ctx context.Context, s3 Answers, server *connection, empty bool) (string, error) {
	env := map[string]string{
		"STORAGE__ENDPOINT": s3["endpoint"], "STORAGE__BUCKET": s3["bucket"], "STORAGE__REGION": s3["region"],
		"STORAGE__ACCESS_KEY": s3["accessKey"], "STORAGE__SECRET_KEY": s3["secretKey"],
	}
	if empty {
		env["INSTALLER_NEW"] = "yes"
	}
	hide := []string{s3["secretKey"]}
	if server != nil {
		hide = append(hide, server.password)
		for n, v := range map[string]string{
			"HOST": server.host, "PORT": strconv.Itoa(server.port), "SECURE": strconv.FormatBool(server.secure), "DATABASE": server.database,
			"USERNAME": server.username, "PASSWORD": server.password, "TRANSPORT": "s3", "S3_ENDPOINT": server.s3, "S3_NAMED_COLLECTION": server.collection,
		} {
			env["CLICKHOUSE_EXTERNAL__"+n] = v
		}
	}
	script, err := assets.ReadFile("assets/try.py")
	if err != nil {
		return "", err
	}
	clear := func(ctx context.Context) error {
		now := int64(0)
		for {
			err := k.CoreV1().Pods(depsNS).Delete(ctx, tryName, metav1.DeleteOptions{GracePeriodSeconds: &now})
			if apierrors.IsNotFound(err) {
				break
			} else if err != nil {
				return err
			}
			if err := pause(ctx, 500*time.Millisecond); err != nil {
				return err
			}
		}
		if err := k.CoreV1().Secrets(depsNS).Delete(ctx, tryName, metav1.DeleteOptions{}); err != nil && !apierrors.IsNotFound(err) {
			return err
		}
		return nil
	}
	if err := clear(ctx); err != nil { // of a run that was interrupted
		return "", err
	}
	defer func() { // also when the person stops here: the keys do not stay in the cluster
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 20*time.Second)
		defer cancel()
		clear(ctx)
	}()
	if err := k.setSecret(ctx, tryName, env); err != nil {
		return "", err
	}
	no := false
	_, err = k.CoreV1().Pods(depsNS).Create(ctx, &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: tryName, Labels: map[string]string{"app": tryName}},
		Spec: corev1.PodSpec{RestartPolicy: corev1.RestartPolicyNever, AutomountServiceAccountToken: &no, Containers: []corev1.Container{{
			Name: tryName, Image: "jumpasaservice/tabularia-backend:" + Version, Command: []string{"python", "-c", string(script)},
			EnvFrom: []corev1.EnvFromSource{{SecretRef: &corev1.SecretEnvSource{LocalObjectReference: corev1.LocalObjectReference{Name: tryName}}}},
		}}},
	}, metav1.CreateOptions{FieldManager: manager})
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeoutCause(ctx, 5*time.Minute, errSlow)
	defer cancel()
	for {
		p, err := k.CoreV1().Pods(depsNS).Get(ctx, tryName, metav1.GetOptions{})
		if err == nil && (p.Status.Phase == corev1.PodSucceeded || p.Status.Phase == corev1.PodFailed) {
			b, err := k.CoreV1().Pods(depsNS).GetLogs(tryName, &corev1.PodLogOptions{}).DoRaw(ctx)
			if err != nil {
				return "", err
			}
			return tryResult(string(b), server, hide)
		}
		if p := k.stuck(ctx, depsNS, "app="+tryName); p != nil {
			return "", p
		}
		if pause(ctx, time.Second) != nil {
			if errors.Is(context.Cause(ctx), errSlow) {
				return "", engine.Fail("slow_start", errors.Join(err, k.story(depsNS, "app="+tryName)), "minutes", 5)
			}
			return "", ctx.Err()
		}
	}
}

// tryResult reads the last line of the attempt.
func tryResult(said string, server *connection, hide []string) (string, error) {
	lines := strings.Split(strings.TrimSpace(said), "\n")
	var end struct {
		OK                    bool
		Step, Detail, Version string
	}
	if err := json.Unmarshal([]byte(lines[len(lines)-1]), &end); err != nil {
		return "", engine.Fail("pod_crash", errors.New(tryName+": "+hidden(said, hide)))
	}
	why := errors.New(hidden(end.Detail, hide))
	switch {
	case end.OK:
		return end.Version, nil
	case end.Step == "storage":
		return "", engine.Fail("storage_refused", why)
	case end.Step == "storage_used":
		return "", engine.Fail("storage_used", why)
	case end.Step == "clickhouse_used":
		return "", engine.Fail("clickhouse_used", why, "database", server.database)
	case end.Step == "clickhouse_storage":
		return "", engine.Fail("clickhouse_blind", why, "s3", server.s3)
	}
	return "", engine.Fail("clickhouse_refused", why, "host", server.host)
}

// hidden takes the secrets out of what somebody else wrote.
func hidden(s string, secrets []string) string {
	for _, x := range secrets {
		if len(x) >= 4 {
			s = strings.ReplaceAll(s, x, "•••")
		}
	}
	return s
}
