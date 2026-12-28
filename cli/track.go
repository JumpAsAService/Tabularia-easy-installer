package cli

import (
	"slices"
	"strings"
	"time"

	"charm.land/lipgloss/v2"

	"github.com/JumpAsAService/Tabularia-easy-installer/engine"
	"github.com/JumpAsAService/Tabularia-easy-installer/install"
)

// lane is a step as the screen follows it.
type lane struct {
	engine.StepInfo
	kind    engine.Kind // the last thing that changed its state; "" is waiting
	msg     *engine.Msg
	problem *engine.Problem
	began   time.Time
	millis  int64
	cur     int64
	tot     int64
	unit    string
	shown   float64 // the bar on the screen, which runs after the real one
	first   int64   // bytes already there when the count began
	since   time.Time
}

// track is the state of a run, made of its events alone.
type track struct {
	lanes []*lane
	log   []string
	end   *engine.Event
	alone bool // the sample data arrives also without us
}

// onlySamples: Tabularia answers, and what is left goes on without us.
func (t *track) onlySamples() bool {
	return t.alone && t.at(install.StepOpen).kind == engine.Done && t.at(install.StepSamples).kind == engine.Start
}

func (t *track) at(id string) *lane {
	for _, l := range t.lanes {
		if l.ID == id {
			return l
		}
	}
	return &lane{}
}

func (t *track) take(e engine.Event) {
	l := t.at(e.Step)
	switch e.Kind {
	case engine.Plan:
		t.lanes = nil
		for _, s := range e.Steps {
			t.lanes = append(t.lanes, &lane{StepInfo: s})
		}
	case engine.Start:
		l.kind, l.began = e.Kind, e.At
	case engine.Note:
		l.msg = e.Msg
		t.alone = t.alone || e.Msg.Key == install.NoteAlone
	case engine.Progress:
		if l.unit != e.Unit || l.tot != e.Total {
			l.first, l.since = e.Current, e.At
		}
		l.cur, l.tot, l.unit = e.Current, e.Total, e.Unit
	case engine.Log:
		t.log = append(t.log, e.Line)
		if len(t.log) > 500 {
			t.log = t.log[100:]
		}
	case engine.Done:
		l.kind, l.msg, l.millis = e.Kind, e.Msg, e.Millis
	case engine.Failed, engine.Stopped:
		l.kind, l.problem, l.millis = e.Kind, e.Problem, e.Millis
	case engine.Finish:
		t.end = &e
	}
}

// left guesses the time from the speed seen so far, once it has seen enough of it.
func (l *lane) left(now time.Time) (time.Duration, bool) {
	spent, came := now.Sub(l.since), l.cur-l.first
	if l.unit != "bytes" || spent < 6*time.Second || came <= 0 || l.cur >= l.tot {
		return 0, false
	}
	return time.Duration(float64(l.tot-l.cur) / float64(came) * float64(spent)), true
}

// ease moves the bars towards where they really are.
func (t *track) ease() {
	for _, l := range t.lanes {
		if l.tot > 0 {
			l.shown += (float64(l.cur)/float64(l.tot) - l.shown) * 0.22
		}
	}
}

// part of the whole run that is done, for the bar some terminals draw on their own.
func (t *track) part() float64 {
	if len(t.lanes) == 0 {
		return 0
	}
	sum := 0.0
	for _, l := range t.lanes {
		switch {
		case l.kind == engine.Done:
			sum++
		case l.tot > 0:
			sum += l.shown
		}
	}
	return sum / float64(len(t.lanes))
}

// draw makes the rail: the steps one under the other, and side by side, as branches, the
// ones that go on together. The branch towards a step at work carries a light along it.
func (t *track) draw(p palette, w words, width, frame int, now time.Time) string {
	name := 0
	for _, l := range t.lanes {
		name = max(name, lipgloss.Width(w.T("step."+l.ID)))
	}
	var b strings.Builder
	for i, l := range t.lanes {
		branch := (i > 0 && slices.Equal(l.Needs, t.lanes[i-1].Needs) && len(l.Needs) > 0) ||
			(i+1 < len(t.lanes) && slices.Equal(l.Needs, t.lanes[i+1].Needs) && len(l.Needs) > 0)
		b.WriteString(p.rail(l, branch, frame))
		title := pad(w.T("step."+l.ID), name)
		switch l.kind {
		case "":
			title = ink(p.muted, title)
		case engine.Failed:
			title = strong(p.bad, title)
		default:
			title = bold(title)
		}
		side := 2
		if !branch {
			side += 3 // the texts of branches and trunk start in one column
		}
		b.WriteString(title + strings.Repeat(" ", side))
		used := 4 + name + 5
		b.WriteString(p.says(l, w, width-used-2, now))
		b.WriteByte('\n')
	}
	return b.String()
}

func (p palette) rail(l *lane, branch bool, frame int) string {
	mark := ink(p.faint, markWaiting)
	line := p.faint
	switch l.kind {
	case engine.Start:
		mark = ink(p.accent, spinner[frame/2%len(spinner)])
	case engine.Done:
		mark, line = ink(p.good, markDone), p.muted
	case engine.Failed:
		mark, line = ink(p.bad, markFailed), p.bad
	case engine.Stopped:
		mark = ink(p.muted, markStopped)
	}
	if !branch {
		return mark + " "
	}
	cells := []string{"├", "─", "─"}
	out := ""
	for i, s := range cells {
		if l.kind == engine.Start && frame/2%5 == i {
			out += ink(p.accent, s)
		} else {
			out += ink(line, s)
		}
	}
	return out + mark + " "
}

// says is what stands beside the name of a step.
func (p palette) says(l *lane, w words, width int, now time.Time) string {
	time := func(s string) string { return ink(p.muted, s) }
	switch l.kind {
	case engine.Done:
		text := cut(w.Msg(*l.msg), width-8)
		return pad(text, max(0, min(width-8, 46))) + "  " + time(took(millis(l.millis)))
	case engine.Failed:
		title, _ := w.Problem(l.problem)
		return ink(p.bad, cut(title, width))
	case engine.Stopped:
		title, _ := w.Problem(engine.Fail("stopped", nil))
		return ink(p.muted, title)
	case engine.Start:
		note := ""
		if l.msg != nil {
			note = w.Msg(*l.msg)
		}
		if l.tot == 0 {
			if spent := took(now.Sub(l.began)); spent != "" && now.Sub(l.began) > 3e9 {
				return pad(ink(p.muted, cut(note, width-8)), max(0, min(width-8, 46))) + "  " + time(spent)
			}
			return ink(p.muted, cut(note, width))
		}
		count := w.T("ui.of", "current", w.Count(l.cur), "total", w.Count(l.tot))
		if l.unit == "bytes" {
			count = w.T("ui.of", "current", int64(float64(l.cur)/1e6), "total", w.MB(l.tot))
		}
		tail := count
		if d, ok := l.left(now); ok {
			tail += "  " + w.T("cli.time_left", "time", about(d))
		} else if note != "" {
			tail += "  " + note
		}
		size := 28
		if width < 72 { // in the usual 80 columns the words need the room
			size = 12
		}
		switch room := width - size - 2; {
		case l.msg != nil && l.msg.Key == install.NoteQuiet:
			return ink(p.warn, cut(note, width))
		case lipgloss.Width(tail) <= room:
			return p.bar(size, l.shown) + "  " + ink(p.muted, tail)
		case lipgloss.Width(tail) <= width:
			return ink(p.muted, tail)
		case lipgloss.Width(count) <= room:
			return p.bar(size, l.shown) + "  " + ink(p.muted, count)
		}
		return ink(p.muted, cut(count, width))
	}
	return ""
}

func millis(n int64) time.Duration { return time.Duration(n) * time.Millisecond }
