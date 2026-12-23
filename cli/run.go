package cli

import (
	"context"
	"errors"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/JumpAsAService/tabularia-installer/engine"
)

type (
	eventMsg engine.Event
	frameMsg time.Time
	overMsg  struct{ err error }
)

const perSecond = 20

func frame() tea.Cmd {
	return tea.Tick(time.Second/perSecond, func(t time.Time) tea.Msg { return frameMsg(t) })
}

// runner draws a run in the terminal, in place, and leaves it written there at the end.
type runner struct {
	w      words
	p      palette
	title  string
	track  track
	stop   context.CancelFunc
	width  int
	height int
	frame  int
	log    bool
	asking bool // «stop here?»
	going  bool // stopping
	over   bool
	began  time.Time
	err    error
}

func (m *runner) Init() tea.Cmd { return tea.Batch(frame(), tea.RequestBackgroundColor) }

func (m *runner) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.BackgroundColorMsg:
		m.p = colours(msg.IsDark())
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
	case eventMsg:
		m.track.take(engine.Event(msg))
	case overMsg:
		m.over, m.err = true, msg.err
		for _, l := range m.track.lanes { // the bars arrive before the program leaves
			if l.kind == engine.Done {
				l.shown = 1
			}
		}
		return m, tea.Quit
	case frameMsg:
		m.frame++
		m.track.ease()
		return m, frame()
	case tea.KeyPressMsg:
		return m, m.key(msg.String())
	}
	return m, nil
}

func (m *runner) key(k string) tea.Cmd {
	switch {
	case m.going:
	case m.asking && (k == "y" || k == "s" || k == "ctrl+c"):
		m.asking, m.going = false, true
		m.stop()
	case m.asking:
		m.asking = false
	case k == "q" || k == "ctrl+c" || k == "esc":
		m.asking = true
	case k == "l":
		m.log = !m.log
	}
	return nil
}

func (m *runner) View() tea.View {
	width := m.width
	if width == 0 {
		width = 80
	}
	var b strings.Builder
	b.WriteString("\n" + indent(header(m.p, m.title), 2) + "\n\n")
	now := time.Now()
	b.WriteString(indent(strings.TrimRight(m.track.draw(m.p, m.w, width-2, m.frame, now), "\n"), 2) + "\n")
	if m.log && !m.over {
		b.WriteString("\n")
		lines := m.track.log
		room := max(4, min(12, m.height-len(m.track.lanes)-9))
		if len(lines) > room {
			lines = lines[len(lines)-room:]
		}
		if len(lines) == 0 {
			lines = []string{m.w.T("ui.log_empty")}
		}
		for _, l := range lines {
			b.WriteString("  " + ink(m.p.muted, cut(l, width-4)) + "\n")
		}
	}
	if !m.over {
		foot := m.w.T("cli.keys_run")
		switch {
		case m.going:
			foot = m.w.T("ui.stopping") + "…"
		case m.asking:
			foot = m.w.T("cli.keys_stop_sure")
		case m.log:
			foot = m.w.T("cli.keys_run_log")
		}
		spent := took(now.Sub(m.began))
		style := m.p.muted
		if m.asking {
			style = m.p.warn
		}
		b.WriteString("\n  " + ink(style, cut(foot, width-12)) + "   " + ink(m.p.faint, spent) + "\n")
	}
	v := tea.NewView(b.String())
	if !m.over {
		v.ProgressBar = tea.NewProgressBar(tea.ProgressBarDefault, int(m.track.part()*100))
	}
	return v
}

// header is the mark and a title: loose fragments, the flow, the grid.
func header(p palette, title string) string {
	return ink(p.muted, "·˙") + ink(p.accent, "╱") + "▦ " + bold(title)
}

// watch runs the steps on the screen. It returns the run's error, and the ground of the
// terminal it found, for what is printed next.
func watch(ctx context.Context, w words, title string, steps []engine.Step) (palette, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	m := &runner{w: w, p: colours(true), title: title, stop: cancel, began: time.Now()}
	prog := tea.NewProgram(m, tea.WithoutSignalHandler())
	done := make(chan struct{})
	go func() {
		defer close(done)
		err := engine.Run(ctx, steps, func(e engine.Event) { prog.Send(eventMsg(e)) })
		prog.Send(overMsg{err})
	}()
	_, err := prog.Run()
	if err != nil && !m.over { // the terminal went away: the steps are not left on their own
		cancel()
		<-done
		return m.p, errors.Join(err, m.err)
	}
	<-done
	return m.p, m.err
}
