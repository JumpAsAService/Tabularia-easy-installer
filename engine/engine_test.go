package engine

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

func ok(context.Context, *Reporter) (Msg, error) { return M("x"), nil }

func collect(t *testing.T, ctx context.Context, steps []Step) (map[string]Event, []Event, error) {
	t.Helper()
	last, every := map[string]Event{}, []Event{}
	err := Run(ctx, steps, func(e Event) {
		every = append(every, e)
		if e.Step != "" {
			last[e.Step] = e
		}
	})
	return last, every, err
}

func TestIndependentStepsRunTogether(t *testing.T) {
	// each of the two waits for the other to have begun: in sequence they would never end
	a, b := make(chan struct{}), make(chan struct{})
	meet := func(mine, other chan struct{}) func(context.Context, *Reporter) (Msg, error) {
		return func(ctx context.Context, _ *Reporter) (Msg, error) {
			close(mine)
			select {
			case <-other:
				return M("x"), nil
			case <-ctx.Done():
				return Msg{}, ctx.Err()
			}
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	last, _, err := collect(t, ctx, []Step{
		{ID: "root", Do: ok},
		{ID: "a", Needs: []string{"root"}, Do: meet(a, b)},
		{ID: "b", Needs: []string{"root"}, Do: meet(b, a)},
		{ID: "end", Needs: []string{"a", "b"}, Do: ok},
	})
	if err != nil || last["end"].Kind != Done {
		t.Fatalf("err %v, end %v", err, last["end"].Kind)
	}
}

func TestAFailureStopsTheOthersAndWhatFollows(t *testing.T) {
	var after atomic.Bool
	running := make(chan struct{})
	last, every, err := collect(t, context.Background(), []Step{
		{ID: "slow", Do: func(ctx context.Context, _ *Reporter) (Msg, error) {
			close(running)
			<-ctx.Done()
			return Msg{}, errors.New("killed")
		}},
		{ID: "bad", Do: func(context.Context, *Reporter) (Msg, error) {
			<-running
			return Msg{}, Fail("port_taken", nil, "port", 8080)
		}},
		{ID: "after", Needs: []string{"bad"}, Do: func(context.Context, *Reporter) (Msg, error) {
			after.Store(true)
			return Msg{}, nil
		}},
	})
	if AsProblem(err).Code != "port_taken" {
		t.Fatalf("the first problem must win, got %v", err)
	}
	if last["slow"].Kind != Stopped || last["bad"].Kind != Failed || after.Load() {
		t.Fatalf("slow %v, bad %v, after ran: %v", last["slow"].Kind, last["bad"].Kind, after.Load())
	}
	end := every[len(every)-1]
	if end.Kind != Finish || end.Problem == nil || end.Problem.Code != "port_taken" {
		t.Fatalf("finish: %+v", end)
	}
}

func TestReadyStepsAreNotDoneAgain(t *testing.T) {
	last, _, err := collect(t, context.Background(), []Step{{
		ID:    "cluster",
		Ready: func(context.Context) (Msg, bool) { return M("there"), true },
		Do: func(context.Context, *Reporter) (Msg, error) {
			t.Error("done twice")
			return Msg{}, nil
		},
	}})
	if err != nil || !last["cluster"].Already {
		t.Fatalf("err %v, %+v", err, last["cluster"])
	}
}

func TestStoppingByHand(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	last, _, err := collect(t, ctx, []Step{
		{ID: "a", Do: func(ctx context.Context, _ *Reporter) (Msg, error) {
			cancel()
			<-ctx.Done()
			return Msg{}, ctx.Err()
		}},
		{ID: "b", Needs: []string{"a"}, Do: ok},
	})
	if !errors.Is(err, ErrStopped) || AsProblem(err).Code != "stopped" || last["a"].Kind != Stopped {
		t.Fatalf("err %v, a %v", err, last["a"].Kind)
	}
}

func TestAPanicIsAFailedStep(t *testing.T) {
	last, _, err := collect(t, context.Background(), []Step{{ID: "a", Do: func(context.Context, *Reporter) (Msg, error) { panic("boom") }}})
	if AsProblem(err).Code != "unexpected" || last["a"].Kind != Failed {
		t.Fatalf("err %v, a %v", err, last["a"].Kind)
	}
}

func TestGraphsThatCannotRun(t *testing.T) {
	for name, steps := range map[string][]Step{
		"cycle":   {{ID: "a", Needs: []string{"b"}, Do: ok}, {ID: "b", Needs: []string{"a"}, Do: ok}},
		"unknown": {{ID: "a", Needs: []string{"z"}, Do: ok}},
		"twice":   {{ID: "a", Do: ok}, {ID: "a", Do: ok}},
	} {
		if Validate(steps) == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// What others said is shown on a terminal, which must not take orders from it.
func TestWhatOthersSaidIsOnlyText(t *testing.T) {
	const said, want = "\x1b[31mno\x1b[0m\r\n\x1b]0;title\a\tè \x1b[2J\u009b1mup", "no\n]0;title\tè 1mup"
	var line string
	NewReporter("x", func(e Event) { line = e.Line }).Log(said)
	p := Fail("x", errors.New(said), "name", said, "n", 7)
	if p.Detail != want || p.Args["name"] != want || p.Args["n"] != 7 || line != want {
		t.Errorf("%q %q %q", p.Detail, p.Args, line)
	}
	if p.Unwrap().Error() != said {
		t.Error("the error itself stays as it was")
	}
}
