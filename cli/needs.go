package cli

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/JumpAsAService/Tabularia-easy-installer/engine"
	"github.com/JumpAsAService/Tabularia-easy-installer/install"
)

// provide says what is missing on this computer and, once that is accepted, installs it. on:
// the installation of Tabularia can go on. --yes accepts nothing here: the conditions are
// somebody else's.
func (a *app) provide(ctx context.Context) (code int, on bool) {
	needs := install.Missing(ctx)
	if len(needs) == 0 || a.json && !a.needs { // the checks say it, as events
		return 0, true
	}
	p, w := a.palette(), a.w
	if !a.json {
		a.say("\n%s\n\n%s\n", indent(header(p, w.T("ui.needs_title")), 2), a.list(p, needs))
	}
	if !a.needs {
		if a.yes || a.plain {
			_, fix := w.Problem(engine.Fail("docker_missing", nil))
			st, _ := a.home.State()
			a.say("%s\n\n    %s\n\n%s\n\n", indent(w.T("cli.needs_with"), 2), a.command("install"+a.given+a.copyUnkept(ctx, st)+" --accept-needs"), indent(wrap(w.T("ui.needs_mine")+": "+fix, a.width()-4), 2))
			return 1, false
		}
		if !a.accepts(ctx) {
			a.say("\n%s\n\n", indent(ink(p.muted, w.T("cli.left")), 2))
			return 1, false
		}
	}
	was := a.plain
	a.plain = was || runtime.GOOS == "linux" // the password is asked in this terminal: nothing else may draw on it
	code = a.operate(ctx, w.T("ui.needs_title"), install.NeedSteps(needs, true), func(palette) {})
	a.plain = was
	if code != 0 {
		if by := orders(needs); by != "" && ctx.Err() == nil && !a.json {
			a.say("%s\n\n%s\n\n", indent(w.T("cli.needs_by_hand"), 2), indent(by, 4))
		}
		return code, false
	}
	return a.await(ctx)
}

var desktopURL = install.DesktopURL

// await goes on when Docker answers: on Windows and on a Mac its installer has only been opened.
// What does not pass by waiting is said.
func (a *app) await(ctx context.Context) (code int, on bool) {
	for first := true; ; first = false {
		pr := install.DockerProblem(ctx)
		if pr == nil {
			return 0, true
		}
		if a.json { // the checks say it, as events
			return 0, true
		}
		if desktopURL() == "" || a.plain || !slices.Contains([]string{"docker_missing", "docker_stopped"}, pr.Code) {
			code = a.fail(pr)
			st, _ := a.home.State()
			a.say("  %s\n\n", a.w.T("cli.go_on", "command", a.command("install"+a.given+a.copyUnkept(ctx, st))))
			return code, false
		}
		if first {
			a.say("\n%s\n\n", indent(wrap(a.w.T("ui.docker_follow")+" "+a.w.T("ui.docker_open")+" "+a.w.T("cli.needs_wait"), a.width()-4), 2))
		}
		select {
		case <-ctx.Done():
			return 1, false
		case <-time.After(3 * time.Second):
		}
	}
}

// list is what is missing, one thing after the other, with all there is to know before accepting.
func (a *app) list(p palette, needs []install.Need) string {
	var b strings.Builder
	text := func(s string, n int) { b.WriteString(indent(wrap(s, a.width()-n-2), n) + "\n") }
	text(a.w.T("ui.needs_about"), 2)
	for _, n := range needs {
		b.WriteString("\n  " + ink(p.accent, markWaiting) + " " + bold(a.w.T("need."+n.ID)) + "\n")
		text(a.w.T("need."+n.ID+".about"), 4)
		if n.Bytes > 0 {
			text(a.w.T("ui.needs_size", "size", n.Bytes/1e6), 4)
		}
		if n.Terms != "" {
			text(a.w.T("need."+n.ID+".terms"), 4)
			b.WriteString("    " + ink(p.accent, n.Terms) + "\n")
		}
		text(a.w.T("need."+n.ID+".changes"), 4)
	}
	if by := orders(needs); by != "" {
		b.WriteString("\n  " + a.w.T("ui.needs_exactly") + ":\n" + indent(ink(p.muted, by), 4) + "\n")
	}
	b.WriteString("\n")
	text(a.w.T("ui.needs_then"), 2)
	return b.String()
}

// orders are the commands, whole: broken into lines they could not be pasted.
func orders(needs []install.Need) string {
	var all []string
	for _, n := range needs {
		if n.Command != "" {
			all = append(all, n.Command)
		}
	}
	return strings.Join(all, "\n")
}

// accepts asks, and takes for a no all that is not a yes.
func (a *app) accepts(ctx context.Context) bool {
	a.say("  %s [%s/%s] ", bold(a.w.T("cli.needs_ask")), strings.ToLower(a.w.T("cli.yes")), strings.ToUpper(a.w.T("cli.no")))
	said := make(chan string, 1)
	go func() { s, _ := bufio.NewReader(os.Stdin).ReadString('\n'); said <- s }()
	select {
	case s := <-said:
		s = strings.ToLower(strings.TrimSpace(s))
		return slices.Contains([]string{"y", "yes", "s", "si", "sì"}, s)
	case <-ctx.Done():
		fmt.Fprintln(a.out)
		return false
	}
}
