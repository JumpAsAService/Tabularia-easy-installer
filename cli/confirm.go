package cli

import (
	"strings"

	tea "charm.land/bubbletea/v2"

	"charm.land/bubbles/v2/textinput"
)

// confirm asks to type a name: for what cannot be undone.
type confirm struct {
	w     words
	p     palette
	name  string
	text  string
	field textinput.Model
	width int
	wrong bool // it was not the name
	yes   bool
	over  bool
}

// named: Tabularia is written with its capital everywhere, and its installation without.
func (m *confirm) named() bool { return strings.EqualFold(strings.TrimSpace(m.field.Value()), m.name) }

func (m *confirm) Init() tea.Cmd { return tea.Batch(m.field.Focus(), tea.RequestBackgroundColor) }

func (m *confirm) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.BackgroundColorMsg:
		m.p = colours(msg.IsDark())
		dress(&m.field, m.p)
		return m, nil
	case tea.WindowSizeMsg:
		m.width = msg.Width
		return m, nil
	case tea.KeyPressMsg:
		switch msg.String() {
		case "ctrl+c", "esc":
			m.over = true
			return m, tea.Quit
		case "enter":
			if m.yes = m.named(); m.yes || m.field.Value() == "" {
				m.over = true
				return m, tea.Quit
			}
			m.wrong = true
			return m, nil
		}
		m.wrong = false
	}
	var cmd tea.Cmd
	m.field, cmd = m.field.Update(msg)
	return m, cmd
}

func (m *confirm) View() tea.View {
	width := m.width
	if width == 0 {
		width = 80
	}
	s := "\n" + indent(header(m.p, m.w.T("ui.uninstall")), 2) + "\n\n" + indent(wrap(m.text, width-7), 7) + "\n\n"
	value := m.field.View()
	if m.over {
		value = m.field.Value()
	}
	s += "       " + ink(m.p.warn, m.w.T("ui.uninstall_type", "name", m.name)) + "  " + value + "\n"
	switch {
	case m.over:
	case m.wrong:
		s += indent(ink(m.p.bad, wrap(m.w.T("cli.not_the_name", "name", m.name), width-7)), 7) + "\n"
	case m.named():
		s += "       " + ink(m.p.muted, m.w.T("cli.confirm_hint")+" · "+m.w.T("cli.keep_hint")) + "\n"
	default:
		s += "       " + ink(m.p.muted, m.w.T("cli.keep_hint")) + "\n"
	}
	return tea.NewView(s)
}

func sure(w words, name, bucket, save string) (bool, error) {
	t := textinput.New()
	t.Prompt = ""
	t.SetWidth(34)
	dress(&t, colours(true))
	m := &confirm{w: w, p: colours(true), name: name, text: w.T("ui.uninstall_sure"), field: t}
	if bucket != "" {
		m.text += " " + w.T("ui.uninstall_storage", "bucket", bucket)
	}
	m.text += "\n\n" + w.T("cli.save_with", "command", save)
	_, err := tea.NewProgram(m).Run()
	return m.yes, err
}
