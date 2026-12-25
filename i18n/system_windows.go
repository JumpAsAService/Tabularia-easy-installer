package i18n

import (
	"strings"

	"golang.org/x/sys/windows"
)

// system: Windows sets none of the variables of the terminal, and says it another way.
func system() string {
	l, _ := windows.GetUserPreferredUILanguages(windows.MUI_LANGUAGE_NAME)
	return strings.Join(l, ",")
}
