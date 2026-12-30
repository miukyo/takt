//go:build !windows

package state

import (
	"os"
	"strings"
)

func systemPreferredLanguages() []string {
	var out []string
	for _, part := range strings.Split(os.Getenv("LANGUAGE"), ":") {
		if tag := normalizeEnvLocale(part); tag != "" {
			out = append(out, tag)
		}
	}
	for _, key := range []string{"LC_ALL", "LC_MESSAGES", "LANG"} {
		if tag := normalizeEnvLocale(os.Getenv(key)); tag != "" {
			out = append(out, tag)
		}
	}
	return out
}

func normalizeEnvLocale(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if i := strings.IndexByte(s, '.'); i >= 0 {
		s = s[:i]
	}
	if i := strings.IndexByte(s, '@'); i >= 0 {
		s = s[:i]
	}
	s = strings.TrimSpace(strings.ReplaceAll(s, "_", "-"))
	switch strings.ToLower(s) {
	case "", "c", "posix":
		return ""
	default:
		return s
	}
}
