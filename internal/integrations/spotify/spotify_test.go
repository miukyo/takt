package spotify

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"takt/internal/domain"
)

func TestParseURLPublicEmbedClientTokenAndMatcher(t *testing.T) {
	id, ok := ParseSpotifyPlaylistURL("https://open.spotify.com/intl-en/playlist/37i9dQZF1DXcBWIGoYBM5M?si=abc")
	if !ok || id != "37i9dQZF1DXcBWIGoYBM5M" {
		t.Fatalf("ParseSpotifyPlaylistURL = (%q, %v)", id, ok)
	}
	if id2, ok2 := ParseSpotifyPlaylistURL("spotify:playlist:ABC123"); !ok2 || id2 != "ABC123" {
		t.Fatalf("ParseSpotifyPlaylistURL URI = (%q, %v)", id2, ok2)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/embed/playlist/PL1":
			_, _ = w.Write([]byte(`<html><body><script id="__NEXT_DATA__" type="application/json">{"props":{"pageProps":{"state":{"data":{"entity":{"name":"Morning Mix","subtitle":"Ada","coverArt":{"sources":[{"url":"https://img/cover.jpg"}]},"trackList":[{"uri":"spotify:track:t1","title":"Starlight","subtitle":"Muse","duration":240000}]}}}}}}</script></body></html>`))
		case "/v1/clienttoken":
			if r.Header.Get("Content-Type") != "application/json" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			_, _ = w.Write([]byte(`{"granted_token":{"token":"ct-123"}}`))
		case "/pathfinder/v2/query":
			switch r.URL.Query().Get("operationName") {
			case "libraryV3":
				_, _ = w.Write([]byte(`{"data":{"me":{"profile":{"name":"Ada"},"libraryV3":{"items":[{"item":{"data":{"__typename":"Playlist","uri":"spotify:playlist:PL1","name":"Morning Mix","ownerV2":{"data":{"name":"Ada"}},"images":{"items":[{"sources":[{"url":"https://img/c.jpg"}]}]}}}},{"item":{"data":{"__typename":"PseudoPlaylist","name":"Liked Songs","count":5}}}]}}}}`))
			case "fetchLibraryTracks":
				_, _ = w.Write([]byte(`{"data":{"me":{"library":{"tracks":{"totalCount":1,"items":[{"track":{"data":{"uri":"spotify:track:l1","name":"Liked Song","duration":{"totalMilliseconds":200000},"artists":{"items":[{"profile":{"name":"Singer"}}]}}}}]}}}}}`))
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	cl := &Client{
		HTTPClient:      srv.Client(),
		EmbedBase:       srv.URL,
		APIPartnerBase:  srv.URL,
		ClientTokenBase: srv.URL,
	}

	pl, err := cl.FetchPublicPlaylist(context.Background(), "https://open.spotify.com/playlist/PL1", "", "")
	if err != nil || pl.Name != "Morning Mix" || len(pl.Tracks) != 1 || pl.Tracks[0].Title != "Starlight" {
		t.Fatalf("FetchPublicPlaylist = (%+v, %v)", pl, err)
	}

	ct, err := cl.MintClientToken(context.Background(), "cid123")
	if err != nil || ct != "ct-123" {
		t.Fatalf("MintClientToken = (%q, %v)", ct, err)
	}

	lib, err := cl.FetchLibrary(context.Background(), "tok", ct)
	if err != nil || len(lib.Playlists) != 2 || !lib.Playlists[1].IsLiked {
		t.Fatalf("FetchLibrary = (%+v, %v)", lib, err)
	}

	liked, err := cl.FetchLikedSongs(context.Background(), "tok", ct)
	if err != nil || len(liked.Tracks) != 1 || liked.Tracks[0].Title != "Liked Song" {
		t.Fatalf("FetchLikedSongs = (%+v, %v)", liked, err)
	}

	matched := ResolveTracks(context.Background(), []TrackItem{{Title: "Starlight", Artists: []string{"Muse"}, DurationMs: 240000}}, 2, func(_ context.Context, _ string) ([]domain.Track, error) {
		return []domain.Track{
			{ID: "bad", Title: "Starlight (Remix)", Artists: []domain.ArtistRef{{Name: "DJ"}}, DurationSec: 200},
			{ID: "good", Title: "Starlight", Artists: []domain.ArtistRef{{Name: "Muse"}}, DurationSec: 241},
		}, nil
	}, nil)
	if len(matched) != 1 || matched[0].ID != "good" {
		t.Fatalf("ResolveTracks = %+v, want [good]", matched)
	}
}
