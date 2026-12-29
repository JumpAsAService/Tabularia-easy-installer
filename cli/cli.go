// Package cli is the installer in a terminal: the same engine as the GUI, drawn with
// characters. Without a terminal it writes plain lines, or JSON for another program.
package cli

import (
	"cmp"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/term"

	"github.com/JumpAsAService/Tabularia-easy-installer/engine"
	"github.com/JumpAsAService/Tabularia-easy-installer/gui"
	"github.com/JumpAsAService/Tabularia-easy-installer/i18n"
	"github.com/JumpAsAService/Tabularia-easy-installer/install"
	"github.com/JumpAsAService/Tabularia-easy-installer/licenses"
)

// Build is the version of the installer itself, set when it is built.
var Build = "dev"

const program = "tabularia-installer"

type app struct {
	w     words
	opts  install.Options
	home  install.Home
	lang  string // as somebody said it, or this computer; empty: nobody did
	yes   bool
	needs bool // what is missing on this computer may be installed
	plain bool
	json  bool
	quiet bool            // does not open the browser
	from  string          // the copy to install from
	usual string          // how long the run to come takes, when it is worth saying
	said  install.Options // what was given on the command line, before anything was filled in
	given string          // of it, the answers as they were written: an installation not begun remembers none
	out   io.Writer
}

// Main runs the command and gives the exit code: 0 fine, 1 a problem, 2 a wrong command.
func Main(args []string) int {
	// one interruption stops in good order, the second at once
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer cancel()
	context.AfterFunc(ctx, cancel)
	lipgloss.EnableLegacyWindowsANSI(os.Stdout) // the old console of Windows has the colours only if asked
	lipgloss.EnableLegacyWindowsANSI(os.Stderr)

	a := &app{out: os.Stdout}
	fs := flag.NewFlagSet(program, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	lang := fs.String("lang", "", "")
	fs.StringVar(&a.opts.Name, "name", install.DefaultName, "")
	fs.StringVar(&a.opts.Email, "email", "", "")
	fs.IntVar(&a.opts.Port, "port", 0, "")
	fs.StringVar(&a.opts.Samples, "samples", "", "")
	clickhouse, file := fs.String("clickhouse", "", ""), fs.String("components", "", "")
	memory := fs.String("clickhouse-memory", "", "")
	https, certificate := fs.String("https", "", ""), fs.String("certificate", "", "")
	key, address := fs.String("key", "", ""), fs.String("address", "", "")
	saveAs := fs.String("file", "", "")
	fs.StringVar(&a.from, "from", "", "")
	fs.BoolVar(&a.yes, "yes", false, "")
	fs.BoolVar(&a.needs, "accept-needs", false, "")
	fs.BoolVar(&a.plain, "plain", false, "")
	fs.BoolVar(&a.json, "json", false, "")
	fs.BoolVar(&a.quiet, "no-open", false, "")
	version, help := fs.Bool("version", false, ""), false
	fs.BoolVar(&help, "help", false, "") // named here, so that the options after it are read too
	fs.BoolVar(&help, "h", false, "")
	words, err := parse(fs, args)
	a.lang = cmp.Or(*lang, i18n.Detect())
	a.speak(a.lang)
	a.opts.Password = os.Getenv("TABULARIA_ADMIN_PASSWORD")
	a.said = a.opts
	fs.Visit(func(f *flag.Flag) {
		if slices.Contains([]string{"email", "port", "samples", "clickhouse", "clickhouse-memory"}, f.Name) {
			a.given += " --" + f.Name + " " + f.Value.String()
		} else if f.Name == "components" {
			a.given += ` --components "` + f.Value.String() + `"`
		}
	})
	if !term.IsTerminal(os.Stdout.Fd()) || !term.IsTerminal(os.Stdin.Fd()) || os.Getenv("TERM") == "dumb" {
		a.plain = true
	}
	command := ""
	if len(words) > 0 {
		command = words[0]
	}
	switch {
	case err != nil:
		fmt.Fprintln(os.Stderr, err)
		return 2
	case len(words) > 1: // «uninstall prova» must not remove another one
		fmt.Fprintln(os.Stderr, a.w.T("cli.one_word", "word", words[1]))
		return 2
	case *version:
		command = "version"
	case help:
		command = "help"
	case command != "share" && *https+*certificate+*key+*address != "": // they would seem to count
		fmt.Fprintln(os.Stderr, "--https: "+a.w.T("cli.opt_https"))
		return 2
	case command != "save" && *saveAs != "":
		fmt.Fprintln(os.Stderr, "--file: "+a.w.T("cli.opt_file"))
		return 2
	case command != "install" && a.from != "":
		fmt.Fprintln(os.Stderr, "--from: "+a.w.T("cli.opt_from"))
		return 2
	case a.from != "" && a.opts.Email+a.opts.Samples+*file+*clickhouse+*memory != "":
		fmt.Fprintln(os.Stderr, a.w.T("cli.from_alone"))
		return 2
	}
	if *file != "" {
		if a.opts.Extras, err = install.ReadExtras(*file); err != nil {
			return a.fail(err)
		}
	}
	if *memory != "" && *clickhouse != install.Here {
		fmt.Fprintln(os.Stderr, "--clickhouse-memory: "+a.w.T("cli.opt_memory"))
		return 2
	}
	switch *clickhouse {
	case "", "none":
	case install.Here: // the one there is nothing to say about
		if a.opts.Extras == nil {
			a.opts.Extras = install.Extras{}
		}
		a.opts.Extras[install.ClickHouse] = []install.Answers{{"where": install.Here, "memory": *memory}}
		a.opts.Extras = a.opts.Extras.Clean()
	default:
		return a.fail(engine.Fail("extra_choice", nil))
	}
	a.said.Extras = a.opts.Extras
	for _, f := range []string{"name", "samples"} {
		if p := a.opts.Validate()[f]; p != nil {
			return a.fail(p)
		}
	}
	if a.home, err = install.HomeOf(a.opts.Name); err != nil {
		return a.fail(err)
	}
	if a.opts = install.Remembered(a.opts, a.home); a.opts.Port == 0 {
		a.opts.Port = install.FreePort()
	}
	if st, err := a.home.State(); *lang == "" && err == nil && st != nil && st.Lang != "" {
		a.lang = st.Lang
		a.speak(a.lang)
	}

	if a.from != "" {
		a.given = "" // the port: copyUnkept says it
	}
	switch command {
	case "":
		return a.open(ctx)
	case "help":
		a.help()
	case "version":
		fmt.Fprintf(a.out, "%s %s\nTabularia %s\n", program, Build, install.Version)
	case "licenses":
		fmt.Fprint(a.out, licenses.Text)
	case "check":
		return a.check(ctx)
	case "install":
		return a.install(ctx)
	case "upgrade":
		return a.upgrade(ctx)
	case "add":
		return a.add(ctx)
	case "components":
		fmt.Fprint(a.out, install.Example(func(k string) string { return a.w.T(k) }))
	case "ui":
		return a.ui(ctx)
	case "save":
		return a.operate(ctx, a.w.T("ui.save"), install.SaveSteps(a.opts.Name, a.home, *saveAs), a.saved)
	case "status":
		return a.status(ctx)
	case "start":
		a.usual = a.w.T("ui.usual_start")
		return a.operate(ctx, a.w.T("ui.start"), install.StartSteps(a.opts.Name, a.home), func(p palette) { a.back(p, a.w.T("ui.running_now")) })
	case "stop":
		return a.operate(ctx, a.w.T("ui.stop"), install.StopSteps(a.opts.Name, a.home), func(p palette) {
			a.say("\n  %s\n\n%s\n\n    %s\n\n", bold(a.w.T("ui.asleep")), indent(a.stopped(), 4), ink(p.muted, a.w.T("cli.start_with", "command", a.command("start"))))
		})
	case "share":
		how, err := a.connection(*https, *certificate, *key, *address)
		if err != nil {
			code := a.fail(err)
			if engine.AsProblem(err).Code == "https_which" {
				a.say("  %s\n\n", a.w.T("cli.address_with"))
			}
			return code
		}
		was, _ := a.home.HTTPS()
		return a.operate(ctx, a.w.T("ui.share"), install.ShareSteps(a.opts.Name, a.home, how), func(p palette) {
			a.shared(p)
			if was != nil && how != nil && how.Kind == install.InClear {
				a.say("%s\n\n", indent(wrap(a.w.T("ui.https_back"), a.width()-6), 4))
			}
		})
	case "unshare":
		return a.operate(ctx, a.w.T("ui.share"), install.UnshareSteps(a.opts.Name, a.home), func(p palette) {
			st, _ := a.home.State()
			a.say("\n  %s %s\n\n    %s\n\n", ink(p.good, markDone), bold(a.w.T("ui.unshared")), link(p, install.URL(st.Port)))
		})
	case "uninstall":
		return a.uninstall(ctx)
	default:
		fmt.Fprintln(os.Stderr, a.w.T("cli.unknown_command", "name", command))
		a.help()
		return 2
	}
	return 0
}

// connection is how the colleagues' one was asked for. Nil: it was not, and stays as it is.
func (a *app) connection(kind, certificate, key, address string) (*install.HTTPS, error) {
	var said [2]string
	for i, file := range []string{certificate, key} {
		if file == "" {
			continue
		}
		b, err := os.ReadFile(file)
		if err != nil {
			return nil, engine.Fail("https_file", err, "file", file)
		}
		said[i] = string(b)
	}
	how, p := a.home.HTTPSOf(kind, said[0], said[1], address)
	if p != nil {
		return nil, p
	}
	return how, nil
}

// open is the program started with no command: a double click, or somebody who does not know
// the commands yet. It never asks which face they want.
func (a *app) open(ctx context.Context) int {
	if screen() {
		code := a.ui(ctx)
		if code != 0 && runtime.GOOS == "windows" { // the window would go away with what went wrong
			fmt.Fprintf(os.Stderr, "  %s", a.w.T("cli.press_enter"))
			fmt.Scanln()
		}
		return code
	}
	if a.plain || a.json { // nobody is there to answer
		a.help()
		return 0
	}
	if _, there := install.Settled(a.opts, a.home); there {
		return a.status(ctx)
	}
	return a.install(ctx)
}

// screen says whether a browser opened here is seen by who is asking: not from a terminal on
// a server.
func screen() bool {
	if os.Getenv("SSH_CONNECTION") != "" {
		return false
	}
	return runtime.GOOS == "windows" || runtime.GOOS == "darwin" || os.Getenv("DISPLAY") != "" || os.Getenv("WAYLAND_DISPLAY") != ""
}

// parse reads the options wherever they are, and gives the words among them.
func parse(fs *flag.FlagSet, args []string) (words []string, err error) {
	for {
		if err := fs.Parse(args); err != nil || fs.NArg() == 0 {
			return words, err
		}
		words, args = append(words, fs.Arg(0)), fs.Args()[1:]
	}
}

// say prints with the colours this terminal can show: none on a file or a pipe.
func (a *app) say(format string, args ...any) { lipgloss.Fprintf(a.out, format, args...) }

// self is what to write to call this program: its name, where the terminal finds it by that,
// or what was written this time. It is often a file in the folder of the downloads.
func self() string {
	if there, err := exec.LookPath(program); err == nil {
		me, _ := os.Executable()
		a, no := os.Stat(there)
		if b, err := os.Stat(me); no == nil && err == nil && os.SameFile(a, b) {
			return program
		}
	}
	return typed(os.Args[0], runtime.GOOS)
}

// typed is a path as the terminal takes it. The one Windows opens is PowerShell, which only
// repeats what is between quotes: & has it run.
func typed(path, system string) string {
	switch {
	case !strings.Contains(path, " "):
		return path
	case system == "windows":
		return `& "` + path + `"`
	}
	return `"` + path + `"`
}

func (a *app) command(c string) string {
	s := self() + " " + c
	if a.opts.Name != install.DefaultName {
		s += " --name " + a.opts.Name
	}
	return s
}

func (a *app) width() int {
	w, _, err := term.GetSize(os.Stdout.Fd())
	if err != nil || w <= 0 {
		return 80
	}
	return w
}

func (a *app) palette() palette {
	if a.plain {
		return colours(true) // the colours are taken away when it is printed
	}
	return colours(lipgloss.HasDarkBackground(os.Stdin, os.Stdout))
}

func (a *app) fail(err error) int {
	pr := engine.AsProblem(err)
	a.failed(a.palette(), pr)
	return 1
}

func (a *app) failed(p palette, pr *engine.Problem) {
	lipgloss.Fprintf(os.Stderr, "\n%s\n", indent(p.problem(a.w, pr, a.width()-2), 2))
	if pr.Detail != "" && pr.Code != "stopped" {
		lipgloss.Fprintf(os.Stderr, "\n%s\n", indent(ink(p.muted, shorten(wrap(pr.Detail, a.width()-4), 14)), 4))
	}
	fmt.Fprintln(os.Stderr)
}

// shorten keeps the first lines and the last ones, where a program says what stopped it:
// there can be hundreds, and what to do next must stay on the screen. --json and the page
// have them all.
func shorten(s string, lines int) string {
	l := strings.Split(s, "\n")
	if len(l) <= lines {
		return s
	}
	first, last := lines/3, lines-lines/3-1
	return strings.Join(l[:first], "\n") + fmt.Sprintf("\n… +%d\n", len(l)-first-last) + strings.Join(l[len(l)-last:], "\n")
}

func (a *app) help() {
	p, w := a.palette(), a.w
	a.say("\n%s\n%s\n", indent(header(p, program), 2), indent(ink(p.muted, wrap(w.T("ui.tagline", "version", install.Version), a.width()-7)), 7))
	list := func(title string, rows [][2]string) {
		a.say("\n  %s\n", bold(title))
		for _, r := range rows {
			a.say("    %s  %s\n", ink(p.accent, pad(r[0], 12)), strings.TrimSpace(indent(wrap(r[1], a.width()-20), 18)))
		}
	}
	list(w.T("cli.commands"), [][2]string{
		{"install", w.T("cli.help_install")}, {"ui", w.T("cli.help_ui")}, {"check", w.T("cli.help_check")},
		{"upgrade", w.T("cli.help_upgrade", "version", install.Version)}, {"add", w.T("cli.help_add")}, {"components", w.T("cli.help_components")},
		{"save", w.T("cli.help_save")}, {"status", w.T("cli.help_status")}, {"stop", w.T("cli.help_stop")}, {"start", w.T("cli.help_start")},
		{"share", w.T("cli.help_share")}, {"unshare", w.T("cli.help_unshare")},
		{"uninstall", w.T("cli.help_uninstall")}, {"version", w.T("cli.help_version")}, {"licenses", w.T("cli.help_licenses")},
	})
	list(w.T("cli.options"), [][2]string{
		{"--email", w.T("cli.opt_email")}, {"--port", w.T("cli.opt_port")}, {"--name", w.T("cli.opt_name")},
		{"--samples", w.T("cli.opt_samples")}, {"--clickhouse", w.T("cli.opt_clickhouse")}, {"--clickhouse-memory", w.T("cli.opt_memory")}, {"--components", w.T("cli.opt_components")},
		{"--from", w.T("cli.opt_from")}, {"--file", w.T("cli.opt_file")},
		{"--https", w.T("cli.opt_https")}, {"--certificate", w.T("cli.opt_certificate")}, {"--key", w.T("cli.opt_key")}, {"--address", w.T("cli.opt_address")},
		{"--yes", w.T("cli.opt_yes")}, {"--accept-needs", w.T("cli.opt_accept_needs")}, {"--no-open", w.T("cli.opt_no_open")}, {"--plain", w.T("cli.opt_plain")},
		{"--json", w.T("cli.opt_json")}, {"--lang", w.T("cli.opt_lang")},
	})
	a.say("\n%s\n", indent(ink(p.muted, wrap(w.T("cli.password_env"), a.width()-4)), 2))
	for _, s := range a.outside() {
		a.say("\n%s\n", indent(ink(p.muted, s), 2))
	}
	a.say("\n")
}

// outside is where to go for what this program does not do.
func (a *app) outside() []string {
	return []string{
		wrap(a.w.T("ui.company"), a.width()-6) + "\n" + install.GuidesURL,
		wrap(a.w.T("ui.help")+" "+a.w.T("ui.help_open")+". "+a.w.T("ui.help_public"), a.width()-6) + "\n" + install.HelpURL,
	}
}

func (a *app) check(ctx context.Context) int {
	o, _ := install.Settled(a.opts, a.home)
	o.Upgrade = install.Upgradable(a.home)
	checks := install.Checks(ctx, o, a.home)
	code := 0
	for _, c := range checks {
		if c.Level == install.Blocked {
			code = 1
		}
	}
	if a.json {
		json.NewEncoder(a.out).Encode(checks)
		return code
	}
	p := a.palette()
	a.say("\n%s\n\n%s\n\n", indent(header(p, a.w.T("ui.checks_title")), 2), indent(checksText(a.w, p, checks, false, false, 0, a.width()-2), 2))
	return code
}

// speak sets the language of what follows.
func (a *app) speak(lang string) {
	a.w = i18n.Load(lang)
	a.opts.Lang = a.w.Lang
}

// fromCopy installs from a copy, which has the answers in it.
func (a *app) fromCopy(ctx context.Context) int {
	read := func() (install.Options, *engine.Problem) {
		return install.FromCopy(ctx, install.Options{Name: a.opts.Name, Port: a.said.Port, Password: a.said.Password, Lang: a.opts.Lang}, a.home, a.from)
	}
	o, p := read()
	if p != nil && p.Code == "docker_missing" { // there was a Tabularia, and only Docker can say whether it still is
		a.opts.From, _ = filepath.Abs(a.from)
		if code, on := a.provide(ctx); !on {
			return code
		}
		o, p = read()
	}
	if p == nil {
		p = o.Validate()["port"]
	}
	if p != nil {
		if a.fail(p); p.Code == "copy_back" && !a.json {
			a.say("  %s\n\n", a.w.T("cli.go_on", "command", a.command("install")))
		}
		return 1
	}
	a.opts = o
	if code, on := a.provide(ctx); !on {
		return code
	}
	if s := o.Extras[install.Storage]; len(s) > 0 && !a.json {
		a.say("\n%s\n", indent(wrap(a.w.T("ui.from_outside", "bucket", s[0]["bucket"]), a.width()-4), 2))
	}
	a.usual = a.w.T("ui.usual")
	return a.operate(ctx, a.w.T("ui.setup_title"), install.Steps(o, a.home), a.ready)
}

func (a *app) install(ctx context.Context) int {
	if a.from != "" {
		return a.fromCopy(ctx)
	}
	if p := install.Refused(a.opts, a.home); p != nil {
		return a.fail(p)
	}
	o, goingOn := install.Settled(a.opts, a.home)
	if goingOn && a.differs(o) {
		return a.fail(engine.Fail("already_set", nil, "email", o.Email, "port", o.Port))
	}
	if code, on := a.provide(ctx); !on {
		return code
	}
	if !goingOn && o.From == "" && !a.yes && !a.plain && !a.json {
		var yes bool
		var err error
		if o, yes, err = ask(ctx, a.w, o, a.home); err != nil {
			return a.fail(err)
		}
		if a.speak(o.Lang); !yes {
			a.say("\n  %s\n\n", ink(a.palette().muted, a.w.T("cli.left")))
			return 1
		}
	}
	if goingOn && o.From == "" && install.Lost(ctx, o.Name, a.home) { // nobody starts from empty without being told
		a.fail(engine.Fail("cluster_gone", nil))
		if !a.yes {
			a.say("  %s\n  %s\n\n", a.w.T("cli.from_with", "command", a.command("install --from FILE")), a.w.T("cli.empty_with", "command", a.command("install --yes")))
			return 1
		}
	}
	if o.Email == "" {
		fmt.Fprintln(os.Stderr, a.w.T("cli.need_email"))
		return 2
	}
	for _, f := range []string{"email", "password", "port"} {
		if p := o.Validate()[f]; p != nil {
			return a.fail(p)
		}
	}
	if p := o.Extras.FirstProblem(); p != nil {
		return a.fail(p)
	}
	if a.opts = o; !goingOn {
		a.usual = a.w.T("ui.usual")
	}
	return a.operate(ctx, a.w.T("ui.setup_title"), install.Steps(o, a.home), a.ready)
}

// add connects components to an installation that is there.
func (a *app) add(ctx context.Context) int {
	if o, there := install.Settled(a.opts, a.home); !there {
		return a.none(ctx)
	} else if a.said.Extras == nil {
		if a.yes || a.plain || a.json {
			fmt.Fprintln(os.Stderr, a.w.T("cli.need_components", "command", a.command("components")))
			return 2
		}
		if st, err := a.home.State(); err == nil { // one that was refused is not there: it can be asked again, another way
			for _, id := range st.Pending {
				delete(o.Extras, id)
			}
		}
		f, yes, err := newForm(ctx, a.w, o, a.home).add(o.Extras).run()
		if err != nil {
			return a.fail(err)
		}
		if !yes {
			a.say("\n  %s\n\n", ink(a.palette().muted, a.w.T("cli.left")))
			return 1
		}
		a.opts.Extras, a.opts.Password = f.Extras, cmp.Or(f.Password, a.opts.Password)
	}
	return a.install(ctx)
}

// none says that this person has no installation, or that it is somebody else's.
func (a *app) none(ctx context.Context) int {
	_, err := install.StatusOf(ctx, a.opts.Name, a.home)
	return a.fail(cmp.Or(err, error(engine.Fail("not_installed", nil))))
}

// differs: an answer was given that is not the installation's, and cannot become so. To
// leave it unsaid would make somebody look for Tabularia where it is not. The password may
// have changed in Tabularia since, and the sample data needs the one of now.
func (a *app) differs(o install.Options) bool {
	return a.said.Port != 0 && a.said.Port != o.Port || a.said.Email != "" && a.said.Email != o.Email
}

// upgrade takes an older installation to the version this installer carries.
func (a *app) upgrade(ctx context.Context) int {
	o, there := install.Settled(a.opts, a.home)
	if !there {
		return a.none(ctx)
	}
	o.Upgrade = true
	switch s, err := install.StatusOf(ctx, o.Name, a.home); {
	case err != nil:
		return a.fail(err)
	case s.Phase == install.Gone:
		return a.fail(engine.Fail("cluster_gone", nil))
	case s.Version == install.Version && s.Phase == install.Partial:
		return a.fail(engine.Fail("not_finished", nil))
	case s.Version == install.Version:
		if a.json {
			return 0
		}
		a.say("\n  %s %s\n\n", ink(a.palette().good, markDone), a.w.T("ui.up_to_date", "version", install.Version))
		return 0
	}
	return a.operate(ctx, a.w.T("ui.upgrade", "version", install.Version), install.Steps(o, a.home), func(p palette) {
		a.back(p, a.w.T("ui.upgraded", "version", install.Version))
		a.say("%s    %s\n\n", a.copyAt(p), ink(p.muted, install.ReleaseURL(install.Version)))
	})
}

// stopped is what not to do while Tabularia is.
func (a *app) stopped() string {
	return wrap(a.w.T("cli.not_running_note", "node", a.home.Node()), a.width()-6)
}

// copyAt says where the copy of the database is, when there is one, and how to put it back.
func (a *app) copyAt(p palette) string {
	st, err := a.home.State()
	if err != nil || st == nil || st.Backup == "" {
		return ""
	}
	return indent(ink(p.muted, wrap(a.w.T("ui.copy_at"), a.width()-6)), 4) + "\n    " + st.Backup + "\n    " + ink(p.muted, install.RestoreURL) + "\n\n"
}

// operate runs steps in the way that suits where the output goes, then tells the end.
func (a *app) operate(ctx context.Context, title string, steps []engine.Step, after func(palette)) int {
	if a.json {
		out := json.NewEncoder(a.out)
		code := 0
		if install.Run(ctx, a.home, steps, func(e engine.Event) {
			if out.Encode(e); len(e.Without) > 0 {
				code = 1
			}
		}) != nil {
			return 1
		}
		return code
	}
	var mu sync.Mutex
	var without []*engine.Problem // what the installation is there without
	for i, s := range steps {
		if s.Optional {
			steps[i].Do = func(ctx context.Context, r *engine.Reporter) (engine.Msg, error) {
				m, err := s.Do(ctx, r)
				if err != nil && ctx.Err() == nil {
					mu.Lock()
					defer mu.Unlock()
					without = append(without, engine.AsProblem(err))
				}
				return m, err
			}
		}
	}
	p, err := a.palette(), error(nil)
	if a.plain {
		err = install.Run(ctx, a.home, steps, lines{a: a, last: map[string]int64{}}.write)
	} else {
		p, err = watch(ctx, a.w, a.home, title, a.usual, steps)
	}
	if err != nil {
		pr := engine.AsProblem(err)
		if pr.Code == "stopped" && title == a.w.T("ui.save") {
			pr = engine.Fail("copy_stopped", nil) // there is nothing to go on with
		}
		a.failed(p, pr)
		if pr.Code == "newer_here" || pr.Code == "busy_installer" {
			return 1 // nothing this program can go on with
		}
		if pr.Code == "share_asleep" || pr.Code == "copy_asleep" {
			a.say("  %s\n\n", a.w.T("cli.start_with", "command", a.command("start")))
		}
		if pr.Code == "older_here" {
			a.say("  %s\n\n", a.w.T("cli.upgrade_with", "version", install.Version, "command", a.command("upgrade")))
		} else if st, _ := a.home.State(); (st != nil || a.opts.From != "") && title == a.w.T("ui.setup_title") {
			// when only the sample data is missing Tabularia is there, and whoever installed it
			// needs to know where, and how to sign in
			if k, err := a.home.Keys(); err == nil && st != nil && st.NodeID != "" {
				if s, _ := install.StatusOf(context.WithoutCancel(ctx), a.opts.Name, a.home); s.Phase == install.Running {
					a.say("  %s %s\n\n%s\n\n", ink(p.good, markDone), bold(a.w.T("ui.running_now")), indent(access(a.w, p, a.address(st), st, k), 4))
				}
			}
			next, again := "cli.go_on", a.command("install"+a.copyUnkept(ctx, st))
			switch pr.Code {
			case "samples_sign_in":
				next = "cli.sign_in_with"
			case "copy_missing", "copy_broken":
				next, again = "cli.from_with", a.command("install --from FILE")
			}
			again = strings.ReplaceAll(again, " ", "\u00a0") // wrap keeps it on one line, and puts the spaces back
			a.say("%s\n\n", indent(ink(p.muted, wrap(a.w.T(next, "command", again), a.width()-4)), 2))
		} else if title == a.w.T("ui.upgrade", "version", install.Version) {
			safe := a.w.T("ui.data_there")
			if s, _ := install.StatusOf(context.WithoutCancel(ctx), a.opts.Name, a.home); s.Phase == install.Running {
				safe += " " + a.w.T("ui.still_running")
			}
			a.say("%s\n\n%s  %s\n\n", indent(wrap(safe, a.width()-4), 2), a.copyAt(p), ink(p.muted, a.w.T("cli.go_on", "command", a.command("upgrade"))))
		}
		return 1
	}
	after(p)
	parts := 0
	for _, pr := range without {
		a.failed(p, pr)
		if pr.Code == "share_closed" {
			a.say("  %s\n\n", ink(p.muted, a.w.T("cli.share_again", "command", a.command("share"))))
		} else {
			parts++
		}
	}
	if parts > 0 {
		a.say("  %s\n\n", ink(p.muted, a.w.T("cli.add_with", "command", a.command("add"))))
	}
	return min(len(without), 1)
}

// copyUnkept is how to say again which copy to start from, when it ended before the
// installation could remember it.
func (a *app) copyUnkept(ctx context.Context, st *install.State) string {
	from := a.opts.From
	if from == "" || st != nil && (st.From == from || !st.Back.IsZero() && !install.Lost(context.WithoutCancel(ctx), a.opts.Name, a.home)) {
		return ""
	}
	said := ` --from "` + from + `"`
	if a.said.Port != 0 {
		said += fmt.Sprintf(" --port %d", a.said.Port)
	}
	return said
}

// ready is what a person needs now: the address and how to sign in.
func (a *app) ready(p palette) {
	st, _ := a.home.State()
	k, err := a.home.Keys()
	if st == nil || err != nil {
		return
	}
	w, url := a.w, a.address(st)
	a.say("\n  %s %s\n\n%s\n", ink(p.good, markDone), bold(w.T("ui.installed_in")), indent(access(w, p, url, st, k), 4))
	if a.opts.From != "" || !st.Back.IsZero() { // the password kept here is the one of the first time
		a.say("%s\n", indent(ink(p.muted, wrap(w.T("ui.password_now"), a.width()-6)), 4))
	}
	if a.opts.From != "" {
		a.say("\n%s\n", indent(wrap(w.T("ui.first_copy"), a.width()-6), 4))
	}
	if st.Samples != "" && st.Samples != install.NoSamples {
		a.say("\n%s\n", indent(wrap(w.T("samples."+cmp.Or(a.samples(), install.SamplesLoading)), a.width()-6), 4))
	}
	more := w.T("ui.more")
	if a.scripts() {
		more = w.T("ui.more_scripts")
	}
	tomorrow := "ui.tomorrow_engine"
	if install.DesktopURL() != "" {
		tomorrow = "ui.tomorrow_desktop"
	}
	share := ""
	if url == install.URL(st.Port) {
		share = indent(w.T("cli.share_with", "command", a.command("share")), 4)
	}
	about := w.T("ui.save_about")
	if x, _ := a.home.Extras(); len(x[install.Storage]) > 0 {
		about = w.T("ui.save_about_outside", "bucket", x[install.Storage][0]["bucket"])
	}
	notes := []string{about + " " + w.T("cli.save_with", "command", a.command("save")), w.T("ui.facts", "node", a.home.Node()), more}
	if screen() {
		notes = append([]string{w.T("ui.tomorrow") + ": " + w.T(tomorrow, "url", install.URL(st.Port))}, notes...)
	} else if share != "" { // on a server that address opens for nobody: this comes first
		a.say("\n%s\n", share)
		share = ""
	}
	for _, s := range notes {
		a.say("\n%s\n", indent(ink(p.muted, wrap(s, a.width()-6)), 4))
	}
	for _, s := range a.outside() {
		a.say("\n%s\n", indent(ink(p.muted, s), 4))
	}
	a.say("\n")
	if share != "" {
		a.say("%s\n\n", share)
	}
	if !a.plain && !a.quiet && !a.yes {
		OpenBrowser(url)
	}
}

// saved says where the copy is, and what to do with it.
func (a *app) saved(p palette) {
	st, _ := a.home.State()
	if st == nil || st.Copy == nil {
		return
	}
	w, c := a.w, st.Copy
	a.say("\n  %s %s\n\n    %s\n    %s\n", ink(p.good, markDone), bold(w.T("ui.saved")), c.File, ink(p.muted, w.MB(c.Bytes)))
	notes := []string{w.T("ui.saved_away"), w.T("ui.saved_secret")}
	if c.Bucket != "" {
		notes = append(notes, w.T("ui.saved_outside", "bucket", c.Bucket))
	}
	for _, s := range append(notes, w.T("cli.from_with", "command", a.command("install --from FILE"))) {
		a.say("\n%s\n", indent(wrap(s, a.width()-6), 4))
	}
	a.say("\n")
}

// address is where Tabularia is to be opened now.
func (a *app) address(st *install.State) string {
	return install.Address(context.Background(), a.opts.Name, st)
}

// access is the address and how to sign in.
func access(w words, p palette, url string, st *install.State, k *install.Keys) string {
	password := ink(p.muted, w.T("ui.your_password"))
	if k.AdminMade {
		password = bold(k.AdminPassword)
	}
	lead := w.T("ui.sign_in")
	return link(p, url) + "\n" +
		ink(p.muted, lead) + "  " + st.Email + "\n" + pad("", lipgloss.Width(lead)) + "  " + password
}

func link(p palette, url string) string {
	return lipgloss.NewStyle().Foreground(p.accent).Bold(true).Underline(true).Hyperlink(url).Render(url)
}

// shared is what whoever lets the colleagues in has to tell them, to do and to know.
func (a *app) shared(p palette) {
	s, err := install.StatusOf(context.Background(), a.opts.Name, a.home)
	if err != nil || s.Shared == nil {
		return
	}
	w := a.w
	text := func(s string) { a.say("%s\n\n", indent(wrap(s, a.width()-6), 4)) }
	a.say("\n  %s %s\n\n", ink(p.good, markDone), bold(w.T("ui.shared")))
	if s.Shared.URL == "" {
		text(w.T("ui.share_lost", "port", s.Shared.Port))
	} else {
		text(w.T("ui.share_on", "url", link(p, s.Shared.URL)))
	}
	a.say("    %s\n", w.T("ui.share_steps"))
	list := func(mark func(int) string, keys ...string) {
		for i, k := range keys {
			m := mark(i) + " "
			a.say("    %s%s\n", m, strings.TrimPrefix(indent(wrap(w.T(k, facts(s.Shared)...), a.width()-6-len(m)), 4+len(m)), strings.Repeat(" ", 4+len(m))))
		}
		a.say("\n")
	}
	list(func(i int) string { return fmt.Sprintf("%d.", i+1) }, "ui.share_users", "ui.share_group", "ui.share_folder")
	list(func(int) string { return "-" }, append(s.Shared.Wrong, s.Shared.Tell...)...)
	if a.scripts() {
		st, _ := a.home.State()
		text(w.T("ui.share_notebooks", "url", install.URL(st.Port)))
	}
	if s.Shared.HTTPS == "" {
		a.say("    %s\n", ink(p.muted, w.T("cli.https_with", "command", a.command("share --https on"))))
	}
	a.say("    %s\n\n", ink(p.muted, w.T("cli.unshare_with", "command", a.command("unshare"))))
}

// facts are what the sentences about the colleagues' way in leave to fill in.
func facts(s *install.Shared) []any {
	return []any{"port", s.Port, "ip", s.IP, "name", s.Name, "until", s.Until.Local().Format(time.DateOnly)}
}

// scripts says whether the scripts were connected, and the notebooks with them.
func (a *app) scripts() bool {
	x, _ := a.home.Extras()
	return len(x[install.Scripts]) > 0
}

// samples says how the sample data is now, which the end of the run may not know: who did
// not wait for it left it on its way.
func (a *app) samples() string {
	s, _ := install.StatusOf(context.Background(), a.opts.Name, a.home)
	return s.Samples
}

// back is the end of a start or an upgrade: who does it knows the rest already.
func (a *app) back(p palette, title string) {
	st, _ := a.home.State()
	if st == nil {
		return
	}
	url := a.address(st)
	a.say("\n  %s %s\n\n    %s\n    %s\n\n", ink(p.good, markDone), bold(title), link(p, url), st.Email)
	if !a.plain && !a.quiet && !a.yes {
		OpenBrowser(url)
	}
}

func (a *app) status(ctx context.Context) int {
	s, err := install.StatusOf(ctx, a.opts.Name, a.home)
	if a.json {
		out := struct {
			install.Status
			Problem *engine.Problem `json:"problem,omitempty"`
		}{Status: s}
		if err != nil {
			out.Problem = engine.AsProblem(err)
		}
		json.NewEncoder(a.out).Encode(out)
		if err != nil {
			return 1
		}
		return 0
	}
	if err != nil {
		return a.fail(err)
	}
	p, w := a.palette(), a.w
	mark, key, next := ink(p.good, markDone), "ui.running_now", ""
	switch s.Phase {
	case install.Absent:
		mark, key, next = ink(p.muted, markWaiting), "ui.absent", w.T("cli.install_with", "command", a.command("install"))
	case install.Partial:
		mark, key, next = ink(p.warn, markWarn), "ui.partial", w.T("cli.go_on", "command", a.command("install"))
	case install.Gone:
		mark, key, next = ink(p.warn, markWarn), "problem.cluster_gone.title", wrap(w.T("problem.cluster_gone.fix"), a.width()-6)+"\n\n"+w.T("cli.from_with", "command", a.command("install --from FILE"))+"\n"+w.T("cli.empty_with", "command", a.command("install --yes"))
	case install.Running:
		if next = w.T("cli.share_with", "command", a.command("share")); s.Shared != nil {
			next = w.T("cli.unshare_with", "command", a.command("unshare"))
		}
		next += "\n" + w.T("cli.save_with", "command", a.command("save"))
	case install.Asleep:
		mark, key, next = ink(p.muted, markStopped), "ui.asleep", a.stopped()+"\n\n"+w.T("cli.start_with", "command", a.command("start"))
	case install.Waking:
		mark, key, next = ink(p.accent, spinner[0]), "ui.waking", w.T("ui.usual_start")
	case install.Silent:
		mark, key, next = ink(p.warn, markWarn), "ui.silent", wrap(w.T("cli.silent_with", "stop", a.command("stop"), "start", a.command("start")), a.width()-6)
	}
	a.say("\n  %s %s\n", mark, bold(w.T(key)))
	if s.Phase == install.Running {
		a.say("\n    %s\n    %s\n", ink(p.accent, s.URL), s.Email)
		if s.Shared != nil && s.Shared.URL == "" {
			a.say("%s\n", indent(wrap(w.T("ui.share_lost", "port", s.Shared.Port), a.width()-6), 4))
		}
		if s.Shared != nil {
			for _, k := range s.Shared.Wrong {
				a.say("%s\n", indent(wrap(w.T(k, facts(s.Shared)...), a.width()-6), 4))
			}
		}

	}
	if s.Phase != install.Absent {
		facts := []string{"Tabularia " + s.Version, w.T("ui.since", "date", s.Since.Local().Format(time.DateOnly))}
		if s.Memory > 0 {
			facts = append(facts, w.T("ui.memory_used", "memory", s.Memory))
		}
		a.say("    %s\n    %s\n    %s\n", ink(p.muted, strings.Join(facts, " · ")), ink(p.muted, s.Files), ink(p.muted, w.T("cli.password_at")))
	}
	if s.Copy != nil {
		a.say("\n    %s\n    %s\n", w.T("ui.save_last", "date", s.Copy.Made.Local().Format(time.DateOnly)), ink(p.muted, s.Copy.File))
	} else if s.Phase == install.Running || s.Phase == install.Asleep {
		a.say("\n    %s\n", w.T("ui.save_none"))
	}
	if s.Samples != "" {
		a.say("\n    %s\n", w.T("samples."+s.Samples))
	}
	if s.Samples == install.SamplesFailed {
		next = w.T("cli.samples_with", "command", a.command("install"))
	}
	if s.Upgrade != "" {
		up := w.T("cli.upgrade_with", "version", s.Upgrade, "command", a.command("upgrade"))
		if s.Phase == install.Asleep {
			up = next + "\n" + up
		}
		next = up
	}
	if next != "" {
		a.say("\n%s\n", indent(next, 4))
	}
	a.say("\n")
	return 0
}

func (a *app) uninstall(ctx context.Context) int {
	if st, err := a.home.State(); err != nil {
		return a.fail(err)
	} else if st == nil {
		return a.none(ctx)
	}
	if !a.yes {
		if a.plain || a.json {
			fmt.Fprintln(os.Stderr, a.w.T("cli.need_yes"))
			return 2
		}
		bucket := ""
		if x, _ := a.home.Extras(); len(x[install.Storage]) > 0 {
			bucket = x[install.Storage][0]["bucket"]
		}
		yes, err := sure(a.w, a.opts.Name, bucket, a.command("save"))
		if err != nil {
			return a.fail(err)
		}
		if !yes {
			a.say("\n  %s\n\n", ink(a.palette().muted, a.w.T("cli.left")))
			return 1
		}
	}
	return a.operate(ctx, a.w.T("ui.uninstall"), install.RemoveSteps(a.opts.Name, a.home), func(p palette) {
		a.say("\n  %s %s\n\n", ink(p.good, markDone), a.w.T("ui.removed"))
	})
}

func (a *app) ui(ctx context.Context) int {
	p := a.palette()
	// opened again without a word: they are looking for the page they had
	if at, once := gui.Already(a.home, Build); at != "" && reflect.DeepEqual(a.said, install.Options{Name: a.said.Name, Lang: a.said.Lang}) {
		a.say("\n%s\n\n    %s\n\n    %s\n\n", indent(header(p, a.w.T("ui.title")), 2), a.w.T("cli.gui_there"), ink(p.accent, at))
		if !a.quiet {
			<-openPage(ctx, once, func() bool { return gui.Spent(a.home, once) })
		}
		return 0
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	o := a.opts
	o.Password = a.said.Password // one remembered is not one given: the form says what an empty one means
	s, err := gui.Listen(o, a.home, a.lang, Build)
	if err != nil {
		return a.fail(err)
	}
	s.Program = self()
	if screen() {
		s.Show = show
	}
	how := a.w.T("cli.gui_at")
	if !screen() {
		next := "install"
		if _, there := install.Settled(a.opts, a.home); there {
			next = "status"
		}
		how = a.w.T("cli.gui_away", "command", a.command(next), "port", s.Port())
	}
	a.say("\n%s\n\n%s\n\n    %s\n\n%s\n", indent(header(p, a.w.T("ui.title")), 2), indent(wrap(how, a.width()-6), 4),
		ink(p.accent, s.Address()), indent(wrap(a.w.T("cli.gui_close"), a.width()-6), 4))
	if !a.quiet {
		once := s.Once()
		opening := openPage(ctx, once, func() bool { return s.Spent(once) })
		defer func() { cancel(); <-opening }()
	}
	if err := s.Serve(ctx); err != nil {
		return a.fail(err)
	}
	a.say("\n    %s\n\n", ink(p.muted, a.w.T("cli.gui_closed")))
	return 0
}

// lines writes a run for a file or a log: one line per thing that changed.
type lines struct {
	a    *app
	last map[string]int64
}

func (l lines) write(e engine.Event) {
	w := l.a.w
	name := pad(w.T("step."+e.Step), 11)
	switch e.Kind {
	case engine.Start:
		l.a.say("… %s\n", strings.TrimSpace(name))
	case engine.Note:
		l.a.say("  %s %s\n", name, w.Msg(*e.Msg))
	case engine.Progress: // every tenth is enough
		if e.Total == 0 { // a new count is about to begin
			delete(l.last, e.Step)
			return
		}
		tenth := int64(-1)
		if e.Total > 0 {
			tenth = e.Current * 10 / e.Total
		}
		if was, seen := l.last[e.Step]; seen && was == tenth {
			return
		}
		l.last[e.Step] = tenth
		if e.Unit == "bytes" {
			l.a.say("  %s %s\n", name, w.T("ui.of", "current", int64(float64(e.Current)/1e6), "total", w.MB(e.Total)))
		} else {
			l.a.say("  %s %s\n", name, w.T("ui.of", "current", w.Count(e.Current), "total", w.Count(e.Total)))
		}
	case engine.Done:
		l.a.say("✓ %s %s  %s\n", name, w.Msg(*e.Msg), took(millis(e.Millis)))
	case engine.Failed:
		title, _ := w.Problem(e.Problem)
		l.a.say("✕ %s %s\n", name, title)
	}
}

// OpenBrowser asks the desktop to open an address; when it cannot, the address is on the
// screen anyway. Everybody on this computer can read it among the programs that run: one with
// a key goes through openPage.
func OpenBrowser(url string) {
	if !screen() {
		return
	}
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", url)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	default:
		cmd = exec.Command("xdg-open", url)
	}
	if cmd.Start() == nil {
		go cmd.Wait()
	}
}

// show opens a folder on the desktop.
func show(dir string) {
	by := map[string]string{"darwin": "open", "windows": "explorer"}[runtime.GOOS]
	cmd := exec.Command(cmp.Or(by, "xdg-open"), dir)
	if cmd.Start() == nil {
		go cmd.Wait()
	}
}
