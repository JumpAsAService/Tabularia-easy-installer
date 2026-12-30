package cli

import (
	"cmp"
	"context"
	"slices"
	"strconv"
	"strings"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/JumpAsAService/Tabularia-easy-installer/engine"
	"github.com/JumpAsAService/Tabularia-easy-installer/i18n"
	"github.com/JumpAsAService/Tabularia-easy-installer/install"
)

type checkedMsg []install.Check

const (
	fEmail = iota
	fPassword
	fPort
	fSamples
	fExtras
	fGo
	fLang // the first on the screen: after the last question the round starts again from here
)

// form looks at the computer and asks the questions, on one screen.
type form struct {
	w       words
	p       palette
	ctx     context.Context
	home    install.Home
	opts    install.Options
	fields  [fSamples]textinput.Model // the answers that are typed
	touched [fSamples]bool
	size    int  // of the sample data, in sizes
	picked  bool // that size was chosen: until then it is the one advised
	best    string
	rows    []int // what is asked, in the order of the screen
	extras  install.Extras
	slot    int // what the row of the components stands on, in slots
	sheet   *sheet
	adding  bool            // to an installation that is there: only the components
	has     map[string]bool // what it has already
	stored  install.Extras
	at      int
	checks  []install.Check
	looking bool
	frame   int
	width   int
	height  int
	tight   bool // the terminal is low: what can be done without is left out
	yes     bool
	over    bool
}

func newForm(ctx context.Context, w words, o install.Options, h install.Home) *form {
	f := &form{w: w, p: colours(true), ctx: ctx, home: h, opts: o, looking: true, at: fLang, extras: o.Extras, rows: []int{fLang, fEmail, fPassword, fPort, fSamples, fExtras, fGo}}
	if f.extras == nil {
		f.extras = install.Extras{}
	}
	for i := range f.fields {
		t := textinput.New()
		t.Prompt = ""
		t.SetWidth(36)
		f.fields[i] = t
	}
	f.fields[fEmail].SetValue(o.Email)
	f.fields[fEmail].Placeholder = "ada@example.com"
	f.fields[fPassword].SetValue(o.Password)
	f.fields[fPassword].EchoMode = textinput.EchoPassword
	f.fields[fPassword].EchoCharacter = '•'
	f.speak(w.Lang)
	f.fields[fPort].SetValue(strconv.Itoa(o.Port))
	f.fields[fPort].CharLimit = 5
	// some, unless something else is said: who looks at Tabularia needs something to see
	f.picked = o.Samples != ""
	f.size = max(0, slices.IndexFunc(sizes, func(s install.Size) bool { return s.ID == cmp.Or(o.Samples, install.Sizes[0].ID) }))
	f.dress()
	return f
}

// speak changes the language of the form, and of what comes after it.
func (f *form) speak(lang string) {
	f.w = i18n.Load(lang)
	f.opts.Lang = f.w.Lang
	f.fields[fPassword].Placeholder = f.w.T("ui.password_made")
}

// sizes of the sample data, with none first.
var sizes = append([]install.Size{{ID: install.NoSamples}}, install.Sizes...)

// add asks only for components, for an installation that has these already.
func (f *form) add(stored install.Extras) *form {
	f.picked = true
	f.adding, f.stored, f.has = true, stored, map[string]bool{}
	for id, list := range stored {
		f.has[id] = len(list) > 0
	}
	f.extras, f.rows, f.at, f.slot = install.Extras{}, []int{fExtras, fPassword, fGo}, fExtras, 1
	f.fields[fPassword].Placeholder = ""
	return f
}

func (f *form) dress() {
	for i := range f.fields {
		dress(&f.fields[i], f.p)
	}
}

// dress makes a field readable on this ground: the text has the terminal's own colour.
func dress(t *textinput.Model, p palette) {
	s := t.Styles()
	s.Focused.Text, s.Focused.Placeholder = lipgloss.NewStyle(), lipgloss.NewStyle().Foreground(p.muted)
	s.Blurred.Text, s.Blurred.Placeholder = s.Focused.Text, s.Focused.Placeholder
	t.SetStyles(s)
}

func (f *form) look() tea.Cmd {
	f.looking = true
	o := f.options()
	if !f.picked {
		o.Samples = install.AdvisedSamples
	}
	return func() tea.Msg { return checkedMsg(install.Checks(f.ctx, o, f.home)) }
}

func (f *form) Init() tea.Cmd {
	return tea.Batch(f.look(), frame(), tea.RequestBackgroundColor)
}

func (f *form) options() install.Options {
	o := f.opts
	o.Email = strings.TrimSpace(f.fields[fEmail].Value())
	o.Password = f.fields[fPassword].Value()
	o.Port, _ = strconv.Atoi(f.fields[fPort].Value())
	o.Samples = sizes[f.size].ID
	o.Extras = f.extras
	return o
}

// advised takes from the checks the size of the sample data that suits this computer.
func (f *form) advised() {
	for _, c := range f.checks {
		if i := slices.IndexFunc(sizes, func(s install.Size) bool { return s.ID == c.Size }); i >= 0 {
			if f.best = c.Size; !f.picked {
				f.size = i
			}
		}
	}
}

func (f *form) problem(i int) *engine.Problem {
	if f.adding { // the password of now, whatever it is
		return nil
	}
	return f.options().Validate()[[]string{"email", "password", "port"}[i]]
}

func (f *form) blocked() bool {
	for _, c := range f.checks {
		if c.Level == install.Blocked {
			return true
		}
	}
	return false
}

func (f *form) move(to int) tea.Cmd {
	var cmds []tea.Cmd
	if f.at < fSamples {
		f.fields[f.at].Blur()
		f.touched[f.at] = true
		if f.at == fPort && f.problem(fPort) == nil {
			cmds = append(cmds, f.look())
		}
	}
	f.at = to
	if f.at < fSamples {
		cmds = append(cmds, f.fields[f.at].Focus())
	}
	return tea.Batch(cmds...)
}

// step goes to the row after, or before.
func (f *form) step(by int) tea.Cmd {
	n := len(f.rows)
	return f.move(f.rows[(slices.Index(f.rows, f.at)+by+n)%n])
}

func (f *form) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if k, ok := msg.(tea.KeyPressMsg); ok && f.sheet != nil {
		return f, f.sheet.key(k)
	}
	switch msg := msg.(type) {
	case tea.BackgroundColorMsg:
		f.p = colours(msg.IsDark())
		f.dress()
		return f, nil
	case tea.WindowSizeMsg:
		f.width, f.height, f.tight = msg.Width, msg.Height, false
		return f, nil
	case frameMsg:
		f.frame++
		return f, frame()
	case checkedMsg:
		f.looking, f.checks = false, msg
		f.advised()
		return f, nil
	case tea.KeyPressMsg:
		switch msg.String() {
		case "ctrl+c", "esc":
			f.over = true
			return f, tea.Quit
		case "tab", "down":
			return f, f.step(1)
		case "shift+tab", "up":
			return f, f.step(-1)
		case "ctrl+r":
			return f, f.look()
		case "left", "right", "space":
			step := 1
			if msg.String() == "left" {
				step = -1
			}
			if f.at == fLang {
				if to := slices.Index(i18n.Languages, f.w.Lang) + step; to >= 0 && to < len(i18n.Languages) {
					f.speak(i18n.Languages[to])
				}
				return f, nil
			}
			if f.at == fSamples {
				if to := f.size + step; to >= 0 && to < len(sizes) {
					f.size, f.picked = to, true
					return f, f.look() // each size wants its own disk and memory
				}
				return f, nil
			}
			if f.at == fExtras {
				f.slot = min(max(f.slot+step, 0), len(f.slots())-1)
				return f, nil
			}
		case "enter":
			if f.at == fExtras && f.slot > 0 {
				return f, f.open(f.slots()[f.slot])
			}
			if f.at != fGo {
				if f.at < fSamples && f.problem(f.at) != nil {
					f.touched[f.at] = true
					return f, nil
				}
				return f, f.step(1)
			}
			if f.adding && len(f.extras) == 0 {
				f.slot = 1
				return f, f.move(fExtras)
			}
			for i := range f.fields {
				if f.problem(i) != nil {
					f.touched[i] = true
					return f, f.move(i)
				}
			}
			if f.looking {
				return f, nil
			}
			if f.blocked() {
				return f, f.look()
			}
			f.yes, f.over = true, true
			return f, tea.Quit
		}
	}
	if f.sheet != nil {
		return f, f.sheet.typed(msg)
	}
	if f.at >= fSamples {
		return f, nil
	}
	var cmd tea.Cmd
	f.fields[f.at], cmd = f.fields[f.at].Update(msg)
	return f, cmd
}

func (f *form) View() tea.View {
	width := f.width
	if width == 0 {
		width = 80
	}
	if f.sheet != nil && !f.over {
		return tea.NewView(f.sheet.view(width))
	}
	s := f.draw(width)
	if !f.tight && f.height > 0 && lipgloss.Height(s) > f.height { // the top would go out of sight
		f.tight = true
		s = f.draw(width)
	}
	return tea.NewView(s)
}

func (f *form) draw(width int) string {
	w, p := f.w, f.p
	blank := "\n"
	if f.tight {
		blank = ""
	}
	var b strings.Builder
	title, tagline := w.T("ui.setup_title"), w.T("ui.tagline", "version", install.Version)
	if f.adding {
		title, tagline = w.T("ui.extras_adding"), w.T("ui.extras_about")
	}
	b.WriteString("\n" + indent(header(p, title), 2) + "\n")
	if !f.tight {
		b.WriteString(indent(ink(p.muted, wrap(tagline, width-7)), 7) + "\n")
	}
	b.WriteString("\n")
	b.WriteString(indent(checksText(w, p, f.checks, f.looking, f.tight && f.at != f.rows[0], f.frame, width-2), 2) + "\n\n")

	labels := []string{w.T("ui.email"), w.T("ui.password"), w.T("ui.port"), w.T("ui.samples"), w.T("ui.extras")}
	hints := []string{w.T("ui.email_hint"), w.T("ui.password_hint", "min", install.MinPassword), w.T("ui.port_hint", "url", install.URL(f.options().Port)), "", ""}
	if f.adding {
		hints[fPassword] = w.T("ui.extras_password")
	}
	col := 0
	for _, l := range append(labels, w.T("ui.language")) {
		col = max(col, lipgloss.Width(l))
	}
	row := func(i int, label, value string) {
		mark, name := " ", ink(p.muted, pad(label, col))
		if f.at == i && !f.over {
			mark, name = ink(p.accent, "▌"), bold(pad(label, col))
		}
		b.WriteString("  " + mark + " " + name + "  " + value + "\n")
	}
	if f.adding { // it has a language
	} else if f.over {
		row(fLang, w.T("ui.language"), w.T("ui.language_name"))
	} else {
		var names []string
		for _, l := range i18n.Languages {
			names = append(names, i18n.Load(l).T("ui.language_name"))
		}
		row(fLang, w.T("ui.language"), f.choice(names, slices.Index(i18n.Languages, w.Lang), f.at == fLang, width-col-8)+blank)
	}
	for _, i := range f.rows {
		if i >= len(labels) {
			continue
		}
		l := labels[i]
		here := f.at == i && !f.over
		value := ""
		switch {
		case f.over:
			value = f.settled(i)
		case i == fSamples:
			value = f.sizeRow(here, width-col-8)
		case i == fExtras:
			var names []string
			for _, s := range f.slots() {
				names = append(names, f.slotName(s))
			}
			value = f.choice(names, f.slot, here, width-col-8)
		default:
			value = f.fields[i].View()
		}
		row(i, l, value)
		switch {
		case f.over:
		case i < fSamples && f.touched[i] && f.problem(i) != nil:
			title, fix := w.Problem(f.problem(i))
			b.WriteString(indent(ink(p.bad, wrap(title+". "+fix, width-col-8)), col+6) + "\n")
		case here && i == fSamples:
			b.WriteString(ink(p.muted, indent(f.sizeAbout(width-col-8), col+6)) + "\n")
		case here && i == fExtras:
			b.WriteString(ink(p.muted, indent(f.extrasAbout(width-col-8), col+6)) + "\n")
		case here:
			b.WriteString(indent(ink(p.muted, wrap(hints[i], width-col-8)), col+6) + "\n")
		default:
			b.WriteString(blank)
		}
	}
	if f.over {
		return b.String()
	}
	label := w.T("ui.install")
	if f.adding {
		label = w.T("ui.extras_apply")
	}
	if f.blocked() {
		label = w.T("ui.recheck")
	}
	button := lipgloss.NewStyle().Padding(0, 3).Foreground(p.muted).Render(label)
	mark := "   "
	if f.at == fGo {
		button = lipgloss.NewStyle().Padding(0, 3).Bold(true).Background(p.accent).Foreground(c("#ffffff")).Render(label)
		mark = " " + ink(p.accent, "▌") + " "
	}
	b.WriteString("\n " + mark + strings.Repeat(" ", col+2) + button + "\n")
	keys := w.T("cli.keys_form")
	if f.at == fSamples || f.at == fLang || f.at == fExtras && f.slot == 0 {
		keys = w.T("cli.keys_choice")
	} else if f.at == fExtras {
		keys = w.T("cli.keys_extras")
	}
	b.WriteString("\n" + indent(ink(p.muted, wrap(keys, width-4)), 2) + "\n")
	return b.String()
}

func (f *form) sizeRow(here bool, width int) string {
	var names []string
	for _, s := range sizes {
		names = append(names, f.w.T("size."+s.ID))
	}
	return f.choice(names, f.size, here, width)
}

// choice draws the answers in a row; where there is no room for all, only the chosen one.
func (f *form) choice(names []string, chosen int, here bool, width int) string {
	var all []string
	for i, name := range names {
		switch {
		case i != chosen:
			name = ink(f.p.muted, name)
		case here:
			name = lipgloss.NewStyle().Bold(true).Underline(true).Foreground(f.p.accent).Render(name)
		default:
			name = bold(name)
		}
		all = append(all, name)
	}
	if row := strings.Join(all, "   "); lipgloss.Width(row) <= width {
		return row
	}
	return ink(f.p.muted, "‹ ") + cut(all[chosen], width-4) + ink(f.p.muted, " ›")
}

// sizeAbout says what the chosen size brings, on as many lines as the longest of them takes: the button
// below stays where it is while the choice changes.
func (f *form) sizeAbout(width int) string {
	var about []string
	for _, s := range sizes {
		text := f.w.T("size.none_about")
		if s.ID != install.NoSamples {
			text = f.w.T("ui.samples_size", "orders", f.w.Count(s.Orders), "activities", f.w.Count(s.Activities), "time", f.w.T("size."+s.ID+"_time"), "disk", s.Disk)
			if f.best == s.ID {
				text += " · " + f.w.T("ui.samples_best")
			} else if f.best != "" {
				text += " · " + f.w.T("ui.samples_better", "size", f.best)
			}
		}
		about = append(about, text)
	}
	return tallest(about, f.size, width)
}

// tallest wraps the chosen text and gives it as many lines as the longest one takes.
func tallest(texts []string, chosen, width int) string {
	lines := 0
	for _, t := range texts {
		lines = max(lines, lipgloss.Height(wrap(t, width)))
	}
	t := wrap(texts[chosen], width)
	return t + strings.Repeat("\n", lines-lipgloss.Height(t))
}

// settled is an answer as it stays written once the form is over.
func (f *form) settled(i int) string {
	if i == fSamples {
		return f.w.T("size." + sizes[f.size].ID)
	}
	if i == fExtras {
		return cmp.Or(f.chosenExtras(), ink(f.p.muted, f.w.T("ui.extras_none")))
	}
	v := f.fields[i].Value()
	if i == fPassword {
		if v == "" && f.adding {
			return ink(f.p.muted, f.w.T("ui.your_password"))
		}
		if v == "" {
			return ink(f.p.muted, f.w.T("ui.password_made"))
		}
		return strings.Repeat("•", 8) // not its length
	}
	return v
}

// checksText says what was found. In short, what only warns keeps to its title: what to do
// was read already.
func checksText(w words, p palette, checks []install.Check, looking, short bool, frame, width int) string {
	if looking && len(checks) == 0 {
		return ink(p.accent, spinner[frame/2%len(spinner)]) + " " + ink(p.muted, w.T("ui.checking"))
	}
	var fine, rest []string
	for _, c := range checks {
		if c.Level == install.Fine {
			fine = append(fine, strings.ReplaceAll(w.Msg(c.Found), " ", "\u00a0")) // a fact stays on one line
			continue
		}
		mark, col := markWarn, p.warn
		if c.Level == install.Blocked {
			mark, col = markFailed, p.bad
		}
		title, fix := w.Problem(c.Problem)
		found := ""
		if c.ID != "cluster" && c.ID != "port" && c.ID != "docker" && c.ID != "engine" { // the title has said it
			found = "  " + ink(p.muted, w.Msg(c.Found))
		}
		line := cut(ink(col, mark)+" "+strong(col, title)+found, width)
		if !short || c.Level == install.Blocked {
			line += "\n" + indent(wrap(fix, width-2), 2)
		}
		rest = append(rest, line)
	}
	var out []string
	if len(fine) > 0 {
		lead := ink(p.good, markDone)
		if looking {
			lead = ink(p.accent, spinner[frame/2%len(spinner)])
		}
		out = append(out, lead+" "+strings.TrimPrefix(indent(ink(p.muted, wrap(strings.Join(fine, "\u00a0· "), width-2)), 2), "  "))
	}
	return strings.Join(append(out, rest...), "\n")
}

func ask(ctx context.Context, w words, o install.Options, h install.Home) (install.Options, bool, error) {
	return newForm(ctx, w, o, h).run()
}

func (f *form) run() (install.Options, bool, error) {
	if _, err := tea.NewProgram(f).Run(); err != nil {
		return f.opts, false, err
	}
	return f.options(), f.yes, nil
}
