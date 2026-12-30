//go:build windows

package state

import (
	"os"
	"strings"
	"syscall"
	"unicode/utf16"
	"unsafe"
)

var (
	kernel32DLL               = syscall.NewLazyDLL("kernel32.dll")
	procGetUserDefaultLocName = kernel32DLL.NewProc("GetUserDefaultLocaleName")
)

func systemPreferredLanguages() []string {
	var buf [85]uint16 // LOCALE_NAME_MAX_LENGTH
	r1, _, _ := procGetUserDefaultLocName.Call(
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(len(buf)),
	)
	var out []string
	if r1 > 0 {
		n := int(r1)
		if n > len(buf) {
			n = len(buf)
		}
		// Return value includes terminating NUL when present.
		if n > 0 && buf[n-1] == 0 {
			n--
		}
		if tag := normalizeEnvLocale(string(utf16.Decode(buf[:n]))); tag != "" {
			out = append(out, tag)
		}
	}
	for _, key := range []string{"LC_ALL", "LC_MESSAGES", "LANG", "LANGUAGE"} {
		for _, part := range strings.Split(os.Getenv(key), ":") {
			if tag := normalizeEnvLocale(part); tag != "" {
				out = append(out, tag)
			}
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
