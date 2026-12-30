// Package i18n holds every sentence the installer says, once for the CLI and the GUI.
package i18n

import (
	"embed"
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"runtime"
	"strings"

	"github.com/JumpAsAService/Tabularia-easy-installer/engine"
)

//go:embed *.json
var files embed.FS

// Languages, the first being the one to fall back to.
var Languages = []string{"en", "it"}

// Catalog is one language.
type Catalog struct {
	Lang string
	Text map[string]string
}

// Load gives the catalog of lang, or English.
func Load(lang string) *Catalog { return load(lang, runtime.GOOS) }

func load(lang, system string) *Catalog {
	b, err := files.ReadFile(lang + ".json")
	if err != nil {
		lang = Languages[0]
		b, _ = files.ReadFile(lang + ".json")
	}
	c := &Catalog{Lang: lang}
	if err := json.Unmarshal(b, &c.Text); err != nil {
		panic(err) // the catalogs are compiled in: a test reads them
	}
	for k, v := range c.Text { // on a server Docker is not a program to open
		if key, ok := strings.CutSuffix(k, ".linux"); ok {
			if delete(c.Text, k); system == "linux" {
				c.Text[key] = v
			}
		}
	}
	return c
}

// Detect finds the person's language as the other programs of the terminal do. Empty: this
// computer does not say.
func Detect() string {
	for _, v := range []string{"LC_ALL", "LC_MESSAGES", "LANG"} {
		if s := os.Getenv(v); s != "" {
			return First(s)
		}
	}
	return First(system())
}

// First is the first language of a list that is known here, or empty. The list is written
// as a browser sends it, or a system: «it-IT,it;q=0.9,en;q=0.8», «it_IT.UTF-8».
func First(list string) string {
	for s := range strings.SplitSeq(strings.ToLower(list), ",") {
		for _, l := range Languages {
			if strings.HasPrefix(strings.TrimSpace(s), l) {
				return l
			}
		}
	}
	return ""
}

var slot = regexp.MustCompile(`\{(\w+)(\|\w+)?\}`)

// T says the sentence of key, with name/value pairs for its slots.
func (c *Catalog) T(key string, kv ...any) string { return c.Msg(engine.M(key, kv...)) }

// Msg says a sentence of the engine.
func (c *Catalog) Msg(m engine.Msg) string {
	text, ok := c.Text[m.Key]
	if !ok {
		return m.Key
	}
	return slot.ReplaceAllStringFunc(text, func(s string) string {
		f := slot.FindStringSubmatch(s)
		v, ok := m.Args[f[1]]
		if !ok {
			return s
		}
		if f[2] == "|gb" {
			return c.GB(number(v))
		}
		if f[2] == "|size" { // of the sample data
			return c.T("size." + fmt.Sprint(v))
		}
		return fmt.Sprint(v)
	})
}

// Maybe is a sentence that may not be there.
func (c *Catalog) Maybe(key string) string { return c.Text[key] }

// Problem gives what happened and what to do.
func (c *Catalog) Problem(p *engine.Problem) (title, fix string) {
	return c.Msg(engine.Msg{Key: "problem." + p.Code + ".title", Args: p.Args}),
		c.Msg(engine.Msg{Key: "problem." + p.Code + ".fix", Args: p.Args})
}

func (c *Catalog) comma(s string) string {
	if c.Lang == "it" {
		return strings.Replace(s, ".", ",", 1)
	}
	return s
}

// GB writes bytes as whole gigabytes, or with a decimal under ten.
func (c *Catalog) GB(n int64) string {
	g := float64(n) / (1 << 30)
	if g < 9.95 && g != float64(int64(g)) {
		return c.comma(fmt.Sprintf("%.1f", g)) + " GB"
	}
	return fmt.Sprintf("%.0f GB", g)
}

// MB writes bytes as a download counts them.
func (c *Catalog) MB(n int64) string { return fmt.Sprintf("%.0f MB", float64(n)/1e6) }

// Count writes a number with its thousands apart.
func (c *Catalog) Count(n int64) string {
	s, sep := fmt.Sprint(n), ","
	if c.Lang == "it" {
		sep = "."
	}
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + sep + s[i:]
	}
	return s
}

func number(v any) int64 {
	switch n := v.(type) {
	case int:
		return int64(n)
	case int64:
		return n
	case float64:
		return int64(n)
	}
	return 0
}
