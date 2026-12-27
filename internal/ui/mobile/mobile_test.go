package mobile

import (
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

func newMobileTestStore(t *testing.T, withPlayer bool) *state.Store {
	t.Helper()
	lib := storage.NewStore(filepath.Join(t.TempDir(), "library.json"))
	t.Cleanup(lib.Close)

	track1 := domain.Track{
		ID:          "m-track-1",
		Title:       "Midnight Drive",
		Artists:     []domain.ArtistRef{{ID: "UC1", Name: "Neon Pulse"}},
		Album:       &domain.AlbumRef{ID: "MPRE1", Name: "After Hours"},
		DurationSec: 215,
	}
	track2 := domain.Track{
		ID:          "m-track-2",
		Title:       "Quiet Rain",
		Artists:     []domain.ArtistRef{{ID: "UC2", Name: "Soft Echo"}},
		DurationSec: 184,
	}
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
	st.BrowseData.Set(domain.BrowseData{
		Title: "Home",
		Chips: []domain.BrowseLink{
			{Title: "Relax", Params: "relax-1"},
			{Title: "Focus", Params: "focus-1"},
		},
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
				Items: []domain.ShelfItem{
					{Kind: domain.KindAlbum, ID: "MPRE1", Title: "After Hours", Subtitle: "Neon Pulse · 2026"},
				},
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
	return st
}

func mountMobile(st *state.Store) func() {
	return func() {
		_ = fonts.Register()
		c := ui.Current()
		st.SetPoster(c.Post, c.Toast)
		ui.OnCleanup(func() { st.SetPoster(nil, nil) })
		ui.Effect(func() {
			prefs := c.Preferences()
			prefs.Accent = s.Color{}
			mode := st.Appearance.Get()
			light := theme.Light().WithPreferences(prefs)
			dark := theme.Dark().WithPreferences(prefs)
			switch mode {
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
	}
}

func TestMobileNavigationTabsAndBackStack(t *testing.T) {
	st := newMobileTestStore(t, false)
	tt := ui.NewTester(mountMobile(st), 390, 844)
	tt.SetInsets(47, 0, 34, 0)
	tt.SetDark(false)
	tt.Advance(32 * time.Millisecond)

	if !tt.HasText("Quick Picks") || !tt.HasText("Midnight Drive") {
		t.Fatalf("home view missing expected content, texts=%q", tt.Texts())
	}

	tt.SetDark(true)
	tt.Advance(32 * time.Millisecond)

	// Switch to Explore tab and populate mood cards.
	st.BrowseData.Set(domain.BrowseData{
		Title: "Moods & Genres",
		Sections: []domain.Section{
			{
				Title: "Moods & Moments",
				Items: []domain.ShelfItem{
					{Kind: domain.KindBrowseLink, ID: "FEmusic_mood_chill", Title: "Chill", HasColor: true, Color: 0xFF6B8EB8},
					{Kind: domain.KindBrowseLink, ID: "FEmusic_mood_focus", Title: "Focus", HasColor: true, Color: 0xFF8B7BAE},
				},
			},
		},
	})
	if err := tt.Click("Explore"); err != nil {
		t.Fatalf("click Explore tab: %v", err)
	}
	tt.Advance(320 * time.Millisecond)
	if !tt.HasText("Explore") || !tt.HasText("Chill") || !tt.HasText("Focus") {
		t.Fatalf("explore view missing moods, texts=%q", tt.Texts())
	}
	if err := tt.Click("Charts"); err != nil {
		t.Fatalf("click Charts segment: %v", err)
	}
	tt.Advance(64 * time.Millisecond)
	if got := st.Route.Peek().Kind; got != domain.RouteCharts {
		t.Fatalf("Route.Kind = %v, want RouteCharts", got)
	}

	// Switch to Library hub, push Favorites, verify Back button, then pop back.
	if err := tt.Click("Library"); err != nil {
		t.Fatalf("click Library tab: %v", err)
	}
	tt.Advance(320 * time.Millisecond)
	for _, want := range []string{"Library", "Favorites", "Recently Played", "Playlists", "Albums", "Artists", "Songs", "Spotify"} {
		if !tt.HasText(want) {
			t.Fatalf("library hub missing %q, texts=%q", want, tt.Texts())
		}
	}
	if err := tt.Click("Favorites"); err != nil {
		t.Fatalf("click Favorites row: %v", err)
	}
	tt.Advance(320 * time.Millisecond)
	if got := st.Route.Peek().Kind; got != domain.RouteFavorites {
		t.Fatalf("Route.Kind = %v, want RouteFavorites", got)
	}
	if !tt.HasText("Midnight Drive") {
		t.Fatalf("expected favorite track on Favorites page, texts=%q", tt.Texts())
	}
	if err := tt.Click("Back"); err != nil {
		t.Fatalf("click Back from Favorites: %v", err)
	}
	tt.Advance(320 * time.Millisecond)
	if got := st.Route.Peek().Kind; got != domain.RouteLibrary {
		t.Fatalf("after Back Route.Kind = %v, want RouteLibrary", got)
	}

	// Switch to Search tab and type a query.
	if err := tt.Click("Search"); err != nil {
		t.Fatalf("click Search tab: %v", err)
	}
	tt.Advance(320 * time.Millisecond)
	if !tt.HasText("Recent Searches") {
		t.Fatalf("expected Recent Searches on Search tab, texts=%q", tt.Texts())
	}
	if err := tt.Click("Search YouTube Music"); err != nil {
		t.Fatalf("click Search input: %v", err)
	}
	tt.Type("miles davis")
	if got := st.SearchQuery.Peek(); got != "miles davis" {
		t.Fatalf("SearchQuery = %q, want %q", got, "miles davis")
	}

	// Open Settings from floating top bar pill and go back.
	if err := tt.Click("Settings"); err != nil {
		t.Fatalf("click Settings: %v", err)
	}
	tt.Advance(320 * time.Millisecond)
	if got := st.Route.Peek().Kind; got != domain.RouteSettings {
		t.Fatalf("Route.Kind = %v, want RouteSettings", got)
	}
	for _, want := range []string{"Appearance", "Audio & Playback", "Lyrics", "Storage & Cache", "About Takt"} {
		if !tt.HasText(want) {
			t.Fatalf("settings missing section %q, texts=%q", want, tt.Texts())
		}
	}
	if err := tt.Click("Back"); err != nil {
		t.Fatalf("click Back from Settings: %v", err)
	}
	tt.Advance(320 * time.Millisecond)

	if u := tt.Untracked(); len(u) > 0 {
		t.Errorf("untracked signal reads: %v", u)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Errorf("static effects: %v", se)
	}
}

func TestMobileKeyBackBehavior(t *testing.T) {
	st := newMobileTestStore(t, false)
	tt := ui.NewTester(mountMobile(st), 390, 844)
	tt.SetInsets(47, 0, 34, 0)
	tt.Advance(32 * time.Millisecond)

	// On Home (root tab), KeyBack should not pop or navigate away.
	if st.Route.Peek().Kind != domain.RouteHome {
		t.Fatalf("initial route = %v, want RouteHome", st.Route.Peek().Kind)
	}
	tt.Key(0, ui.KeyBack)
	tt.Advance(64 * time.Millisecond)
	if st.Route.Peek().Kind != domain.RouteHome {
		t.Fatalf("after KeyBack on Home, route = %v, want RouteHome", st.Route.Peek().Kind)
	}

	// Open Settings (pushed route), verify KeyBack pops back to Home.
	st.OpenSettings(0)
	tt.Advance(320 * time.Millisecond)
	if st.Route.Peek().Kind != domain.RouteSettings {
		t.Fatalf("route = %v, want RouteSettings", st.Route.Peek().Kind)
	}
	tt.Key(0, ui.KeyBack)
	tt.Advance(320 * time.Millisecond)
	if st.Route.Peek().Kind != domain.RouteHome {
		t.Fatalf("after KeyBack on Settings, route = %v, want RouteHome", st.Route.Peek().Kind)
	}

	// Open Now Playing sheet on top of pushed route; first KeyBack closes sheet, second pops route.
	st.Navigate(domain.Route{Kind: domain.RouteAlbum, ID: "MPRE1", Title: "After Hours"})
	tt.Advance(320 * time.Millisecond)
	st.OpenFullView(0)
	tt.Advance(320 * time.Millisecond)
	if !st.FullViewOpen.Peek() {
		t.Fatal("expected FullViewOpen = true")
	}
	tt.Key(0, ui.KeyBack)
	tt.Advance(320 * time.Millisecond)
	if st.FullViewOpen.Peek() {
		t.Fatal("expected first KeyBack to close Now Playing sheet")
	}
	if st.Route.Peek().Kind != domain.RouteAlbum {
		t.Fatalf("after closing sheet, route = %v, want RouteAlbum", st.Route.Peek().Kind)
	}
	tt.Key(0, ui.KeyBack)
	tt.Advance(320 * time.Millisecond)
	if st.Route.Peek().Kind != domain.RouteHome {
		t.Fatalf("after second KeyBack, route = %v, want RouteHome", st.Route.Peek().Kind)
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Errorf("untracked signal reads: %v", u)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Errorf("static effects: %v", se)
	}
}

func TestMobileMiniPlayerAndNowPlayingSheet(t *testing.T) {
	st := newMobileTestStore(t, true)
	st.SetLyricsFetcher(nil)
	tt := ui.NewTester(mountMobile(st), 390, 844)
	tt.SetInsets(47, 0, 34, 0)
	track1 := domain.Track{
		ID:          "m-track-1",
		Title:       "Midnight Drive",
		Artists:     []domain.ArtistRef{{ID: "UC1", Name: "Neon Pulse"}},
		Album:       &domain.AlbumRef{ID: "MPRE1", Name: "After Hours"},
		DurationSec: 215,
	}
	track2 := domain.Track{
		ID:          "m-track-2",
		Title:       "Quiet Rain",
		Artists:     []domain.ArtistRef{{ID: "UC2", Name: "Soft Echo"}},
		DurationSec: 184,
	}
	st.Player.PlayTracks([]domain.Track{track1, track2}, 0, false)
	tt.Advance(32 * time.Millisecond)
	st.DurationSec.Set(215)
	st.PositionSec.Set(42)
	st.Progress.Set(42.0 / 215.0)
	// MiniPlayer should be visible above the bottom nav bar.
	miniRect, ok := tt.Find("Open Now Playing")
	if !ok {
		t.Fatalf("missing MiniPlayer Open Now Playing button, texts=%q", tt.Texts())
	}
	tabRect, ok := tt.Find("Home")
	if !ok {
		t.Fatalf("missing Home tab in BottomBar")
	}
	if miniRect.Y >= tabRect.Y {
		t.Fatalf("expected MiniPlayer above BottomBar (mini.Y < tab.Y), got mini=%+v tab=%+v", miniRect, tabRect)
	}

	// Tap MiniPlayer to open full-screen Now Playing sheet.
	if err := tt.Click("Open Now Playing"); err != nil {
		t.Fatalf("open Now Playing: %v", err)
	}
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
	if !tt.HasText("First line under city lights") {
		t.Fatalf("expected inline live lyric preview pill in Now Playing, texts=%q", tt.Texts())
	}
	previewAfter, ok := tt.Find("Open Synced Lyrics")
	if !ok {
		t.Fatal("inline lyric preview slot disappeared after lyrics loaded")
	}
	deltaY := previewAfter.Y - previewBefore.Y
	if deltaY < -1 || deltaY > 1 || previewAfter.H != previewBefore.H {
		t.Fatalf("inline lyric preview slot shifted after lyrics loaded: before=%+v after=%+v", previewBefore, previewAfter)
	}

	// Tap inline lyric preview pill to enter full synced lyrics mode.
	if err := tt.Click("Open Synced Lyrics"); err != nil {
		t.Fatalf("click Open Synced Lyrics: %v", err)
	}
	tt.Advance(300 * time.Millisecond)
	if !tt.HasText("Second line fades into dawn") {
		t.Fatalf("expected full synced lyrics lines, texts=%q", tt.Texts())
	}

	// Switch to Queue mode inside Now Playing.
	if err := tt.Click("Now Playing Queue"); err != nil {
		t.Fatalf("click Now Playing Queue: %v", err)
	}
	tt.Advance(300 * time.Millisecond)
	if !tt.HasText("Playing Next") || !tt.HasText("Quiet Rain") {
		t.Fatalf("expected queue list in Now Playing, texts=%q", tt.Texts())
	}

	// Open Equalizer dialog and verify it fits cleanly inside 390px viewport.
	if err := tt.Click("Now Playing Equalizer"); err != nil {
		t.Fatalf("click Now Playing Equalizer: %v", err)
	}
	tt.Advance(300 * time.Millisecond)
	if !st.EqualizerDialogOpen.Peek() {
		t.Fatal("expected EqualizerDialogOpen = true")
	}
	tt.Key(0, ui.KeyEscape)
	tt.Advance(220 * time.Millisecond)
	if st.EqualizerDialogOpen.Peek() {
		t.Fatal("expected Equalizer dialog dismissed on Escape")
	}

	// Close Now Playing sheet.
	if err := tt.Click("Close Now Playing"); err != nil {
		t.Fatalf("click Close Now Playing: %v", err)
	}
	tt.Advance(320 * time.Millisecond)
	if st.FullViewOpen.Peek() {
		t.Fatal("expected FullViewOpen = false after close")
	}

	// Touch swipe left across MiniPlayer advances without error.
	miniRect, ok = tt.Find("Open Now Playing")
	if !ok {
		t.Fatal("expected MiniPlayer visible after closing Now Playing")
	}
	cy := miniRect.Y + miniRect.H/2
	start := ui.Point{X: miniRect.X + miniRect.W*0.75, Y: cy}
	mid := ui.Point{X: miniRect.X + miniRect.W*0.45, Y: cy}
	end := ui.Point{X: miniRect.X + miniRect.W*0.15, Y: cy}
	tt.FingerDown(start)
	tt.FingerMove(mid)
	tt.FingerMove(end)
	tt.FingerUp(end)
	tt.Advance(64 * time.Millisecond)

	if u := tt.Untracked(); len(u) > 0 {
		t.Errorf("untracked signal reads: %v", u)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Errorf("static effects: %v", se)
	}
}

func TestMobileNowPlayingBlocksUnderlyingChromeAndDragsToClose(t *testing.T) {
	st := newMobileTestStore(t, true)
	st.SetLyricsFetcher(nil)
	track1 := domain.Track{
		ID:          "m-flight-track",
		Title:       "Drag Flight",
		Artists:     []domain.ArtistRef{{ID: "UC9", Name: "Drag Artist"}},
		Album:       &domain.AlbumRef{ID: "MPRE9", Name: "Drag Album"},
		DurationSec: 215,
	}
	st.Player.PlayTracks([]domain.Track{track1}, 0, false)
	tt := ui.NewTester(mountMobile(st), 390, 844)
	tt.SetInsets(47, 0, 34, 0)
	tt.SetDark(false)
	tt.Advance(32 * time.Millisecond)

	st.OpenFullView(0)
	tt.Advance(120 * time.Millisecond)
	if !st.FullViewOpen.Peek() {
		t.Fatal("expected FullViewOpen = true")
	}
	if _, ok := tt.Find("Main Navigation"); !ok {
		t.Fatal("bottom bar disappeared before the open transition finished")
	}
	if _, ok := tt.Find("Open Now Playing"); !ok {
		t.Fatal("MiniPlayer disappeared before the open transition finished")
	}
	tt.Advance(420 * time.Millisecond)
	if _, ok := tt.Find("Main Navigation"); ok {
		t.Fatal("bottom bar remained after the open transition finished")
	}
	if _, ok := tt.Find("Open Now Playing"); ok {
		t.Fatal("MiniPlayer remained after the open transition finished")
	}

	settings, ok := tt.Find("Settings")
	if !ok {
		t.Fatalf("missing underlying Settings button before click-through check")
	}
	tt.ClickAt(settings.Center())
	tt.Advance(360 * time.Millisecond)
	if !st.FullViewOpen.Peek() {
		t.Fatal("click on underlying Settings closed Now Playing (click-through)")
	}
	if st.Route.Peek().Kind != domain.RouteHome {
		t.Fatalf("click on underlying Settings navigated to %v", st.Route.Peek().Kind)
	}

	closeMid, ok := tt.Find("Close Now Playing")
	if !ok {
		t.Fatal("missing Close Now Playing before drag")
	}

	start := ui.Point{X: 195, Y: 300}
	tt.FingerDown(start)
	if _, ok := tt.Find("Main Navigation"); ok {
		t.Fatal("bottom bar appeared on touch down before dragging")
	}
	if _, ok := tt.Find("Open Now Playing"); ok {
		t.Fatal("MiniPlayer appeared on touch down before dragging")
	}
	tt.FingerMove(ui.Point{X: 195, Y: 350})
	tt.Advance(16 * time.Millisecond)
	if _, ok := tt.Find("Main Navigation"); !ok {
		t.Fatal("bottom bar did not appear when drag started")
	}
	if _, ok := tt.Find("Open Now Playing"); !ok {
		t.Fatal("MiniPlayer did not appear when drag started")
	}
	tt.FingerMove(ui.Point{X: 195, Y: 390})
	tt.FingerUp(ui.Point{X: 195, Y: 390})
	tt.Advance(500 * time.Millisecond)
	if !st.FullViewOpen.Peek() {
		t.Fatal("short drag closed Now Playing")
	}
	if _, ok := tt.Find("Main Navigation"); ok {
		t.Fatal("bottom bar remained after short drag snapped back")
	}
	if _, ok := tt.Find("Open Now Playing"); ok {
		t.Fatal("MiniPlayer remained after short drag snapped back")
	}

	tt.FingerDown(start)
	tt.FingerMove(ui.Point{X: 195, Y: 360})
	tt.FingerMove(ui.Point{X: 195, Y: 520})
	if _, ok := tt.Find("Main Navigation"); !ok {
		t.Fatal("bottom bar did not appear during long Now Playing drag")
	}
	if _, ok := tt.Find("Open Now Playing"); !ok {
		t.Fatal("MiniPlayer did not appear during long Now Playing drag")
	}
	tt.FingerUp(ui.Point{X: 195, Y: 520})
	if st.FullViewOpen.Peek() {
		t.Fatal("drag down did not close Now Playing")
	}
	if tt.Image().RGBAAt(195, 800).R >= 128 || !tt.FrameRequested() {
		t.Fatal("Now Playing exited instantly instead of fading and sliding down")
	}

	tt.Advance(150 * time.Millisecond)
	if closeMidRect, ok := tt.Find("Close Now Playing"); ok && closeMidRect.Y <= closeMid.Y+300 {
		t.Fatalf("close transition did not move the sheet down: before=%+v after=%+v", closeMid, closeMidRect)
	}
	if _, ok := tt.Find("Open Now Playing"); !ok {
		t.Fatal("MiniPlayer disappeared during the close transition")
	}
	tt.Advance(450 * time.Millisecond)
	if _, ok := tt.Find("Open Now Playing"); !ok {
		t.Fatal("MiniPlayer did not remain after close transition")
	}

	// Closing from the chevron button must animate too, not exit on release.
	st.OpenFullView(0)
	tt.Advance(120 * time.Millisecond)
	if _, ok := tt.Find("Main Navigation"); !ok {
		t.Fatal("bottom bar missing during reopened Full View transition")
	}
	tt.Advance(420 * time.Millisecond)
	if _, ok := tt.Find("Main Navigation"); ok {
		t.Fatal("bottom bar remained after reopened Full View finished opening")
	}
	if err := tt.Click("Close Now Playing"); err != nil {
		t.Fatalf("click Close Now Playing: %v", err)
	}
	if _, ok := tt.Find("Main Navigation"); !ok {
		t.Fatal("bottom bar did not return when Close Now Playing started")
	}
	if _, ok := tt.Find("Open Now Playing"); !ok {
		t.Fatal("MiniPlayer did not return when Close Now Playing started")
	}
	if tt.Image().RGBAAt(195, 800).R >= 128 || !tt.FrameRequested() {
		t.Fatal("Close Now Playing exited instantly instead of fading and sliding down")
	}
	tt.Advance(520 * time.Millisecond)
	if st.FullViewOpen.Peek() {
		t.Fatal("FullViewOpen still set after close transition")
	}
}

func TestMobileArtistAndAlbumDetailPages(t *testing.T) {
	st := newMobileTestStore(t, false)
	tt := ui.NewTester(mountMobile(st), 390, 844)
	tt.SetInsets(47, 0, 34, 0)
	tt.Advance(32 * time.Millisecond)

	st.ArtistData.Set(&domain.ArtistDetail{
		ID:          "UC1",
		Name:        "Neon Pulse",
		Subscribers: "1.2M subscribers",
		Description: "Synthwave duo from the future.",
		Sections: []domain.Section{
			{
				Title: "Top Songs",
				Items: []domain.ShelfItem{
					{Kind: domain.KindSong, ID: "s1", Title: "Electric Sky", Subtitle: "Neon Pulse"},
				},
			},
		},
	})
	st.Navigate(domain.Route{Kind: domain.RouteArtist, ID: "UC1", Title: "Neon Pulse"})
	tt.Advance(320 * time.Millisecond)
	for _, want := range []string{"Neon Pulse", "1.2M subscribers", "Top Songs", "Electric Sky", "Subscribe"} {
		if !tt.HasText(want) {
			t.Fatalf("artist detail missing %q, texts=%q", want, tt.Texts())
		}
	}

	st.AlbumData.Set(&domain.AlbumDetail{
		ID:      "MPRE1",
		Title:   "After Hours",
		Type:    "Album",
		Year:    2026,
		Artists: []domain.ArtistRef{{ID: "UC1", Name: "Neon Pulse"}},
		Tracks: []domain.Track{
			{ID: "t1", Title: "Opening Night", DurationSec: 195},
			{ID: "t2", Title: "City Glow", DurationSec: 210},
		},
	})
	st.Navigate(domain.Route{Kind: domain.RouteAlbum, ID: "MPRE1", Title: "After Hours"})
	tt.Advance(320 * time.Millisecond)
	for _, want := range []string{"ALBUM", "After Hours", "Opening Night", "City Glow", "Save"} {
		if !tt.HasText(want) {
			t.Fatalf("album detail missing %q, texts=%q", want, tt.Texts())
		}
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Errorf("untracked signal reads: %v", u)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Errorf("static effects: %v", se)
	}
}

func TestMobileEdgeToEdgeNoDoubleInset(t *testing.T) {
	st := newMobileTestStore(t, false)
	tt := ui.NewTester(mountMobile(st), 390, 844)
	tt.SetInsets(47, 0, 34, 0)
	tt.Advance(32 * time.Millisecond)

	settingsRect, ok := tt.Find("Settings")
	if !ok {
		t.Fatalf("missing Settings button in TopBar, texts=%q", tt.Texts())
	}
	if settingsRect.Y < 47 || settingsRect.Y >= 70 {
		t.Fatalf("Settings Y=%v, expected single top safe-area inset in [47, 70)", settingsRect.Y)
	}

	homeRect, ok := tt.Find("Home")
	if !ok {
		t.Fatalf("missing Home tab in BottomBar")
	}
	homeBottom := homeRect.Y + homeRect.H
	if homeBottom <= 844-34-24 || homeBottom >= 844-34 {
		t.Fatalf("Home tab bottom=%v, expected single bottom safe-area inset in (%v, %v)", homeBottom, 844-34-24, 844-34)
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Errorf("untracked signal reads: %v", u)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Errorf("static effects: %v", se)
	}
}

func TestMobileHideScrollbarsPolicy(t *testing.T) {
	prev := theme.HideScrollbars
	theme.HideScrollbars = true
	defer func() { theme.HideScrollbars = prev }()

	if got := theme.Light().Scrollbar; got != s.Transparent {
		t.Fatalf("Light().Scrollbar = %v, want Transparent when HideScrollbars=true", got)
	}
	if got := theme.Dark().Scrollbar; got != s.Transparent {
		t.Fatalf("Dark().Scrollbar = %v, want Transparent when HideScrollbars=true", got)
	}

	st := newMobileTestStore(t, false)
	items := make([]domain.ShelfItem, 0, 24)
	for i := range 24 {
		items = append(items, domain.ShelfItem{
			Kind:  domain.KindBrowseLink,
			ID:    string(rune('A' + i)),
			Title: "Mood Item",
		})
	}
	st.BrowseData.Set(domain.BrowseData{
		Title: "Home",
		Chips: []domain.BrowseLink{{Title: "Chill", Params: "p1"}, {Title: "Focus", Params: "p2"}, {Title: "Workout", Params: "p3"}, {Title: "Energy", Params: "p4"}},
		Sections: []domain.Section{
			{Title: "Moods", Items: items},
		},
	})

	tt := ui.NewTester(mountMobile(st), 390, 844)
	tt.SetDark(true)
	tt.Advance(32 * time.Millisecond)

	// Scroll through Home, Explore, Library, Search, and Settings verifying no scrollbar chrome appears.
	tt.Wheel(ui.Point{X: 195, Y: 400}, 0, -240, true, 0)
	tt.Advance(48 * time.Millisecond)
	img := tt.Image()
	rightEdgeMatchesBg := true
	bg := img.RGBAAt(389, 400)
	for y := 200; y < 600; y += 20 {
		px := img.RGBAAt(386, y)
		if px != bg {
			rightEdgeMatchesBg = false
			break
		}
	}
	if !rightEdgeMatchesBg {
		t.Errorf("expected no vertical scrollbar pixels along right edge on Home while HideScrollbars=true")
	}

	for _, tab := range []string{"Explore", "Library", "Search"} {
		if err := tt.Click(tab); err != nil {
			t.Fatalf("click %s: %v", tab, err)
		}
		tt.Advance(240 * time.Millisecond)
		tt.Wheel(ui.Point{X: 195, Y: 400}, 0, -180, true, 0)
		tt.Advance(48 * time.Millisecond)
	}
	if err := tt.Click("Settings"); err != nil {
		t.Fatalf("click Settings: %v", err)
	}
	tt.Advance(240 * time.Millisecond)
	tt.Wheel(ui.Point{X: 195, Y: 400}, 0, -180, true, 0)
	tt.Advance(48 * time.Millisecond)

	if u := tt.Untracked(); len(u) > 0 {
		t.Errorf("untracked signal reads: %v", u)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Errorf("static effects: %v", se)
	}
}

func TestMobileAndroidUpdaterDialogAndPermissionFlow(t *testing.T) {
	st := newMobileTestStore(t, false)
	tt := ui.NewTester(mountMobile(st), 390, 844)
	tt.SetInsets(47, 0, 34, 0)
	tt.SetDark(true)
	tt.Advance(32 * time.Millisecond)

	rel := &domain.UpdateRelease{
		Version:        "0.2.0",
		Tag:            "v0.2.0",
		ReleaseURL:     "https://github.com/miukyo/takt/releases/tag/v0.2.0",
		Notes:          "## Highlights\n- Faster playback",
		APKName:        "takt-0.2.0_arm64-v8a.apk",
		APKURL:         "https://example.com/takt-0.2.0_arm64-v8a.apk",
		APKSize:        54 * 1024 * 1024,
		ExpectedSHA256: "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
		SHASource:      "SHA256SUMS + GitHub",
	}

	// Available update shows top bar icon and opens frosted dialog with release notes & SHA badge.
	st.AppUpdate.Set(domain.UpdateState{
		Supported:          true,
		Phase:              domain.UpdateAvailable,
		CurrentVersion:     "0.1.5",
		Release:            rel,
		CanInstallPackages: false,
	})
	tt.Advance(32 * time.Millisecond)
	if err := tt.Click("Update available"); err != nil {
		t.Fatalf("expected Update available top-bar button: %v", err)
	}
	tt.Advance(300 * time.Millisecond)
	for _, want := range []string{"Software Update", "Download Now", "Remind Me Later", "What's New", "Highlights"} {
		if !tt.HasText(want) {
			t.Fatalf("available dialog missing %q, texts=%q", want, tt.Texts())
		}
	}

	// Downloading shows top-bar percentage ring and background/cancel actions.
	st.AppUpdate.Set(domain.UpdateState{
		Supported:       true,
		Phase:           domain.UpdateDownloading,
		CurrentVersion:  "0.1.5",
		Release:         rel,
		DownloadedBytes: 27 * 1024 * 1024,
		TotalBytes:      54 * 1024 * 1024,
		Progress:        0.5,
	})
	tt.Advance(48 * time.Millisecond)
	for _, want := range []string{"Continue in Background", "Cancel Download", "50"} {
		if !tt.HasText(want) {
			t.Fatalf("downloading state missing %q, texts=%q", want, tt.Texts())
		}
	}

	// Permission required + denied hint + verified SHA-256 pill.
	verifiedSHA := "abcdef0123456789abcdef0123456789abcdef0123456789abcdef0123456789"
	st.AppUpdate.Set(domain.UpdateState{
		Supported:            true,
		Phase:                domain.UpdatePermissionRequired,
		CurrentVersion:       "0.1.5",
		Release:              rel,
		Progress:             1,
		VerifiedSHA256:       verifiedSHA,
		LocalAPKPath:         "/cache/updates/takt-0.2.0.apk",
		CanInstallPackages:   false,
		PermissionDeniedHint: true,
	})
	tt.Advance(48 * time.Millisecond)
	for _, want := range []string{"Install Permission", "Allow in Settings", "SHA-256 verified · abcdef01…456789"} {
		if !tt.HasText(want) {
			t.Fatalf("permission dialog missing %q, texts=%q", want, tt.Texts())
		}
	}

	// Ready to install after permission granted.
	st.AppUpdate.Set(domain.UpdateState{
		Supported:          true,
		Phase:              domain.UpdateReady,
		CurrentVersion:     "0.1.5",
		Release:            rel,
		Progress:           1,
		VerifiedSHA256:     verifiedSHA,
		LocalAPKPath:       "/cache/updates/takt-0.2.0.apk",
		CanInstallPackages: true,
	})
	tt.Advance(48 * time.Millisecond)
	if !tt.HasText("Install Now") {
		t.Fatalf("ready dialog missing Install Now, texts=%q", tt.Texts())
	}

	// Close dialog and verify Settings About Takt updater & permission rows.
	if err := tt.Click("Later"); err != nil {
		t.Fatalf("click Later: %v", err)
	}
	tt.Advance(200 * time.Millisecond)
	st.OpenSettings(0)
	tt.Advance(100 * time.Millisecond)
	for _, want := range []string{"About Takt", "Install Unknown Apps", "Allowed", "Install"} {
		if !tt.HasText(want) {
			t.Fatalf("settings missing %q, texts=%q", want, tt.Texts())
		}
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked signal reads: %+v", u)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Fatalf("unexpected static effects: %+v", se)
	}
}
