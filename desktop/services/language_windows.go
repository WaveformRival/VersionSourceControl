package services

import (
	"strings"

	"golang.org/x/sys/windows"
)

// Language is the language of the texts for these settings: the chosen one, or
// that of Windows (Russian when it is Russian, else English, as the window does).
func Language(s UISettings) string {
	if s.Language != "" {
		return s.Language
	}
	languages, err := windows.GetUserPreferredUILanguages(windows.MUI_LANGUAGE_NAME)
	if err != nil || len(languages) == 0 || strings.HasPrefix(languages[0], "ru") {
		return "ru"
	}
	return "en"
}
