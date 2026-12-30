package components

import (
	"fmt"
	"strings"

	"takt/internal/domain"
)

// Clamp32 restricts v to [lo, hi].
func Clamp32(v, lo, hi float32) float32 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// SectionKey returns a stable reconciliation key for a browse/search section.
func SectionKey(sec domain.Section) string {
	first := ""
	if len(sec.Items) > 0 {
		first = sec.Items[0].ID
	}
	return fmt.Sprintf("%s|%s|%d", sec.Title, first, len(sec.Items))
}

// LibraryRouteTitle returns the display title for a library sub-route.
func LibraryRouteTitle(kind domain.RouteKind) string {
	switch kind {
	case domain.RouteRecent:
		return "Recently Played"
	case domain.RouteLibraryAlbums:
		return "Albums"
	case domain.RouteLibraryArtists:
		return "Artists"
	case domain.RouteLibrarySongs:
		return "Songs"
	case domain.RouteLibraryPlaylists:
		return "Playlists"
	default:
		return "Favorites"
	}
}

// FilterTracks returns tracks matching query across title, artist names, and album name.
func FilterTracks(list []domain.Track, query string) []domain.Track {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return list
	}
	var out []domain.Track
	for _, tr := range list {
		hay := strings.ToLower(tr.Title + " " + domain.JoinArtists(tr.Artists))
		if tr.Album != nil {
			hay += " " + strings.ToLower(tr.Album.Name)
		}
		if strings.Contains(hay, q) {
			out = append(out, tr)
		}
	}
	return out
}

// ClassifySectionItems reports whether all items are browse links and partitions tracks from other items.
func ClassifySectionItems(items []domain.ShelfItem) (allLinks bool, tracks, others []domain.ShelfItem) {
	allLinks = len(items) > 0
	for _, it := range items {
		if it.Kind != domain.KindBrowseLink {
			allLinks = false
		}
		if it.Kind == domain.KindSong || it.Kind == domain.KindEpisode {
			tracks = append(tracks, it)
		} else {
			others = append(others, it)
		}
	}
	return allLinks, tracks, others
}

// ShelfItemsToTracks converts shelf items to domain tracks using ToTrack.
func ShelfItemsToTracks(items []domain.ShelfItem) []domain.Track {
	tracks := make([]domain.Track, 0, len(items))
	for _, it := range items {
		tracks = append(tracks, it.ToTrack())
	}
	return tracks
}
