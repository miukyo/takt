package state

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"takt/internal/auth"
	"takt/internal/domain"
	"takt/internal/integrations"
	"takt/internal/integrations/discord"
	"takt/internal/integrations/spotify"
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
