package state

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo"

	"takt/internal/auth"
	"takt/internal/cache"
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
	if !st.FullCoverArtwork.Peek() {
		t.Fatal("full-screen Now Playing artwork should be enabled by default")
	}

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
	st.SetFullCoverArtwork(false)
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
		InsetNowPlayingArtwork: !st.FullCoverArtwork.Peek(),
		DisableLyricsBlur:      !st.LyricsBlur.Peek(),
		HideLyricsTranslations: !st.LyricsShowTranslations.Peek(),
		LyricsProviderOrder:    st.LyricsProviderOrder.Peek(),
	}); err != nil {
		t.Fatalf("SaveSync: %v", err)
	}
	loaded := lib.Load()
	if loaded.Appearance != "dark" || !loaded.InsetNowPlayingArtwork || !loaded.DisableLyricsBlur || !loaded.HideLyricsTranslations ||
		len(loaded.LyricsProviderOrder) == 0 || loaded.LyricsProviderOrder[0] != "betterlyrics" {
		t.Fatalf("persisted preferences mismatch: %+v", loaded)
	}
	st.ResetLyricsProviderOrder()
	if got := st.LyricsProviderOrder.Peek(); got[0] != "lrc.red" {
		t.Fatalf("expected default order restored with lrc.red first, got %v", got)
	}

	// 4-way lyrics display mode cycling and persistence.
	st.SetLyricsDisplayMode(domain.LyricsModeBoth)
	if st.LyricsDisplayMode.Peek() != domain.LyricsModeBoth || !st.LyricsShowTranslations.Peek() {
		t.Fatalf("expected Both mode, got %v", st.LyricsDisplayMode.Peek())
	}
	st.CycleLyricsDisplayMode()
	if st.LyricsDisplayMode.Peek() != domain.LyricsModeRomanization || !st.LyricsShowTranslations.Peek() {
		t.Fatalf("expected Romanization mode, got %v", st.LyricsDisplayMode.Peek())
	}
	st.CycleLyricsDisplayMode()
	if st.LyricsDisplayMode.Peek() != domain.LyricsModeTranslation || !st.LyricsShowTranslations.Peek() {
		t.Fatalf("expected Translation mode, got %v", st.LyricsDisplayMode.Peek())
	}
	st.CycleLyricsDisplayMode()
	if st.LyricsDisplayMode.Peek() != domain.LyricsModeOff || st.LyricsShowTranslations.Peek() {
		t.Fatalf("expected Off mode, got %v", st.LyricsDisplayMode.Peek())
	}
	st.SetLyricsTranslationLanguage("id_ID")
	if got := st.LyricsTranslationLanguage.Peek(); got != "id-id" {
		t.Fatalf("expected normalized language id-id, got %q", got)
	}
	st.SetLyricsTranslationLanguage("in")
	if got := st.LyricsTranslationLanguage.Peek(); got != "id" {
		t.Fatalf("expected canonical language id, got %q", got)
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

	// Default mode is Manual.
	if st.LosslessMode.Peek() != domain.LosslessModeManual {
		t.Fatalf("default LosslessMode = %q, want manual", st.LosslessMode.Peek())
	}

	integStore := integrations.NewStore(filepath.Join(t.TempDir(), "integrations.enc"), &memIntegSecrets{})
	cfg := integrations.DefaultConfig()
	// Legacy Enabled: true with empty Mode migrates to Enable.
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

	if st.LosslessMode.Peek() != domain.LosslessModeEnable || !st.LosslessConnected.Peek() {
		t.Fatalf("lossless not restored: mode=%q connected=%v", st.LosslessMode.Peek(), st.LosslessConnected.Peek())
	}
	if !st.losslessClient.Available() {
		t.Fatal("lossless client not configured from restored config")
	}

	st.SetLosslessMode(domain.LosslessModeDisable)
	if st.LosslessMode.Peek() != domain.LosslessModeDisable || st.losslessClient.Available() || !st.LosslessConnected.Peek() {
		t.Fatalf("disabling lossless should keep connected=true while disabling availability: mode=%q avail=%v connected=%v",
			st.LosslessMode.Peek(), st.losslessClient.Available(), st.LosslessConnected.Peek())
	}
	st.SetLosslessMode(domain.LosslessModeManual)
	if st.LosslessMode.Peek() != domain.LosslessModeManual || !st.losslessClient.Available() || !st.LosslessConnected.Peek() {
		t.Fatalf("manual mode did not restore state/client: mode=%q avail=%v connected=%v",
			st.LosslessMode.Peek(), st.losslessClient.Available(), st.LosslessConnected.Peek())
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
	if loaded.Lossless.Session != "fresh-session" || loaded.Lossless.Mode != domain.LosslessModeManual || loaded.Lossless.Enabled {
		t.Fatalf("persisted lossless config = %+v", loaded.Lossless)
	}

	st.onLosslessSessionRejected()
	if st.LosslessConnected.Peek() || st.losslessClient.Available() || st.CurrentTrackLosslessAvailable.Peek() {
		t.Fatal("rejected lossless session was not cleared")
	}

	st.DisconnectLossless()
	loaded, ok, err = integStore.Load()
	if err != nil || !ok {
		t.Fatalf("Load after disconnect = (%v, %v)", ok, err)
	}
	if loaded.Lossless.Mode != domain.LosslessModeManual || loaded.Lossless.Enabled || loaded.Lossless.Session != "" || loaded.Lossless.Expires != 0 {
		t.Fatalf("lossless config not cleared while preserving mode: %+v", loaded.Lossless)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (fn roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return fn(r)
}

func TestManualLosslessUpgradeAndAvailabilityFlow(t *testing.T) {
	libPath := filepath.Join(t.TempDir(), "library.json")
	lib := storage.NewStore(libPath)
	eng := player.NewEngine(nil, nil, domain.LibrarySnapshot{})
	defer eng.Close()
	st := NewStore(nil, eng, nil, lib, domain.LibrarySnapshot{})
	defer st.CloseIntegrations()

	availCh := make(chan bool, 4)
	st.SetPoster(func(fn func()) {
		fn()
		select {
		case availCh <- st.CurrentTrackLosslessAvailable.Peek():
		default:
		}
	}, func(string) {})

	// Auto-connect is skipped in Disable mode.
	autoCalled := false
	st.losslessAutoLoginFn = func(_ *mygo.Window, _ func(string), _ func(string, bool, error)) func() {
		autoCalled = true
		return nil
	}
	st.SetLosslessMode(domain.LosslessModeDisable)
	st.TryAutoConnectLossless()
	if autoCalled {
		t.Fatal("TryAutoConnectLossless must skip when mode is disable")
	}

	// Switch back to Manual and stub Monochrome catalog search returning a playable match.
	st.losslessClient = lossless.NewClient(&http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			rec := httptest.NewRecorder()
			rec.Header().Set("Content-Type", "application/json")
			_, _ = rec.WriteString(`{"tracks":[{"trackId":"mono:99","title":"Neon Sky","artists":[{"name":"Ada"}],"duration":180}]}`)
			return rec.Result(), nil
		}),
	})
	st.SetLosslessMode(domain.LosslessModeManual)
	st.saveLosslessSession(lossless.Session{Token: "sess-1", ExpiresAt: time.Now().Add(time.Hour)})

	tr := domain.Track{ID: "vid-up", Title: "Neon Sky", Artists: []domain.ArtistRef{{Name: "Ada"}}, DurationSec: 180}
	st.CurrentTrack.Set(&tr)
	st.checkCurrentTrackLosslessAvailability(tr)

	deadline := time.After(3 * time.Second)
	for {
		select {
		case got := <-availCh:
			if got {
				goto available
			}
		case <-deadline:
			t.Fatal("timed out waiting for CurrentTrackLosslessAvailable = true")
		}
	}
available:

	st.UpgradeCurrentTrackToLossless()
	if !st.IsTrackLosslessSaved(tr.ID) || st.CurrentTrackLosslessAvailable.Peek() {
		t.Fatalf("expected upgraded track saved and availability cleared: saved=%v avail=%v",
			st.IsTrackLosslessSaved(tr.ID), st.CurrentTrackLosslessAvailable.Peek())
	}

	st.DowngradeCurrentTrackFromLossless()
	if st.IsTrackLosslessSaved(tr.ID) {
		t.Fatal("expected downgraded track removed from saved lossless tracks")
	}
	deadline = time.After(3 * time.Second)
	for {
		select {
		case got := <-availCh:
			if got {
				goto reavailable
			}
		case <-deadline:
			t.Fatal("timed out waiting for CurrentTrackLosslessAvailable restored after downgrade")
		}
	}
reavailable:

	// Re-upgrade, flush to disk, and confirm persistence in library.json.
	st.UpgradeCurrentTrackToLossless()
	lib.Close()
	loaded := storage.NewStore(libPath).Load()
	if len(loaded.LosslessTracks) != 1 || loaded.LosslessTracks[0] != tr.ID {
		t.Fatalf("persisted LosslessTracks = %v, want [%s]", loaded.LosslessTracks, tr.ID)
	}
}

func TestTryAutoConnectLosslessFallsBackToManualSettings(t *testing.T) {
	st := NewStore(nil, nil, nil, nil, domain.LibrarySnapshot{})
	defer st.CloseIntegrations()
	st.SetPoster(func(fn func()) { fn() }, func(string) {})

	called := false
	st.losslessAutoLoginFn = func(_ *mygo.Window, _ func(string), done func(string, bool, error)) func() {
		called = true
		done("", false, context.DeadlineExceeded)
		return nil
	}

	st.TryAutoConnectLossless()

	if !called {
		t.Fatal("expected automatic Monochrome check to start without a valid session")
	}
	if got := st.LosslessStatus.Peek(); !strings.Contains(got, "Connect manually in Settings") {
		t.Fatalf("lossless status = %q, want manual Settings guidance", got)
	}
	if st.IntegrationsBusy.Peek() {
		t.Fatal("automatic connection attempt must not block other integrations")
	}
}

func TestTryAutoConnectLosslessSkipsValidSession(t *testing.T) {
	st := NewStore(nil, nil, nil, nil, domain.LibrarySnapshot{})
	defer st.CloseIntegrations()
	st.losslessClient.Configure(false, "valid-session", time.Now().Add(time.Hour))
	called := false
	st.losslessAutoLoginFn = func(_ *mygo.Window, _ func(string), _ func(string, bool, error)) func() {
		called = true
		return nil
	}

	st.TryAutoConnectLossless()

	if called {
		t.Fatal("automatic check should be skipped when a valid session exists")
	}
}

func TestPerSongLyricsSourcePersistenceAndAutoSelect(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasPrefix(r.URL.Path, "/match.json"):
			_, _ = w.Write([]byte(`{"hits":[{"isrc":"US1234567890"}]}`))
		case strings.HasPrefix(r.URL.Path, "/s/US1234567890.song.json"):
			_, _ = w.Write([]byte(`{"lyrics":{"sync":"word","lines":[{"text":"Word line","begin":1,"end":3,"words":[[{"text":"Word","begin":1,"end":2}],[{"text":"line","begin":2,"end":3}]]}]}}`))
		case strings.HasPrefix(r.URL.Path, "/api/search"):
			_, _ = w.Write([]byte(`[{"syncedLyrics":"[00:01.00]LRCLIB line"}]`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	cacheDir := t.TempDir()
	newFetcher := func(order []string) *amlyrics.Fetcher {
		return amlyrics.NewFetcher(amlyrics.FetcherConfig{
			HTTPClient:       srv.Client(),
			LRCRedBase:       srv.URL,
			BetterLyricsBase: srv.URL,
			BiniLyricsBase:   srv.URL,
			UnisonBase:       srv.URL,
			SimpMusicBase:    srv.URL,
			KPoeBases:        []string{srv.URL},
			LRCLIBBase:       srv.URL,
			KuGouSearchBase:  srv.URL,
			KuGouLyricsBase:  srv.URL,
			MegalobizBase:    srv.URL,
			GeniusBase:       srv.URL,
			CacheDir:         cacheDir,
			CacheTTL:         time.Minute,
			ProviderOrder:    order,
		})
	}
	attachPoster := func(st *Store) <-chan struct{} {
		done := make(chan struct{}, 4)
		st.SetPoster(func(fn func()) {
			fn()
			select {
			case done <- struct{}{}:
			default:
			}
		}, nil)
		return done
	}
	loadWait := func(st *Store, done <-chan struct{}, tr domain.Track) {
		t.Helper()
		st.LoadLyricsForTrack(tr)
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatalf("timed out loading lyrics for %s", tr.ID)
		}
	}

	libPath := filepath.Join(t.TempDir(), "library.json")
	lib1 := storage.NewStore(libPath)
	st1 := NewStore(nil, nil, nil, lib1, domain.LibrarySnapshot{Volume: 0.7})
	st1.SetLyricsTranslator(nil)
	st1.SetLyricsFetcher(newFetcher(nil))
	done1 := attachPoster(st1)

	trackA := domain.Track{ID: "vidA", Title: "Song A", Artists: []domain.ArtistRef{{Name: "Artist A"}}, DurationSec: 180}
	trackB := domain.Track{ID: "Vida", Title: "Song B", Artists: []domain.ArtistRef{{Name: "Artist B"}}, DurationSec: 180}

	// 1. Initial load selects top-ranked lrc.red.
	loadWait(st1, done1, trackA)
	if got := st1.LyricsState.Peek(); got.ActiveIndex != 0 || got.Active() == nil || got.Active().Provider != "lrc.red" {
		t.Fatalf("initial trackA lyrics = idx:%d active:%+v, want lrc.red at 0", got.ActiveIndex, got.Active())
	}

	// 2. Switching source updates live signals and saves per-song override.
	st1.SwitchLyricsSource()
	if got := st1.LyricsState.Peek(); got.ActiveIndex != 1 || got.Active() == nil || got.Active().Provider != "LRCLIB" {
		t.Fatalf("after SwitchLyricsSource trackA = idx:%d active:%+v, want LRCLIB at 1", got.ActiveIndex, got.Active())
	}
	if got := st1.Lyrics.Peek().Source; got != "LRCLIB" {
		t.Fatalf("Lyrics.Source = %q, want LRCLIB", got)
	}

	// 3. Reloading the same track from RAM cache keeps the saved source.
	loadWait(st1, done1, trackA)
	if got := st1.LyricsState.Peek(); got.ActiveIndex != 1 || got.Active() == nil || got.Active().Provider != "LRCLIB" {
		t.Fatalf("cached reload trackA = idx:%d active:%+v, want LRCLIB at 1", got.ActiveIndex, got.Active())
	}

	// 4. Another song (even differing only by ID case) stays on default index 0.
	loadWait(st1, done1, trackB)
	if got := st1.LyricsState.Peek(); got.ActiveIndex != 0 || got.Active() == nil || got.Active().Provider != "lrc.red" {
		t.Fatalf("trackB lyrics = idx:%d active:%+v, want lrc.red at 0", got.ActiveIndex, got.Active())
	}

	lib1.Close()
	loaded := storage.NewStore(libPath).Load()
	if loaded.LyricsSources["vidA"] != "LRCLIB" || len(loaded.LyricsSources) != 1 {
		t.Fatalf("persisted LyricsSources = %+v, want map[vidA:LRCLIB]", loaded.LyricsSources)
	}

	// 5. Simulated restart restores override from disk snapshot and disk lyrics cache.
	lib2 := storage.NewStore(libPath)
	st2 := NewStore(nil, nil, nil, lib2, loaded)
	st2.SetLyricsTranslator(nil)
	st2.SetLyricsFetcher(newFetcher(loaded.LyricsProviderOrder))
	done2 := attachPoster(st2)

	loadWait(st2, done2, trackA)
	if got := st2.LyricsState.Peek(); got.ActiveIndex != 1 || got.Active() == nil || got.Active().Provider != "LRCLIB" {
		t.Fatalf("restarted trackA = idx:%d active:%+v, want LRCLIB at 1", got.ActiveIndex, got.Active())
	}
	if got := st2.Lyrics.Peek().Source; got != "LRCLIB" {
		t.Fatalf("restarted Lyrics.Source = %q, want LRCLIB", got)
	}

	// 6. Global provider reorder preserves the per-song override for trackA.
	st2.SetLyricsProviderOrder([]string{"betterlyrics", "lrc.red", "lrclib"})
	if got := st2.LyricsState.Peek(); got.ActiveIndex != 1 || got.Active() == nil || got.Active().Provider != "LRCLIB" {
		t.Fatalf("after reorder trackA = idx:%d active:%+v, want LRCLIB at 1", got.ActiveIndex, got.Active())
	}

	// 7. Canonical provider match and missing provider fallback behave cleanly.
	stCanon := NewStore(nil, nil, nil, nil, domain.LibrarySnapshot{
		LyricsSources: map[string]string{
			"vidCanon":   "Apple Music",
			"vidMissing": "KuGou",
		},
	})
	sources := []*amlyrics.SourceResult{{Provider: "lrc.red"}, {Provider: "LyricsPlus"}}
	if idx := stCanon.preferredLyricsSourceIndex("vidCanon", sources); idx != 1 {
		t.Fatalf("canonical fallback idx = %d, want 1", idx)
	}
	if idx := stCanon.preferredLyricsSourceIndex("vidMissing", sources); idx != 0 {
		t.Fatalf("missing provider fallback idx = %d, want 0", idx)
	}

	// 8. Cycling back to index 0 clears the saved per-song override on disk.
	st2.SwitchLyricsSource()
	if got := st2.LyricsState.Peek(); got.ActiveIndex != 0 || got.Active() == nil || got.Active().Provider != "lrc.red" {
		t.Fatalf("cycled back trackA = idx:%d active:%+v, want lrc.red at 0", got.ActiveIndex, got.Active())
	}
	lib2.Close()
	if got := storage.NewStore(libPath).Load().LyricsSources; got != nil {
		t.Fatalf("expected LyricsSources cleared after cycling to index 0, got %+v", got)
	}
}

func TestLyricsTranslationVisibilityLanguageSwitchAndProviderOrder(t *testing.T) {
	var edgeCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/edge":
			edgeCalls.Add(1)
			to := r.URL.Query().Get("to")
			var req []string
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			resp := make([]map[string]any, len(req))
			for i, txt := range req {
				out := to + ":" + txt
				if to == "ja" {
					out = txt
				}
				resp[i] = map[string]any{
					"detectedLanguage": map[string]any{"language": "ja", "score": 1.0},
					"translations":     []map[string]any{{"text": out}},
				}
			}
			_ = json.NewEncoder(w).Encode(resp)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	st := NewStore(nil, nil, nil, nil, domain.LibrarySnapshot{
		LyricsDisplayMode:         domain.LyricsModeBoth,
		LyricsTranslationLanguage: "en",
	})
	st.SetLyricsTranslator(amlyrics.NewTranslator(amlyrics.TranslatorConfig{
		HTTPClient:       srv.Client(),
		EdgeTranslateURL: srv.URL + "/edge",
		CacheDir:         t.TempDir(),
	}))
	st.SetPoster(func(fn func()) { fn() }, nil)

	waitIdle := func(timeout time.Duration) {
		t.Helper()
		deadline := time.Now().Add(timeout)
		for time.Now().Before(deadline) {
			if !st.LyricsTranslating.Peek() {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatal("timed out waiting for LyricsTranslating to clear")
	}

	// Visibility gating: hidden lyrics must not trigger translation requests on LoadLyricsForTrack.
	st.SetLyricsVisible(false)
	lyricsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/get") {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"syncedLyrics": "[00:01.00] 君が好き\n[00:04.00] ありがとう\n",
			})
			return
		}
		http.NotFound(w, r)
	}))
	defer lyricsSrv.Close()
	st.SetLyricsFetcher(amlyrics.NewFetcher(amlyrics.FetcherConfig{
		HTTPClient:       lyricsSrv.Client(),
		LRCLIBBase:       lyricsSrv.URL,
		LRCRedBase:       lyricsSrv.URL,
		BetterLyricsBase: lyricsSrv.URL,
		BiniLyricsBase:   lyricsSrv.URL,
		UnisonBase:       lyricsSrv.URL,
		SimpMusicBase:    lyricsSrv.URL,
		KPoeBases:        []string{lyricsSrv.URL},
		KuGouSearchBase:  lyricsSrv.URL,
		KuGouLyricsBase:  lyricsSrv.URL,
		MegalobizBase:    lyricsSrv.URL,
		GeniusBase:       lyricsSrv.URL,
		CacheDir:         t.TempDir(),
	}))
	tr := domain.Track{ID: "vid-tr-1", Title: "Song", Artists: []domain.ArtistRef{{Name: "Artist"}}, DurationSec: 120}
	st.CurrentTrack.Set(&tr)
	st.LoadLyricsForTrack(tr)
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if !st.LyricsState.Peek().Loading && st.LyricsState.Peek().Active() != nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if edgeCalls.Load() != 0 {
		t.Fatalf("expected 0 translation calls while lyrics hidden, got %d", edgeCalls.Load())
	}

	// Opening lyrics triggers on-demand translation & local romanization.
	st.SetLyricsVisible(true)
	waitIdle(5 * time.Second)
	active := st.LyricsState.Peek().Active()
	if active == nil || active.Lines[0].Translation != "en:君が好き" || active.Lines[0].Transliteration == "" {
		t.Fatalf("expected en translation + local romanization, got %+v", active)
	}

	// Switching target language to "id" replaces translations cleanly.
	st.SetLyricsTranslationLanguage("id")
	waitIdle(5 * time.Second)
	active = st.LyricsState.Peek().Active()
	if active == nil || active.Lines[0].Translation != "id:君が好き" || active.TranslationLanguage != "id" {
		t.Fatalf("expected id translation after language switch, got %+v", active)
	}

	// Switching to same language ("ja") clears stale "id" translation back to pristine base lines.
	st.SetLyricsTranslationLanguage("ja")
	waitIdle(5 * time.Second)
	active = st.LyricsState.Peek().Active()
	if active == nil || active.Lines[0].Translation != "" || active.TranslationLanguage != "" {
		t.Fatalf("expected stale translation cleared on SameLanguage, got %+v", active)
	}
	if active.Lines[0].Transliteration == "" {
		t.Fatal("expected romanization preserved after SameLanguage translation clear")
	}

	// SetLyricsProviderOrder re-runs ApplyLyricsTranslations for the newly active provider.
	st.SetLyricsTranslationLanguage("en")
	waitIdle(5 * time.Second)
	st.setLyricsBaseSources("vid-order-tr", []*amlyrics.SourceResult{
		{Provider: "lrc.red", IsWordSynced: true, Lines: []amlyrics.Line{{Text: "君が好き"}}},
		{Provider: "BetterLyrics", IsWordSynced: true, Lines: []amlyrics.Line{{Text: "ありがとう"}}},
	})
	st.LyricsState.Set(amlyrics.State{
		VideoID: "vid-order-tr",
		Sources: []*amlyrics.SourceResult{
			{Provider: "lrc.red", IsWordSynced: true, Lines: []amlyrics.Line{{Text: "君が好き"}}},
			{Provider: "BetterLyrics", IsWordSynced: true, Lines: []amlyrics.Line{{Text: "ありがとう"}}},
		},
		ActiveIndex: 0,
	})
	st.MoveLyricsProvider("betterlyrics", -1)
	waitIdle(5 * time.Second)
	active = st.LyricsState.Peek().Active()
	if active == nil || active.Provider != "BetterLyrics" || active.Lines[0].Translation != "en:ありがとう" {
		t.Fatalf("expected SetLyricsProviderOrder to translate newly active provider, got %+v", active)
	}

	// RefreshCacheSizes includes lyrics-translations directory bytes.
	tempCache := t.TempDir()
	t.Setenv("LOCALAPPDATA", tempCache)
	t.Setenv("XDG_CACHE_HOME", tempCache)
	t.Setenv("HOME", tempCache)
	lyrDir := cache.DefaultDir("lyrics")
	trDir := cache.DefaultDir("lyrics-translations")
	if err := os.MkdirAll(lyrDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(trDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(lyrDir, "a.bin"), make([]byte, 123), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(trDir, "b.bin"), make([]byte, 456), 0o644); err != nil {
		t.Fatal(err)
	}
	st.RefreshCacheSizes()
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if st.LyricsCacheBytes.Peek() == 579 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("expected LyricsCacheBytes=579 (lyrics+lyrics-translations), got %d", st.LyricsCacheBytes.Peek())
}
