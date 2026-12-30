package install

import (
	"cmp"
	"context"
	"errors"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/JumpAsAService/Tabularia-easy-installer/engine"
)

// NoSamples is the answer of who wants none.
const NoSamples = "none"

// Size is how much sample data to load. The names are those of Tabularia's guides.
type Size struct {
	ID         string `json:"id"`
	Orders     int64  `json:"orders"`
	Activities int64  `json:"activities"` // of the CRM
	Disk       int64  `json:"disk"`       // free disk it wants, on top of the rest
	Memory     int64  `json:"memory"`     // free memory, while it loads

	// The computer its flows run well on: what Docker has, and the cores. Without them it is
	// never the one advised.
	Docker int64 `json:"-"`
	CPUs   int   `json:"-"`
}

// Sizes from the smallest. Numbers of infrastructure/sampledb in Tabularia. The joins of the
// robust one, 42 million rows with 42, want 1.9 GB in each of the two processes of the worker
// (workerMemory): with 20 GB there is some to spare.
var Sizes = []Size{
	{"small", 30_000, 60_000, 1 * gb, 1 * gb, 1, 1},
	{"medium", 1_000_000, 2_000_000, 4 * gb, 3 * gb, 8 * gb, 4},
	{"robust", 12_000_000, 60_000_000, 20 * gb, 3 * gb, 20 * gb, 8},
	{"massive", 12_000_000, 1_000_000_000, 50 * gb, 3 * gb, 0, 0},
}

// size of the sample data asked for; the zero one when there is none.
func (o Options) size() Size {
	for _, s := range Sizes {
		if s.ID == o.Samples {
			return s
		}
	}
	return Size{}
}

// AdvisedSamples asks Checks for the size it advises. It is not an answer: an installation is
// told one of Sizes.
const AdvisedSamples = "advised"

// advised is the largest size that runs well on a computer with this memory for Docker, these
// cores, and room on the disk for so much of it; the smallest when none does.
func advised(docker int64, cpus int, room int64) string {
	for _, s := range slices.Backward(Sizes) {
		if s.Docker > 0 && docker >= s.Docker*95/100 && cpus >= s.CPUs && room >= s.Disk {
			return s.ID
		}
	}
	return Sizes[0].ID
}

const samplesJob = "sampledb-init"

// NoteAlone is told when the Job is there: from then on it goes on by itself, and whoever
// draws the run can say so. Before, stopping leaves the sample data out.
const NoteAlone = "note.samples_alone"

// samplesStep loads the sample data. A Job in the cluster does the work, and this step
// watches it: who stops watching does not stop the Job.
func samplesStep(o Options, h Home) engine.Step {
	return engine.Step{ID: StepSamples, Needs: []string{StepApp, StepDoor}, Do: func(ctx context.Context, r *engine.Reporter) (engine.Msg, error) {
		k, err := connect(h)
		if err != nil {
			return engine.Msg{}, err
		}
		job, err := k.samplesJob(ctx)
		if err != nil {
			return engine.Msg{}, err
		}
		if size := scale(job); job != nil && ended(job) != batchv1.JobFailed && size != o.Samples {
			if st, err := h.State(); err == nil && st != nil {
				st.Samples = size
				h.write("state.json", st)
			}
			return engine.Msg{}, engine.Fail("samples_there", nil, "size", size)
		}
		if job == nil || ended(job) == batchv1.JobFailed {
			r.Note(engine.M("note.service"))
			if err := k.apply(ctx, "samples.yaml"); err != nil {
				return engine.Msg{}, err
			}
			if err := k.waitFor(ctx, depsNS, "app in (sampledb-postgres, sampledb-clickhouse)", 5*time.Minute, func(int, int, []string) {}); err != nil {
				return engine.Msg{}, onlySamples(err)
			}
			if err := k.beginSamples(ctx, o, h); err != nil {
				return engine.Msg{}, err
			}
		}
		r.Note(engine.M(NoteAlone))
		if err := k.watchSamples(ctx, r); err != nil {
			if ctx.Err() != nil {
				return engine.M("done.samples_later"), nil
			}
			return engine.Msg{}, err
		}
		k.CoreV1().Secrets(depsNS).Delete(ctx, "sampledb-admin", metav1.DeleteOptions{})
		return engine.M("done.samples"), nil
	}}
}

// onlySamples: when their databases do not start, Tabularia is there all the same, and it is
// the first thing to say. The rest is among the details.
func onlySamples(err error) error {
	if p := (*engine.Problem)(nil); errors.As(err, &p) && (p.Code == "slow_start" || p.Code == "pod_crash") {
		return engine.Fail("samples_failed", err)
	}
	return err
}

// samplesJob is nil when there is none.
func (k *clients) samplesJob(ctx context.Context) (*batchv1.Job, error) {
	job, err := k.BatchV1().Jobs(depsNS).Get(ctx, samplesJob, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return nil, nil
	}
	return job, err
}

// scale is the size of the sample data a Job was started for. Those of the first installers do
// not say it: whatever had been asked for, they load the smallest.
func scale(job *batchv1.Job) string {
	if job != nil && len(job.Spec.Template.Spec.Containers) > 0 {
		for _, e := range job.Spec.Template.Spec.Containers[0].Env {
			if e.Name == "SAMPLES_SCALE" {
				return e.Value
			}
		}
		return Sizes[0].ID
	}
	return ""
}

// ended is Complete, Failed, or "" for a Job still at work.
func ended(job *batchv1.Job) batchv1.JobConditionType {
	for _, c := range job.Status.Conditions {
		if c.Status == corev1.ConditionTrue && (c.Type == batchv1.JobComplete || c.Type == batchv1.JobFailed) {
			return c.Type
		}
	}
	return ""
}

// beginSamples starts the Job, in the place of one that failed.
func (k *clients) beginSamples(ctx context.Context, o Options, h Home) error {
	keys, err := h.Keys()
	if err != nil {
		return err
	}
	inBackground := metav1.DeletePropagationBackground
	for {
		err := k.BatchV1().Jobs(depsNS).Delete(ctx, samplesJob, metav1.DeleteOptions{PropagationPolicy: &inBackground})
		if apierrors.IsNotFound(err) {
			break
		} else if err != nil {
			return err
		}
		if err := pause(ctx, time.Second); err != nil {
			return err
		}
	}
	// the password given now, for who changed it in Tabularia after the installation
	password := cmp.Or(o.Password, keys.AdminPassword)
	if err := k.CoreV1().Secrets(depsNS).Delete(ctx, "sampledb-admin", metav1.DeleteOptions{}); err != nil && !apierrors.IsNotFound(err) {
		return err
	}
	if err := k.secret(ctx, "sampledb-admin", map[string]string{"email": o.Email, "password": password}); err != nil {
		return err
	}
	return k.apply(ctx, "samples-job.yaml", "VERSION", Version, "@scale@", o.Samples)
}

// watchSamples follows the Job to its end, telling what its log says.
func (k *clients) watchSamples(ctx context.Context, r *engine.Reporter) error {
	var pod string
	var told int
	var tale *story
	silent := 0
	for {
		job, err := k.samplesJob(ctx)
		switch {
		case err == nil && job == nil:
			return engine.Fail("samples_failed", errors.New("the Job is gone"))
		case err == nil:
			silent = 0
		default:
			if silent++; silent < patience {
				break
			}
			if _, p := askDocker(ctx); p != nil {
				return p
			}
			return engine.Fail("cluster_failed", err)
		}
		end := batchv1.JobConditionType("")
		if job != nil {
			end = ended(job)
		}
		if name, text := k.samplesLog(ctx); name != "" {
			if name != pod { // a second attempt starts its log again
				pod, told, tale = name, 0, &story{r: r}
			}
			lines := strings.Split(text, "\n") // the last one may be half written
			for ; told < len(lines)-1; told++ {
				r.Log(lines[told])
				tale.hear(lines[told])
			}
			if end == batchv1.JobFailed {
				code := "samples_failed"
				if strings.Contains(text, "sign-in failed") {
					code = "samples_sign_in"
				}
				return engine.Fail(code, errors.New(strings.Join(lines[max(0, len(lines)-12):], "\n")))
			}
		}
		switch end {
		case batchv1.JobComplete:
			return nil
		case batchv1.JobFailed:
			return engine.Fail("samples_failed", nil)
		}
		if p := k.stuck(ctx, depsNS, "app="+samplesJob); p != nil {
			return p
		}
		if err := pause(ctx, time.Second); err != nil {
			return err
		}
	}
}

// samplesLog reads what the newest attempt has written so far.
func (k *clients) samplesLog(ctx context.Context) (pod, text string) {
	pods, err := k.CoreV1().Pods(depsNS).List(ctx, metav1.ListOptions{LabelSelector: "app=" + samplesJob})
	if err != nil || len(pods.Items) == 0 {
		return "", ""
	}
	last := slices.MaxFunc(pods.Items, func(a, b corev1.Pod) int { return a.CreationTimestamp.Compare(b.CreationTimestamp.Time) })
	b, err := k.CoreV1().Pods(depsNS).GetLogs(last.Name, &corev1.PodLogOptions{}).DoRaw(ctx)
	if err != nil {
		return "", ""
	}
	return last.Name, string(b)
}

// story turns the log of the sample data into notes and counts. The image it comes from
// has the version of this installer, so the lines are known; one that is not is only a
// line of the log.
type story struct {
	r          *engine.Reporter
	flows, ran int64
}

var (
	rowsLine  = regexp.MustCompile(`(orders|CRM activities) ([\d,]+)/([\d,]+)`)
	thingLine = regexp.MustCompile(`\] (table imported|flow created|ran|FAILED): (.+?)(?: ← .*| — .*)?$`)
	tellings  = []struct{ in, key string }{
		{"generating the data", "note.samples_customers"},
		{"Generating orders", "note.samples_orders"},
		{"Generating the CRM", "note.samples_activities"},
		{"Generating the web shop", "note.samples_shop"},
		{"waiting for the tables", "note.samples_import"},
		{"view saved", "note.samples_pages"},
	}
)

func (s *story) hear(line string) {
	if f := rowsLine.FindStringSubmatch(line); f != nil {
		s.r.Progress(count(f[2]), count(f[3]), "rows")
		return
	}
	if f := thingLine.FindStringSubmatch(line); f != nil {
		switch f[1] {
		case "table imported":
			s.r.Note(engine.M("note.samples_table", "name", f[2]))
		case "flow created":
			s.flows++
		default:
			s.ran++
			s.r.Note(engine.M("note.samples_flow", "name", f[2]))
			if s.ran <= s.flows {
				s.r.Progress(s.ran, s.flows, "items")
			}
		}
		return
	}
	for _, t := range tellings {
		if strings.Contains(line, t.in) {
			s.r.Progress(0, 0, "") // the count before was of something else
			s.r.Note(engine.M(t.key))
			return
		}
	}
	if strings.Contains(line, "running the flows") && s.flows > 0 {
		s.r.Note(engine.M("note.samples_flows"))
		s.r.Progress(0, s.flows, "items")
	}
}

func count(s string) int64 {
	n, _ := strconv.ParseInt(strings.ReplaceAll(s, ",", ""), 10, 64)
	return n
}

// What the sample data of an installation is doing.
const (
	SamplesLoading = "loading"
	SamplesReady   = "ready"
	SamplesFailed  = "failed"
)

func samplesState(ctx context.Context, h Home) string {
	k, err := connect(h)
	if err != nil {
		return ""
	}
	job, err := k.samplesJob(ctx)
	switch {
	case err != nil || job == nil:
		return ""
	case ended(job) == batchv1.JobComplete:
		return SamplesReady
	case ended(job) == batchv1.JobFailed:
		return SamplesFailed
	}
	return SamplesLoading
}
