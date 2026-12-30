package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/JumpAsAService/Tabularia-easy-installer/engine"
	"github.com/JumpAsAService/Tabularia-easy-installer/i18n"
	"github.com/JumpAsAService/Tabularia-easy-installer/install"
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
	// in 80 columns the words are whole
	it, run := i18n.Load("it"), middle()
	for note, want := range map[string]string{"note.image": "arrivano i programmi", "note.node_image": "circa 400 MB", install.NoteQuiet: "controlla la connessione"} {
		run.take(engine.Event{Kind: engine.Note, Step: "images", Msg: msg(note)})
		for _, now := range []time.Time{t0, t0.Add(20 * time.Second)} { // with no guess yet of the time, and with one
			if note != install.NoteQuiet && now != t0 {
				want = "100 di 400 MB  ancora circa 1 min"
			}
			if out := ansi.Strip(run.draw(colours(true), it, 78, 0, now)); !strings.Contains(out, want) || strings.Contains(out, "…") {
				t.Errorf("%s:\n%s", note, out)
			}
		}
	}
	plain := ansi.Strip(middle().draw(colours(true), i18n.Load("en"), 100, 0, t0.Add(20*time.Second)))
	for _, want := range []string{"100 of 400 MB", "about 1 min left", "├──", "31s", markFailed} {
		if !strings.Contains(plain, want) {
			t.Errorf("%q is not there:\n%s", want, plain)
		}
	}
}

// A command cut in two cannot be copied.
func TestAHyphenDoesNotBreak(t *testing.T) {
	if got := wrap("Per continuare, scrivi /opt/tabularia-installer install", 32); got != "Per continuare, scrivi\n/opt/tabularia-installer install" {
		t.Errorf("%q", got)
	}
}

// Nor can one with its last word on the next line.
func TestACommandStaysOnItsLine(t *testing.T) {
	if got := wrap("Installalo come dice docs.docker.com, poi avvialo: sudo systemctl enable --now docker. Poi torna qui.", 76); got != "Installalo come dice docs.docker.com, poi avvialo:\nsudo systemctl enable --now docker. Poi torna qui." {
		t.Errorf("%q", got)
	}
}

func TestTheHelpFits(t *testing.T) {
	for _, lang := range i18n.Languages {
		_, out := main(t, "help", "--lang", lang) // no terminal: 80 columns
		for _, l := range strings.Split(out, "\n") {
			if lipgloss.Width(l) > 80 {
				t.Errorf("a line of %d: %s", lipgloss.Width(l), l)
			}
		}
	}
}

// All of the form is in sight in the 24 rows a terminal opens with, also in Italian and with
// something to say about this computer.
func TestTheFormFitsALowTerminal(t *testing.T) {
	f := newForm(t.Context(), i18n.Load("it"), install.Options{Name: "form-test", Port: 18080}, install.Home(t.TempDir()))
	f.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	f.Update(checkedMsg{{ID: "docker", Level: install.Fine, Found: engine.M("found.docker", "version", "1")},
		{ID: "memory", Level: install.Warning, Found: engine.M("found.memory", "bytes", int64(5<<30)), Problem: engine.Fail("little_memory", nil, "want", int64(8<<30))},
		{ID: "network", Level: install.Warning, Found: engine.M("found.network_none"), Problem: engine.Fail("no_network", nil)}})
	for range f.rows {
		v := ansi.Strip(f.View().Content)
		if n := lipgloss.Height(v); n > 24 {
			t.Errorf("%d rows at field %d:\n%s", n, f.at, v)
		}
		if f.at == fLang && !strings.Contains(v, "sottodomini") {
			t.Errorf("what to do about the network is not said:\n%s", v)
		}
		if f.at == fPort && !strings.Contains(v, "http://localhost:18080") {
			t.Errorf("the address is cut:\n%s", v)
		}
		f.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	}
	f.Update(tea.WindowSizeMsg{Width: 80, Height: 50})
	if v := f.View().Content; !strings.Contains(ansi.Strip(v), f.w.T("ui.setup_title")) || lipgloss.Height(v) < 25 {
		t.Errorf("with room for it, it is still small:\n%s", v)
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
	if f.at != fSamples || f.options().Samples != "small" {
		t.Fatalf("field %d, samples %q: who does not choose finds something to look at", f.at, f.options().Samples)
	}
	f.Update(tea.KeyPressMsg{Code: tea.KeyLeft})
	f.Update(tea.KeyPressMsg{Code: tea.KeyLeft}) // nothing before the first
	if f.options().Samples != install.NoSamples {
		t.Fatalf("samples %q: they can be left out", f.options().Samples)
	}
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
			if s := sizes[f.size]; !strings.HasSuffix(strings.Split(v, " Optional components")[0], " GB more disk") || lipgloss.Height(f.View().Content) != height {
				t.Errorf("%q at %d columns:\n%s", s.ID, width, f.View().Content)
			}
		}
	}
	f.width = 80
	press(f, "enter")
	if v := ansi.Strip(f.View().Content); f.at != fExtras || len(f.options().Extras) != 0 || !strings.Contains(v, "‹ none ›") {
		t.Fatalf("field %d, components %v: none is what one gets without choosing\n%s", f.at, f.options().Extras, v)
	}
	if press(f, "enter"); f.at != fGo || f.sheet != nil {
		t.Fatalf("field %d: Enter goes on here too", f.at)
	}
	f.Update(tea.KeyPressMsg{Code: tea.KeyUp})
	f.Update(tea.KeyPressMsg{Code: tea.KeyRight})
	if v := ansi.Strip(f.View().Content); !strings.Contains(v, "Your own S3 storage") {
		t.Fatalf("the storage is not the first:\n%s", v)
	}
	if press(f, "enter", "enter"); f.sheet == nil {
		t.Fatal("chosen, it is not asked about")
	}
	f.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	if press(f, "enter"); f.at != fGo || len(f.options().Extras) != 0 {
		t.Fatalf("field %d, components %v: left, and it came back", f.at, f.options().Extras)
	}
	f.Update(tea.KeyPressMsg{Code: tea.KeyUp})
	f.Update(tea.KeyPressMsg{Code: tea.KeyRight})
	f.Update(tea.KeyPressMsg{Code: tea.KeyRight})
	press(f, "enter")
	if v := ansi.Strip(f.View().Content); f.sheet == nil || !strings.Contains(v, "The installer creates it") || !strings.Contains(v, "ClickHouse does better on another machine") {
		t.Fatalf("ClickHouse made here is not the first choice:\n%s", v)
	}
	f.Update(tea.KeyPressMsg{Code: tea.KeyRight})
	for range len(f.sheet.questions()) {
		press(f, "enter")
	}
	if v := ansi.Strip(f.View().Content); f.sheet == nil || !strings.Contains(v, "cannot see this storage") || strings.Contains(v, "does better on another") {
		t.Fatalf("a server elsewhere with the storage here:\n%s", v)
	}
	f.Update(tea.KeyPressMsg{Code: tea.KeyUp})
	for f.sheet.at > 0 {
		f.Update(tea.KeyPressMsg{Code: tea.KeyUp})
	}
	f.Update(tea.KeyPressMsg{Code: tea.KeyLeft})
	press(f, "enter", "enter") // where, and how much memory
	if v := ansi.Strip(f.View().Content); f.sheet != nil || f.options().Extras.Where() != install.Here || !strings.Contains(v, "‹ ClickHouse engine ›") {
		t.Fatalf("%v\n%s", f.options().Extras, v)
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
	for typed, want := range map[string]bool{"tabularia": true, " Tabularia ": true, "tabulari": false, "": false} {
		f := newForm(t.Context(), i18n.Load("en"), install.Options{}, "")
		m := &confirm{w: f.w, p: f.p, name: "tabularia", field: f.fields[fEmail]}
		m.field.Focus()
		m.field.SetValue(typed)
		m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
		if m.yes != want {
			t.Errorf("%q: %v", typed, m.yes)
		}
		if v := ansi.Strip(m.View().Content); !m.over && (!strings.Contains(v, "not «tabularia»") || !strings.Contains(v, "esc to keep")) {
			t.Errorf("%q is not said to be wrong:\n%s", typed, v)
		}
	}
}

func TestAddingAsksOnlyForWhatIsMissing(t *testing.T) {
	has := install.Extras{install.ClickHouse: {{"where": install.Here, "memory": "4"}}}
	f := newForm(t.Context(), i18n.Load("en"), install.Options{Name: "form-test", Port: 18080}, install.Home(t.TempDir())).add(has)
	for _, s := range f.slots() {
		if s.c.ID == install.Storage {
			t.Errorf("%s is offered to an installation that has it", s.c.ID)
		}
	}
	// of the ClickHouse that is there the memory can change, and nothing else
	if press(f, "enter"); f.sheet == nil || len(f.sheet.questions()) != 1 || f.sheet.a["memory"] != "4" {
		t.Fatalf("%s", ansi.Strip(f.View().Content))
	}
	press(f, "backspace", "9", "enter")
	if a := f.options().Extras[install.ClickHouse]; f.sheet != nil || len(a) != 1 || a[0]["memory"] != "9" || a[0]["where"] != install.Here {
		t.Fatalf("%v\n%s", a, ansi.Strip(f.View().Content))
	}
	f = newForm(t.Context(), i18n.Load("en"), install.Options{Name: "form-test", Port: 18080}, install.Home(t.TempDir())).add(install.Extras{install.ClickHouse: {{"where": install.Elsewhere}}})
	if f.slots()[1].c.ID == install.ClickHouse {
		t.Error("a server of the person's can be changed from here")
	}
	press(f, "enter", "n", "i", "g", "h", "t", "enter", "enter", "enter") // the first is one more server
	if x := f.options().Extras; f.sheet != nil || len(x[install.Servers]) != 1 || x[install.Servers][0]["name"] != "night" {
		t.Fatalf("%v\n%s", x, ansi.Strip(f.View().Content))
	}
	for _, width := range []int{48, 80} {
		f.width = width
		for _, s := range f.slots()[1:] {
			f.open(s)
			f.sheet.tried = true
			for _, l := range strings.Split(f.View().Content, "\n") {
				if lipgloss.Width(l) > width {
					t.Errorf("%d columns, a line of %d: %s", width, lipgloss.Width(l), ansi.Strip(l))
				}
			}
			f.sheet = nil
		}
	}
}

// «add» takes its answers from the file too: it asked for the file it had been given.
func TestAddReadsTheFile(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("TABULARIA_INSTALLER_HOME", dir)
	file := filepath.Join(dir, "components.yaml")
	os.WriteFile(file, []byte("ai: {kind: anthropic}\n"), 0o600) // the key is missing: it stops there, before Docker
	os.MkdirAll(filepath.Join(dir, "there"), 0o700)
	os.WriteFile(filepath.Join(dir, "there", "state.json"), []byte(`{"name":"there","port":8099,"email":"ada@example.com","nodeId":"x"}`), 0o600)
	args := []string{"add", "--name", "there", "--yes", "--lang", "en"}
	if code := Main(args); code != 2 {
		t.Errorf("with nothing to add: %d", code)
	}
	if code := Main(append(args, "--components", file)); code != 1 {
		t.Errorf("with a file that misses an answer: %d", code)
	}
}

// The form proposes the size that suits the computer, until the person moves from it.
func TestTheFormTakesTheSizeAdvised(t *testing.T) {
	said := func(size string) checkedMsg {
		return checkedMsg{{ID: "samples", Level: install.Fine, Found: engine.M("found.samples", "size", size), Size: size}}
	}
	f := newForm(t.Context(), i18n.Load("en"), install.Options{Name: "form-test", Port: 18080}, "")
	f.Update(said("robust"))
	if got := f.options().Samples; got != "robust" {
		t.Errorf("%s, not the one advised", got)
	}
	f.at = fSamples
	if s := strings.Join(strings.Fields(ansi.Strip(f.draw(120))), " "); !strings.Contains(s, "advised for this computer") || !strings.Contains(s, "sample data advised: «Robust»") {
		t.Errorf("it does not say so:\n%s", s)
	}
	f.Update(tea.KeyPressMsg{Code: tea.KeyLeft})
	f.Update(said("robust"))
	if got := f.options().Samples; got != "medium" {
		t.Errorf("%s, not the one chosen", got)
	}
	if s := strings.Join(strings.Fields(ansi.Strip(f.draw(120))), " "); !strings.Contains(s, "for this computer we advise «Robust»") {
		t.Errorf("it does not say which one:\n%s", s)
	}
	f = newForm(t.Context(), i18n.Load("en"), install.Options{Name: "form-test", Port: 18080, Samples: "small"}, "")
	if f.Update(said("robust")); f.options().Samples != "small" {
		t.Error("the size asked for was changed")
	}
}
