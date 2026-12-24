package ytmusic

import (
	"testing"

	"github.com/miukyo/innertubex/pages"

	"takt/internal/domain"
)

func TestParseInputURL(t *testing.T) {
	cases := []struct {
		raw       string
		wantOK    bool
		wantVideo string
		wantKind  domain.RouteKind
		wantID    string
	}{
		{"https://music.youtube.com/watch?v=dQw4w9WgXcQ", true, "dQw4w9WgXcQ", 0, ""},
		{"https://youtu.be/dQw4w9WgXcQ", true, "dQw4w9WgXcQ", 0, ""},
		{"dQw4w9WgXcQ", true, "dQw4w9WgXcQ", 0, ""},
		{"https://music.youtube.com/browse/MPREb_12345abc", true, "", domain.RouteAlbum, "MPREb_12345abc"},
		{"MPREb_12345abc", true, "", domain.RouteAlbum, "MPREb_12345abc"},
		{"https://music.youtube.com/playlist?list=PL12345", true, "", domain.RoutePlaylist, "PL12345"},
		{"VLPL12345", true, "", domain.RoutePlaylist, "PL12345"},
		{"https://music.youtube.com/playlist?list=OLAK5uy_abc", true, "", domain.RoutePlaylist, "OLAK5uy_abc"},
		{"https://music.youtube.com/channel/UC1234567890abcdef", true, "", domain.RouteArtist, "UC1234567890abcdef"},
		{"UC1234567890abcdef", true, "", domain.RouteArtist, "UC1234567890abcdef"},
		{"MPSPabc123", true, "", domain.RoutePodcast, "MPSPabc123"},
		{"not a valid url", false, "", 0, ""},
		{"", false, "", 0, ""},
	}
	for _, tc := range cases {
		got, ok := ParseInputURL(tc.raw)
		if ok != tc.wantOK {
			t.Errorf("ParseInputURL(%q) ok=%v, want %v", tc.raw, ok, tc.wantOK)
			continue
		}
		if !ok {
			continue
		}
		if tc.wantVideo != "" {
			if !got.IsVideo || got.VideoID != tc.wantVideo {
				t.Errorf("ParseInputURL(%q) = %+v, want video %q", tc.raw, got, tc.wantVideo)
			}
		} else if got.IsVideo || got.Route.Kind != tc.wantKind || got.Route.ID != tc.wantID {
			t.Errorf("ParseInputURL(%q) = %+v, want route (%v, %q)", tc.raw, got, tc.wantKind, tc.wantID)
		}
	}
}

func TestIsAllowedMediaURL(t *testing.T) {
	allowed := []string{
		"https://rr1---sn-abc.googlevideo.com/videoplayback?itag=140",
		"https://googlevideo.com/videoplayback?id=1",
		"https://www.youtube.com/videoplayback?id=1",
		"https://music.youtube.com:443/videoplayback?id=1",
	}
	for _, u := range allowed {
		if !IsAllowedMediaURL(u) {
			t.Errorf("expected allowed: %s", u)
		}
	}
	denied := []string{
		"http://rr1.googlevideo.com/videoplayback?itag=140",
		"https://user:pass@rr1.googlevideo.com/videoplayback",
		"https://evil.com/videoplayback",
		"https://rr1.googlevideo.com:8443/videoplayback",
		"https://rr1.googlevideo.com/otherpath",
	}
	for _, u := range denied {
		if IsAllowedMediaURL(u) {
			t.Errorf("expected denied: %s", u)
		}
	}
}

func TestMapYTItem(t *testing.T) {
	dur := 213
	year := 1987
	song, ok := mapYTItem(pages.SongItem{
		ID:              "dQw4w9WgXcQ",
		Title:           "Never Gonna Give You Up",
		Artists:         []pages.ArtistRef{{ID: "UC1", Name: "Rick Astley"}},
		Album:           &pages.AlbumRef{ID: "MPRE1", Name: "Whenever You Need Somebody"},
		DurationSeconds: &dur,
		Explicit:        true,
		Thumbnail:       "https://lh3.googleusercontent.com/abc=w60-h60-l90-rj",
	})
	if !ok || song.Kind != domain.KindSong || song.Track == nil {
		t.Fatalf("expected mapped song, got %+v ok=%v", song, ok)
	}
	if song.DurationSec != 213 || !song.Explicit || song.Subtitle != "Rick Astley · Whenever You Need Somebody" {
		t.Errorf("unexpected song mapping: %+v", song)
	}

	alb, ok := mapYTItem(pages.AlbumItem{
		ID:      "MPRE1",
		Title:   "Whenever You Need Somebody",
		Artists: []pages.ArtistRef{{ID: "UC1", Name: "Rick Astley"}},
		Year:    &year,
	})
	if !ok || alb.Kind != domain.KindAlbum || alb.Subtitle != "Rick Astley · 1987" {
		t.Errorf("unexpected album mapping: %+v ok=%v", alb, ok)
	}

	pl, ok := mapYTItem(pages.PlaylistItem{
		ID:       "VLPL123",
		Title:    "Classics",
		Subtitle: "Curated",
	})
	if !ok || pl.Kind != domain.KindPlaylist || pl.PlaylistID != "PL123" {
		t.Errorf("unexpected playlist mapping: %+v ok=%v", pl, ok)
	}
}

func TestExtractSuggestions(t *testing.T) {
	raw := map[string]any{
		"contents": []any{
			map[string]any{
				"searchSuggestionsSectionRenderer": map[string]any{
					"contents": []any{
						map[string]any{
							"searchSuggestionRenderer": map[string]any{
								"suggestion": map[string]any{
									"runs": []any{
										map[string]any{"text": "never "},
										map[string]any{"text": "gonna give you up"},
									},
								},
							},
						},
						map[string]any{
							"searchSuggestionRenderer": map[string]any{
								"suggestion": map[string]any{
									"simpleText": "Never Gonna Give You Up",
								},
							},
						},
						map[string]any{
							"searchSuggestionRenderer": map[string]any{
								"navigationEndpoint": map[string]any{
									"searchEndpoint": map[string]any{
										"query": "rick astley",
									},
								},
							},
						},
						map[string]any{
							"historySuggestionRenderer": map[string]any{
								"suggestion": map[string]any{
									"simpleText": "synthwave mix",
								},
							},
						},
					},
				},
			},
		},
	}
	got := extractSuggestions(raw)
	if len(got) != 3 || got[0] != "never gonna give you up" || got[1] != "rick astley" || got[2] != "synthwave mix" {
		t.Fatalf("unexpected suggestions: %q", got)
	}
}

func TestMergeUniqueSections(t *testing.T) {
	existing := []domain.Section{
		{Title: "Quick Picks", Items: []domain.ShelfItem{{Kind: domain.KindSong, ID: "v1", Title: "One"}}},
		{Title: "Albums", Items: []domain.ShelfItem{{Kind: domain.KindAlbum, ID: "a1", Title: "Alb"}}},
	}
	incoming := []domain.Section{
		{Title: " Quick Picks ", Items: []domain.ShelfItem{{Kind: domain.KindSong, ID: "v1", Title: "One"}}},
		{Title: "Quick Picks", Items: []domain.ShelfItem{{Kind: domain.KindSong, ID: "v2", Title: "Two"}}},
		{Title: "Mood Playlists", Items: []domain.ShelfItem{{Kind: domain.KindPlaylist, ID: "p1", Title: "Chill"}}},
		{Title: "Mood Playlists", Items: []domain.ShelfItem{{Kind: domain.KindPlaylist, ID: "p1", Title: "Chill"}}},
	}
	got := MergeUniqueSections(existing, incoming)
	if len(got) != 4 {
		t.Fatalf("len(MergeUniqueSections) = %d, want 4 (%+v)", len(got), got)
	}
	wantFirst := []string{"v1", "a1", "v2", "p1"}
	for i, w := range wantFirst {
		if got[i].Items[0].ID != w {
			t.Errorf("got[%d].Items[0].ID = %q, want %q", i, got[i].Items[0].ID, w)
		}
	}
}
