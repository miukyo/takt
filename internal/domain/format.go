package domain

import (
	"fmt"
	"strings"
)

// FormatDuration renders seconds as m:ss or h:mm:ss ("0:00" when <= 0).
func FormatDuration(sec int) string {
	if sec <= 0 {
		return "0:00"
	}
	h := sec / 3600
	m := (sec % 3600) / 60
	s := sec % 60
	if h > 0 {
		return fmt.Sprintf("%d:%02d:%02d", h, m, s)
	}
	return fmt.Sprintf("%d:%02d", m, s)
}

// FormatMillis renders milliseconds as m:ss or h:mm:ss.
func FormatMillis(ms int64) string {
	if ms <= 0 {
		return "0:00"
	}
	return FormatDuration(int(ms / 1000))
}

// JoinArtists formats a list of artist references into a comma-separated string.
func JoinArtists(artists []ArtistRef) string {
	if len(artists) == 0 {
		return ""
	}
	names := make([]string, 0, len(artists))
	for _, a := range artists {
		if name := strings.TrimSpace(a.Name); name != "" {
			names = append(names, name)
		}
	}
	return strings.Join(names, ", ")
}

// HighResThumb upgrades small Google user-content thumbnail size parameters to size×size.
// Non-matching URLs are returned unchanged.
func HighResThumb(rawURL string, size int) string {
	if rawURL == "" || size <= 0 {
		return rawURL
	}
	if !strings.Contains(rawURL, "googleusercontent.com/") && !strings.Contains(rawURL, "ggpht.com/") {
		return rawURL
	}
	idx := strings.LastIndex(rawURL, "=")
	if idx == -1 || idx < strings.LastIndex(rawURL, "/") {
		return rawURL
	}
	suffix := rawURL[idx+1:]
	if strings.HasPrefix(suffix, "w") && strings.Contains(suffix, "-h") {
		return fmt.Sprintf("%s=w%d-h%d-l90-rj", rawURL[:idx], size, size)
	}
	if strings.HasPrefix(suffix, "s") && len(suffix) <= 8 {
		return fmt.Sprintf("%s=s%d-c-k-c0x00ffffff-no-rj", rawURL[:idx], size)
	}
	return rawURL
}

// NormalizePlaylistID trims surrounding whitespace and strips any leading "VL" browse prefix.
func NormalizePlaylistID(raw string) string {
	return strings.TrimPrefix(strings.TrimSpace(raw), "VL")
}

// FormatBytes renders a byte count in human-readable B/KB/MB/GB units.
func FormatBytes(n int64) string {
	switch {
	case n < 1024:
		return fmt.Sprintf("%d B", n)
	case n < 1024*1024:
		return fmt.Sprintf("%.1f KB", float64(n)/1024)
	case n < 1024*1024*1024:
		return fmt.Sprintf("%.1f MB", float64(n)/(1024*1024))
	default:
		return fmt.Sprintf("%.2f GB", float64(n)/(1024*1024*1024))
	}
}

// IsValidPermutation reports whether order is a permutation of 0..n-1.
func IsValidPermutation(order []int, n int) bool {
	if n <= 0 || len(order) != n {
		return false
	}
	seen := make([]bool, n)
	for _, idx := range order {
		if idx < 0 || idx >= n || seen[idx] {
			return false
		}
		seen[idx] = true
	}
	return true
}

// IsSystemPlaylistID reports whether raw identifies a synthetic, radio, or album-backed playlist
// that cannot be edited, renamed, or deleted as a user playlist.
func IsSystemPlaylistID(raw string) bool {
	id := NormalizePlaylistID(raw)
	switch id {
	case "", "LM", "SE", "SS":
		return true
	}
	return strings.HasPrefix(id, "RD") || strings.HasPrefix(id, "OLAK5uy_")
}
