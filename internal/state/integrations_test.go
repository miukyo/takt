package state

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"takt/internal/auth"
	"takt/internal/domain"
	"takt/internal/integrations"
	"takt/internal/integrations/discord"
	"takt/internal/integrations/spotify"
	"takt/internal/lossless"
	"takt/internal/player"
	"takt/internal/storage"
	"takt/plugins/amlyrics"
)

type memIntegSecrets struct {
	data map[string][]byte
}

func (m *memIntegSecrets) Get(key string) ([]byte, error) {
	v, ok := m.data[key]
	if !ok {
		return nil, auth.ErrNotFound
	}
	return bytes.Clone(v), nil
}

func (m *memIntegSecrets) Set(key string, val []byte) error {
	if m.data == nil {
		m.data = make(map[string][]byte)
	}
	m.data[key] = bytes.Clone(val)
	return nil
}

func (m *memIntegSecrets) Delete(key string) error {
	delete(m.data, key)
	return nil
}

func TestIntegrationsStatePersistenceAndSpotifyRouting(t *testing.T) {
	if integrations.DefaultDiscordAppID != "1585599375986401323" || discord.DefaultAppID != "1585599375986401323" {
		t.Fatalf("unexpected default Discord AppID: integ=%q discord=%q", integrations.DefaultDiscordAppID, discord.DefaultAppID)
	}

	libPath := filepath.Join(t.TempDir(), "library.json")
	lib := storage.NewStore(libPath)
	defer lib.Close()
	st := NewStore(nil, nil, nil, lib, domain.LibrarySnapshot{Volume: 0.7})
	defer st.CloseIntegrations()

	integPath := filepath.Join(t.TempDir(), "integrations.enc")
	sec := &memIntegSecrets{}
	integStore := integrations.NewStore(integPath, sec)

	// Seed an old Discord AppID and verify restore migrates to 1585599375986401323.
	legacy := integrations.DefaultConfig()
	legacy.Discord.AppID = "1543679166967193620"
	legacy.Discord.Enabled = true
	legacy.Discord.ShowWhenPaused = true
	if err := integStore.Save(legacy); err != nil {
		t.Fatalf("Save legacy config: %v", err)
	}

	st.SetIntegrationsStore(integStore)
	st.RestoreIntegrations()

	if !st.DiscordEnabled.Peek() || st.DiscordAppID.Peek() != "1585599375986401323" || !st.DiscordShowWhenPaused.Peek() {
		t.Fatalf("restored discord settings mismatch: enabled=%v appID=%q paused=%v",
			st.DiscordEnabled.Peek(), st.DiscordAppID.Peek(), st.DiscordShowWhenPaused.Peek())
	}

	// OpenSettings(2) routes to RouteSettings with SidebarID == "settings" and category 2.
	st.OpenSettings(2)
	if got := st.Route.Peek(); got.Kind != domain.RouteSettings {
		t.Fatalf("expected RouteSettings, got %+v", got)
	}
	if got := st.SidebarID.Peek(); got != "settings" {
		t.Fatalf("expected SidebarID 'settings', got %q", got)
	}
	if st.SettingsCategory.Peek() != 2 {
		t.Fatalf("expected SettingsCategory 2, got %d", st.SettingsCategory.Peek())
	}

	// SetAppearance, SetLyricsBlur, and lyrics provider order persist into library.json.
	st.SetAppearance("dark")
	st.SetLyricsBlur(false)
	st.SetLyricsShowTranslations(false)
	st.LyricsState.Set(amlyrics.State{
		VideoID: "vid-order",
		Sources: []*amlyrics.SourceResult{
			{Provider: "lrc.red", IsWordSynced: true, Lines: []amlyrics.Line{{Text: "A"}}},
			{Provider: "BetterLyrics", IsWordSynced: true, Lines: []amlyrics.Line{{Text: "B"}}},
		},
		ActiveIndex: 0,
	})
	st.MoveLyricsProvider("betterlyrics", -1)
	if got := st.LyricsProviderOrder.Peek(); got[0] != "betterlyrics" {
		t.Fatalf("expected betterlyrics moved to front, got %v", got)
	}
	if active := st.LyricsState.Peek().Active(); active == nil || active.Provider != "BetterLyrics" {
		t.Fatalf("expected live LyricsState re-ranked to BetterLyrics, got %+v", active)
	}
	if err := lib.SaveSync(domain.LibrarySnapshot{
		Volume:                 st.Volume.Peek(),
		Appearance:             st.Appearance.Peek(),
		DisableLyricsBlur:      !st.LyricsBlur.Peek(),
		HideLyricsTranslations: !st.LyricsShowTranslations.Peek(),
		LyricsProviderOrder:    st.LyricsProviderOrder.Peek(),
	}); err != nil {
		t.Fatalf("SaveSync: %v", err)
	}
	loaded := lib.Load()
	if loaded.Appearance != "dark" || !loaded.DisableLyricsBlur || !loaded.HideLyricsTranslations ||
		len(loaded.LyricsProviderOrder) == 0 || loaded.LyricsProviderOrder[0] != "betterlyrics" {
		t.Fatalf("persisted preferences mismatch: %+v", loaded)
	}
	st.ResetLyricsProviderOrder()
	if got := st.LyricsProviderOrder.Peek(); got[0] != "lrc.red" {
		t.Fatalf("expected default order restored with lrc.red first, got %v", got)
	}

	// OpenPastedURL recognizes Spotify playlist links and routes to RouteSpotifyPlaylist.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`<html><body><script id="__NEXT_DATA__" type="application/json">{"props":{"pageProps":{"state":{"data":{"entity":{"name":"Roadtrip","subtitle":"Ada","trackList":[]}}}}}}</script></body></html>`))
	}))
	defer srv.Close()
	st.SetSpotifyClient(&spotify.Client{HTTPClient: srv.Client(), EmbedBase: srv.URL})

	if ok := st.OpenPastedURL("https://open.spotify.com/playlist/PLROAD123"); !ok {
		t.Fatal("expected OpenPastedURL to accept Spotify playlist link")
	}
	if got := st.Route.Peek(); got.Kind != domain.RouteSpotifyPlaylist || got.ID != "PLROAD123" {
		t.Fatalf("unexpected route after Spotify URL: %+v", got)
	}
	if got := st.SidebarID.Peek(); got != "spotify" {
		t.Fatalf("expected sidebar highlight 'spotify', got %q", got)
	}
}

func TestPlaySpotifyTrackMatchesAndPlaysSelectedTrack(t *testing.T) {
	lib := storage.NewStore(filepath.Join(t.TempDir(), "library.json"))
	defer lib.Close()
	eng := player.NewEngine(nil, nil, domain.LibrarySnapshot{})
	defer eng.Close()
	st := NewStore(nil, eng, nil, lib, domain.LibrarySnapshot{})
	st.SetPoster(func(fn func()) { fn() }, func(string) {})
	st.SetSpotifyMatchCache(spotify.NewMatchCache(t.TempDir()))

	var queried string
	var searchCalls int
	st.spotifySearchFn = func(_ context.Context, query string) ([]domain.Track, error) {
		searchCalls++
		queried = query
		if query == "Dreams Fleetwood Mac" {
			return []domain.Track{{
				ID:      "yt-dreams",
				Title:   "Dreams",
				Artists: []domain.ArtistRef{{Name: "Fleetwood Mac"}},
			}}, nil
		}
		return []domain.Track{{ID: "yt-other", Title: "Other"}}, nil
	}
	st.SpotifyActivePlaylist.Set(&spotify.PlaylistDetail{
		Name: "Chill",
		Tracks: []spotify.TrackItem{
			{Title: "Other", Artists: []string{"Someone"}},
			{Title: "Dreams", Artists: []string{"Fleetwood Mac"}},
		},
	})

	waitPlay := func() player.Snapshot {
		t.Helper()
		deadline := time.Now().Add(2 * time.Second)
		for {
			snap := eng.Snapshot()
			if snap.Current != nil || time.Now().After(deadline) {
				return snap
			}
			time.Sleep(10 * time.Millisecond)
		}
	}

	st.PlaySpotifyTrack(1)
	snap := waitPlay()
	if snap.Current == nil || snap.Current.ID != "yt-dreams" {
		t.Fatalf("current track = %+v, want matched yt-dreams", snap.Current)
	}
	if len(snap.Queue) != 1 || snap.Queue[0].ID != "yt-dreams" {
		t.Fatalf("queue = %+v, want only matched track", snap.Queue)
	}
	if queried != "Dreams Fleetwood Mac" {
		t.Fatalf("search query = %q, want selected track title and artist", queried)
	}
	if searchCalls != 1 {
		t.Fatalf("searchCalls after first play = %d, want 1", searchCalls)
	}
	if st.SpotifyImportBusy.Peek() || st.SpotifyImportProgress.Peek() != "" {
		t.Fatalf("Spotify matching state not cleared: busy=%v progress=%q", st.SpotifyImportBusy.Peek(), st.SpotifyImportProgress.Peek())
	}

	// Second play of the same Spotify track must hit MatchCache without re-searching.
	st.PlaySpotifyTrack(1)
	deadline := time.Now().Add(2 * time.Second)
	for st.SpotifyImportBusy.Peek() && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if searchCalls != 1 {
		t.Fatalf("searchCalls after cached replay = %d, want 1", searchCalls)
	}
}

func TestLosslessConfigRestoreToggleAndSessionPersistence(t *testing.T) {
	lib := storage.NewStore(filepath.Join(t.TempDir(), "library.json"))
	defer lib.Close()
	eng := player.NewEngine(nil, nil, domain.LibrarySnapshot{})
	defer eng.Close()
	st := NewStore(nil, eng, nil, lib, domain.LibrarySnapshot{})
	defer st.CloseIntegrations()
	st.SetPoster(func(fn func()) { fn() }, func(string) {})

	integStore := integrations.NewStore(filepath.Join(t.TempDir(), "integrations.enc"), &memIntegSecrets{})
	cfg := integrations.DefaultConfig()
	cfg.Lossless = integrations.LosslessConfig{
		Enabled: true,
		Session: "saved-session",
		Expires: time.Now().Add(3 * time.Hour).Unix(),
	}
	if err := integStore.Save(cfg); err != nil {
		t.Fatalf("Save: %v", err)
	}
	st.SetIntegrationsStore(integStore)
	st.RestoreIntegrations()

	if !st.LosslessEnabled.Peek() || !st.LosslessConnected.Peek() {
		t.Fatalf("lossless not restored: enabled=%v connected=%v", st.LosslessEnabled.Peek(), st.LosslessConnected.Peek())
	}
	if !st.losslessClient.Available() {
		t.Fatal("lossless client not configured from restored config")
	}

	st.SetLosslessEnabled(false)
	if st.LosslessEnabled.Peek() || st.losslessClient.Available() || !st.LosslessConnected.Peek() {
		t.Fatalf("disabling lossless should keep connected=true while disabling availability: enabled=%v avail=%v connected=%v",
			st.LosslessEnabled.Peek(), st.losslessClient.Available(), st.LosslessConnected.Peek())
	}
	st.SetLosslessEnabled(true)
	if !st.LosslessEnabled.Peek() || !st.losslessClient.Available() || !st.LosslessConnected.Peek() {
		t.Fatal("re-enabling lossless did not restore state/client")
	}

	st.saveLosslessSession(lossless.Session{
		Token:     "fresh-session",
		ExpiresAt: time.Now().Add(4 * time.Hour),
	})
	if !st.LosslessConnected.Peek() || st.losslessClient == nil {
		t.Fatal("saving session did not connect lossless")
	}
	loaded, ok, err := integStore.Load()
	if err != nil || !ok {
		t.Fatalf("Load after session save = (%v, %v)", ok, err)
	}
	if loaded.Lossless.Session != "fresh-session" || !loaded.Lossless.Enabled {
		t.Fatalf("persisted lossless config = %+v", loaded.Lossless)
	}

	st.onLosslessSessionRejected()
	if st.LosslessConnected.Peek() || st.losslessClient.Available() {
		t.Fatal("rejected lossless session was not cleared")
	}

	st.DisconnectLossless()
	loaded, ok, err = integStore.Load()
	if err != nil || !ok {
		t.Fatalf("Load after disconnect = (%v, %v)", ok, err)
	}
	if loaded.Lossless.Enabled || loaded.Lossless.Session != "" || loaded.Lossless.Expires != 0 {
		t.Fatalf("lossless config not cleared: %+v", loaded.Lossless)
	}
}
