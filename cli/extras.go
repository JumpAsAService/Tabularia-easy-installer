package cli

import (
	"cmp"
	"maps"
	"slices"
	"strings"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/JumpAsAService/Tabularia-easy-installer/engine"
	"github.com/JumpAsAService/Tabularia-easy-installer/install"
)

// slot is one thing the row of the components can stand on: a component, or one more of
// those there can be many of. The first is none of them: the answer as it is, from which one
// goes on.
type slot struct {
	c  install.Component
	at int // among its answers; as many as they are for one more
}

// slots are what can be filled in. What the installation has already, and cannot be asked
// again, is not offered.
func (f *form) slots() []slot {
	out := []slot{{}}
	for _, c := range install.Components {
		if f.adding && c.First {
			continue
		}
		if f.keeps(c.ID) { // it stays where it is; of one made here the memory can still change
			if f.stored.Where() != install.Here {
				continue
			}
			c.Fields = slices.DeleteFunc(slices.Clone(c.Fields), func(q install.Field) bool { return q.ID != "memory" })
		}
		n := len(f.extras[c.ID])
		for i := range n {
			out = append(out, slot{c, i})
		}
		if n == 0 || n < c.Many {
			out = append(out, slot{c, n})
		}
	}
	return out
}

// keeps: the installation has it, and only some of its answers can still change.
func (f *form) keeps(id string) bool { return f.adding && id == install.ClickHouse && f.has[id] }

// about is what a component is for, or what can be done with the one that is there.
func (f *form) about(id string) string {
	if f.keeps(id) {
		return f.w.T("extra." + id + ".there")
	}
	return f.w.T("extra." + id + ".about")
}

func (f *form) slotName(s slot) string {
	if s.c.ID == "" {
		return cmp.Or(f.chosenExtras(), f.w.T("ui.extras_none"))
	}
	name := f.w.T("extra." + s.c.ID)
	if a := f.answersOf(s); a != nil {
		if s.c.Many > 0 {
			name += " · " + a["name"]
		}
		return "✓ " + name
	}
	return name
}

func (f *form) answersOf(s slot) install.Answers {
	if s.at < len(f.extras[s.c.ID]) {
		return f.extras[s.c.ID][s.at]
	}
	return nil
}

// extrasAbout is what the chosen component is for, and which ones there will be.
func (f *form) extrasAbout(width int) string {
	about, all := []string{f.w.T("ui.extras_about")}, f.slots()
	for _, s := range all[1:] {
		about = append(about, f.about(s.c.ID))
	}
	return tallest(about, f.slot, width)
}

// chosenExtras lists the components asked for.
func (f *form) chosenExtras() string {
	var names []string
	for _, c := range install.Components {
		if n := len(f.extras[c.ID]); n > 0 {
			names = append(names, f.w.T("extra."+c.ID))
		}
	}
	return strings.Join(names, ", ")
}

// sheet asks the questions of one component, in the place of the form.
type sheet struct {
	slot
	f      *form
	a      install.Answers
	inputs map[string]*textinput.Model
	at     int
	tried  bool
}

func (f *form) open(s slot) tea.Cmd {
	sh := &sheet{slot: s, f: f, a: install.Answers{}, inputs: map[string]*textinput.Model{}}
	if f.keeps(s.c.ID) {
		for _, k := range []string{"where", "memory"} {
			sh.a[k] = f.stored[s.c.ID][0][k]
		}
	}
	maps.Copy(sh.a, f.answersOf(s))
	for _, q := range s.c.Fields {
		if sh.a[q.ID] == "" && f.answersOf(s) == nil {
			sh.a[q.ID] = q.Default
		}
		if q.Kind == "choice" || q.Kind == "yes" {
			continue
		}
		t := textinput.New()
		t.Prompt, t.Placeholder = "", q.Example
		t.SetWidth(44)
		t.SetValue(sh.a[q.ID])
		if q.Kind == "secret" {
			t.EchoMode, t.EchoCharacter = textinput.EchoPassword, '•'
		}
		dress(&t, f.p)
		sh.inputs[q.ID] = &t
	}
	f.sheet = sh
	return sh.focus(0)
}

// close takes the row back to the answer: from there one goes on.
func (f *form) close() { f.sheet, f.slot = nil, 0 }

// questions are those that make sense with the answers so far.
func (s *sheet) questions() []install.Field {
	return slices.DeleteFunc(slices.Clone(s.c.Fields), func(q install.Field) bool { return !q.Asked(s.a) })
}

func (s *sheet) focus(to int) tea.Cmd {
	qs := s.questions()
	for _, t := range s.inputs {
		t.Blur()
	}
	s.at = min(max(to, 0), len(qs)-1)
	if t := s.inputs[qs[s.at].ID]; t != nil {
		return t.Focus()
	}
	return nil
}

// asked are the answers of the form with these among them.
func (s *sheet) asked() install.Extras {
	x := install.Extras{}
	for id, list := range s.f.extras {
		x[id] = slices.Clone(list)
	}
	a := maps.Clone(s.a)
	if s.slot.at < len(x[s.c.ID]) {
		x[s.c.ID][s.slot.at] = a
	} else {
		x[s.c.ID] = append(x[s.c.ID], a)
	}
	return x.Clean()
}

// problems of this component alone, by field.
func (s *sheet) problems() map[string]*engine.Problem {
	x := s.asked()
	if s.f.adding { // what the installation has counts too
		for id := range s.f.has {
			if len(x[id]) == 0 {
				x[id] = s.f.stored[id]
			}
		}
	}
	out := map[string]*engine.Problem{}
	at := s.c.ID + "."
	if s.c.Many > 0 {
		at += string(rune('0'+s.slot.at)) + "."
	}
	for k, p := range x.Problems() {
		if f, ok := strings.CutPrefix(k, at); ok {
			out[f] = p
		} else if k == s.c.ID {
			out[s.c.Fields[0].ID] = p
		}
	}
	return out
}

func (s *sheet) key(msg tea.KeyPressMsg) tea.Cmd {
	qs := s.questions()
	q := qs[s.at]
	switch msg.String() {
	case "ctrl+c":
		s.f.over = true
		return tea.Quit
	case "esc":
		s.f.close()
		return nil
	case "ctrl+d":
		if s.slot.at < len(s.f.extras[s.c.ID]) {
			s.f.extras[s.c.ID] = slices.Delete(slices.Clone(s.f.extras[s.c.ID]), s.slot.at, s.slot.at+1)
			if len(s.f.extras[s.c.ID]) == 0 {
				delete(s.f.extras, s.c.ID)
			}
		}
		s.f.close()
		return s.f.look()
	case "tab", "down":
		return s.focus(s.at + 1)
	case "shift+tab", "up":
		return s.focus(s.at - 1)
	case "left", "right", "space":
		if all := choices(q); all != nil {
			step := 1
			if msg.String() == "left" {
				step = -1
			}
			if to := slices.Index(all, s.a[q.ID]) + step; to >= 0 && to < len(all) {
				s.a[q.ID] = all[to]
			}
			return nil
		}
	case "enter":
		if s.at < len(qs)-1 {
			return s.focus(s.at + 1)
		}
		s.tried = true
		if bad := s.problems(); len(bad) > 0 {
			return s.focus(max(0, slices.IndexFunc(qs, func(q install.Field) bool { return bad[q.ID] != nil })))
		}
		s.f.extras = s.asked()
		s.f.close()
		return s.f.look() // a server made here wants its own disk and memory
	}
	return s.typed(msg)
}

func (s *sheet) typed(msg tea.Msg) tea.Cmd {
	q := s.questions()[s.at]
	t := s.inputs[q.ID]
	if t == nil {
		return nil
	}
	var cmd tea.Cmd
	*t, cmd = t.Update(msg)
	s.a[q.ID] = t.Value()
	return cmd
}

func choices(q install.Field) []string {
	if q.Kind == "yes" {
		return []string{"true", "false"}
	}
	return q.Choices
}

// say is a text of the questions: some components say it their way.
func (s *sheet) say(key string) string {
	return cmp.Or(s.f.w.Maybe("extra."+s.c.ID+"."+key), s.f.w.Maybe("extra."+key))
}

func (s *sheet) view(width int) string {
	w, p := s.f.w, s.f.p
	var b strings.Builder
	b.WriteString("\n" + indent(header(p, w.T("extra."+s.c.ID)), 2) + "\n")
	b.WriteString(indent(ink(p.muted, wrap(s.f.about(s.c.ID), width-7)), 7) + "\n\n")
	qs, col := s.questions(), 0
	for _, q := range qs {
		col = max(col, min(30, lipgloss.Width(s.say(q.ID))))
	}
	var bad map[string]*engine.Problem
	if s.tried {
		bad = s.problems()
	}
	room := width - col - 8
	for i, q := range qs {
		here := i == s.at
		label := cut(s.say(q.ID), col)
		mark, name := " ", ink(p.muted, pad(label, col))
		if here {
			mark, name = ink(p.accent, "▌"), bold(pad(label, col))
		}
		value := ""
		if all := choices(q); all != nil {
			names := []string{w.T("cli.yes"), w.T("cli.no")}
			if q.Kind == "choice" {
				names = nil
				for _, c := range all {
					names = append(names, s.say(q.ID+"."+c))
				}
			}
			value = s.f.choice(names, max(0, slices.Index(all, s.a[q.ID])), here, room)
		} else {
			s.inputs[q.ID].SetWidth(max(12, min(44, room-1)))
			value = s.inputs[q.ID].View()
		}
		b.WriteString("  " + mark + " " + name + "  " + value + "\n")
		under := ""
		switch {
		case bad[q.ID] != nil:
			pr := *bad[q.ID]
			if pr.Code == "extra_missing" {
				pr.Args = map[string]any{"name": s.say(q.ID)}
			}
			title, fix := w.Problem(&pr)
			under = ink(p.bad, wrap(title+". "+fix, room))
		case here && q.Kind == "choice":
			under = ink(p.muted, wrap(s.say(q.ID+"."+s.a[q.ID]+".about"), room))
			if s.a[q.ID] == install.Here && (s.c.ID == install.ClickHouse || s.c.ID == install.Servers) { // before it is chosen
				title, fix := w.Problem(engine.Fail("clickhouse_here", nil))
				under += "\n" + ink(p.warn, wrap(markWarn+" "+title, room)) + "\n" + ink(p.muted, wrap(fix, room))
			}
		case here:
			hint := cmp.Or(s.say(q.ID+"."+s.a["where"]+".about"), s.say(q.ID+".about"))
			if q.Optional && hint == "" {
				hint = w.T("ui.extras_optional")
			}
			under = ink(p.muted, wrap(hint, room))
		}
		b.WriteString(strings.TrimRight(indent(under, col+6), " ") + "\n")
	}
	b.WriteString("\n" + indent(ink(p.muted, wrap(w.T("cli.keys_extra"), width-4)), 2) + "\n")
	return b.String()
}
