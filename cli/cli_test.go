package cli

import (
	"bytes"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/JumpAsAService/tabularia-installer/engine"
	"github.com/JumpAsAService/tabularia-installer/i18n"
	"github.com/JumpAsAService/tabularia-installer/install"
)

var t0 = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

func msg(key string, kv ...any) *engine.Msg { m := engine.M(key, kv...); return &m }

// middle is a run seen while the images arrive.
func middle() *track {
	t := &track{}
	for _, e := range []engine.Event{
		{Kind: engine.Plan, Steps: []engine.StepInfo{{ID: "checks"}, {ID: "cluster", Needs: []string{"checks"}}, {ID: "images", Needs: []string{"cluster"}},
			{ID: "database", Needs: []string{"cluster"}}, {ID: "app", Needs: []string{"images", "database"}}}},
		{Kind: engine.Start, Step: "checks"}, {Kind: engine.Done, Step: "checks", Msg: msg("done.checks"), Millis: 400},
		{Kind: engine.Start, Step: "cluster"}, {Kind: engine.Done, Step: "cluster", Msg: msg("done.cluster", "name", "tabularia"), Millis: 31000},
		{Kind: engine.Start, Step: "images"}, {Kind: engine.Start, Step: "database"},
		{Kind: engine.Progress, Step: "images", Unit: "bytes", Total: 400e6},
		{Kind: engine.Progress, Step: "images", Unit: "bytes", Current: 100e6, Total: 400e6},
		{Kind: engine.Failed, Step: "database", Problem: engine.Fail("cluster_failed", nil)},
	} {
		e.At = t0
		t.take(e)
	}
	return t
}

func TestTheRailFitsEveryTerminal(t *testing.T) {
	for _, lang := range i18n.Languages {
		w := i18n.Load(lang)
		for _, width := range []int{40, 60, 80, 200} {
			out := middle().draw(colours(true), w, width-4, 7, t0.Add(20*time.Second))
			lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
			if len(lines) != 5 {
				t.Fatalf("%s, %d columns: %d lines\n%s", lang, width, len(lines), out)
			}
			for _, l := range lines {
				if n := lipgloss.Width(l); n > width-2 {
					t.Errorf("%s, %d columns: a line of %d\n%s", lang, width, n, ansi.Strip(l))
				}
			}
		}
	}
	plain := ansi.Strip(middle().draw(colours(true), i18n.Load("en"), 100, 0, t0.Add(20*time.Second)))
	for _, want := range []string{"100 of 400 MB", "about 1m left", "├──", "31s", markFailed} {
		if !strings.Contains(plain, want) {
			t.Errorf("%q is not there:\n%s", want, plain)
		}
	}
}

func TestLinesForALog(t *testing.T) {
	var b bytes.Buffer
	l := lines{a: &app{w: i18n.Load("en"), out: &b, plain: true}, last: map[string]int64{}}
	for i := range int64(101) {
		l.write(engine.Event{Kind: engine.Progress, Step: "images", Unit: "bytes", Current: i * 1e6, Total: 100e6})
	}
	l.write(engine.Event{Kind: engine.Done, Step: "images", Msg: msg("done.images", "n", 4), Millis: 65000})
	got := strings.Split(strings.TrimSpace(b.String()), "\n")
	if len(got) != 12 || !strings.HasPrefix(got[11], "✓ ") || !strings.HasSuffix(got[11], "1m 05s") {
		t.Errorf("%d lines:\n%s", len(got), b.String())
	}
}

// What is typed has the terminal's own colour: one fixed for a dark ground cannot be read
// on a light one.
func TestFieldsOnALightGround(t *testing.T) {
	f := newForm(t.Context(), i18n.Load("en"), install.Options{Name: "form-test", Port: 18080}, "")
	f.p = colours(false)
	f.dress()
	for _, l := range strings.Split(f.View().Content, "\n") {
		if strings.Contains(ansi.Strip(l), "18080") && !strings.Contains(l, "\x1b[m18080") {
			t.Errorf("the port has a colour of its own: %q", l)
		}
	}
}

func press(f *form, keys ...string) {
	for _, k := range keys {
		m := tea.KeyPressMsg{Text: k, Code: []rune(k)[0]}
		switch k {
		case "enter":
			m = tea.KeyPressMsg{Code: tea.KeyEnter}
		case "tab":
			m = tea.KeyPressMsg{Code: tea.KeyTab}
		}
		f.Update(m)
	}
}

func TestTheFormAsksAgainForWhatIsWrong(t *testing.T) {
	f := newForm(t.Context(), i18n.Load("en"), install.Options{Name: "form-test", Port: 18080}, install.Home(t.TempDir()))
	f.Init()
	f.Update(checkedMsg{{ID: "docker", Level: install.Fine, Found: engine.M("found.docker", "version", "1")}})
	if v := ansi.Strip(f.View().Content); f.at != fLang || !strings.Contains(v, "English   Italiano") {
		t.Fatalf("the language is not the first question:\n%s", v)
	}
	f.Update(tea.KeyPressMsg{Code: tea.KeyRight})
	if v := ansi.Strip(f.View().Content); f.options().Lang != "it" || !strings.Contains(v, "Dati di esempio") {
		t.Fatalf("it does not speak Italian:\n%s", v)
	}
	f.Update(tea.KeyPressMsg{Code: tea.KeyLeft})
	press(f, "enter", "a", "d", "a", "enter")
	if f.at != fEmail || !strings.Contains(ansi.Strip(f.View().Content), f.w.T("problem.bad_email.title")) {
		t.Fatal("a wrong address was let through")
	}
	press(f, "@", "x", ".", "i", "o", "enter", "enter", "enter")
	if f.at != fSamples || f.options().Samples != install.NoSamples {
		t.Fatalf("field %d, samples %q: none is what one gets without choosing", f.at, f.options().Samples)
	}
	f.Update(tea.KeyPressMsg{Code: tea.KeyLeft}) // nothing before the first
	f.Update(tea.KeyPressMsg{Code: tea.KeyRight})
	if v := ansi.Strip(f.View().Content); f.options().Samples != "small" || !strings.Contains(v, "30,000 orders and 60,000 contacts") {
		t.Fatalf("chose %q:\n%s", f.options().Samples, v)
	}
	for _, width := range []int{48, 80, 100} { // it says the disk in full, and the button does not move
		f.width = width
		height := lipgloss.Height(f.View().Content)
		for range sizes {
			f.Update(tea.KeyPressMsg{Code: tea.KeyRight})
			v := strings.Join(strings.Fields(ansi.Strip(f.View().Content)), " ")
			if s := sizes[f.size]; !strings.HasSuffix(strings.Split(v, " ClickHouse engine")[0], " GB more disk") || lipgloss.Height(f.View().Content) != height {
				t.Errorf("%q at %d columns:\n%s", s.ID, width, f.View().Content)
			}
		}
	}
	f.width = 80
	press(f, "enter")
	if f.at != fClickHouse || f.options().ClickHouse != install.NoClickHouse {
		t.Fatalf("field %d, ClickHouse %q: none is what one gets without choosing", f.at, f.options().ClickHouse)
	}
	f.Update(tea.KeyPressMsg{Code: tea.KeyRight})
	if v := ansi.Strip(f.View().Content); f.options().ClickHouse != install.ClickHouseHere || !strings.Contains(v, "nothing to fill in") {
		t.Fatalf("chose %q:\n%s", f.options().ClickHouse, v)
	}
	press(f, "enter")
	if f.at != fGo {
		t.Fatalf("stopped at field %d", f.at)
	}
	f.Update(checkedMsg{{ID: "network", Level: install.Blocked, Found: engine.M("found.network_none"), Problem: engine.Fail("no_network", nil)}})
	if press(f, "enter"); f.yes {
		t.Error("it began with a check that blocks")
	}
	f.Update(checkedMsg{})
	if press(f, "enter"); !f.yes || f.options().Email != "ada@x.io" {
		t.Errorf("%v %+v", f.yes, f.options().Email)
	}
	for _, l := range strings.Split(f.View().Content, "\n") {
		if lipgloss.Width(l) > 80 {
			t.Errorf("a line of %d", lipgloss.Width(l))
		}
	}
}

func TestTheUninstallWantsTheName(t *testing.T) {
	for typed, want := range map[string]bool{"tabularia": true, "tabulari": false, "": false} {
		f := newForm(t.Context(), i18n.Load("en"), install.Options{}, "")
		m := &confirm{w: f.w, p: f.p, name: "tabularia", field: f.fields[fEmail]}
		m.field.Focus()
		m.field.SetValue(typed)
		m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
		if m.yes != want {
			t.Errorf("%q: %v", typed, m.yes)
		}
	}
}
