package state

import (
	"context"
	"fmt"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/miukyo/innertubex/pages"

	"takt/internal/cache"
	"takt/internal/domain"
	"takt/internal/integrations"
	"takt/internal/integrations/discord"
	"takt/internal/integrations/spotify"
	"takt/internal/lossless"
	"takt/internal/player"
	"takt/internal/ytmusic"
	"takt/plugins/amlyrics"
)

func normalizeAppearance(mode string) string {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "light":
		return "light"
	case "dark":
		return "dark"
	default:
		return "system"
	}
}

// SetIntegrationsStore attaches the encrypted integrations store and initializes Discord workers on desktop.
func (s *Store) SetIntegrationsStore(store *integrations.Store) {
	s.integMu.Lock()
	s.integStore = store
	if s.discordRPC == nil && runtime.GOOS != "android" && runtime.GOOS != "ios" {
		rpc := discord.NewClient(discord.Config{
			Enabled:           s.integCfg.Discord.Enabled,
			AppID:             integrations.DefaultDiscordAppID,
			ActivityType:      s.integCfg.Discord.ActivityType,
			StatusDisplayType: s.integCfg.Discord.StatusDisplayType,
			ShowWhenPaused:    s.integCfg.Discord.ShowWhenPaused,
			ShowListenButton:  s.integCfg.Discord.ShowListenButton,
		})
		rpc.SetOnStatus(func(st discord.Status) {
			s.Post(func() {
				if s.DiscordConnected.Peek() != st.Connected {
					s.DiscordConnected.Set(st.Connected)
				}
				if s.DiscordLastErr.Peek() != st.LastError {
					s.DiscordLastErr.Set(st.LastError)
				}
			})
		})
		s.discordRPC = rpc
	}
	s.integMu.Unlock()
}

// SetSpotifyClient overrides the Spotify API client (primarily for tests).
func (s *Store) SetSpotifyClient(c *spotify.Client) {
	s.integMu.Lock()
	if c != nil {
		s.spotifyClient = c
	}
	s.integMu.Unlock()
}

// SetSpotifyMatchCache overrides the Spotify-to-YouTube-Music match cache (primarily for tests).
func (s *Store) SetSpotifyMatchCache(mc *spotify.MatchCache) {
	s.integMu.Lock()
	s.spotifyMatchCache = mc
	s.integMu.Unlock()
}

func (s *Store) matchCache() *spotify.MatchCache {
	s.integMu.Lock()
	mc := s.spotifyMatchCache
	s.integMu.Unlock()
	return mc
}

// SetOpenExternalFunc overrides the OS browser launcher (primarily for tests).
func (s *Store) SetOpenExternalFunc(fn func(string) error) {
	s.integMu.Lock()
	s.openExternalFn = fn
	s.integMu.Unlock()
}

// RestoreIntegrations decrypts saved integration credentials and applies them to live workers.
func (s *Store) RestoreIntegrations() {
	s.integMu.Lock()
	store := s.integStore
	s.integMu.Unlock()
	if store == nil {
		return
	}
	cfg, ok, err := store.Load()
	if err != nil {
		s.Post(func() {
			s.IntegrationsErr.Set("Could not load saved integrations: " + err.Error())
		})
		return
	}
	if !ok {
		cfg = integrations.DefaultConfig()
	}
	s.integMu.Lock()
	s.integCfg = cfg
	s.integMu.Unlock()
	s.applyLiveIntegrationClients(cfg)
	s.runUI(func() {
		s.syncIntegrationSignals(cfg)
	})
}

// CloseIntegrations stops background polling, clears Discord presence, and closes workers.
func (s *Store) CloseIntegrations() {
	s.cancelLosslessCheck()
	s.integMu.Lock()
	if s.spotifyLoginCancel != nil {
		s.spotifyLoginCancel()
		s.spotifyLoginCancel = nil
	}
	losslessCancel := s.losslessLoginCancel
	s.losslessLoginCancel = nil
	losslessAutoCancel := s.losslessAutoCancel
	s.losslessAutoCancel = nil
	rpc := s.discordRPC
	s.discordRPC = nil
	s.integMu.Unlock()
	if losslessCancel != nil {
		losslessCancel()
	}
	if losslessAutoCancel != nil {
		losslessAutoCancel()
	}
	if rpc != nil {
		rpc.Close()
	}
}

func (s *Store) syncIntegrationSignals(cfg integrations.Config) {
	s.SpotifyConnected.Set(cfg.Spotify.Enabled && strings.TrimSpace(cfg.Spotify.SpDcCookie) != "")
	s.LosslessMode.Set(domain.NormalizeLosslessMode(cfg.Lossless.Mode))
	s.LosslessConnected.Set(s.losslessClient != nil && s.losslessClient.HasSession())
	s.SpotifyDisplayName.Set(cfg.Spotify.DisplayName)
	s.DiscordEnabled.Set(cfg.Discord.Enabled)
	s.DiscordAppID.Set(cfg.Discord.AppID)
	s.DiscordActivityType.Set(cfg.Discord.ActivityType)
	s.DiscordStatusDisplayType.Set(cfg.Discord.StatusDisplayType)
	s.DiscordShowWhenPaused.Set(cfg.Discord.ShowWhenPaused)
	s.DiscordShowListenButton.Set(cfg.Discord.ShowListenButton)
}

func (s *Store) applyLiveIntegrationClients(cfg integrations.Config) {
	s.integMu.Lock()
	rpc := s.discordRPC
	s.integMu.Unlock()

	if rpc != nil {
		rpc.UpdateConfig(discord.Config{
			Enabled:           cfg.Discord.Enabled,
			AppID:             cfg.Discord.AppID,
			ActivityType:      cfg.Discord.ActivityType,
			StatusDisplayType: cfg.Discord.StatusDisplayType,
			ShowWhenPaused:    cfg.Discord.ShowWhenPaused,
			ShowListenButton:  cfg.Discord.ShowListenButton,
		})
	}
	mode := domain.NormalizeLosslessMode(cfg.Lossless.Mode)
	if s.losslessClient != nil {
		var expiresAt time.Time
		if cfg.Lossless.Expires > 0 {
			expiresAt = time.Unix(cfg.Lossless.Expires, 0)
		}
		s.losslessClient.Configure(mode != domain.LosslessModeDisable, cfg.Lossless.Session, expiresAt)
	}
	if s.Player != nil {
		s.Player.SetLosslessMode(mode)
	}
}

func (s *Store) saveIntegrationsData(cfg integrations.Config) error {
	s.integMu.Lock()
	s.integCfg = cfg
	store := s.integStore
	s.integMu.Unlock()
	s.applyLiveIntegrationClients(cfg)
	if store == nil {
		return nil
	}
	return store.Save(cfg)
}

func (s *Store) forwardPlaybackToIntegrations(snap player.Snapshot) {
	s.integMu.Lock()
	rpc := s.discordRPC
	s.integMu.Unlock()

	if rpc != nil {
		if snap.Current != nil {
			rpc.UpdatePlayback(discord.PlaybackState{
				TrackID:    snap.Current.ID,
				Title:      snap.Current.Title,
				Artist:     domain.JoinArtists(snap.Current.Artists),
				Album:      trackAlbumName(*snap.Current),
				ArtworkURL: snap.Current.Thumbnail,
				Position:   snap.Position,
				Duration:   snap.Duration,
				Playing:    snap.Playing,
			})
		} else {
			rpc.Clear()
		}
		st := rpc.Status()
		if s.DiscordConnected.Peek() != st.Connected {
			s.DiscordConnected.Set(st.Connected)
		}
		if s.DiscordLastErr.Peek() != st.LastError {
			s.DiscordLastErr.Set(st.LastError)
		}
	}
}

func trackAlbumName(t domain.Track) string {
	if t.Album == nil {
		return ""
	}
	return strings.TrimSpace(t.Album.Name)
}

// OpenSettings navigates to the dedicated categorized Settings page.
func (s *Store) OpenSettings(category int) {
	if category < 0 || category > 4 {
		category = 0
	}
	if s.FullViewOpen.Peek() {
		s.CloseFullView()
	}
	s.IntegrationsErr.Set("")
	s.IntegrationsStatus.Set("")
	s.SettingsCategory.Set(category)
	s.RefreshCacheSizes()
	s.Navigate(domain.Route{Kind: domain.RouteSettings, Title: "Settings"})
}

// SetAppearance switches between "system", "light", and "dark" themes and persists the choice.
func (s *Store) SetAppearance(mode string) {
	norm := normalizeAppearance(mode)
	if s.Appearance.Peek() == norm {
		return
	}
	s.Appearance.Set(norm)
	s.persistCurrent()
}

// SetFullCoverArtwork controls whether mobile Now Playing artwork fills the screen.
func (s *Store) SetFullCoverArtwork(on bool) {
	if s.FullCoverArtwork.Peek() == on {
		return
	}
	s.FullCoverArtwork.Set(on)
	s.persistCurrent()
}

// SetLyricsBlur enables or disables unfocused lyric blur and persists the choice.
func (s *Store) SetLyricsBlur(on bool) {
	if s.LyricsBlur.Peek() == on {
		return
	}
	s.LyricsBlur.Set(on)
	s.persistCurrent()
}

// SetLyricsDisplayMode updates the 4-way romanization/translation display mode,
// triggers on-demand enrichment when needed, and persists the choice.
func (s *Store) SetLyricsDisplayMode(mode domain.LyricsDisplayMode) {
	norm := domain.NormalizeLyricsDisplayMode(string(mode))
	if s.LyricsDisplayMode.Peek() == norm {
		return
	}
	s.LyricsDisplayMode.Set(norm)
	s.LyricsShowTranslations.Set(norm.Enabled())
	s.persistCurrent()
	s.ApplyLyricsTranslations()
}

// CycleLyricsDisplayMode cycles Both -> Romanization -> Translation -> Off -> Both.
func (s *Store) CycleLyricsDisplayMode() {
	s.SetLyricsDisplayMode(s.LyricsDisplayMode.Peek().Next())
}

// SetLyricsTranslationLanguage sets the preferred translation target language tag
// ("" for system default), re-translates active lyrics if enabled, and persists.
func (s *Store) SetLyricsTranslationLanguage(code string) {
	norm := domain.NormalizeLyricsTranslationLanguage(code)
	if s.LyricsTranslationLanguage.Peek() == norm {
		return
	}
	s.LyricsTranslationLanguage.Set(norm)
	s.persistCurrent()
	s.ApplyLyricsTranslations()
}

// SetLyricsShowTranslations toggles lyric translations/romanization and persists the choice.
func (s *Store) SetLyricsShowTranslations(on bool) {
	if on {
		if !s.LyricsDisplayMode.Peek().Enabled() {
			s.SetLyricsDisplayMode(domain.LyricsModeBoth)
		}
		return
	}
	s.SetLyricsDisplayMode(domain.LyricsModeOff)
}

// ApplyLyricsTranslations fetches missing romanization and/or translation lines on demand
// for the currently displayed lyrics source according to LyricsDisplayMode and LyricsTranslationLanguage.
func (s *Store) ApplyLyricsTranslations() {
	tr := s.lyricsTrans()
	if tr == nil {
		return
	}
	mode := s.LyricsDisplayMode.Peek()
	if !mode.Enabled() {
		s.cancelLyricsTransform()
		return
	}
	cur := s.LyricsState.Peek()
	src := cur.Active()
	if src == nil || len(src.Lines) == 0 {
		return
	}
	prefLang := s.LyricsTranslationLanguage.Peek()
	var preferred []string
	if prefLang != "" {
		preferred = []string{prefLang}
	} else {
		preferred = systemPreferredLanguages()
	}
	targetLang := amlyrics.ResolveTargetLanguage(preferred)

	base := s.lyricsBaseSourceFor(cur.VideoID, cur.ActiveIndex, src.Provider, src)
	if base == nil {
		base = cloneLyricsSource(src)
	}
	needRoman := mode.ShowRomanization() && !amlyrics.LinesHaveTransliteration(src.Lines)
	baseHasTargetTrans := amlyrics.LinesHaveTranslationFor(base.Lines, base.TranslationLanguage, targetLang)
	srcHasTargetTrans := amlyrics.LinesHaveTranslationFor(src.Lines, src.TranslationLanguage, targetLang)
	needTrans := mode.ShowTranslation() && !baseHasTargetTrans && !srcHasTargetTrans

	if !needRoman && !needTrans {
		// Restore pristine base translations if switching back to the provider's native language
		// after previously applying an on-demand translation in a different language.
		if mode.ShowTranslation() && baseHasTargetTrans && !srcHasTargetTrans && src.TranslationLanguage != base.TranslationLanguage {
			s.cancelLyricsTransform()
			restored := cloneLyricsSource(base)
			for i := range restored.Lines {
				if restored.Lines[i].Transliteration == "" && i < len(src.Lines) {
					restored.Lines[i].Transliteration = src.Lines[i].Transliteration
				}
			}
			sources := slices.Clone(cur.Sources)
			sources[cur.ActiveIndex] = restored
			cur.Sources = sources
			s.LyricsState.Set(cur)
		}
		return
	}

	s.cancelMu.Lock()
	if s.lyricsTransCancel != nil {
		s.lyricsTransCancel()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	s.lyricsTransCancel = cancel
	gen := s.lyricsTransGen.Add(1)
	s.cancelMu.Unlock()

	s.LyricsTranslating.Set(true)

	videoID := cur.VideoID
	activeIdx := cur.ActiveIndex
	provider := src.Provider
	baseLangHint := base.Language
	baseLinesSnap := slices.Clone(base.Lines)

	go func() {
		defer cancel()
		var (
			wg       sync.WaitGroup
			romanRes amlyrics.RomanizationResult
			transRes amlyrics.TranslationResult
		)
		if needRoman {
			wg.Add(1)
			go func() {
				defer wg.Done()
				romanRes = tr.RomanizeWithHint(ctx, videoID, baseLinesSnap, targetLang, baseLangHint)
			}()
		}
		if needTrans {
			wg.Add(1)
			go func() {
				defer wg.Done()
				transRes = tr.Translate(ctx, videoID, baseLinesSnap, targetLang)
			}()
		}
		wg.Wait()

		gotRoman := ctx.Err() == nil && needRoman && romanRes.Status == amlyrics.RomanizationOK && len(romanRes.Lines) == len(baseLinesSnap)
		gotTrans := ctx.Err() == nil && needTrans && transRes.Status == amlyrics.TranslationOK && len(transRes.Lines) == len(baseLinesSnap)
		sameLang := ctx.Err() == nil && needTrans && transRes.Status == amlyrics.TranslationSameLanguage
		s.Post(func() {
			if gen != s.lyricsTransGen.Load() {
				return
			}
			s.LyricsTranslating.Set(false)
			if !gotRoman && !gotTrans && !sameLang {
				return
			}
			now := s.LyricsState.Peek()
			if now.VideoID != videoID || now.ActiveIndex != activeIdx {
				return
			}
			active := now.Active()
			if active == nil || active.Provider != provider || len(active.Lines) != len(baseLinesSnap) {
				return
			}
			rebuilt := s.lyricsBaseSourceFor(videoID, activeIdx, provider, active)
			if rebuilt == nil || len(rebuilt.Lines) != len(baseLinesSnap) {
				rebuilt = cloneLyricsSource(active)
			}
			if gotRoman {
				for i := range rebuilt.Lines {
					if rebuilt.Lines[i].Transliteration == "" {
						rebuilt.Lines[i].Transliteration = romanRes.Lines[i].Transliteration
					}
				}
			} else {
				for i := range rebuilt.Lines {
					if rebuilt.Lines[i].Transliteration == "" && i < len(active.Lines) {
						rebuilt.Lines[i].Transliteration = active.Lines[i].Transliteration
					}
				}
			}
			switch {
			case gotTrans:
				rebuilt.TranslationLanguage = targetLang
				for i := range rebuilt.Lines {
					rebuilt.Lines[i].Translation = transRes.Lines[i].Translation
				}
			case sameLang:
				// Clear any stale translation from a prior target language back to pristine base lines.
				rebuilt.TranslationLanguage = base.TranslationLanguage
			default:
				if amlyrics.SameLanguage(active.TranslationLanguage, targetLang) {
					rebuilt.TranslationLanguage = active.TranslationLanguage
					for i := range rebuilt.Lines {
						if i < len(active.Lines) {
							rebuilt.Lines[i].Translation = active.Lines[i].Translation
						}
					}
				}
			}
			sources := slices.Clone(now.Sources)
			sources[activeIdx] = rebuilt
			now.Sources = sources
			s.LyricsState.Set(now)
		})
	}()
}

func (s *Store) cancelLyricsTransform() {
	s.cancelMu.Lock()
	if s.lyricsTransCancel != nil {
		s.lyricsTransCancel()
		s.lyricsTransCancel = nil
	}
	s.lyricsTransGen.Add(1)
	s.cancelMu.Unlock()
	if s.LyricsTranslating != nil {
		s.LyricsTranslating.Set(false)
	}
}

// SetLyricsProviderOrder updates preferred lyrics provider priority, re-ranks loaded sources, and persists.
func (s *Store) SetLyricsProviderOrder(order []string) {
	norm := amlyrics.NormalizeProviderOrder(order)
	if slices.Equal(s.LyricsProviderOrder.Peek(), norm) {
		return
	}
	s.LyricsProviderOrder.Set(norm)
	if f := s.lyricsFetcher(); f != nil {
		f.SetProviderOrder(norm)
	}
	cur := s.LyricsState.Peek()
	if len(cur.Sources) > 1 {
		cur.Sources = amlyrics.RankSources(cur.Sources, norm)
		cur.ActiveIndex = s.preferredLyricsSourceIndex(cur.VideoID, cur.Sources)
		s.LyricsState.Set(cur)
		if src := cur.Active(); src != nil {
			s.Lyrics.Set(domainLyricsFromSource(cur.VideoID, src))
		}
		if s.shouldAutoTranslateLyrics() {
			s.ApplyLyricsTranslations()
		}
	}
	s.persistCurrent()
}

// MoveLyricsProvider shifts provider id by delta positions (-1 up, +1 down) in priority order.
func (s *Store) MoveLyricsProvider(id string, delta int) {
	if delta == 0 {
		return
	}
	cur := amlyrics.NormalizeProviderOrder(s.LyricsProviderOrder.Peek())
	idx := slices.Index(cur, strings.ToLower(strings.TrimSpace(id)))
	if idx < 0 {
		return
	}
	dst := idx + delta
	if dst < 0 {
		dst = 0
	} else if dst >= len(cur) {
		dst = len(cur) - 1
	}
	if dst == idx {
		return
	}
	cur[idx], cur[dst] = cur[dst], cur[idx]
	s.SetLyricsProviderOrder(cur)
}

// ResetLyricsProviderOrder restores the default lyrics provider ranking order.
func (s *Store) ResetLyricsProviderOrder() {
	s.SetLyricsProviderOrder(amlyrics.DefaultProviderOrder())
}

// PruneCaches compacts legacy uncompressed entries and enforces size/TTL limits on DiskCache stores.
func (s *Store) PruneCaches() {
	s.Art.Prune()
	if f := s.lyricsFetcher(); f != nil {
		f.PruneCache()
	}
	if t := s.lyricsTrans(); t != nil {
		t.PruneCache()
	}
	s.pages.Prune()
	s.spotifyMatchCache.Prune()
	if s.Player != nil {
		s.Player.PruneAudioCaches()
	}
}

// RefreshCacheSizes measures the artwork, lyrics, and page disk cache folders in the background.
func (s *Store) RefreshCacheSizes() {
	pageDir := s.pages.Dir()
	go func() {
		artBytes := cache.DirSize(cache.DefaultDir("artwork"))
		lyrBytes := cache.DirSize(cache.DefaultDir("lyrics")) + cache.DirSize(cache.DefaultDir("lyrics-translations"))
		pageBytes := cache.DirSize(pageDir)
		s.Post(func() {
			s.ArtworkCacheBytes.Set(artBytes)
			s.LyricsCacheBytes.Set(lyrBytes)
			s.PageCacheBytes.Set(pageBytes)
		})
	}()
}

// ClearPageCache deletes cached browse, detail, library, and Spotify pages from memory and disk.
func (s *Store) ClearPageCache() {
	s.pages.Clear()
	pageDir := s.pages.Dir()
	go func() {
		pageBytes := cache.DirSize(pageDir)
		s.Post(func() {
			s.PageCacheBytes.Set(pageBytes)
			s.Toast("Page cache cleared")
		})
	}()
}

// ClearArtworkCache deletes cached artwork from memory and disk, then refreshes cache sizes.
func (s *Store) ClearArtworkCache() {
	art := s.Art
	go func() {
		if art != nil {
			art.ClearCache()
		} else {
			cache.CleanDir(cache.DefaultDir("artwork"))
		}
		artBytes := cache.DirSize(cache.DefaultDir("artwork"))
		s.Post(func() {
			s.ArtworkCacheBytes.Set(artBytes)
			s.Toast("Artwork cache cleared")
		})
	}()
}

// ClearLyricsCache deletes cached lyrics from memory and disk, then refreshes cache sizes.
func (s *Store) ClearLyricsCache() {
	f := s.lyricsFetcher()
	t := s.lyricsTrans()
	go func() {
		if f != nil {
			f.ClearCache()
		} else {
			cache.CleanDir(cache.DefaultDir("lyrics"))
		}
		if t != nil {
			t.ClearCache()
		} else {
			cache.CleanDir(cache.DefaultDir("lyrics-translations"))
		}
		lyrBytes := cache.DirSize(cache.DefaultDir("lyrics")) + cache.DirSize(cache.DefaultDir("lyrics-translations"))
		s.Post(func() {
			s.LyricsCacheBytes.Set(lyrBytes)
			s.Toast("Lyrics cache cleared")
		})
	}()
}

// SaveDiscordSettings persists and immediately applies Discord Desktop IPC Rich Presence settings,
// forwarding the current playback snapshot right away so changes take effect without restarting playback.
func (s *Store) SaveDiscordSettings() {
	s.integMu.Lock()
	cfg := s.integCfg
	s.integMu.Unlock()
	cfg.Discord = integrations.DiscordConfig{
		Enabled:           s.DiscordEnabled.Peek(),
		AppID:             integrations.DefaultDiscordAppID,
		ActivityType:      s.DiscordActivityType.Peek(),
		StatusDisplayType: s.DiscordStatusDisplayType.Peek(),
		ShowWhenPaused:    s.DiscordShowWhenPaused.Peek(),
		ShowListenButton:  s.DiscordShowListenButton.Peek(),
	}
	err := s.saveIntegrationsData(cfg)
	s.syncIntegrationSignals(cfg)
	if s.Player != nil {
		s.forwardPlaybackToIntegrations(s.Player.Snapshot())
	}
	if err != nil {
		s.IntegrationsErr.Set(err.Error())
		return
	}
	s.IntegrationsErr.Set("")
}

func (s *Store) ConnectLossless() {
	s.integMu.Lock()
	previousCancel := s.losslessLoginCancel
	s.losslessLoginCancel = nil
	autoCancel := s.losslessAutoCancel
	s.losslessAutoCancel = nil
	loginFn := s.losslessLoginFn
	s.integMu.Unlock()
	if previousCancel != nil {
		previousCancel()
	}
	if autoCancel != nil {
		autoCancel()
	}
	if loginFn == nil {
		return
	}
	s.IntegrationsErr.Set("")
	s.LosslessStatus.Set("")
	s.IntegrationsBusy.Set(true)
	s.IntegrationsStatus.Set("Opening browser check for lossless playback.")

	cancel := loginFn(s.Window(), func(msg string) {
		s.Post(func() { s.IntegrationsStatus.Set(msg) })
	}, func(token string, canceled bool, err error) {
		s.integMu.Lock()
		s.losslessLoginCancel = nil
		s.integMu.Unlock()
		if canceled {
			s.Post(func() {
				s.IntegrationsBusy.Set(false)
				s.IntegrationsStatus.Set("")
			})
			return
		}
		if err != nil {
			s.Post(func() {
				s.IntegrationsBusy.Set(false)
				s.IntegrationsStatus.Set("")
				s.IntegrationsErr.Set(err.Error())
			})
			return
		}
		s.Post(func() { s.IntegrationsStatus.Set("Verifying lossless playback access.") })
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			client := s.losslessClient
			if client == nil {
				s.Post(func() {
					s.IntegrationsBusy.Set(false)
					s.IntegrationsStatus.Set("")
					s.IntegrationsErr.Set("Lossless playback client is unavailable.")
				})
				return
			}
			session, err := client.CreateSession(ctx, token)
			if err != nil {
				s.Post(func() {
					s.IntegrationsBusy.Set(false)
					s.IntegrationsStatus.Set("")
					s.IntegrationsErr.Set(err.Error())
				})
				return
			}
			s.saveLosslessSession(session)
		}()
	})

	s.integMu.Lock()
	s.losslessLoginCancel = cancel
	s.integMu.Unlock()
}

// TryAutoConnectLossless quietly attempts a short Monochrome browser check once per app launch.
func (s *Store) TryAutoConnectLossless() {
	s.integMu.Lock()
	client := s.losslessClient
	mode := domain.NormalizeLosslessMode(s.integCfg.Lossless.Mode)
	skipAuto := mode == domain.LosslessModeDisable ||
		((runtime.GOOS == "android" || runtime.GOOS == "ios") && mode != domain.LosslessModeEnable)
	if skipAuto || client == nil || client.HasSession() || s.losslessAutoTried {
		s.integMu.Unlock()
		return
	}
	loginFn := s.losslessAutoLoginFn
	if loginFn == nil {
		s.integMu.Unlock()
		return
	}
	s.losslessAutoTried = true
	s.integMu.Unlock()

	ctx, cancelCtx := context.WithTimeout(context.Background(), 10*time.Second)
	var challengeMu sync.Mutex
	var cancelChallenge func()
	cancelAuto := func() {
		cancelCtx()
		challengeMu.Lock()
		cancel := cancelChallenge
		challengeMu.Unlock()
		if cancel != nil {
			cancel()
		}
	}
	s.integMu.Lock()
	s.losslessAutoCancel = cancelAuto
	s.integMu.Unlock()
	s.Post(func() { s.LosslessStatus.Set("Checking Monochrome access…") })

	var finished sync.Once
	finish := func(status string) {
		finished.Do(func() {
			cancelCtx()
			s.integMu.Lock()
			s.losslessAutoCancel = nil
			s.integMu.Unlock()
			if status != "" {
				s.Post(func() { s.LosslessStatus.Set(status) })
			}
		})
	}
	cancel := loginFn(s.Window(), func(string) {}, func(token string, canceled bool, err error) {
		if canceled || ctx.Err() == context.Canceled {
			finish("")
			return
		}
		if err != nil {
			finish("Automatic Monochrome check failed: " + err.Error() + ". Connect manually in Settings.")
			return
		}
		if strings.TrimSpace(token) == "" {
			finish("Automatic Monochrome check returned no session. Connect manually in Settings.")
			return
		}
		if ctx.Err() != nil {
			finish("Automatic Monochrome check timed out. Connect manually in Settings.")
			return
		}
		session, err := client.CreateSession(ctx, token)
		if err != nil {
			if ctx.Err() == context.Canceled {
				finish("")
				return
			}
			finish("Could not create a Monochrome session: " + err.Error() + ". Connect manually in Settings.")
			return
		}
		if err := s.saveLosslessSessionWithToast(session, false); err != nil {
			finish("Could not save the Monochrome session: " + err.Error() + ". Connect manually in Settings.")
			return
		}
		finish("")
	})
	challengeMu.Lock()
	cancelChallenge = cancel
	challengeMu.Unlock()
	if ctx.Err() != nil && cancel != nil {
		cancel()
	}
}

func (s *Store) saveLosslessSession(session lossless.Session) {
	_ = s.saveLosslessSessionWithToast(session, true)
}

func (s *Store) saveLosslessSessionWithToast(session lossless.Session, showToast bool) error {
	s.integMu.Lock()
	cfg := s.integCfg
	s.integMu.Unlock()
	mode := domain.NormalizeLosslessMode(cfg.Lossless.Mode)
	if showToast && mode == domain.LosslessModeDisable {
		mode = domain.LosslessModeManual
	}
	cfg.Lossless = integrations.LosslessConfig{
		Mode:    mode,
		Enabled: mode == domain.LosslessModeEnable,
		Session: session.Token,
		Expires: session.ExpiresAt.Unix(),
	}
	err := s.saveIntegrationsData(cfg)
	s.Post(func() {
		s.syncIntegrationSignals(cfg)
		if showToast {
			s.IntegrationsBusy.Set(false)
		}
		if err != nil {
			if showToast {
				s.IntegrationsStatus.Set("")
			}
			s.IntegrationsErr.Set(err.Error())
			return
		}
		if mode == domain.LosslessModeEnable {
			s.IntegrationsStatus.Set("Lossless playback connected. FLAC is tried before YouTube Music.")
		} else {
			s.IntegrationsStatus.Set("Lossless playback connected. Available tracks can be upgraded manually.")
		}
		if showToast {
			s.Toast("Lossless playback connected")
		}
		if cur := s.CurrentTrack.Peek(); cur != nil {
			s.checkCurrentTrackLosslessAvailability(*cur)
		}
	})
	return err
}

func (s *Store) DisconnectLossless() {
	s.cancelLosslessCheck()
	s.integMu.Lock()
	cfg := s.integCfg
	s.integMu.Unlock()
	mode := domain.NormalizeLosslessMode(cfg.Lossless.Mode)
	cfg.Lossless = integrations.LosslessConfig{
		Mode:    mode,
		Enabled: mode == domain.LosslessModeEnable,
	}
	_ = s.saveIntegrationsData(cfg)
	s.syncIntegrationSignals(cfg)
	s.CurrentTrackLosslessAvailable.Set(false)
	s.LosslessStatus.Set("")
	s.IntegrationsStatus.Set("Disconnected lossless playback.")
}

func (s *Store) SetLosslessMode(mode string) {
	norm := domain.NormalizeLosslessMode(mode)
	s.integMu.Lock()
	cfg := s.integCfg
	s.integMu.Unlock()
	if domain.NormalizeLosslessMode(cfg.Lossless.Mode) != norm || cfg.Lossless.Enabled != (norm == domain.LosslessModeEnable) {
		cfg.Lossless.Mode = norm
		cfg.Lossless.Enabled = norm == domain.LosslessModeEnable
		_ = s.saveIntegrationsData(cfg)
	}
	s.syncIntegrationSignals(cfg)
	if norm == domain.LosslessModeManual {
		if cur := s.CurrentTrack.Peek(); cur != nil {
			s.checkCurrentTrackLosslessAvailability(*cur)
			return
		}
	}
	s.cancelLosslessCheck()
	s.CurrentTrackLosslessAvailable.Set(false)
}

func makeLosslessTrackSet(ids []string) map[string]struct{} {
	if len(ids) == 0 {
		return nil
	}
	out := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		if id = strings.TrimSpace(id); id != "" {
			out[id] = struct{}{}
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func (s *Store) cancelLosslessCheck() {
	s.cancelMu.Lock()
	if s.losslessCheckCancel != nil {
		s.losslessCheckCancel()
		s.losslessCheckCancel = nil
	}
	s.losslessCheckGen.Add(1)
	s.cancelMu.Unlock()
}

// IsTrackLosslessSaved reports whether trackID is saved for automatic lossless playback in manual mode.
func (s *Store) IsTrackLosslessSaved(trackID string) bool {
	trackID = strings.TrimSpace(trackID)
	if trackID == "" {
		return false
	}
	s.integMu.Lock()
	_, ok := s.losslessTracks[trackID]
	s.integMu.Unlock()
	return ok
}

func (s *Store) cloneLosslessTracksSlice() []string {
	s.integMu.Lock()
	defer s.integMu.Unlock()
	if len(s.losslessTracks) == 0 {
		return nil
	}
	out := make([]string, 0, len(s.losslessTracks))
	for id := range s.losslessTracks {
		out = append(out, id)
	}
	slices.Sort(out)
	return out
}

func (s *Store) checkCurrentTrackLosslessAvailability(track domain.Track) {
	s.cancelLosslessCheck()
	s.CurrentTrackLosslessAvailable.Set(false)
	if track.ID == "" || track.Title == "" || track.IsEpisode {
		return
	}
	if s.LosslessMode.Peek() != domain.LosslessModeManual {
		return
	}
	if s.losslessClient == nil || !s.losslessClient.Available() {
		return
	}
	if s.IsTrackLosslessSaved(track.ID) {
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	s.cancelMu.Lock()
	s.losslessCheckCancel = cancel
	gen := s.losslessCheckGen.Load()
	s.cancelMu.Unlock()

	client := s.losslessClient
	go func() {
		defer cancel()
		ok, err := client.CheckAvailable(ctx, track)
		if err != nil || ctx.Err() != nil {
			return
		}
		s.Post(func() {
			if gen != s.losslessCheckGen.Load() {
				return
			}
			if s.LosslessMode.Peek() != domain.LosslessModeManual || s.IsTrackLosslessSaved(track.ID) {
				s.CurrentTrackLosslessAvailable.Set(false)
				return
			}
			if cur := s.CurrentTrack.Peek(); cur == nil || cur.ID != track.ID {
				return
			}
			s.CurrentTrackLosslessAvailable.Set(ok)
		})
	}()
}

// UpgradeCurrentTrackToLossless saves the active track for lossless playback and reloads it in place.
func (s *Store) UpgradeCurrentTrackToLossless() {
	tr := s.CurrentTrack.Peek()
	if tr == nil || strings.TrimSpace(tr.ID) == "" {
		return
	}
	id := strings.TrimSpace(tr.ID)
	s.integMu.Lock()
	if s.losslessTracks == nil {
		s.losslessTracks = make(map[string]struct{})
	}
	s.losslessTracks[id] = struct{}{}
	s.integMu.Unlock()
	s.cancelLosslessCheck()
	s.CurrentTrackLosslessAvailable.Set(false)
	s.persistCurrent()
	if s.Player != nil {
		s.Player.SetTrackLossless(id, true)
		s.Player.ReloadCurrentTrack()
	}
}

// DowngradeCurrentTrackFromLossless removes the active track from saved lossless tracks and reloads it from YouTube Music.
func (s *Store) DowngradeCurrentTrackFromLossless() {
	tr := s.CurrentTrack.Peek()
	if tr == nil || strings.TrimSpace(tr.ID) == "" {
		return
	}
	id := strings.TrimSpace(tr.ID)
	s.integMu.Lock()
	delete(s.losslessTracks, id)
	if len(s.losslessTracks) == 0 {
		s.losslessTracks = nil
	}
	s.integMu.Unlock()
	s.persistCurrent()
	if s.Player != nil {
		s.Player.SetTrackLossless(id, false)
		s.Player.ReloadCurrentTrack()
	}
	s.checkCurrentTrackLosslessAvailability(*tr)
}

func (s *Store) onLosslessSessionRejected() {
	s.Post(func() {
		s.cancelLosslessCheck()
		s.CurrentTrackLosslessAvailable.Set(false)
		s.integMu.Lock()
		cfg := s.integCfg
		s.integMu.Unlock()
		if cfg.Lossless.Session == "" && cfg.Lossless.Expires == 0 {
			s.syncIntegrationSignals(cfg)
			return
		}
		cfg.Lossless.Session = ""
		cfg.Lossless.Expires = 0
		_ = s.saveIntegrationsData(cfg)
		s.syncIntegrationSignals(cfg)
		s.LosslessStatus.Set("Session expired — reconnect to resume lossless playback.")
		s.IntegrationsStatus.Set("Lossless session expired. Reconnect to resume FLAC playback.")
	})
}

// ConnectSpotifyWebView launches an ephemeral MyGo WebView for Spotify sign-in.
func (s *Store) ConnectSpotifyWebView() {
	s.integMu.Lock()
	if s.spotifyLoginCancel != nil {
		s.spotifyLoginCancel()
	}
	loginFn := s.spotifyLoginFn
	s.integMu.Unlock()
	if loginFn == nil {
		return
	}
	s.IntegrationsErr.Set("")
	s.IntegrationsBusy.Set(true)
	s.IntegrationsStatus.Set("Opening Spotify sign-in window…")

	cancel := loginFn(s.Window(), func(msg string) {
		s.Post(func() { s.IntegrationsStatus.Set(msg) })
	}, func(spDc, cookieHeader string, canceled bool, err error) {
		s.integMu.Lock()
		s.spotifyLoginCancel = nil
		s.integMu.Unlock()
		if canceled {
			s.Post(func() {
				s.IntegrationsBusy.Set(false)
				s.IntegrationsStatus.Set("")
			})
			return
		}
		if err != nil {
			s.Post(func() {
				s.IntegrationsBusy.Set(false)
				s.IntegrationsStatus.Set("")
				s.IntegrationsErr.Set(err.Error())
			})
			return
		}
		s.saveSpotifySession(spDc, cookieHeader)
	})

	s.integMu.Lock()
	s.spotifyLoginCancel = cancel
	s.integMu.Unlock()
}

// SaveManualSpotifyCookie saves a user-pasted sp_dc cookie.
func (s *Store) SaveManualSpotifyCookie() {
	spDc := strings.TrimSpace(s.SpotifySpDcInput.Peek())
	if spDc == "" {
		s.IntegrationsErr.Set("Paste your Spotify sp_dc cookie value first.")
		return
	}
	s.IntegrationsErr.Set("")
	s.IntegrationsBusy.Set(true)
	s.saveSpotifySession(spDc, "sp_dc="+spDc)
}

func (s *Store) saveSpotifySession(spDc, cookieHeader string) {
	s.integMu.Lock()
	cfg := s.integCfg
	s.spotifyToken = spotify.TokenInfo{}
	s.spotifyClientToken = ""
	s.integMu.Unlock()
	cfg.Spotify = integrations.SpotifyConfig{
		Enabled:      true,
		SpDcCookie:   spDc,
		CookieHeader: cookieHeader,
		DisplayName:  cfg.Spotify.DisplayName,
		SavedAt:      time.Now().Unix(),
	}
	err := s.saveIntegrationsData(cfg)
	s.Post(func() {
		s.syncIntegrationSignals(cfg)
		s.IntegrationsBusy.Set(false)
		s.SpotifySpDcInput.Set("")
		if err != nil {
			s.IntegrationsErr.Set(err.Error())
			return
		}
		s.IntegrationsStatus.Set("Spotify connected · syncing library…")
		s.Toast("Spotify connected")
		s.SyncSpotifyLibrary()
	})
}

// DisconnectSpotify clears stored Spotify cookies and resets synced playlists.
func (s *Store) DisconnectSpotify() {
	s.integMu.Lock()
	cfg := s.integCfg
	s.spotifyToken = spotify.TokenInfo{}
	s.spotifyClientToken = ""
	s.integMu.Unlock()
	cfg.Spotify = integrations.SpotifyConfig{}
	_ = s.saveIntegrationsData(cfg)
	s.syncIntegrationSignals(cfg)
	s.SpotifyPlaylists.Set([]spotify.PlaylistSummary{})
	s.pages.Delete(libSpotifyPlaylistsKey)
	s.SpotifyActivePlaylist.Set(nil)
	s.IntegrationsStatus.Set("Disconnected from Spotify.")
}

func (s *Store) ensureSpotifyTokens(ctx context.Context) (accessToken, clientToken string, err error) {
	s.integMu.Lock()
	cfg := s.integCfg
	tok := s.spotifyToken
	ct := s.spotifyClientToken
	harvest := s.spotifyHarvestFn
	cl := s.spotifyClient
	s.integMu.Unlock()

	if tok.Valid(time.Now()) && ct != "" {
		return tok.AccessToken, ct, nil
	}
	if cfg.Spotify.SpDcCookie == "" && cfg.Spotify.CookieHeader == "" {
		return "", "", fmt.Errorf("Spotify is not connected")
	}
	tok, err = harvest(ctx, cfg.Spotify.SpDcCookie, cfg.Spotify.CookieHeader)
	if err != nil {
		return "", "", err
	}
	if tok.ClientID != "" && cl != nil {
		if minted, mErr := cl.MintClientToken(ctx, tok.ClientID); mErr == nil {
			ct = minted
		}
	}
	s.integMu.Lock()
	s.spotifyToken = tok
	s.spotifyClientToken = ct
	s.integMu.Unlock()
	return tok.AccessToken, ct, nil
}

// SyncSpotifyLibrary fetches the connected user's Spotify playlists and Liked Songs.
func (s *Store) SyncSpotifyLibrary() {
	if !s.SpotifyConnected.Peek() {
		return
	}
	s.SpotifyLoading.Set(true)
	s.SpotifyErr.Set("")

	epoch := s.pages.Epoch()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
		defer cancel()
		tok, ct, err := s.ensureSpotifyTokens(ctx)
		if err != nil {
			s.Post(func() {
				s.SpotifyLoading.Set(false)
				s.SpotifyErr.Set(err.Error())
			})
			return
		}
		s.integMu.Lock()
		cl := s.spotifyClient
		cfg := s.integCfg
		s.integMu.Unlock()
		lib, err := cl.FetchLibrary(ctx, tok, ct)
		if err != nil {
			s.Post(func() {
				s.SpotifyLoading.Set(false)
				s.SpotifyErr.Set("Could not sync Spotify library: " + err.Error())
			})
			return
		}
		updatedName := false
		if lib.DisplayName != "" && lib.DisplayName != cfg.Spotify.DisplayName {
			cfg.Spotify.DisplayName = lib.DisplayName
			_ = s.saveIntegrationsData(cfg)
			updatedName = true
		}
		s.pages.PutEpoch(epoch, libSpotifyPlaylistsKey, lib.Playlists, nil)
		s.Post(func() {
			if updatedName {
				s.syncIntegrationSignals(cfg)
			}
			s.SpotifyPlaylists.Set(lib.Playlists)
			s.SpotifyLoading.Set(false)
			s.SpotifyErr.Set("")
		})
	}()
}

// OpenSpotifyPlaylist navigates to a Spotify playlist detail route.
func (s *Store) OpenSpotifyPlaylist(id, title string) {
	if strings.TrimSpace(id) == "" {
		return
	}
	if strings.TrimSpace(title) == "" {
		title = "Spotify Playlist"
	}
	s.Navigate(domain.Route{
		Kind:  domain.RouteSpotifyPlaylist,
		ID:    id,
		Title: title,
	})
}

// ImportSpotifyPublicURL parses a pasted public Spotify playlist URL and opens it.
func (s *Store) ImportSpotifyPublicURL(raw string) bool {
	id, ok := spotify.ParseSpotifyPlaylistURL(raw)
	if !ok {
		s.SpotifyErr.Set("Enter a valid Spotify playlist URL (e.g. https://open.spotify.com/playlist/...).")
		return false
	}
	s.SpotifyErr.Set("")
	s.SpotifyURLInput.Set("")
	s.OpenSpotifyPlaylist(id, "Spotify Playlist")
	return true
}

func (s *Store) fetchSpotifyPlaylist(ctx context.Context, id string) (*spotify.PlaylistDetail, error) {
	s.integMu.Lock()
	cl := s.spotifyClient
	connected := s.integCfg.Spotify.Enabled && s.integCfg.Spotify.SpDcCookie != ""
	s.integMu.Unlock()

	if connected {
		if tok, ct, tErr := s.ensureSpotifyTokens(ctx); tErr == nil {
			return cl.FetchPlaylist(ctx, tok, ct, id)
		} else if id == "__liked__" {
			return nil, tErr
		}
		return cl.FetchPublicPlaylist(ctx, id, "", "")
	}
	if id == "__liked__" {
		return nil, fmt.Errorf("Connect Spotify in Settings to view Liked Songs.")
	}
	return cl.FetchPublicPlaylist(ctx, id, "", "")
}

func (s *Store) loadSpotifyPlaylist(id, title string, forceRefresh bool) {
	key := spotifyPlaylistCacheKey(id)
	if !forceRefresh {
		var cached spotify.PlaylistDetail
		if _, ok := s.pages.Get(key, &cached); ok {
			s.SpotifyErr.Set("")
			s.SpotifyActivePlaylist.Set(&cached)
			s.SpotifyLoading.Set(false)
			s.pages.Enqueue(key, func(ctx context.Context) (any, *pages.PageContinuation, error) {
				detail, err := s.fetchSpotifyPlaylist(ctx, id)
				if err != nil {
					return nil, nil, err
				}
				return detail, nil, nil
			}, nil)
			return
		}
	}
	s.SpotifyLoading.Set(true)
	s.SpotifyErr.Set("")
	s.SpotifyActivePlaylist.Set(&spotify.PlaylistDetail{ID: id, Name: title})

	epoch := s.pages.Epoch()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
		defer cancel()
		detail, err := s.fetchSpotifyPlaylist(ctx, id)
		if err == nil && detail != nil {
			s.pages.PutEpoch(epoch, key, detail, nil)
		}
		s.Post(func() {
			s.SpotifyLoading.Set(false)
			if err != nil {
				s.SpotifyErr.Set(err.Error())
				return
			}
			s.SpotifyActivePlaylist.Set(detail)
		})
	}()
}

// PlaySpotifyPlaylist matches the active Spotify playlist onto YouTube Music and begins playback.
func (s *Store) PlaySpotifyPlaylist() {
	pl := s.SpotifyActivePlaylist.Peek()
	if pl == nil || len(pl.Tracks) == 0 || (s.YT == nil && s.spotifySearchFn == nil) || s.Player == nil || s.SpotifyImportBusy.Peek() {
		return
	}
	s.SpotifyImportBusy.Set(true)
	s.SpotifyImportProgress.Set(fmt.Sprintf("Matching 0 / %d tracks…", len(pl.Tracks)))

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		defer cancel()
		matched := spotify.ResolveTracksCached(ctx, pl.Tracks, 4, s.matchCache(), s.spotifySearch, func(done, total int) {
			s.Post(func() {
				s.SpotifyImportProgress.Set(fmt.Sprintf("Matching %d / %d tracks…", done, total))
			})
		})
		s.Post(func() {
			s.SpotifyImportBusy.Set(false)
			s.SpotifyImportProgress.Set("")
			if len(matched) == 0 {
				s.Toast("No matching YouTube Music tracks found.")
				return
			}
			s.Player.PlayTracks(matched, 0, false)
			s.Toast(fmt.Sprintf("Playing %d matched tracks from Spotify", len(matched)))
		})
	}()
}

// PlaySpotifyTrack matches the selected track from the active Spotify playlist onto YouTube
// Music and plays it immediately.
func (s *Store) PlaySpotifyTrack(index int) {
	pl := s.SpotifyActivePlaylist.Peek()
	if pl == nil || index < 0 || index >= len(pl.Tracks) || s.Player == nil || s.SpotifyImportBusy.Peek() {
		return
	}
	if s.YT == nil && s.spotifySearchFn == nil {
		return
	}
	spTrack := pl.Tracks[index]
	s.SpotifyImportBusy.Set(true)
	s.SpotifyImportProgress.Set(fmt.Sprintf("Matching %s…", spTrack.Title))

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		matched, ok := spotify.MatchTrackCached(ctx, spTrack, s.matchCache(), s.spotifySearch)
		s.Post(func() {
			s.SpotifyImportBusy.Set(false)
			s.SpotifyImportProgress.Set("")
			if !ok {
				s.Toast("No matching YouTube Music track found.")
				return
			}
			s.Player.PlayTracks([]domain.Track{matched}, 0, false)
			s.Toast("Playing " + matched.Title)
		})
	}()
}

// ImportSpotifyToYouTubePlaylist matches all tracks in the active Spotify playlist and creates
// a synced YouTube Music playlist containing them.
func (s *Store) ImportSpotifyToYouTubePlaylist() {
	pl := s.SpotifyActivePlaylist.Peek()
	if pl == nil || len(pl.Tracks) == 0 || s.YT == nil || s.SpotifyImportBusy.Peek() {
		return
	}
	if !s.IsSignedInPeek() {
		s.OpenAuthDialog()
		return
	}
	s.SpotifyImportBusy.Set(true)
	s.SpotifyImportProgress.Set(fmt.Sprintf("Matching 0 / %d tracks…", len(pl.Tracks)))

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
		defer cancel()
		matched := spotify.ResolveTracksCached(ctx, pl.Tracks, 4, s.matchCache(), s.spotifySearch, func(done, total int) {
			s.Post(func() {
				s.SpotifyImportProgress.Set(fmt.Sprintf("Matching %d / %d tracks…", done, total))
			})
		})
		if len(matched) == 0 {
			s.Post(func() {
				s.SpotifyImportBusy.Set(false)
				s.SpotifyImportProgress.Set("")
				s.SpotifyErr.Set("Could not match any Spotify tracks on YouTube Music.")
			})
			return
		}
		s.Post(func() {
			s.SpotifyImportProgress.Set(fmt.Sprintf("Creating playlist (%d tracks)…", len(matched)))
		})
		newID, err := s.YT.CreatePlaylist(ctx, pl.Name)
		if err != nil {
			s.Post(func() {
				s.SpotifyImportBusy.Set(false)
				s.SpotifyImportProgress.Set("")
				s.SpotifyErr.Set("Could not create YouTube Music playlist: " + err.Error())
			})
			return
		}
		videoIDs := make([]string, 0, len(matched))
		for _, t := range matched {
			if t.ID != "" {
				videoIDs = append(videoIDs, t.ID)
			}
		}
		if err := s.YT.AddSongsToPlaylist(ctx, newID, videoIDs...); err != nil {
			s.Post(func() {
				s.SpotifyImportBusy.Set(false)
				s.SpotifyImportProgress.Set("")
				s.SpotifyErr.Set("Playlist created, but adding tracks failed: " + err.Error())
			})
			return
		}
		s.Post(func() {
			s.SpotifyImportBusy.Set(false)
			s.SpotifyImportProgress.Set("")
			s.Toast(fmt.Sprintf("Imported %d tracks to %s", len(videoIDs), pl.Name))
			s.SyncPlaylists()
			s.Navigate(domain.Route{Kind: domain.RoutePlaylist, ID: newID, Title: pl.Name})
		})
	}()
}

func (s *Store) spotifySearch(ctx context.Context, query string) ([]domain.Track, error) {
	if s.spotifySearchFn != nil {
		return s.spotifySearchFn(ctx, query)
	}
	return s.searchTracksForSpotify(ctx, query)
}

func (s *Store) searchTracksForSpotify(ctx context.Context, query string) ([]domain.Track, error) {
	if s.YT == nil {
		return nil, fmt.Errorf("ytmusic client unavailable")
	}
	res, err := s.YT.Search(ctx, query, ytmusic.ScopeSongs)
	if err != nil {
		return nil, err
	}
	var tracks []domain.Track
	for _, sec := range res.Sections {
		for _, it := range sec.Items {
			if it.Kind != domain.KindSong && it.Kind != domain.KindEpisode {
				continue
			}
			if it.Track != nil || it.ID != "" {
				tracks = append(tracks, it.ToTrack())
			}
		}
	}
	return tracks, nil
}
