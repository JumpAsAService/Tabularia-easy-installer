package cli

import (
	"image/color"
	"strings"

	"charm.land/lipgloss/v2"

	"github.com/JumpAsAService/Tabularia-easy-installer/engine"
)

// palette is Tabularia's, in the two grounds a terminal can have. The text itself keeps
// the terminal's own colour.
type palette struct {
	accent, good, warn, bad, muted, faint color.Color
}

func colours(dark bool) palette {
	if dark {
		return palette{accent: c("#4f8cff"), good: c("#6ee7b7"), warn: c("#f59e0b"), bad: c("#ff6b6b"), muted: c("#8b93a7"), faint: c("#3d4a66")}
	}
	return palette{accent: c("#3b6fe0"), good: c("#0a7d56"), warn: c("#a35a00"), bad: c("#e02424"), muted: c("#5f6b81"), faint: c("#b3bdd0")}
}

func c(hex string) color.Color { return lipgloss.Color(hex) }

// ink colours line by line: a block would be squared off with spaces.
func ink(col color.Color, s string) string {
	style, l := lipgloss.NewStyle().Foreground(col), strings.Split(s, "\n")
	for i := range l {
		l[i] = style.Render(l[i])
	}
	return strings.Join(l, "\n")
}

func bold(s string) string { return lipgloss.NewStyle().Bold(true).Render(s) }
func strong(col color.Color, s string) string {
	return lipgloss.NewStyle().Foreground(col).Bold(true).Render(s)
}

// the state of a step, in one character
const (
	markDone    = "●"
	markWaiting = "○"
	markFailed  = "✕"
	markStopped = "◌"
	markWarn    = "▲"
)

var spinner = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

// noise is what has not arrived yet: Tabularia's mark draws loose fragments before the
// flow and order after it, and so does the bar.
var noise = []rune("·  ˙ ·   · ˙   ·  ·  ˙  ")

func (p palette) bar(width int, part float64) string {
	part = min(max(part, 0), 1)
	full := int(part*float64(width)*2 + 0.5) // half cells
	whole := full / 2
	s := repeat("━", whole)
	if full%2 == 1 {
		s += "╸"
		whole++
	}
	rest := make([]rune, 0, width)
	for i := whole; i < width; i++ {
		rest = append(rest, noise[i%len(noise)])
	}
	return ink(p.accent, s) + ink(p.muted, string(rest))
}

func repeat(s string, n int) string {
	out := ""
	for range n {
		out += s
	}
	return out
}

func (p palette) problem(w words, pr *engine.Problem, width int) string {
	title, fix := w.Problem(pr)
	return ink(p.bad, markFailed) + " " + strong(p.bad, title) + "\n" + indent(wrap(fix, width-2), 2)
}
