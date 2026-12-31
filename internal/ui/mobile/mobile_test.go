package mobile

import (
	"fmt"
	"math"
	"path/filepath"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"takt/internal/domain"
	"takt/internal/player"
	"takt/internal/state"
	"takt/internal/storage"
	"takt/internal/ui/dialogs"
	"takt/internal/ui/fonts"
	"takt/internal/ui/theme"
)

func sampleTracks() (domain.Track, domain.Track) {
	t1 := domain.Track{
		ID: "m-track-1", Title: "Midnight Drive",
		Artists: []domain.ArtistRef{{ID: "UC1", Name: "Neon Pulse"}},
		Album:   &domain.AlbumRef{ID: "MPRE1", Name: "After Hours"}, DurationSec: 215,
	}
	t2 := domain.Track{
		ID: "m-track-2", Title: "Quiet Rain",
		Artists: []domain.ArtistRef{{ID: "UC2", Name: "Soft Echo"}}, DurationSec: 184,
	}
	return t1, t2
}

func newMobileTester(t *testing.T, withPlayer bool) (*state.Store, *ui.Tester) {
	t.Helper()
	lib := storage.NewStore(filepath.Join(t.TempDir(), "library.json"))
	t.Cleanup(lib.Close)

	track1, track2 := sampleTracks()
	snap := domain.LibrarySnapshot{
		Volume:         0.75,
		Favorites:      []domain.Track{track1},
		Recent:         []domain.Track{track1, track2},
		RecentSearches: []string{"ambient synth", "late night jazz"},
	}
	var eng *player.Engine
	if withPlayer {
		eng = player.NewEngine(nil, nil, snap)
		t.Cleanup(eng.Close)
	}
	st := state.NewStore(nil, eng, nil, lib, snap)
	st.SetLyricsTranslator(nil)
	st.BrowseData.Set(domain.BrowseData{
		Title: "Home",
		Chips: []domain.BrowseLink{{Title: "Relax", Params: "relax-1"}, {Title: "Focus", Params: "focus-1"}},
		Sections: []domain.Section{
			{
				Title: "Quick Picks",
				Items: []domain.ShelfItem{
					{Kind: domain.KindSong, ID: track1.ID, Title: track1.Title, Subtitle: "Neon Pulse", DurationSec: track1.DurationSec, Track: &track1},
					{Kind: domain.KindSong, ID: track2.ID, Title: track2.Title, Subtitle: "Soft Echo", DurationSec: track2.DurationSec, Track: &track2},
				},
			},
			{
				Title: "Recommended Albums",
				Items: []domain.ShelfItem{{Kind: domain.KindAlbum, ID: "MPRE1", Title: "After Hours", Subtitle: "Neon Pulse · 2026"}},
			},
		},
	})
	st.CurrentTrack.Set(&track1)
	st.DurationSec.Set(215)
	st.PositionSec.Set(42)
	st.Progress.Set(42.0 / 215.0)
	st.Queue.Set([]domain.Track{track1, track2})
	st.QueueIndex.Set(0)
	st.Lyrics.Set(domain.LyricsData{
		VideoID: track1.ID,
		Synced: []domain.LyricLine{
			{Text: "First line under city lights", StartMs: 0, EndMs: 50000},
			{Text: "Second line fades into dawn", StartMs: 50000, EndMs: 120000},
		},
	})

	tt := ui.NewTester(func() {
		_ = fonts.Register()
		c := ui.Current()
		st.SetPoster(c.Post, c.Toast)
		ui.OnCleanup(func() { st.SetPoster(nil, nil) })
		ui.Effect(func() {
			prefs := c.Preferences()
			prefs.Accent = s.Color{}
			light, dark := theme.Light().WithPreferences(prefs), theme.Dark().WithPreferences(prefs)
			switch st.Appearance.Get() {
			case "light":
				c.SetTheme(light)
			case "dark":
				c.SetTheme(dark)
			default:
				c.SetThemes(light, dark)
			}
		})
		View(st)
		dialogs.OpenURLDialog(st)
		dialogs.AuthDialog(st)
		dialogs.PlaylistPickerDialog(st)
		dialogs.PlaylistCreateDialog(st)
		dialogs.PlaylistEditDialog(st)
		dialogs.EqualizerDialog(st)
		dialogs.UpdateDialog(st)
	}, 390, 844)
	tt.SetInsets(47, 0, 34, 0)
	return st, tt
}

func checkMobileHygiene(t *testing.T, tt *ui.Tester) {
	t.Helper()
	if u := tt.Untracked(); len(u) > 0 {
		t.Errorf("untracked signal reads: %v", u)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Errorf("static effects: %v", se)
	}
}

func mustClick(t *testing.T, tt *ui.Tester, label string) {
	t.Helper()
	if err := tt.Click(label); err != nil {
		t.Fatalf("click %q: %v", label, err)
	}
}

func mustHaveTexts(t *testing.T, tt *ui.Tester, ctx string, wants ...string) {
	t.Helper()
	for _, want := range wants {
		if !tt.HasText(want) {
			t.Fatalf("%s missing %q, texts=%q", ctx, want, tt.Texts())
		}
	}
}

func TestMobileNavigationTabsAndBackStack(t *testing.T) {
	st, tt := newMobileTester(t, false)
	tt.SetDark(false)
	tt.Advance(32 * time.Millisecond)
	mustHaveTexts(t, tt, "home", "Quick Picks", "Midnight Drive")

	tt.SetDark(true)
	tt.Advance(32 * time.Millisecond)

	st.BrowseData.Set(domain.BrowseData{
		Title: "Moods & Genres",
		Sections: []domain.Section{{
			Title: "Moods & Moments",
			Items: []domain.ShelfItem{
				{Kind: domain.KindBrowseLink, ID: "FEmusic_mood_chill", Title: "Chill", HasColor: true, Color: 0xFF6B8EB8},
				{Kind: domain.KindBrowseLink, ID: "FEmusic_mood_focus", Title: "Focus", HasColor: true, Color: 0xFF8B7BAE},
			},
		}},
	})
	mustClick(t, tt, "Explore")
	tt.Advance(320 * time.Millisecond)
	mustHaveTexts(t, tt, "explore", "Explore", "Chill", "Focus")
	mustClick(t, tt, "Charts")
	tt.Advance(64 * time.Millisecond)
	if got := st.Route.Peek().Kind; got != domain.RouteCharts {
		t.Fatalf("Route.Kind = %v, want RouteCharts", got)
	}

	mustClick(t, tt, "Library")
	tt.Advance(320 * time.Millisecond)
	mustHaveTexts(t, tt, "library hub", "Library", "Favorites", "Recently Played", "Playlists", "Albums", "Artists", "Songs", "Spotify")
	mustClick(t, tt, "Favorites")
	tt.Advance(320 * time.Millisecond)
	if st.Route.Peek().Kind != domain.RouteFavorites {
		t.Fatalf("Route.Kind = %v, want RouteFavorites", st.Route.Peek().Kind)
	}
	mustHaveTexts(t, tt, "favorites", "Midnight Drive")
	mustClick(t, tt, "Back")
	tt.Advance(320 * time.Millisecond)
	if st.Route.Peek().Kind != domain.RouteLibrary {
		t.Fatalf("after Back Route.Kind = %v, want RouteLibrary", st.Route.Peek().Kind)
	}

	mustClick(t, tt, "Search")
	tt.Advance(320 * time.Millisecond)
	mustHaveTexts(t, tt, "search", "Recent Searches")
	mustClick(t, tt, "Search YouTube Music")
	tt.Type("miles davis")
	if got := st.SearchQuery.Peek(); got != "miles davis" {
		t.Fatalf("SearchQuery = %q, want %q", got, "miles davis")
	}

	mustClick(t, tt, "Settings")
	tt.Advance(320 * time.Millisecond)
	if st.Route.Peek().Kind != domain.RouteSettings {
		t.Fatalf("Route.Kind = %v, want RouteSettings", st.Route.Peek().Kind)
	}
	mustHaveTexts(t, tt, "settings", "Appearance", "Audio & Playback", "Lyrics", "Storage & Cache", "About Takt")
	mustClick(t, tt, "Back")
	tt.Advance(320 * time.Millisecond)
	checkMobileHygiene(t, tt)
}

func TestMobileKeyBackBehavior(t *testing.T) {
	st, tt := newMobileTester(t, false)
	tt.Advance(32 * time.Millisecond)

	tt.Key(0, ui.KeyBack)
	tt.Advance(64 * time.Millisecond)
	if st.Route.Peek().Kind != domain.RouteHome {
		t.Fatalf("after KeyBack on Home, route = %v", st.Route.Peek().Kind)
	}

	st.OpenSettings(0)
	tt.Advance(320 * time.Millisecond)
	tt.Key(0, ui.KeyBack)
	tt.Advance(320 * time.Millisecond)
	if st.Route.Peek().Kind != domain.RouteHome {
		t.Fatalf("after KeyBack on Settings, route = %v", st.Route.Peek().Kind)
	}

	st.Navigate(domain.Route{Kind: domain.RouteAlbum, ID: "MPRE1", Title: "After Hours"})
	tt.Advance(320 * time.Millisecond)
	st.OpenFullView(0)
	tt.Advance(320 * time.Millisecond)
	tt.Key(0, ui.KeyBack)
	tt.Advance(320 * time.Millisecond)
	if st.FullViewOpen.Peek() || st.Route.Peek().Kind != domain.RouteAlbum {
		t.Fatalf("first KeyBack: fullView=%v route=%v", st.FullViewOpen.Peek(), st.Route.Peek().Kind)
	}
	tt.Key(0, ui.KeyBack)
	tt.Advance(320 * time.Millisecond)
	if st.Route.Peek().Kind != domain.RouteHome {
		t.Fatalf("second KeyBack route = %v, want RouteHome", st.Route.Peek().Kind)
	}
	checkMobileHygiene(t, tt)
}

func TestMobileMiniPlayerAndNowPlayingSheet(t *testing.T) {
	st, tt := newMobileTester(t, true)
	st.SetLyricsFetcher(nil)
	track1, track2 := sampleTracks()
	st.Player.PlayTracks([]domain.Track{track1, track2}, 0, false)
	tt.Advance(32 * time.Millisecond)
	st.DurationSec.Set(215)
	st.PositionSec.Set(42)
	st.Progress.Set(42.0 / 215.0)

	miniRect, ok := tt.Find("Open Now Playing")
	if !ok {
		t.Fatalf("missing MiniPlayer, texts=%q", tt.Texts())
	}
	navRect, ok := tt.Find("Main Navigation")
	if !ok || miniRect.Y+miniRect.H > navRect.Y {
		t.Fatalf("expected MiniPlayer above BottomBar, mini=%+v nav=%+v", miniRect, navRect)
	}

	mustClick(t, tt, "Open Now Playing")
	tt.Advance(340 * time.Millisecond)
	if !st.FullViewOpen.Peek() {
		t.Fatal("expected FullViewOpen = true")
	}
	previewBefore, ok := tt.Find("Open Synced Lyrics")
	if !ok {
		t.Fatalf("missing reserved inline lyric preview slot, texts=%q", tt.Texts())
	}

	st.Lyrics.Set(domain.LyricsData{
		VideoID: track1.ID,
		Synced: []domain.LyricLine{
			{Text: "First line under city lights", StartMs: 0, EndMs: 50000},
			{Text: "Second line fades into dawn", StartMs: 50000, EndMs: 120000},
		},
	})
	tt.Advance(32 * time.Millisecond)
	mustHaveTexts(t, tt, "inline lyric", "First line under city lights")
	previewAfter, ok := tt.Find("Open Synced Lyrics")
	if !ok || previewAfter.Y-previewBefore.Y < -1 || previewAfter.Y-previewBefore.Y > 1 || previewAfter.H != previewBefore.H {
		t.Fatalf("inline lyric preview slot shifted: before=%+v after=%+v", previewBefore, previewAfter)
	}

	mustClick(t, tt, "Open Synced Lyrics")
	tt.Advance(300 * time.Millisecond)
	mustHaveTexts(t, tt, "synced lyrics", "Second line fades into dawn")

	mustClick(t, tt, "Now Playing Queue")
	tt.Advance(300 * time.Millisecond)
	mustHaveTexts(t, tt, "queue", "Playing Next", "Quiet Rain")

	if _, ok := tt.Find("Now Playing Equalizer"); ok {
		t.Fatal("expected Now Playing Equalizer button removed from bottom bar")
	}
	mustClick(t, tt, "Now Playing More Options")
	tt.Advance(100 * time.Millisecond)
	mustClick(t, tt, "Equalizer…")
	tt.Advance(300 * time.Millisecond)
	if !st.EqualizerDialogOpen.Peek() {
		t.Fatal("expected EqualizerDialogOpen = true")
	}
	tt.Key(0, ui.KeyEscape)
	tt.Advance(220 * time.Millisecond)
	if st.EqualizerDialogOpen.Peek() {
		t.Fatal("expected Equalizer dialog dismissed on Escape")
	}

	mustClick(t, tt, "Close Now Playing")
	tt.Advance(320 * time.Millisecond)
	if st.FullViewOpen.Peek() {
		t.Fatal("expected FullViewOpen = false after close")
	}

	miniRect, ok = tt.Find("Open Now Playing")
	if !ok {
		t.Fatal("expected MiniPlayer visible after closing Now Playing")
	}
	cy := miniRect.Y + miniRect.H/2
	tt.FingerDown(ui.Point{X: miniRect.X + miniRect.W*0.75, Y: cy})
	tt.FingerMove(ui.Point{X: miniRect.X + miniRect.W*0.45, Y: cy})
	tt.FingerMove(ui.Point{X: miniRect.X + miniRect.W*0.15, Y: cy})
	tt.FingerUp(ui.Point{X: miniRect.X + miniRect.W*0.15, Y: cy})
	tt.Advance(64 * time.Millisecond)
	checkMobileHygiene(t, tt)
}

func TestMobileNowPlayingArtworkIsFullBleedSquare(t *testing.T) {
	st, tt := newMobileTester(t, false)
	st.Playing.Set(true)
	st.OpenFullView(0)
	tt.Advance(500 * time.Millisecond)

	artwork, ok := tt.Find("Now Playing cover artwork")
	if !ok {
		t.Fatal("missing Now Playing cover artwork")
	}
	if artwork.X != 0 || artwork.Y < -0.5 || artwork.Y > 0.5 || artwork.W != 390 || artwork.H != 390 {
		t.Fatalf("cover artwork bounds = %+v, want 390×390 square at the screen origin", artwork)
	}

	st.Playing.Set(false)
	tt.Advance(500 * time.Millisecond)
	artwork, ok = tt.Find("Now Playing cover artwork")
	if !ok || artwork.X != 0 || artwork.Y < -0.5 || artwork.Y > 0.5 || artwork.W != 390 || artwork.H != 390 {
		t.Fatalf("paused full-cover bounds = %+v, want unscaled 390×390 square", artwork)
	}

	st.SetFullCoverArtwork(false)
	tt.Advance(500 * time.Millisecond)
	artwork, ok = tt.Find("Now Playing cover artwork")
	if !ok || artwork.X <= 20 || artwork.Y <= 50 || artwork.W >= 390 || artwork.W-artwork.H < -0.5 || artwork.W-artwork.H > 0.5 {
		t.Fatalf("paused inset cover bounds = %+v, want a centered scaled square below the header", artwork)
	}

	st.SetFullCoverArtwork(true)
	tt.Advance(500 * time.Millisecond)
	artwork, ok = tt.Find("Now Playing cover artwork")
	if !ok || artwork.X != 0 || artwork.Y < -0.5 || artwork.Y > 0.5 || artwork.W != 390 || artwork.H != 390 {
		t.Fatalf("full cover artwork bounds = %+v, want 390×390 square at the screen origin", artwork)
	}
	checkMobileHygiene(t, tt)
}

func TestMobileFullCoverArtworkSetting(t *testing.T) {
	st, tt := newMobileTester(t, false)
	st.OpenSettings(0)
	tt.Advance(350 * time.Millisecond)
	if !st.FullCoverArtwork.Peek() {
		t.Fatal("full-screen cover art should be enabled by default")
	}

	mustClick(t, tt, "Full-screen cover art")
	tt.Advance(16 * time.Millisecond)
	if st.FullCoverArtwork.Peek() {
		t.Fatal("expected Full-screen cover art setting to turn off")
	}
	checkMobileHygiene(t, tt)
}

func TestMobileNowPlayingBlocksUnderlyingChromeAndDragsToClose(t *testing.T) {
	st, tt := newMobileTester(t, true)
	st.SetLyricsFetcher(nil)
	st.Player.PlayTracks([]domain.Track{{
		ID: "m-flight-track", Title: "Drag Flight",
		Artists: []domain.ArtistRef{{ID: "UC9", Name: "Drag Artist"}},
		Album:   &domain.AlbumRef{ID: "MPRE9", Name: "Drag Album"}, DurationSec: 215,
	}}, 0, false)
	tt.SetDark(false)
	tt.Advance(32 * time.Millisecond)

	assertChrome := func(want bool, ctx string) {
		t.Helper()
		_, hasNav := tt.Find("Main Navigation")
		_, hasMini := tt.Find("Open Now Playing")
		if hasNav != want || hasMini != want {
			t.Fatalf("%s: want chrome=%v, got nav=%v mini=%v", ctx, want, hasNav, hasMini)
		}
	}

	st.OpenFullView(0)
	tt.Advance(120 * time.Millisecond)
	assertChrome(true, "mid-open")
	tt.Advance(420 * time.Millisecond)
	assertChrome(false, "fully open")

	settings, ok := tt.Find("Settings")
	if !ok {
		t.Fatal("missing underlying Settings button")
	}
	tt.ClickAt(settings.Center())
	tt.Advance(360 * time.Millisecond)
	if !st.FullViewOpen.Peek() || st.Route.Peek().Kind != domain.RouteHome {
		t.Fatalf("click-through occurred: fullView=%v route=%v", st.FullViewOpen.Peek(), st.Route.Peek().Kind)
	}

	closeMid, ok := tt.Find("Close Now Playing")
	if !ok {
		t.Fatal("missing Close Now Playing before drag")
	}
	start := ui.Point{X: 195, Y: 300}
	tt.FingerDown(start)
	assertChrome(false, "touch down before drag")
	tt.FingerMove(ui.Point{X: 195, Y: 350})
	tt.Advance(16 * time.Millisecond)
	assertChrome(true, "drag start")
	tt.FingerMove(ui.Point{X: 195, Y: 390})
	tt.FingerUp(ui.Point{X: 195, Y: 390})
	tt.Advance(500 * time.Millisecond)
	if !st.FullViewOpen.Peek() {
		t.Fatal("short drag closed Now Playing")
	}
	assertChrome(false, "after short drag snap-back")

	tt.FingerDown(start)
	tt.FingerMove(ui.Point{X: 195, Y: 360})
	tt.FingerMove(ui.Point{X: 195, Y: 520})
	assertChrome(true, "long drag")
	tt.FingerUp(ui.Point{X: 195, Y: 520})
	if st.FullViewOpen.Peek() {
		t.Fatal("drag down did not close Now Playing")
	}
	if tt.Image().RGBAAt(195, 800).R >= 128 || !tt.FrameRequested() {
		t.Fatal("Now Playing exited instantly instead of fading and sliding down")
	}
	tt.Advance(150 * time.Millisecond)
	if r, ok := tt.Find("Close Now Playing"); ok && r.Y <= closeMid.Y+300 {
		t.Fatalf("close transition did not slide sheet down: before=%+v after=%+v", closeMid, r)
	}
	if _, ok := tt.Find("Open Now Playing"); !ok {
		t.Fatal("MiniPlayer disappeared during close transition")
	}
	tt.Advance(450 * time.Millisecond)
	if _, ok := tt.Find("Open Now Playing"); !ok {
		t.Fatal("MiniPlayer did not remain after close transition")
	}

	st.OpenFullView(0)
	tt.Advance(120 * time.Millisecond)
	if _, ok := tt.Find("Main Navigation"); !ok {
		t.Fatal("bottom bar missing during reopened Full View transition")
	}
	tt.Advance(420 * time.Millisecond)
	assertChrome(false, "reopened full view")
	mustClick(t, tt, "Close Now Playing")
	assertChrome(true, "chevron close started")
	if tt.Image().RGBAAt(195, 800).R >= 128 || !tt.FrameRequested() {
		t.Fatal("Close Now Playing exited instantly instead of animating")
	}
	tt.Advance(520 * time.Millisecond)
	if st.FullViewOpen.Peek() {
		t.Fatal("FullViewOpen still set after close transition")
	}
}

func TestMobileArtistAndAlbumDetailPages(t *testing.T) {
	st, tt := newMobileTester(t, false)
	tt.Advance(32 * time.Millisecond)

	st.ArtistData.Set(&domain.ArtistDetail{
		ID: "UC1", Name: "Neon Pulse", Subscribers: "1.2M subscribers", Description: "Synthwave duo from the future.",
		Sections: []domain.Section{{Title: "Top Songs", Items: []domain.ShelfItem{{Kind: domain.KindSong, ID: "s1", Title: "Electric Sky", Subtitle: "Neon Pulse"}}}},
	})
	st.Navigate(domain.Route{Kind: domain.RouteArtist, ID: "UC1", Title: "Neon Pulse"})
	tt.Advance(320 * time.Millisecond)
	mustHaveTexts(t, tt, "artist detail", "Neon Pulse", "1.2M subscribers", "Top Songs", "Electric Sky", "Subscribe")

	st.AlbumData.Set(&domain.AlbumDetail{
		ID: "MPRE1", Title: "After Hours", Type: "Album", Year: 2026,
		Artists: []domain.ArtistRef{{ID: "UC1", Name: "Neon Pulse"}},
		Tracks:  []domain.Track{{ID: "t1", Title: "Opening Night", DurationSec: 195}, {ID: "t2", Title: "City Glow", DurationSec: 210}},
	})
	st.Navigate(domain.Route{Kind: domain.RouteAlbum, ID: "MPRE1", Title: "After Hours"})
	tt.Advance(320 * time.Millisecond)
	mustHaveTexts(t, tt, "album detail", "ALBUM", "After Hours", "Opening Night", "City Glow", "Save")
	checkMobileHygiene(t, tt)
}

func TestMobileEdgeToEdgeNoDoubleInset(t *testing.T) {
	_, tt := newMobileTester(t, false)
	tt.Advance(32 * time.Millisecond)

	settingsRect, ok := tt.Find("Settings")
	if !ok || settingsRect.Y < 47 || settingsRect.Y >= 70 {
		t.Fatalf("Settings rect=%+v (ok=%v), want single top inset in [47,70)", settingsRect, ok)
	}
	tabRect, ok := tt.Find("Explore")
	tabBottom := tabRect.Y + tabRect.H
	if !ok || tabBottom <= 844-34-24 || tabBottom >= 844-34 {
		t.Fatalf("Explore tab bottom=%v (ok=%v), want single bottom inset", tabBottom, ok)
	}
	checkMobileHygiene(t, tt)
}

func TestMobileHideScrollbarsPolicy(t *testing.T) {
	prev := theme.HideScrollbars
	theme.HideScrollbars = true
	defer func() { theme.HideScrollbars = prev }()
	if theme.Light().Scrollbar != s.Transparent || theme.Dark().Scrollbar != s.Transparent {
		t.Fatal("expected transparent scrollbar colors when HideScrollbars=true")
	}

	st, tt := newMobileTester(t, false)
	items := make([]domain.ShelfItem, 24)
	for i := range items {
		items[i] = domain.ShelfItem{Kind: domain.KindBrowseLink, ID: string(rune('A' + i)), Title: "Mood Item"}
	}
	st.BrowseData.Set(domain.BrowseData{
		Title:    "Home",
		Chips:    []domain.BrowseLink{{Title: "Chill", Params: "p1"}, {Title: "Focus", Params: "p2"}, {Title: "Workout", Params: "p3"}, {Title: "Energy", Params: "p4"}},
		Sections: []domain.Section{{Title: "Moods", Items: items}},
	})
	tt.SetDark(true)
	tt.Advance(32 * time.Millisecond)

	tt.Wheel(ui.Point{X: 195, Y: 400}, 0, -240, true, 0)
	tt.Advance(48 * time.Millisecond)
	img := tt.Image()
	bg := img.RGBAAt(389, 400)
	for y := 200; y < 600; y += 20 {
		if img.RGBAAt(386, y) != bg {
			t.Errorf("unexpected vertical scrollbar pixel along right edge at y=%d", y)
			break
		}
	}
	for _, target := range []string{"Explore", "Library", "Search", "Settings"} {
		mustClick(t, tt, target)
		tt.Advance(240 * time.Millisecond)
		tt.Wheel(ui.Point{X: 195, Y: 400}, 0, -180, true, 0)
		tt.Advance(48 * time.Millisecond)
	}
	checkMobileHygiene(t, tt)
}

func TestMobileAndroidUpdaterDialogAndPermissionFlow(t *testing.T) {
	st, tt := newMobileTester(t, false)
	tt.SetDark(true)
	tt.Advance(32 * time.Millisecond)

	rel := &domain.UpdateRelease{
		Version: "0.2.0", Tag: "v0.2.0",
		ReleaseURL:     "https://github.com/miukyo/takt/releases/tag/v0.2.0",
		Notes:          "## Highlights\n- Faster playback",
		APKName:        "takt-0.2.0_arm64-v8a.apk",
		APKURL:         "https://example.com/takt-0.2.0_arm64-v8a.apk",
		APKSize:        54 * 1024 * 1024,
		ExpectedSHA256: "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
		SHASource:      "SHA256SUMS + GitHub",
	}
	verifiedSHA := "abcdef0123456789abcdef0123456789abcdef0123456789abcdef0123456789"

	st.AppUpdate.Set(domain.UpdateState{Supported: true, Phase: domain.UpdateAvailable, CurrentVersion: "0.1.5", Release: rel})
	tt.Advance(32 * time.Millisecond)
	mustClick(t, tt, "Update available")
	tt.Advance(300 * time.Millisecond)
	mustHaveTexts(t, tt, "available dialog", "Software Update", "Download Now", "Remind Me Later", "What's New", "Highlights")

	st.AppUpdate.Set(domain.UpdateState{Supported: true, Phase: domain.UpdateDownloading, CurrentVersion: "0.1.5", Release: rel, DownloadedBytes: 27 * 1024 * 1024, TotalBytes: 54 * 1024 * 1024, Progress: 0.5})
	tt.Advance(48 * time.Millisecond)
	mustHaveTexts(t, tt, "downloading", "Continue in Background", "Cancel Download", "50")

	st.AppUpdate.Set(domain.UpdateState{Supported: true, Phase: domain.UpdatePermissionRequired, CurrentVersion: "0.1.5", Release: rel, Progress: 1, VerifiedSHA256: verifiedSHA, LocalAPKPath: "/cache/updates/takt-0.2.0.apk", PermissionDeniedHint: true})
	tt.Advance(48 * time.Millisecond)
	mustHaveTexts(t, tt, "permission dialog", "Install Permission", "Allow in Settings", "Enable \"Allow from this source\" in Android Settings.")

	st.AppUpdate.Set(domain.UpdateState{Supported: true, Phase: domain.UpdateReady, CurrentVersion: "0.1.5", Release: rel, Progress: 1, VerifiedSHA256: verifiedSHA, LocalAPKPath: "/cache/updates/takt-0.2.0.apk", CanInstallPackages: true})
	tt.Advance(48 * time.Millisecond)
	mustHaveTexts(t, tt, "ready dialog", "Install Now")

	mustClick(t, tt, "Later")
	tt.Advance(200 * time.Millisecond)
	st.OpenSettings(0)
	tt.Advance(100 * time.Millisecond)
	mustHaveTexts(t, tt, "settings updater", "About Takt", "Install Unknown Apps", "Allowed", "Install")
	checkMobileHygiene(t, tt)
}

func TestMobileDialogsRenderAsBottomSheets(t *testing.T) {
	st, tt := newMobileTester(t, false)
	tt.SetDark(true)
	tt.Advance(32 * time.Millisecond)

	assertDocked := func(label string) ui.Rect {
		t.Helper()
		r, ok := tt.Find(label)
		if !ok {
			t.Fatalf("missing sheet %q, texts=%q", label, tt.Texts())
		}
		if r.W < 389 || r.W > 391 || r.Y+r.H < 843 || r.Y+r.H > 845 {
			t.Fatalf("sheet %q not bottom-docked full-width: %+v", label, r)
		}
		return r
	}

	// AuthDialog renders as bottom sheet, hides X close button, and dismisses on swipe down.
	st.OpenAuthDialog()
	tt.Advance(360 * time.Millisecond)
	authRect := assertDocked("Account Sheet")
	if _, ok := tt.Find("Close Account Dialog"); ok {
		t.Fatal("unexpected Close Account Dialog button inside mobile sheet")
	}
	start := ui.Point{X: authRect.Center().X, Y: authRect.Y + 20}
	tt.FingerDown(start)
	tt.FingerMove(ui.Point{X: start.X, Y: start.Y + 40})
	tt.Advance(50 * time.Millisecond)
	tt.FingerMove(ui.Point{X: start.X, Y: start.Y + 150})
	tt.Advance(50 * time.Millisecond)
	tt.FingerUp(ui.Point{X: start.X, Y: start.Y + 150})
	tt.Advance(240 * time.Millisecond)
	if st.AuthDialog.Peek() {
		t.Fatal("swipe-down did not dismiss AuthDialog sheet")
	}

	// OpenURLDialog renders as bottom sheet and dismisses on backdrop tap.
	st.OpenURLDialog.Set(true)
	tt.Advance(360 * time.Millisecond)
	assertDocked("Open Link Sheet")
	tt.ClickAt(ui.Point{X: 195, Y: 60})
	tt.Advance(240 * time.Millisecond)
	if st.OpenURLDialog.Peek() {
		t.Fatal("backdrop tap did not dismiss OpenURLDialog sheet")
	}

	// EqualizerDialog renders as bottom sheet, hides X close button, uses 1-column stacked Tone Pad;
	// dragging Tone Pad vertically must NOT dismiss it.
	st.OpenEqualizerDialog()
	tt.Advance(360 * time.Millisecond)
	assertDocked("Equalizer Sheet")
	if _, ok := tt.Find("Close Equalizer"); ok {
		t.Fatal("unexpected Close Equalizer button inside mobile sheet")
	}
	if !st.EditingEqualizerPeek().Enabled {
		st.UpdateEditingEqualizer(func(eq domain.EqualizerSettings) domain.EqualizerSettings {
			eq.Enabled = true
			eq.Mode = domain.EqualizerModeDynamic
			return eq
		})
		tt.Advance(48 * time.Millisecond)
	}
	pad, ok := tt.Find("Equalizer Tone Pad")
	if !ok {
		t.Fatalf("missing Equalizer Tone Pad in sheet, texts=%q", tt.Texts())
	}
	if pad.W < 219 || pad.W > 221 || pad.H < 219 || pad.H > 221 {
		t.Fatalf("expected 220x220 stacked Tone Pad on mobile, got %+v", pad)
	}
	for _, label := range []string{"Tilt", "Contour", "Broad", "Focused"} {
		r, found := tt.Find(label)
		if !found {
			t.Fatalf("missing %q in mobile Equalizer sheet, texts=%q", label, tt.Texts())
		}
		if r.Y < pad.Y+pad.H-1 {
			t.Fatalf("expected %q stacked below Tone Pad (pad bottom=%.1f), got %+v", label, pad.Y+pad.H, r)
		}
	}
	padStart := pad.Center()
	padEnd := ui.Point{X: padStart.X, Y: pad.Y + pad.H - 10}
	tt.FingerDown(padStart)
	tt.FingerMove(ui.Point{X: padStart.X, Y: (padStart.Y + padEnd.Y) / 2})
	tt.Advance(40 * time.Millisecond)
	tt.FingerMove(padEnd)
	tt.Advance(40 * time.Millisecond)
	tt.FingerUp(padEnd)
	tt.Advance(240 * time.Millisecond)
	if !st.EqualizerDialogOpen.Peek() {
		t.Fatal("dragging Equalizer Tone Pad vertically unexpectedly dismissed Equalizer sheet")
	}
	tt.Key(0, ui.KeyBack)
	tt.Advance(240 * time.Millisecond)
	if st.EqualizerDialogOpen.Peek() {
		t.Fatal("KeyBack did not dismiss Equalizer sheet")
	}

	// Playlist dialogs & UpdateDialog render as bottom sheets and dismiss on Back/Escape.
	st.Account.Set(&domain.AccountInfo{Name: "Alice", Source: "WebView"})
	for _, tc := range []struct {
		name    string
		label   string
		noClose string
		open    func()
		isOpen  func() bool
		key     ui.Key
	}{
		{"picker", "Add to Playlist Sheet", "Close Add to Playlist", func() { st.PlaylistPickerOpen.Set(true) }, st.PlaylistPickerOpen.Peek, ui.KeyBack},
		{"create", "New Playlist Sheet", "Close New Playlist", func() { st.PlaylistCreateOpen.Set(true) }, st.PlaylistCreateOpen.Peek, ui.KeyEscape},
		{"edit", "Edit Playlist Sheet", "Close Edit Playlist", func() { st.PlaylistEditOpen.Set(true) }, st.PlaylistEditOpen.Peek, ui.KeyBack},
		{"update", "Software Update Sheet", "", func() {
			st.AppUpdate.Set(domain.UpdateState{
				Supported:      true,
				Phase:          domain.UpdateAvailable,
				CurrentVersion: "0.1.5",
				Release: &domain.UpdateRelease{
					Version: "0.2.0",
					Tag:     "v0.2.0",
					Notes:   "## Highlights\n- Sheet updates",
				},
			})
			st.OpenUpdateDialog()
		}, st.UpdateDialogOpen.Peek, ui.KeyEscape},
	} {
		tc.open()
		tt.Advance(360 * time.Millisecond)
		assertDocked(tc.label)
		if tc.noClose != "" {
			if _, ok := tt.Find(tc.noClose); ok {
				t.Fatalf("unexpected close button %q inside %s", tc.noClose, tc.label)
			}
		}
		tt.Key(0, tc.key)
		tt.Advance(240 * time.Millisecond)
		if tc.isOpen() {
			t.Fatalf("%s sheet did not dismiss on key %v", tc.name, tc.key)
		}
	}
	checkMobileHygiene(t, tt)
}

func TestMobileNowPlayingBackFromLyricsQueueAndKeepAwake(t *testing.T) {
	keepAwake := false
	prevHook := keepScreenOnHook
	keepScreenOnHook = func(on bool) { keepAwake = on }
	t.Cleanup(func() { keepScreenOnHook = prevHook })

	st, tt := newMobileTester(t, false)
	tt.SetDark(true)
	tt.Advance(32 * time.Millisecond)

	st.OpenFullView(0)
	tt.Advance(360 * time.Millisecond)
	if keepAwake {
		t.Fatal("expected keepAwake=false on Now Playing player view")
	}
	if _, ok := tt.Find("Now Playing Equalizer"); ok {
		t.Fatal("expected Now Playing Equalizer button removed from bottom bar")
	}

	// Entering Lyrics enables keep-awake; Back returns to Player and disables keep-awake.
	mustClick(t, tt, "Now Playing Lyrics")
	tt.Advance(300 * time.Millisecond)
	if !keepAwake {
		t.Fatal("expected keepAwake=true on Lyrics view")
	}
	tt.Key(0, ui.KeyBack)
	tt.Advance(300 * time.Millisecond)
	if !st.FullViewOpen.Peek() {
		t.Fatal("expected Back from Lyrics to stay in Now Playing Player")
	}
	if keepAwake {
		t.Fatal("expected keepAwake=false after leaving Lyrics via Back")
	}
	if _, ok := tt.Find("Now Playing Play"); !ok {
		t.Fatalf("expected Player view visible after Back from Lyrics, texts=%q", tt.Texts())
	}

	// Entering Queue keeps keep-awake false; Back returns to Player; next Back closes Full View.
	mustClick(t, tt, "Now Playing Queue")
	tt.Advance(300 * time.Millisecond)
	if keepAwake {
		t.Fatal("expected keepAwake=false on Queue view")
	}
	tt.Key(0, ui.KeyBack)
	tt.Advance(300 * time.Millisecond)
	if !st.FullViewOpen.Peek() {
		t.Fatal("expected Back from Queue to stay in Now Playing Player")
	}
	tt.Key(0, ui.KeyBack)
	tt.Advance(520 * time.Millisecond)
	if st.FullViewOpen.Peek() {
		t.Fatal("expected second Back from Player to close Full View")
	}

	// Closing Now Playing directly from Lyrics clears keep-awake.
	st.OpenFullView(0)
	tt.Advance(360 * time.Millisecond)
	mustClick(t, tt, "Now Playing Lyrics")
	tt.Advance(300 * time.Millisecond)
	if !keepAwake {
		t.Fatal("expected keepAwake=true on reopened Lyrics view")
	}
	mustClick(t, tt, "Close Now Playing")
	tt.Advance(520 * time.Millisecond)
	if keepAwake {
		t.Fatal("expected keepAwake=false after closing Now Playing from Lyrics")
	}

	// Equalizer opens from Now Playing More Options menu.
	st.OpenFullView(0)
	tt.Advance(360 * time.Millisecond)
	mustClick(t, tt, "Now Playing More Options")
	tt.Advance(100 * time.Millisecond)
	mustClick(t, tt, "Equalizer…")
	tt.Advance(360 * time.Millisecond)
	if !st.EqualizerDialogOpen.Peek() {
		t.Fatal("expected Equalizer sheet opened from More Options")
	}
	checkMobileHygiene(t, tt)
}

func TestMobileSettingsLosslessConnect(t *testing.T) {
	st, tt := newMobileTester(t, false)
	tt.SetDark(true)
	tt.Advance(32 * time.Millisecond)

	st.OpenSettings(0)
	tt.Advance(320 * time.Millisecond)
	mustHaveTexts(t, tt, "lossless settings", "Lossless Audio", "Not connected", "Connect", "Disable", "Manual", "Enable")

	st.LosslessConnected.Set(true)
	tt.Advance(64 * time.Millisecond)
	mustHaveTexts(t, tt, "lossless connected", "FLAC via Monochrome", "Disconnect")

	// Scroll down so Lossless Audio card clears the floating bottom mini-player/nav bar.
	tt.Scroll(ui.Point{X: 195, Y: 400}, 0, 260)
	tt.Advance(64 * time.Millisecond)
	if disc, ok := tt.Find("Disconnect"); !ok || disc.X+disc.W > 390 {
		t.Fatalf("Disconnect button out of bounds: rect=%+v ok=%v", disc, ok)
	}
	mustClick(t, tt, "Disconnect")
	tt.Advance(64 * time.Millisecond)
	if st.LosslessConnected.Peek() {
		t.Fatal("expected LosslessConnected=false after Disconnect")
	}
	mustHaveTexts(t, tt, "lossless disconnected", "Not connected", "Connect")
	checkMobileHygiene(t, tt)
}

func TestMobileNowPlayingAudioOutputSheetAndFadeMasks(t *testing.T) {
	st, tt := newMobileTester(t, false)
	tt.SetDark(true)
	tt.Advance(32 * time.Millisecond)

	t1, t2 := sampleTracks()
	t3 := domain.Track{
		ID: "m-track-3", Title: "Neon Horizon",
		Artists: []domain.ArtistRef{{ID: "UC3", Name: "Night Wave"}}, DurationSec: 201,
	}
	st.AudioOutputAvailable.Set(true)
	st.AudioOutputDevices.Set([]domain.AudioOutputDevice{
		{
			ID:                 7,
			Name:               "USB-C Hi-Fi DAC",
			Kind:               domain.OutputDeviceKindUSB,
			MaxBitDepth:        32,
			SupportsDirect:     true,
			SupportsBitPerfect: true,
		},
	})
	st.CurrentTrack.Set(&t1)
	st.Queue.Set([]domain.Track{t1, t2, t3})
	st.QueueUIDs.Set([]uint64{1, 2, 3})
	st.QueueIndex.Set(0)
	st.Lyrics.Set(domain.LyricsData{
		VideoID: t1.ID,
		Synced: []domain.LyricLine{
			{Text: "First line under city lights", StartMs: 0, EndMs: 50000},
			{Text: "Second line fades into dawn", StartMs: 50000, EndMs: 120000},
		},
	})
	tt.Advance(32 * time.Millisecond)

	st.OpenFullView(0)
	tt.Advance(360 * time.Millisecond)

	lyricsRect, okL := tt.Find("Now Playing Lyrics")
	audioRect, okA := tt.Find("Now Playing Audio Output")
	queueRect, okQ := tt.Find("Now Playing Queue")
	if !okL || !okA || !okQ {
		t.Fatalf("expected all 3 bottom mode buttons, got lyrics=%v audio=%v queue=%v texts=%q", okL, okA, okQ, tt.Texts())
	}
	if !(lyricsRect.X < audioRect.X && audioRect.X < queueRect.X) {
		t.Fatalf("expected button order Lyrics < Audio Output < Queue, got lyrics=%+v audio=%+v queue=%+v", lyricsRect, audioRect, queueRect)
	}

	mustClick(t, tt, "Now Playing Audio Output")
	tt.Advance(360 * time.Millisecond)
	if !st.AudioOutputSheetOpen.Peek() {
		t.Fatal("expected AudioOutputSheetOpen=true after clicking quick button")
	}
	mustHaveTexts(t, tt, "audio output sheet", "Audio Output", "Output Device", "USB-C Hi-Fi DAC", "Bit-Perfect Output", "Output Precision")

	mustClick(t, tt, "USB-C Hi-Fi DAC")
	tt.Advance(64 * time.Millisecond)
	if got := st.AudioOutputPrefs.Peek().PreferredDeviceID; got != 7 {
		t.Fatalf("expected PreferredDeviceID=7, got %d", got)
	}

	mustClick(t, tt, "USB")
	tt.Advance(64 * time.Millisecond)
	if got := st.AudioOutputPrefs.Peek().BitPerfectMode; got != domain.BitPerfectModeUSB {
		t.Fatalf("expected BitPerfectMode=%q, got %q", domain.BitPerfectModeUSB, got)
	}

	tt.Key(0, ui.KeyBack)
	tt.Advance(360 * time.Millisecond)
	if st.AudioOutputSheetOpen.Peek() {
		t.Fatal("expected KeyBack to close Audio Output sheet")
	}
	if !st.FullViewOpen.Peek() {
		t.Fatal("expected KeyBack from Audio Output sheet to keep Full View open")
	}

	mustClick(t, tt, "Now Playing Lyrics")
	tt.Advance(300 * time.Millisecond)
	if mobileLyricsFontSize != 30 {
		t.Fatalf("expected mobileLyricsFontSize=30, got %v", mobileLyricsFontSize)
	}
	mustHaveTexts(t, tt, "masked lyrics", "Second line fades into dawn")
	tt.Frame()
	checkMobileHygiene(t, tt)

	mustClick(t, tt, "Now Playing Queue")
	tt.Advance(300 * time.Millisecond)
	mustHaveTexts(t, tt, "masked queue", "Playing Next", t2.Title)
	tt.Frame()
	checkMobileHygiene(t, tt)
}

func TestMobileSeeAllAndSearchListLayoutAndTitle(t *testing.T) {
	st, tt := newMobileTester(t, false)
	tt.SetDark(true)
	tt.Advance(32 * time.Millisecond)

	makeSongs := func(prefix string, n int) []domain.ShelfItem {
		out := make([]domain.ShelfItem, 0, n)
		for i := 1; i <= n; i++ {
			title := prefix + " " + string(rune('0'+i))
			tr := domain.Track{
				ID:          prefix + "-" + string(rune('0'+i)),
				Title:       title,
				Artists:     []domain.ArtistRef{{ID: "UC1", Name: "Artist"}},
				DurationSec: 180,
			}
			out = append(out, domain.ShelfItem{
				Kind:        domain.KindSong,
				ID:          tr.ID,
				Title:       tr.Title,
				Subtitle:    "Artist",
				DurationSec: tr.DurationSec,
				Track:       &tr,
			})
		}
		return out
	}

	songs := makeSongs("Song", 6)
	st.BrowseData.Set(domain.BrowseData{
		Title: "Home",
		Sections: []domain.Section{
			{
				Title: "Quick Picks",
				Items: songs,
				More:  &domain.BrowseLink{ID: "FEmusic_quick_picks", Title: "Quick Picks"},
			},
		},
	})
	tt.Advance(64 * time.Millisecond)

	// "See All" navigates to RouteBrowse, shows section title (not "Home"), and lays out tracks vertically.
	mustClick(t, tt, "See All Quick Picks")
	tt.Advance(320 * time.Millisecond)
	if st.Route.Peek().Kind != domain.RouteBrowse {
		t.Fatalf("expected RouteBrowse after See All, got %v", st.Route.Peek().Kind)
	}
	st.BrowseData.Set(domain.BrowseData{
		Title:    "Quick Picks",
		Sections: []domain.Section{{Title: "Quick Picks", Items: songs}},
	})
	st.BrowseLoading.Set(false)
	tt.Advance(100 * time.Millisecond)
	if !tt.HasText("Quick Picks") {
		t.Fatalf("expected See All page title \"Quick Picks\", texts=%q", tt.Texts())
	}
	if tt.HasText("Home") {
		// Ignore the bottom nav tab "Home" by checking Y position.
		if hr, ok := tt.Find("Home"); ok && hr.Y < 200 {
			t.Fatalf("See All header unexpectedly showed \"Home\" at %+v", hr)
		}
	}
	r1, ok1 := tt.Find("Song 1")
	r4, ok4 := tt.Find("Song 4")
	r5, ok5 := tt.Find("Song 5")
	if !ok1 || !ok4 || !ok5 {
		t.Fatalf("missing See All tracks: ok1=%v ok4=%v ok5=%v texts=%q", ok1, ok4, ok5, tt.Texts())
	}
	if r5.Y <= r4.Y || r5.X != r1.X {
		t.Fatalf("expected vertical list on See All: r1=%+v r4=%+v r5=%+v", r1, r4, r5)
	}

	// Search: "All" scope keeps 4-row horizontal pager for 6 songs.
	st.Navigate(domain.Route{Kind: domain.RouteSearch, Title: "Search"})
	st.SearchScope.Set(0)
	st.SearchResults.Set([]domain.Section{{Title: "Songs", Items: songs}})
	st.SearchLoading.Set(false)
	tt.Advance(120 * time.Millisecond)
	s1, ok1 := tt.Find("Song 1")
	s5, ok5 := tt.Find("Song 5")
	if !ok1 || !ok5 || s5.X <= s1.X {
		t.Fatalf("expected 4-row horizontal pager in Search All scope: s1=%+v s5=%+v ok1=%v ok5=%v", s1, s5, ok1, ok5)
	}

	// Search: "Songs" scope renders vertical list.
	st.SearchScope.Set(1)
	tt.Advance(120 * time.Millisecond)
	s1, ok1 = tt.Find("Song 1")
	s4, ok4 := tt.Find("Song 4")
	s5, ok5 = tt.Find("Song 5")
	if !ok1 || !ok4 || !ok5 || s5.Y <= s4.Y || s5.X != s1.X {
		t.Fatalf("expected vertical list in Search Songs scope: s1=%+v s4=%+v s5=%+v", s1, s4, s5)
	}

	// Search: "Albums" scope renders album rows vertically.
	albums := []domain.ShelfItem{
		{Kind: domain.KindAlbum, ID: "MPRE1", Title: "Album One", Subtitle: "Artist One · 2025"},
		{Kind: domain.KindAlbum, ID: "MPRE2", Title: "Album Two", Subtitle: "Artist Two · 2026"},
	}
	st.SearchScope.Set(2)
	st.SearchResults.Set([]domain.Section{{Title: "Albums", Items: albums}})
	tt.Advance(120 * time.Millisecond)
	a1, okA1 := tt.Find("Album One")
	a2, okA2 := tt.Find("Album Two")
	if !okA1 || !okA2 || a2.Y <= a1.Y || a2.X != a1.X {
		t.Fatalf("expected vertical list in Search Albums scope: a1=%+v a2=%+v ok1=%v ok2=%v", a1, a2, okA1, okA2)
	}
	checkMobileHygiene(t, tt)
}

func TestMobileTrackColumnPagerTopAlignsShortColumns(t *testing.T) {
	makeSongs := func(n int) []domain.ShelfItem {
		out := make([]domain.ShelfItem, 0, n)
		for i := 1; i <= n; i++ {
			out = append(out, domain.ShelfItem{
				Kind:     domain.KindSong,
				ID:       fmt.Sprintf("align-s%d", i),
				Title:    fmt.Sprintf("Track %d", i),
				Subtitle: "Artist",
			})
		}
		return out
	}

	st, tt := newMobileTester(t, false)
	tt.SetDark(true)

	for _, count := range []int{6, 5} {
		st.BrowseData.Set(domain.BrowseData{
			Title:    "Home",
			Sections: []domain.Section{{Title: "Quick picks", Items: makeSongs(count)}},
		})
		tt.Advance(120 * time.Millisecond)

		r1, ok1 := tt.Find("Track 1")
		r5, ok5 := tt.Find("Track 5")
		if !ok1 || !ok5 {
			t.Fatalf("count=%d: missing pager tracks: ok1=%v ok5=%v texts=%q", count, ok1, ok5, tt.Texts())
		}
		if r5.X <= r1.X {
			t.Fatalf("count=%d: expected Track 5 in second column: r1=%+v r5=%+v", count, r1, r5)
		}
		if math.Abs(float64(r5.Y-r1.Y)) > 1 {
			t.Fatalf("count=%d: expected short second column top-aligned with first: Track 1=%+v Track 5=%+v", count, r1, r5)
		}
	}
	checkMobileHygiene(t, tt)
}

func TestMobileTabletColumnsAndDesktopFullView(t *testing.T) {
	colCases := []struct {
		w        float32
		mood     int
		card     int
		list     int
		settings int
	}{
		{390, 2, 2, 1, 1},
		{600, 3, 3, 1, 1},
		{740, 3, 3, 2, 1},
		{840, 4, 4, 2, 2},
		{1080, 5, 5, 2, 2},
		{1280, 5, 6, 3, 2},
	}
	for _, tc := range colCases {
		if got := mobileMoodColumns(tc.w); got != tc.mood {
			t.Fatalf("mobileMoodColumns(%.0f) = %d, want %d", tc.w, got, tc.mood)
		}
		if got := mobileCardGridColumns(tc.w); got != tc.card {
			t.Fatalf("mobileCardGridColumns(%.0f) = %d, want %d", tc.w, got, tc.card)
		}
		if got := mobileListColumns(tc.w); got != tc.list {
			t.Fatalf("mobileListColumns(%.0f) = %d, want %d", tc.w, got, tc.list)
		}
		if got := mobileSettingsColumns(tc.w); got != tc.settings {
			t.Fatalf("mobileSettingsColumns(%.0f) = %d, want %d", tc.w, got, tc.settings)
		}
	}

	st, tt := newMobileTester(t, false)
	tt.SetDark(true)
	var keepAwake bool
	prevHook := keepScreenOnHook
	keepScreenOnHook = func(on bool) { keepAwake = on }
	t.Cleanup(func() { keepScreenOnHook = prevHook })

	moods := make([]domain.ShelfItem, 4)
	for i := range moods {
		moods[i] = domain.ShelfItem{
			Kind:  domain.KindBrowseLink,
			ID:    fmt.Sprintf("mood-%d", i+1),
			Title: fmt.Sprintf("Mood %d", i+1),
		}
	}
	st.BrowseData.Set(domain.BrowseData{
		Title:    "Home",
		Sections: []domain.Section{{Title: "Moods", Items: moods}},
	})
	tt.Resize(840, 1080)
	tt.Advance(140 * time.Millisecond)

	// 1. 4 mood cards sit on one row at 840px.
	var prevMood ui.Rect
	for i := 1; i <= 4; i++ {
		r, ok := tt.Find(fmt.Sprintf("Mood %d", i))
		if !ok {
			t.Fatalf("missing Mood %d at 840x1080, texts=%q", i, tt.Texts())
		}
		if i > 1 {
			if math.Abs(float64(r.Y-prevMood.Y)) > 1 {
				t.Fatalf("expected Mood %d on same row as Mood %d: prev=%+v cur=%+v", i, i-1, prevMood, r)
			}
			if r.X <= prevMood.X {
				t.Fatalf("expected Mood %d right of Mood %d: prev=%+v cur=%+v", i, i-1, prevMood, r)
			}
		}
		prevMood = r
	}

	// 2. Library Albums places 4 album cards on one row at 840px.
	st.Account.Set(&domain.AccountInfo{Name: "Tablet Listener"})
	albums := make([]domain.LibraryAlbum, 4)
	albumItems := make([]domain.ShelfItem, 4)
	for i := range albums {
		title := fmt.Sprintf("Album %d", i+1)
		albums[i] = domain.LibraryAlbum{ID: fmt.Sprintf("MPRE-t-%d", i+1), Title: title, Subtitle: "Artist"}
		albumItems[i] = albums[i].ShelfItem()
	}
	st.LibraryAlbums.Set(albums)
	st.Navigate(domain.Route{Kind: domain.RouteLibraryAlbums, Title: "Albums"})
	tt.Advance(320 * time.Millisecond)
	var prevAlb ui.Rect
	for i := 1; i <= 4; i++ {
		r, ok := tt.Find(fmt.Sprintf("Album %d", i))
		if !ok {
			t.Fatalf("missing Album %d at 840x1080, texts=%q", i, tt.Texts())
		}
		if i > 1 {
			if math.Abs(float64(r.Y-prevAlb.Y)) > 1 || r.X <= prevAlb.X {
				t.Fatalf("expected Album %d on same row right of Album %d: prev=%+v cur=%+v", i, i-1, prevAlb, r)
			}
		}
		prevAlb = r
	}

	// 3. See All Songs uses 2 columns; See All Albums uses 4-column cards.
	songs := make([]domain.ShelfItem, 4)
	for i := range songs {
		tr := domain.Track{
			ID:      fmt.Sprintf("tab-song-%d", i+1),
			Title:   fmt.Sprintf("Song %d", i+1),
			Artists: []domain.ArtistRef{{ID: "UC1", Name: "Artist"}},
		}
		songs[i] = domain.ShelfItem{Kind: domain.KindSong, ID: tr.ID, Title: tr.Title, Subtitle: "Artist", Track: &tr}
	}
	st.BrowseData.Set(domain.BrowseData{
		Title:    "Quick Picks",
		Sections: []domain.Section{{Title: "Quick Picks", Items: songs}},
	})
	st.Navigate(domain.Route{Kind: domain.RouteBrowse, ID: "FEmusic_quick_picks", Title: "Quick Picks"})
	tt.Advance(320 * time.Millisecond)
	s1, ok1 := tt.Find("Song 1")
	s2, ok2 := tt.Find("Song 2")
	if !ok1 || !ok2 || math.Abs(float64(s2.Y-s1.Y)) > 1 || s2.X <= s1.X {
		t.Fatalf("expected 2-column See All songs at 840px: s1=%+v s2=%+v ok1=%v ok2=%v", s1, s2, ok1, ok2)
	}

	st.BrowseData.Set(domain.BrowseData{
		Title:    "New Releases",
		Sections: []domain.Section{{Title: "New Releases", Items: albumItems}},
	})
	tt.Advance(140 * time.Millisecond)
	var prevBrowseAlb ui.Rect
	for i := 1; i <= 4; i++ {
		r, ok := tt.Find(fmt.Sprintf("Album %d", i))
		if !ok {
			t.Fatalf("missing See All Album %d at 840x1080, texts=%q", i, tt.Texts())
		}
		if i > 1 && (math.Abs(float64(r.Y-prevBrowseAlb.Y)) > 1 || r.X <= prevBrowseAlb.X) {
			t.Fatalf("expected See All Album %d on same row right of Album %d: prev=%+v cur=%+v", i, i-1, prevBrowseAlb, r)
		}
		prevBrowseAlb = r
	}

	// 4. Settings places Appearance and Lossless Audio side-by-side.
	st.OpenSettings(0)
	tt.Advance(320 * time.Millisecond)
	appRect, okApp := tt.Find("Appearance")
	lossRect, okLoss := tt.Find("Lossless Audio")
	if !okApp || !okLoss || lossRect.X <= appRect.X {
		t.Fatalf("expected side-by-side Settings columns at 840px: Appearance=%+v Lossless=%+v okApp=%v okLoss=%v", appRect, lossRect, okApp, okLoss)
	}

	// 5. Full View uses desktop FullView, tracks keep-awake, and exposes Android Audio Output button.
	st.AudioOutputAvailable.Set(true)
	st.OpenFullView(0)
	tt.Advance(360 * time.Millisecond)
	if _, ok := tt.Find("Close Full View"); !ok {
		t.Fatalf("expected desktop Close Full View at 840x1080, texts=%q", tt.Texts())
	}
	if _, ok := tt.Find("Full View Lyrics"); !ok {
		t.Fatalf("expected Full View Lyrics at 840x1080, texts=%q", tt.Texts())
	}
	if _, ok := tt.Find("Full View Up Next"); !ok {
		t.Fatalf("expected Full View Up Next at 840x1080, texts=%q", tt.Texts())
	}
	if _, ok := tt.Find("Close Now Playing"); ok {
		t.Fatal("did not expect mobile Close Now Playing sheet at 840x1080")
	}
	if !keepAwake {
		t.Fatal("expected keep-awake ON when desktop FullView opens on Lyrics")
	}

	mustClick(t, tt, "Full View Up Next")
	tt.Advance(200 * time.Millisecond)
	if keepAwake {
		t.Fatal("expected keep-awake OFF on desktop FullView Up Next")
	}

	mustClick(t, tt, "Full View Lyrics")
	tt.Advance(200 * time.Millisecond)
	if !keepAwake {
		t.Fatal("expected keep-awake ON again on desktop FullView Lyrics")
	}

	mustClick(t, tt, "Full View Audio Output")
	tt.Advance(320 * time.Millisecond)
	if _, ok := tt.Find("Audio Output Sheet"); !ok {
		t.Fatalf("expected Audio Output Sheet from Full View Audio Output, texts=%q", tt.Texts())
	}
	tt.Key(0, ui.KeyBack)
	tt.Advance(240 * time.Millisecond)
	if st.AudioOutputSheetOpen.Peek() || !st.FullViewOpen.Peek() {
		t.Fatalf("expected KeyBack to close Audio Output Sheet first: sheet=%v fullView=%v", st.AudioOutputSheetOpen.Peek(), st.FullViewOpen.Peek())
	}

	tt.Key(0, ui.KeyBack)
	tt.Advance(240 * time.Millisecond)
	if st.FullViewOpen.Peek() {
		t.Fatal("expected KeyBack to close desktop FullView")
	}
	if keepAwake {
		t.Fatal("expected keep-awake OFF after closing desktop FullView")
	}

	// 6. Resizing down to phone width restores 2-column moods and mobile NowPlaying sheet.
	st.BrowseData.Set(domain.BrowseData{
		Title:    "Home",
		Sections: []domain.Section{{Title: "Moods", Items: moods}},
	})
	st.Navigate(domain.Route{Kind: domain.RouteHome, Title: "Home"})
	tt.Resize(390, 844)
	tt.Advance(320 * time.Millisecond)
	m1, okM1 := tt.Find("Mood 1")
	m3, okM3 := tt.Find("Mood 3")
	if !okM1 || !okM3 || m3.Y <= m1.Y {
		t.Fatalf("expected 2-column moods at 390px: Mood 1=%+v Mood 3=%+v ok1=%v ok3=%v", m1, m3, okM1, okM3)
	}
	st.OpenFullView(0)
	tt.Advance(360 * time.Millisecond)
	if _, ok := tt.Find("Close Now Playing"); !ok {
		t.Fatalf("expected mobile Close Now Playing at 390x844, texts=%q", tt.Texts())
	}
	checkMobileHygiene(t, tt)
}

func TestMobileQueueUsesUpNextForPageListsAndKeepsCollections(t *testing.T) {
	st, tt := newMobileTester(t, true)
	t1 := domain.Track{ID: "q1", Title: "Page Song 1", Artists: []domain.ArtistRef{{Name: "A1"}}}
	t2 := domain.Track{ID: "q2", Title: "Page Song 2", Artists: []domain.ArtistRef{{Name: "A2"}}}
	t3 := domain.Track{ID: "q3", Title: "Page Song 3", Artists: []domain.ArtistRef{{Name: "A3"}}}
	more := domain.BrowseLink{ID: "VL_SONGS", Params: "songs-1"}
	sec := domain.Section{
		Title: "Top Picks",
		More:  &more,
		Items: []domain.ShelfItem{
			{Kind: domain.KindSong, ID: t1.ID, Title: t1.Title, Subtitle: "A1", Track: &t1},
			{Kind: domain.KindSong, ID: t2.ID, Title: t2.Title, Subtitle: "A2", Track: &t2},
			{Kind: domain.KindSong, ID: t3.ID, Title: t3.Title, Subtitle: "A3", Track: &t3},
		},
	}

	// 1. Home page song list queues only the tapped track and clears shuffle so Up Next runs.
	st.BrowseData.Set(domain.BrowseData{Title: "Home", Sections: []domain.Section{sec}})
	st.Navigate(domain.Route{Kind: domain.RouteHome, Title: "Home"})
	tt.Advance(320 * time.Millisecond)
	st.Player.PlayTracks([]domain.Track{t1, t2, t3}, 0, true)
	mustClick(t, tt, "Page Song 2")
	tt.Advance(32 * time.Millisecond)
	if snap := st.Player.Snapshot(); len(snap.Queue) != 1 || snap.Queue[0].ID != "q2" || snap.Shuffle {
		t.Fatalf("Home tap queue = len=%d idx=%d shuffle=%v, want [q2] shuffle=false", len(snap.Queue), snap.QueueIndex, snap.Shuffle)
	}
	mustClick(t, tt, "See All Top Picks")
	tt.Advance(32 * time.Millisecond)
	if r := st.Route.Peek(); r.Kind != domain.RouteBrowse || r.QueueTracks {
		t.Fatalf("Home See All route = %+v, want QueueTracks=false", r)
	}

	// 2. Artist songs section queues the artist's list and propagates QueueTracks=true on See All.
	st.ArtistData.Set(&domain.ArtistDetail{
		ID: "UC1", Name: "Neon Pulse",
		Sections: []domain.Section{sec},
	})
	st.Navigate(domain.Route{Kind: domain.RouteArtist, ID: "UC1", Title: "Neon Pulse"})
	tt.Advance(320 * time.Millisecond)
	mustClick(t, tt, "Page Song 2")
	tt.Advance(32 * time.Millisecond)
	if snap := st.Player.Snapshot(); len(snap.Queue) != 3 || snap.QueueIndex != 1 || snap.Queue[1].ID != "q2" {
		t.Fatalf("Artist tap queue = len=%d idx=%d, want len=3 idx=1", len(snap.Queue), snap.QueueIndex)
	}
	mustClick(t, tt, "See All Top Picks")
	tt.Advance(32 * time.Millisecond)
	if r := st.Route.Peek(); r.Kind != domain.RouteBrowse || !r.QueueTracks {
		t.Fatalf("Artist See All route = %+v, want QueueTracks=true", r)
	}

	// 3. Library Recently Played / Library Songs use Up Next on row click; Play All & Favorites queue the list.
	st.Recent.Set([]domain.Track{t1, t2, t3})
	st.Navigate(domain.Route{Kind: domain.RouteRecent, Title: "Recently Played"})
	tt.Advance(320 * time.Millisecond)
	mustClick(t, tt, "Page Song 3")
	tt.Advance(32 * time.Millisecond)
	if snap := st.Player.Snapshot(); len(snap.Queue) != 1 || snap.Queue[0].ID != "q3" {
		t.Fatalf("Recent tap queue = len=%d, want [q3]", len(snap.Queue))
	}
	mustClick(t, tt, "Play All")
	tt.Advance(32 * time.Millisecond)
	if snap := st.Player.Snapshot(); len(snap.Queue) != 3 || snap.QueueIndex != 0 {
		t.Fatalf("Recent Play All queue = len=%d idx=%d, want len=3 idx=0", len(snap.Queue), snap.QueueIndex)
	}

	st.Favorites.Set([]domain.Track{t1, t2, t3})
	st.Navigate(domain.Route{Kind: domain.RouteFavorites, Title: "Favorites"})
	tt.Advance(320 * time.Millisecond)
	mustClick(t, tt, "Page Song 2")
	tt.Advance(32 * time.Millisecond)
	if snap := st.Player.Snapshot(); len(snap.Queue) != 3 || snap.QueueIndex != 1 || snap.Queue[1].ID != "q2" {
		t.Fatalf("Favorites tap queue = len=%d idx=%d, want len=3 idx=1", len(snap.Queue), snap.QueueIndex)
	}
	checkMobileHygiene(t, tt)
}
