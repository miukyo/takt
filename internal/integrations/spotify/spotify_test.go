package spotify

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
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

	configB64 := base64.StdEncoding.EncodeToString([]byte(`{"clientVersion":"1.2.99.0"}`))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			w.Header().Add("Set-Cookie", "sp_t=device-123; Path=/; Secure; HttpOnly")
			_, _ = w.Write([]byte(`<html><body><script id="appServerConfig" type="text/plain">` + configB64 + `</script></body></html>`))
		case "/embed/playlist/PL1":
			_, _ = w.Write([]byte(`<html><body><script id="__NEXT_DATA__" type="application/json">{"props":{"pageProps":{"state":{"data":{"entity":{"name":"Morning Mix","subtitle":"Ada","coverArt":{"sources":[{"url":"https://img/cover.jpg"}]},"trackList":[{"uri":"spotify:track:t1","title":"Starlight","subtitle":"Muse","duration":240000}]}}}}}}</script></body></html>`))
		case "/v1/clienttoken":
			if r.Method != http.MethodPost || r.Header.Get("Content-Type") != "application/json" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			var body struct {
				ClientData struct {
					ClientVersion string `json:"client_version"`
					ClientID      string `json:"client_id"`
					JSSDKData     struct {
						DeviceID string `json:"device_id"`
						OS       string `json:"os"`
					} `json:"js_sdk_data"`
				} `json:"client_data"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if body.ClientData.ClientVersion != "1.2.99.0" || body.ClientData.ClientID != "cid123" ||
				body.ClientData.JSSDKData.DeviceID != "device-123" || body.ClientData.JSSDKData.OS != "windows" {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"response_type":"RESPONSE_DENIED_TOKEN_RESPONSE"}`))
				return
			}
			_, _ = w.Write([]byte(`{"response_type":"RESPONSE_GRANTED_TOKEN_RESPONSE","granted_token":{"token":"ct-123","expires_after_seconds":3600}}`))
		case "/pathfinder/v2/query":
			if r.Method != http.MethodPost || r.Header.Get("Authorization") != "Bearer tok" ||
				r.Header.Get("Client-Token") != "ct-123" || r.Header.Get("App-Platform") != "WebPlayer" ||
				r.Header.Get("Origin") != "https://open.spotify.com" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			var reqBody struct {
				OperationName string `json:"operationName"`
			}
			if err := json.NewDecoder(r.Body).Decode(&reqBody); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			switch reqBody.OperationName {
			case "libraryV3":
				_, _ = w.Write([]byte(`{"data":{"me":{"profile":{"name":"Ada"},"libraryV3":{"items":[{"item":{"data":{"__typename":"Playlist","uri":"spotify:playlist:PL1","name":"Morning Mix","ownerV2":{"data":{"name":"Ada"}},"images":{"items":[{"sources":[{"url":"https://img/c.jpg"}]}]}}}},{"item":{"data":{"__typename":"PseudoPlaylist","name":"Liked Songs","count":5}}}]}}}}`))
			case "fetchLibraryTracks":
				_, _ = w.Write([]byte(`{"data":{"me":{"library":{"tracks":{"totalCount":1,"items":[{"track":{"data":{"uri":"spotify:track:l1","name":"Liked Song","duration":{"totalMilliseconds":200000},"artists":{"items":[{"profile":{"name":"Singer"}}]}}}}]}}}}}`))
			default:
				w.WriteHeader(http.StatusBadRequest)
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

func TestTokenHarvestPreloadHooksAPIToken(t *testing.T) {
	for _, want := range []string{
		`indexOf("/api/token")`,
		"window.fetch = function",
		"XMLHttpRequest.prototype.send",
		"isAnonymousToken(obj.isAnonymous)",
		"TAKT_SPOTIFY_TOKEN:",
		"__taktSpotifyTokenReplay",
	} {
		if !strings.Contains(tokenHarvestPreload, want) {
			t.Errorf("token harvest preload missing %q", want)
		}
	}
}

func TestMatchTrackAccuracyAndRejections(t *testing.T) {
	ctx := context.Background()

	// Reject exact title when artist is completely wrong.
	_, ok := MatchTrack(ctx, TrackItem{
		Title:      "Dreams",
		Artists:    []string{"Fleetwood Mac"},
		DurationMs: 257000,
	}, func(_ context.Context, _ string) ([]domain.Track, error) {
		return []domain.Track{
			{ID: "wrong-artist", Title: "Dreams", Artists: []domain.ArtistRef{{Name: "The Cranberries"}}, DurationSec: 257},
		}, nil
	})
	if ok {
		t.Fatal("expected exact title with wrong artist to be rejected")
	}

	// Short artist "Sia" must NOT match "Asia".
	_, ok = MatchTrack(ctx, TrackItem{
		Title:      "Chandelier",
		Artists:    []string{"Sia"},
		DurationMs: 216000,
	}, func(_ context.Context, _ string) ([]domain.Track, error) {
		return []domain.Track{
			{ID: "bad-sia", Title: "Chandelier", Artists: []domain.ArtistRef{{Name: "Asia"}}, DurationSec: 216},
		}, nil
	})
	if ok {
		t.Fatal("expected short artist 'Sia' not to match 'Asia'")
	}

	// YouTube "- Topic" suffix, reversed multi-artist order, and featured artist in title.
	got, ok := MatchTrack(ctx, TrackItem{
		Title:      "Stay (feat. Justin Bieber)",
		Artists:    []string{"The Kid LAROI", "Justin Bieber"},
		DurationMs: 141000,
	}, func(_ context.Context, _ string) ([]domain.Track, error) {
		return []domain.Track{
			{ID: "wrong-solo", Title: "Stay", Artists: []domain.ArtistRef{{Name: "Rihanna"}}, DurationSec: 240},
			{ID: "good-multi", Title: "Stay", Artists: []domain.ArtistRef{{Name: "Justin Bieber"}, {Name: "The Kid LAROI - Topic"}}, DurationSec: 142},
		}, nil
	})
	if !ok || got.ID != "good-multi" {
		t.Fatalf("multi-artist match = (%+v, %v), want good-multi", got, ok)
	}

	// Remaster noise stripped cleanly.
	got, ok = MatchTrack(ctx, TrackItem{
		Title:      "Bohemian Rhapsody - Remastered 2011",
		Artists:    []string{"Queen"},
		DurationMs: 354000,
	}, func(_ context.Context, _ string) ([]domain.Track, error) {
		return []domain.Track{
			{ID: "bohemian", Title: "Bohemian Rhapsody", Artists: []domain.ArtistRef{{Name: "Queen"}}, DurationSec: 355},
		}, nil
	})
	if !ok || got.ID != "bohemian" {
		t.Fatalf("remaster match = (%+v, %v), want bohemian", got, ok)
	}

	// Accents and Korean Hangul match accurately.
	got, ok = MatchTrack(ctx, TrackItem{
		Title:      "Déjà Vu",
		Artists:    []string{"Beyoncé"},
		DurationMs: 240000,
	}, func(_ context.Context, _ string) ([]domain.Track, error) {
		return []domain.Track{
			{ID: "deja", Title: "Deja Vu", Artists: []domain.ArtistRef{{Name: "Beyonce"}}, DurationSec: 240},
		}, nil
	})
	if !ok || got.ID != "deja" {
		t.Fatalf("accent match = (%+v, %v), want deja", got, ok)
	}
	got, ok = MatchTrack(ctx, TrackItem{
		Title:      "좋은 날",
		Artists:    []string{"아이유"},
		DurationMs: 233000,
	}, func(_ context.Context, _ string) ([]domain.Track, error) {
		return []domain.Track{
			{ID: "iu", Title: "좋은 날", Artists: []domain.ArtistRef{{Name: "아이유"}}, DurationSec: 233},
		}, nil
	})
	if !ok || got.ID != "iu" {
		t.Fatalf("Korean Hangul match = (%+v, %v), want iu", got, ok)
	}

	// Word-boundary version detection: "Alive" != "live", "Discover" != "cover".
	got, ok = MatchTrack(ctx, TrackItem{
		Title:      "Alive",
		Artists:    []string{"Sia"},
		DurationMs: 263000,
	}, func(_ context.Context, _ string) ([]domain.Track, error) {
		return []domain.Track{
			{ID: "alive", Title: "Alive", Artists: []domain.ArtistRef{{Name: "Sia"}}, DurationSec: 263},
		}, nil
	})
	if !ok || got.ID != "alive" {
		t.Fatalf("word-boundary 'Alive' match = (%+v, %v), want alive", got, ok)
	}
	got, ok = MatchTrack(ctx, TrackItem{
		Title:      "Discover",
		Artists:    []string{"Artist"},
		DurationMs: 200000,
	}, func(_ context.Context, _ string) ([]domain.Track, error) {
		return []domain.Track{
			{ID: "discover", Title: "Discover", Artists: []domain.ArtistRef{{Name: "Artist"}}, DurationSec: 200},
		}, nil
	})
	if !ok || got.ID != "discover" {
		t.Fatalf("word-boundary 'Discover' match = (%+v, %v), want discover", got, ok)
	}

	// Requested Acoustic version beats studio original; album tiebreaker wins ties.
	got, ok = MatchTrack(ctx, TrackItem{
		Title:      "Creep (Acoustic)",
		Artists:    []string{"Radiohead"},
		DurationMs: 259000,
	}, func(_ context.Context, _ string) ([]domain.Track, error) {
		return []domain.Track{
			{ID: "studio", Title: "Creep", Artists: []domain.ArtistRef{{Name: "Radiohead"}}, DurationSec: 239},
			{ID: "acoustic", Title: "Creep (Acoustic)", Artists: []domain.ArtistRef{{Name: "Radiohead"}}, DurationSec: 259},
		}, nil
	})
	if !ok || got.ID != "acoustic" {
		t.Fatalf("acoustic match = (%+v, %v), want acoustic", got, ok)
	}
	got, ok = MatchTrack(ctx, TrackItem{
		Title:      "Time",
		Artists:    []string{"Pink Floyd"},
		Album:      "The Dark Side of the Moon",
		DurationMs: 413000,
	}, func(_ context.Context, _ string) ([]domain.Track, error) {
		return []domain.Track{
			{ID: "comp", Title: "Time", Artists: []domain.ArtistRef{{Name: "Pink Floyd"}}, Album: &domain.AlbumRef{Name: "Greatest Hits"}, DurationSec: 413},
			{ID: "orig", Title: "Time", Artists: []domain.ArtistRef{{Name: "Pink Floyd"}}, Album: &domain.AlbumRef{Name: "The Dark Side of the Moon (2011 Remaster)"}, DurationSec: 413},
		}, nil
	})
	if !ok || got.ID != "orig" {
		t.Fatalf("album tiebreaker = (%+v, %v), want orig", got, ok)
	}

	// Fallback query runs when multi-artist first query returns nothing.
	var queries []string
	got, ok = MatchTrack(ctx, TrackItem{
		Title:      "Collaboration Song",
		Artists:    []string{"Alpha", "Beta"},
		DurationMs: 200000,
	}, func(_ context.Context, q string) ([]domain.Track, error) {
		queries = append(queries, q)
		if q == "Collaboration Song Alpha Beta" {
			return nil, nil
		}
		return []domain.Track{
			{ID: "fb-ok", Title: "Collaboration Song", Artists: []domain.ArtistRef{{Name: "Alpha"}, {Name: "Beta"}}, DurationSec: 200},
		}, nil
	})
	if !ok || got.ID != "fb-ok" || len(queries) != 2 {
		t.Fatalf("fallback match = (%+v, %v) queries=%q", got, ok, queries)
	}
}

func TestMatchCacheMemoryDiskAndNoNegativeCaching(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	mc := NewMatchCache(dir)

	item := TrackItem{ID: "sp-track-1", Title: "Dreams", Artists: []string{"Fleetwood Mac"}, DurationMs: 257000}
	var calls int
	searchFn := func(_ context.Context, _ string) ([]domain.Track, error) {
		calls++
		return []domain.Track{
			{ID: "yt-dreams", Title: "Dreams", Artists: []domain.ArtistRef{{Name: "Fleetwood Mac"}}, DurationSec: 257},
		}, nil
	}

	// Miss -> search -> cache in memory + disk.
	got, ok := MatchTrackCached(ctx, item, mc, searchFn)
	if !ok || got.ID != "yt-dreams" || calls != 1 {
		t.Fatalf("first MatchTrackCached = (%+v, %v) calls=%d", got, ok, calls)
	}
	// Memory hit.
	got, ok = MatchTrackCached(ctx, item, mc, searchFn)
	if !ok || got.ID != "yt-dreams" || calls != 1 {
		t.Fatalf("memory hit MatchTrackCached = (%+v, %v) calls=%d", got, ok, calls)
	}
	// Disk hit from fresh MatchCache instance.
	mc2 := NewMatchCache(dir)
	got, ok = MatchTrackCached(ctx, item, mc2, searchFn)
	if !ok || got.ID != "yt-dreams" || calls != 1 {
		t.Fatalf("disk hit MatchTrackCached = (%+v, %v) calls=%d", got, ok, calls)
	}

	// Negative misses are NOT cached.
	missing := TrackItem{ID: "sp-miss", Title: "Nonexistent Track", Artists: []string{"Nobody"}}
	var missCalls int
	missSearch := func(_ context.Context, _ string) ([]domain.Track, error) {
		missCalls++
		return nil, nil
	}
	if _, ok := MatchTrackCached(ctx, missing, mc2, missSearch); ok {
		t.Fatal("expected miss")
	}
	if _, ok := MatchTrackCached(ctx, missing, mc2, missSearch); ok {
		t.Fatal("expected second miss")
	}
	if missCalls < 2 {
		t.Fatalf("expected uncached misses to search again, missCalls=%d", missCalls)
	}

	// ResolveTracksCached reuses cached entries.
	resolved := ResolveTracksCached(ctx, []TrackItem{item}, 2, mc2, searchFn, nil)
	if len(resolved) != 1 || resolved[0].ID != "yt-dreams" || calls != 1 {
		t.Fatalf("ResolveTracksCached = %+v calls=%d, want [yt-dreams] calls=1", resolved, calls)
	}
}
