//go:build !windows

package services

// Language is the chosen language; the system is asked on Windows only.
func Language(s UISettings) string {
	if s.Language != "" {
		return s.Language
	}
	return "ru"
}
