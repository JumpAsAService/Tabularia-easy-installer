// Package engine runs an installation as what it is: a graph of steps. A step starts as
// soon as the ones it needs are done, so independent steps run at the same time. Every
// step first looks at what is already there, which is how an interrupted installation
// goes on from where it stopped: there is no journal to trust, only the real state.
//
// The engine knows nothing about terminals or browsers. It emits events; whoever draws
// them (the CLI, the GUI, a log) draws the same installation.
package engine

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode"
)

// Msg is a sentence of the catalog (i18n), by key: the engine never writes prose.
type Msg struct {
	Key  string         `json:"key"`
	Args map[string]any `json:"args,omitempty"`
}

// M builds a Msg from a key and name/value pairs.
func M(key string, kv ...any) Msg {
	m := Msg{Key: key}
	for i := 0; i+1 < len(kv); i += 2 {
		if m.Args == nil {
			m.Args = map[string]any{}
		}
		v := kv[i+1]
		if s, ok := v.(string); ok {
			v = plain(s)
		}
		m.Args[fmt.Sprint(kv[i])] = v
	}
	return m
}

// plain is what a program, a server or a file said, without what a terminal would take for
// an order.
func plain(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return -1
		}
		return r
	}, painted.ReplaceAllString(s, ""))
}

var painted = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]`)

// Problem is a failure a person can act on. The catalog holds, for its code, what
// happened («problem.<code>.title») and what to do («problem.<code>.fix»). Detail is the
// raw text of the tool that failed, for whoever wants to read it.
type Problem struct {
	Code   string         `json:"code"`
	Args   map[string]any `json:"args,omitempty"`
	Detail string         `json:"detail,omitempty"`
	cause  error
}

func (p *Problem) Error() string {
	if p.Detail != "" {
		return p.Code + ": " + p.Detail
	}
	return p.Code
}

func (p *Problem) Unwrap() error { return p.cause }

// Fail makes a Problem out of an error (which may be nil) and name/value pairs.
func Fail(code string, cause error, kv ...any) *Problem {
	p := &Problem{Code: code, Args: M("", kv...).Args, cause: cause}
	if cause != nil {
		p.Detail = plain(cause.Error())
	}
	return p
}

// AsProblem finds the Problem in err, or wraps err in an "unexpected" one.
func AsProblem(err error) *Problem {
	var p *Problem
	if errors.As(err, &p) {
		return p
	}
	return Fail("unexpected", err)
}

// Kind says what an Event tells.
type Kind string

const (
	Plan     Kind = "plan"     // the steps about to run
	Start    Kind = "start"    // a step began
	Note     Kind = "note"     // what a step is doing now
	Progress Kind = "progress" // how far a step is, in units that were really counted
	Log      Kind = "log"      // a line of a tool, as the tool wrote it
	Done     Kind = "done"     // a step ended well
	Failed   Kind = "failed"   // a step stopped on a problem
	Stopped  Kind = "stopped"  // a step was interrupted: another failed, or the person asked
	Finish   Kind = "finish"   // the whole run ended (Problem says why, when it did not end well)
)

// StepInfo is a step as the plan shows it.
type StepInfo struct {
	ID       string   `json:"id"`
	Needs    []string `json:"needs,omitempty"`
	Optional bool     `json:"optional,omitempty"`
}

// Event is one thing that happened. Seq counts from 1 within a run.
type Event struct {
	Seq     int        `json:"seq"`
	At      time.Time  `json:"at"`
	Kind    Kind       `json:"kind"`
	Step    string     `json:"step,omitempty"`
	Msg     *Msg       `json:"msg,omitempty"`
	Line    string     `json:"line,omitempty"`
	Current int64      `json:"current,omitempty"`
	Total   int64      `json:"total,omitempty"`
	Unit    string     `json:"unit,omitempty"` // "bytes", "rows" or "items"
	Already bool       `json:"already,omitempty"`
	Millis  int64      `json:"millis,omitempty"` // how long the step (or the run) took
	Steps   []StepInfo `json:"steps,omitempty"`
	Without []string   `json:"without,omitempty"` // at the finish: the optional steps that failed
	Problem *Problem   `json:"problem,omitempty"`
}

// Reporter is how a running step speaks.
type Reporter struct {
	step string
	emit func(Event)
}

func (r *Reporter) Note(m Msg)      { r.emit(Event{Kind: Note, Step: r.step, Msg: &m}) }
func (r *Reporter) Log(line string) { r.emit(Event{Kind: Log, Step: r.step, Line: plain(line)}) }
func (r *Reporter) Progress(current, total int64, unit string) {
	r.emit(Event{Kind: Progress, Step: r.step, Current: current, Total: total, Unit: unit})
}

// NewReporter makes a Reporter outside a run, for the parts used on their own.
func NewReporter(step string, emit func(Event)) *Reporter { return &Reporter{step: step, emit: emit} }

// Step is one piece of the work.
type Step struct {
	ID    string
	Needs []string
	// Ready reports whether the step's result is already in place. Optional.
	Ready func(ctx context.Context) (Msg, bool)
	// Do does the work and says, in one sentence, what is there now. It must be safe to
	// run again after an interruption at any point.
	Do func(ctx context.Context, r *Reporter) (Msg, error)
	// Optional: the rest is worth having also without it. Its failure is told, and the run
	// goes on.
	Optional bool
}

// ErrStopped is the cause of a run that ended because its context was cancelled.
var ErrStopped = errors.New("stopped")

// Validate refuses a graph that could not run: an unknown need, a repeated ID, a cycle.
func Validate(steps []Step) error {
	at := map[string]Step{}
	for _, s := range steps {
		if _, twice := at[s.ID]; twice {
			return fmt.Errorf("step %q is there twice", s.ID)
		}
		at[s.ID] = s
	}
	state := map[string]int{} // 1 being visited, 2 fine
	var visit func(id string) error
	visit = func(id string) error {
		s, known := at[id]
		switch {
		case !known:
			return fmt.Errorf("unknown step %q", id)
		case state[id] == 1:
			return fmt.Errorf("step %q needs itself", id)
		case state[id] == 2:
			return nil
		}
		state[id] = 1
		for _, n := range s.Needs {
			if err := visit(n); err != nil {
				return err
			}
		}
		state[id] = 2
		return nil
	}
	for _, s := range steps {
		if err := visit(s.ID); err != nil {
			return err
		}
	}
	return nil
}

// Run does the steps and returns when nothing is running any more. sink gets the events
// one at a time, in order; it must not block for long. The first failure interrupts the
// steps in progress: what they did stays, and the next run finds it.
func Run(ctx context.Context, steps []Step, sink func(Event)) error {
	if err := Validate(steps); err != nil {
		return err
	}
	began := time.Now()
	var mu sync.Mutex
	seq := 0
	emit := func(e Event) {
		mu.Lock()
		defer mu.Unlock()
		seq++
		e.Seq, e.At = seq, time.Now()
		sink(e)
	}

	optional := map[string]bool{}
	var without []string
	plan := make([]StepInfo, len(steps))
	for i, s := range steps {
		plan[i] = StepInfo{ID: s.ID, Needs: s.Needs, Optional: s.Optional}
		optional[s.ID] = s.Optional
	}
	emit(Event{Kind: Plan, Steps: plan})

	inner, stopAll := context.WithCancel(ctx)
	defer stopAll()

	type result struct {
		id  string
		err error
	}
	results := make(chan result)
	finished := map[string]bool{}
	started := map[string]bool{}
	running := 0
	var first error

	launch := func() {
		if first != nil || inner.Err() != nil {
			return
		}
		for _, s := range steps {
			if started[s.ID] || !all(s.Needs, finished) {
				continue
			}
			started[s.ID] = true
			running++
			go func(s Step) { results <- result{s.ID, runStep(inner, s, emit)} }(s)
		}
	}
	for launch(); running > 0; launch() {
		r := <-results
		running--
		if r.err != nil && optional[r.id] && !errors.Is(r.err, ErrStopped) {
			without, r.err = append(without, r.id), nil
		}
		if r.err == nil {
			finished[r.id] = true
			continue
		}
		if first == nil && !errors.Is(r.err, ErrStopped) {
			first = r.err
			stopAll()
		}
	}

	end := Event{Kind: Finish, Millis: time.Since(began).Milliseconds(), Without: without}
	if first == nil && len(finished) < len(steps) {
		first = Fail("stopped", ErrStopped)
	}
	if first != nil {
		end.Problem = AsProblem(first)
	}
	emit(end)
	return first
}

func runStep(ctx context.Context, s Step, emit func(Event)) (err error) {
	began := time.Now()
	took := func() int64 { return time.Since(began).Milliseconds() }
	// a step that panics is a failed step, not a dead installer with a cluster half made
	defer func() {
		if p := recover(); p != nil {
			err = Fail("unexpected", fmt.Errorf("%v", p))
			emit(Event{Kind: Failed, Step: s.ID, Millis: took(), Problem: AsProblem(err)})
		}
	}()
	emit(Event{Kind: Start, Step: s.ID})
	if s.Ready != nil {
		if m, ok := s.Ready(ctx); ok {
			emit(Event{Kind: Done, Step: s.ID, Msg: &m, Already: true, Millis: took()})
			return nil
		}
	}
	m, err := s.Do(ctx, &Reporter{step: s.ID, emit: emit})
	switch {
	case err == nil:
		emit(Event{Kind: Done, Step: s.ID, Msg: &m, Millis: took()})
		return nil
	case ctx.Err() != nil:
		// whatever the tool said, it said it because it was interrupted
		emit(Event{Kind: Stopped, Step: s.ID, Millis: took()})
		return ErrStopped
	}
	emit(Event{Kind: Failed, Step: s.ID, Millis: took(), Problem: AsProblem(err)})
	return err
}

func all(ids []string, done map[string]bool) bool {
	for _, id := range ids {
		if !done[id] {
			return false
		}
	}
	return true
}
