package cli

import (
	"fmt"
	"regexp"
	"strings"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/JumpAsAService/Tabularia-easy-installer/i18n"
)

type words = *i18n.Catalog

const measure = 76 // the longest line of prose

// order is a command inside a sentence.
var order = regexp.MustCompile(`\bsudo [^.,;:)]+`)

// wrap breaks between words, and not at a hyphen nor inside a command: in two pieces they
// cannot be copied.
func wrap(s string, width int) string {
	const hyphen, space = "\u2011", "\u00a0" // those that do not break
	s = order.ReplaceAllStringFunc(s, func(o string) string { return strings.ReplaceAll(o, " ", space) })
	s = ansi.Wordwrap(strings.ReplaceAll(s, "-", hyphen), max(20, min(width, measure)), "")
	return strings.NewReplacer(hyphen, "-", space, " ").Replace(s)
}

func indent(s string, n int) string {
	pad := strings.Repeat(" ", n)
	return pad + strings.ReplaceAll(s, "\n", "\n"+pad)
}

func cut(s string, width int) string { return ansi.Truncate(s, max(1, width), "…") }

func pad(s string, width int) string {
	return s + strings.Repeat(" ", max(0, width-lipgloss.Width(s)))
}

// took writes a duration as a person would say it. Under a second it is nothing.
func took(d time.Duration) string {
	switch {
	case d < time.Second:
		return ""
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	}
	return fmt.Sprintf("%dm %02ds", int(d.Minutes()), int(d.Seconds())%60)
}

// about rounds a guess to what can be guessed.
func about(d time.Duration) string {
	if d < 50*time.Second {
		return fmt.Sprintf("%d s", max(10, int(d.Seconds()+5)/10*10))
	}
	return fmt.Sprintf("%d min", int(d.Minutes()+0.5))
}
