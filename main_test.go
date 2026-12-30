package main

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"takt/internal/artwork"
	"takt/internal/auth"
	"takt/internal/domain"
	"takt/internal/integrations"
	"takt/internal/player"
	"takt/internal/state"
	"takt/internal/storage"
	appui "takt/internal/ui"
	"takt/internal/ytmusic"
)

type testAuthSecrets struct{ items map[string][]byte }

func (s *testAuthSecrets) Get(key string) ([]byte, error) {
	v, ok := s.items[key]
	if !ok {
		return nil, auth.ErrNotFound
	}
	return bytes.Clone(v), nil
}
func (s *testAuthSecrets) Set(key string, value []byte) error {
	if s.items == nil {
		s.items = make(map[string][]byte)
	}
	s.items[key] = bytes.Clone(value)
	return nil
}
func (s *testAuthSecrets) Delete(key string) error { delete(s.items, key); return nil }

func newFixtureStore(t *testing.T) *state.Store {
	t.Helper()
	lib := storage.NewStore(filepath.Join(t.TempDir(), "library.json"))
	t.Cleanup(lib.Close)
	track1 := domain.Track{
		ID: "dQw4w9WgXcQ", Title: "Midnight Drive",
		Artists: []domain.ArtistRef{{ID: "UC1", Name: "Neon Pulse"}},
		Album:   &domain.AlbumRef{ID: "MPRE1", Name: "After Hours"}, DurationSec: 215,
	}
	track2 := domain.Track{
		ID: "abc12345678", Title: "Quiet Rain",
		Artists: []domain.ArtistRef{{ID: "UC2", Name: "Soft Echo"}}, DurationSec: 184,
	}
	st := state.NewStore(nil, nil, nil, lib, domain.LibrarySnapshot{
		Volume: 0.75, Favorites: []domain.Track{track1}, Recent: []domain.Track{track1, track2},
		RecentSearches: []string{"ambient synth", "late night jazz"},
	})
	st.BrowseData.Set(domain.BrowseData{
		Title: "Home",
		Chips: []domain.BrowseLink{{Title: "Relax", Params: "relax-1"}, {Title: "Focus", Params: "focus-1"}},
		Sections: []domain.Section{
			{Title: "Quick Picks", Items: []domain.ShelfItem{
				{Kind: domain.KindSong, ID: track1.ID, Title: track1.Title, Subtitle: "Neon Pulse", DurationSec: track1.DurationSec, Track: &track1},
				{Kind: domain.KindSong, ID: track2.ID, Title: track2.Title, Subtitle: "Soft Echo", DurationSec: track2.DurationSec, Track: &track2},
			}},
			{Title: "Recommended Albums", Items: []domain.ShelfItem{{Kind: domain.KindAlbum, ID: "MPRE1", Title: "After Hours", Subtitle: "Neon Pulse · 2026"}}},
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

func newEngineStore(t *testing.T) (*state.Store, *player.Engine, *storage.Store, string) {
	t.Helper()
	libPath := filepath.Join(t.TempDir(), "library.json")
	lib := storage.NewStore(libPath)
	t.Cleanup(lib.Close)
	snap := domain.LibrarySnapshot{Volume: 0.75}
	eng := player.NewEngine(nil, nil, snap)
	t.Cleanup(eng.Close)
	return state.NewStore(nil, eng, nil, lib, snap), eng, lib, libPath
}

func mountDesktop(st *state.Store, w, h float32) *ui.Tester {
	tt := ui.NewTester(appui.AppView(st), w, h)
	tt.Advance(32 * time.Millisecond)
	return tt
}

func checkHygiene(t *testing.T, tt *ui.Tester) {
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

func mustFind(t *testing.T, tt *ui.Tester, label string) ui.Rect {
	t.Helper()
	r, ok := tt.Find(label)
	if !ok {
		t.Fatalf("missing %q, texts=%q", label, tt.Texts())
	}
	return r
}

func mustHaveTexts(t *testing.T, tt *ui.Tester, ctx string, wants ...string) {
	t.Helper()
	for _, want := range wants {
		if !tt.HasText(want) {
			t.Fatalf("%s missing %q, texts=%q", ctx, want, tt.Texts())
		}
	}
}

func waitCond(t *testing.T, tt *ui.Tester, desc string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for !cond() && time.Now().Before(deadline) {
		tt.Advance(25 * time.Millisecond)
		time.Sleep(10 * time.Millisecond)
	}
	if !cond() {
		t.Fatalf("timed out waiting for %s, texts=%q", desc, tt.Texts())
	}
}

func queueTrackIDs(q []domain.Track) []string {
	out := make([]string, len(q))
	for i, tr := range q {
		out[i] = tr.ID
	}
	return out
}

func findFullViewRow(tt *ui.Tester, label string) (ui.Rect, bool) {
	for _, a := range tt.AccessAll() {
		if a.Name == label && a.Role == ui.RoleButton && a.Bounds.X >= 0 && a.Bounds.X < 1220 && a.Bounds.W > 0 {
			return a.Bounds, true
		}
	}
	return ui.Rect{}, false
}

func dragRow(tt *ui.Tester, fromRect, toRect ui.Rect) {
	from := fromRect.Center()
	to := ui.Point{X: toRect.Center().X, Y: toRect.Y + 2}
	tt.Press(from, 0)
	tt.MoveTo(ui.Point{X: from.X, Y: from.Y - 12})
	tt.MoveTo(to)
	tt.Release(to)
	tt.Advance(320 * time.Millisecond)
}

func makeTracks(prefix, titlePrefix string, n int) []domain.Track {
	out := make([]domain.Track, n)
	for i := range out {
		out[i] = domain.Track{ID: fmt.Sprintf("%s%02d", prefix, i+1), Title: fmt.Sprintf("%s %02d", titlePrefix, i+1)}
	}
	return out
}

func TestAppNavigationInspectorAndCompactWidth(t *testing.T) {
	t.Run("desktop", func(t *testing.T) {
		st := newFixtureStore(t)
		tt := mountDesktop(st, 1220, 780)
		tt.SetDark(false)
		tt.Advance(32 * time.Millisecond)
		mustHaveTexts(t, tt, "home", "Home", "Quick Picks", "Midnight Drive")

		tt.SetDark(true)
		tt.Advance(32 * time.Millisecond)

		mustClick(t, tt, "Search")
		tt.Advance(32 * time.Millisecond)
		mustHaveTexts(t, tt, "search", "Recent Searches")
		mustClick(t, tt, "Search YouTube Music")
		tt.Type("miles davis")
		if st.SearchQuery.Peek() != "miles davis" {
			t.Fatalf("search query = %q", st.SearchQuery.Peek())
		}

		mustClick(t, tt, "Favorites")
		tt.Advance(32 * time.Millisecond)
		mustHaveTexts(t, tt, "favorites", "Midnight Drive")
		mustClick(t, tt, "Remove Favorite Midnight Drive")
		tt.Advance(32 * time.Millisecond)
		if len(st.Favorites.Peek()) != 0 || !tt.HasText("No Favorites Yet") {
			t.Fatalf("expected empty favorites state")
		}

		mustClick(t, tt, "Recently Played")
		tt.Advance(32 * time.Millisecond)
		mustHaveTexts(t, tt, "recent", "Quiet Rain")

		mustClick(t, tt, "Albums")
		tt.Advance(32 * time.Millisecond)
		mustHaveTexts(t, tt, "albums", "Sign In for Albums")

		mustClick(t, tt, "Up Next")
		tt.Advance(32 * time.Millisecond)
		if !st.InspectorOpen.Peek() || !tt.HasText("Playing Next") {
			t.Fatalf("expected inspector queue open")
		}
		mustClick(t, tt, "Lyrics")
		tt.Advance(32 * time.Millisecond)
		mustHaveTexts(t, tt, "inspector lyrics", "First line under city lights")
		tt.Advance(320 * time.Millisecond)
		checkHygiene(t, tt)
	})

	t.Run("compact_width", func(t *testing.T) {
		tt := mountDesktop(newFixtureStore(t), 740, 540)
		mustHaveTexts(t, tt, "compact", "Quick Picks")
		checkHygiene(t, tt)
	})
}

func TestSpacebarInTextInputsAndMenuAccelerator(t *testing.T) {
	st := newFixtureStore(t)
	var walk func(items []*mygo.MenuItem)
	walk = func(items []*mygo.MenuItem) {
		for _, it := range items {
			if it == nil {
				continue
			}
			if it.Accelerator == "Space" {
				t.Errorf("menu item %q must not capture bare Space", it.Label)
			}
			walk(it.Submenu)
		}
	}
	walk(appui.BuildMenu(st).Items())

	tt := mountDesktop(st, 1220, 780)
	mustClick(t, tt, "Search")
	tt.Advance(32 * time.Millisecond)
	mustClick(t, tt, "Search YouTube Music")
	tt.Type("hello")
	tt.Key(0, ui.KeySpace)
	tt.Type(" ")
	tt.Type("world")
	if got := st.SearchQuery.Peek(); got != "hello world" {
		t.Fatalf("SearchQuery = %q, want 'hello world'", got)
	}
	checkHygiene(t, tt)
}

func TestDetailBrowseAndSidebarCollapse(t *testing.T) {
	st := newFixtureStore(t)
	tt := mountDesktop(st, 1220, 780)

	mustClick(t, tt, "After Hours")
	tt.Advance(32 * time.Millisecond)
	if st.Route.Peek().Kind != domain.RouteAlbum || st.SidebarID.Peek() != "" {
		t.Fatalf("album route/sidebar unexpected: %+v / %q", st.Route.Peek(), st.SidebarID.Peek())
	}

	st.Navigate(domain.Route{Kind: domain.RouteArtist, ID: "UC1", Title: "Neon Pulse"})
	st.ArtistData.Set(&domain.ArtistDetail{
		ID: "UC1", Name: "Neon Pulse",
		Sections: []domain.Section{{Title: "Songs", More: &domain.BrowseLink{ID: "VL_SONGS", Params: "songs-params"}, Items: []domain.ShelfItem{{Kind: domain.KindSong, ID: "s1", Title: "Track One"}}}},
	})
	tt.Advance(32 * time.Millisecond)
	if st.SidebarID.Peek() != "" {
		t.Fatalf("artist SidebarID = %q", st.SidebarID.Peek())
	}
	mustClick(t, tt, "See All Songs")
	tt.Advance(32 * time.Millisecond)
	if st.Route.Peek().Kind != domain.RouteBrowse || st.SidebarID.Peek() != "" {
		t.Fatalf("See All route/sidebar unexpected: %+v / %q", st.Route.Peek(), st.SidebarID.Peek())
	}
	mustClick(t, tt, "Back")
	tt.Advance(32 * time.Millisecond)
	if st.Route.Peek().Kind != domain.RouteArtist || st.SidebarID.Peek() != "" {
		t.Fatalf("Back route/sidebar unexpected: %+v / %q", st.Route.Peek(), st.SidebarID.Peek())
	}

	mustClick(t, tt, "Toggle Sidebar")
	tt.Advance(100 * time.Millisecond)
	if !st.SidebarCollapsed.Peek() {
		t.Fatal("expected SidebarCollapsed=true")
	}
	tt.Advance(260 * time.Millisecond)
	mustClick(t, tt, "Toggle Sidebar")
	tt.Advance(360 * time.Millisecond)
	if st.SidebarCollapsed.Peek() {
		t.Fatal("expected SidebarCollapsed=false")
	}

	mustClick(t, tt, "Up Next")
	tt.Frame()
	tt.Advance(64 * time.Millisecond)
	tt.Resize(1360, 820)
	tt.Frame()
	tt.Advance(300 * time.Millisecond)
	mustHaveTexts(t, tt, "inspector", "Playing Next")
	for _, lbl := range []string{"Toggle Sidebar", "Back", "Quick Search"} {
		mustFind(t, tt, lbl)
	}
	tt.Resize(1220, 780)
	tt.Frame()
	st.ToggleInspectorTab(0)
	tt.Frame()
	tt.Advance(364 * time.Millisecond)
	if st.InspectorOpen.Peek() {
		t.Fatal("expected InspectorOpen=false")
	}
	mustClick(t, tt, "Quick Search")
	tt.Frame()
	if st.Route.Peek().Kind != domain.RouteSearch {
		t.Fatalf("Quick Search route = %v", st.Route.Peek().Kind)
	}
	checkHygiene(t, tt)
}

func TestBrowseAndDetailLoadingTransitionAndLoadMore(t *testing.T) {
	st := newFixtureStore(t)
	tt := mountDesktop(st, 1220, 780)

	st.BrowseData.Set(domain.BrowseData{Title: "Charts"})
	st.BrowseHasMore.Set(false)
	st.BrowseLoading.Set(true)
	st.Navigate(domain.Route{Kind: domain.RouteCharts, Title: "Charts"})
	tt.Frame()
	if !tt.HasText("Loading from YouTube Music…") || tt.HasText("Quick Picks") {
		t.Fatalf("unexpected loading state, texts=%q", tt.Texts())
	}

	st.BrowseData.Set(domain.BrowseData{
		Title: "Charts", Chips: []domain.BrowseLink{{Title: "Global", Params: "global"}},
		Sections: []domain.Section{{Title: "Top Songs", Items: []domain.ShelfItem{{Kind: domain.KindSong, ID: "c1", Title: "Chart Hit"}}}},
	})
	st.BrowseHasMore.Set(true)
	st.BrowseLoading.Set(false)
	tt.Frame()
	tt.Advance(300 * time.Millisecond)
	mustHaveTexts(t, tt, "loaded charts", "Global", "Top Songs", "Chart Hit")
	if tt.HasText("Load More") {
		t.Fatal("unexpected Load More button; expected infinite scrolling")
	}

	st.BrowseLoadingMore.Set(true)
	tt.Frame()
	mustHaveTexts(t, tt, "load more", "Loading more…")
	st.BrowseLoadingMore.Set(false)

	st.DetailLoading.Set(true)
	st.Navigate(domain.Route{Kind: domain.RouteAlbum, ID: "MPRE2", Title: "Night Album"})
	tt.Frame()
	mustHaveTexts(t, tt, "detail loading", "Loading…")
	st.AlbumData.Set(&domain.AlbumDetail{ID: "MPRE2", Title: "Night Album"})
	st.DetailLoading.Set(false)
	tt.Frame()
	tt.Advance(300 * time.Millisecond)
	mustHaveTexts(t, tt, "detail loaded", "Night Album")
	checkHygiene(t, tt)
}

func TestPlayerBarLayoutAndSearchSuggestionsClear(t *testing.T) {
	st := newFixtureStore(t)
	barTrack := domain.Track{
		ID: "bar-anthem-1", Title: "Player Dock Anthem",
		Artists: []domain.ArtistRef{{ID: "UC9", Name: "Dock Artist"}},
		Album:   &domain.AlbumRef{ID: "MPRE_BAR", Name: "Dock Album"}, DurationSec: 215,
	}
	st.CurrentTrack.Set(&barTrack)
	tt := mountDesktop(st, 1220, 780)

	playRect := mustFind(t, tt, "Play")
	var titleRect ui.Rect
	foundTitle := false
	for _, a := range tt.AccessAll() {
		if a.Name == "Player Dock Anthem" && a.Bounds.Y >= 600 {
			titleRect, foundTitle = a.Bounds, true
			break
		}
	}
	if !foundTitle {
		t.Fatal("missing Player Dock Anthem in PlayerBar")
	}
	moreRect, progRect := mustFind(t, tt, "More Options"), mustFind(t, tt, "Playback Position")
	likeLabel := "Add to Favorites"
	likeRect, ok := tt.Find(likeLabel)
	if !ok {
		likeLabel = "Remove from Favorites"
		likeRect = mustFind(t, tt, likeLabel)
	}
	lyricsRect, volRect := mustFind(t, tt, "Lyrics"), mustFind(t, tt, "Volume")
	if !(playRect.X < progRect.X && progRect.X < volRect.X) ||
		!(progRect.Y >= titleRect.Y+titleRect.H && progRect.X < titleRect.X) ||
		!(titleRect.X < moreRect.X && moreRect.X+moreRect.W <= progRect.X+progRect.W+1 && moreRect.Y+moreRect.H <= progRect.Y+1) ||
		!(progRect.X+progRect.W < likeRect.X && likeRect.X < lyricsRect.X && lyricsRect.X < volRect.X) {
		t.Fatalf("PlayerBar layout invariants violated: play=%+v title=%+v more=%+v prog=%+v like=%+v lyrics=%+v vol=%+v",
			playRect, titleRect, moreRect, progRect, likeRect, lyricsRect, volRect)
	}
	mustClick(t, tt, likeLabel)
	tt.Advance(32 * time.Millisecond)
	if !st.IsFavoritePeek(barTrack.ID) {
		t.Fatal("expected track favorited")
	}

	mustClick(t, tt, "More Actions")
	tt.Advance(220 * time.Millisecond)
	mustHaveTexts(t, tt, "track menu", "Play Next", "Add to Queue")
	tt.Key(0, ui.KeyEscape)
	tt.Advance(32 * time.Millisecond)

	mustClick(t, tt, "More Options")
	tt.Advance(220 * time.Millisecond)
	mustHaveTexts(t, tt, "playerbar menu", "Start Radio", "Go to Album", "Go to Artist", "Copy YouTube Music Link")
	if item := mustFind(t, tt, "Start Radio"); item.Y >= moreRect.Y {
		t.Fatalf("expected More Options menu above button")
	}
	mustClick(t, tt, "Go to Artist")
	tt.Advance(32 * time.Millisecond)
	if got := st.Route.Peek(); got.Kind != domain.RouteArtist || got.ID != "UC9" || tt.HasText("Start Radio") {
		t.Fatalf("Go to Artist failed: %+v", got)
	}

	mustClick(t, tt, "Search")
	tt.Advance(320 * time.Millisecond)
	searchTitle, inputRect := mustFind(t, tt, "Search"), mustFind(t, tt, "Search YouTube Music")
	if searchTitle.X < 250 {
		if inputRect.X+inputRect.W < 900 {
			t.Fatalf("expected Search input right-aligned: %+v", inputRect)
		}
	} else if inputRect.X <= searchTitle.X || inputRect.Y+inputRect.H <= searchTitle.Y || searchTitle.Y+searchTitle.H <= inputRect.Y {
		t.Fatalf("unexpected Search header alignment: title=%+v input=%+v", searchTitle, inputRect)
	}

	mustClick(t, tt, "Search YouTube Music")
	tt.Type("ambient")
	tt.Advance(32 * time.Millisecond)
	mustFind(t, tt, "Search Suggestions")
	mustHaveTexts(t, tt, "recent suggestion", "ambient synth")

	st.SearchSuggestions.Set([]string{"ambient beats", "ambient piano"})
	tt.Advance(32 * time.Millisecond)
	mustHaveTexts(t, tt, "live suggestions", "ambient beats", "ambient piano")
	tt.Key(0, ui.KeyDown)
	tt.Advance(16 * time.Millisecond)
	tt.Key(0, ui.KeyEnter)
	tt.Advance(32 * time.Millisecond)
	if st.SearchSubmitted.Peek() != "ambient beats" {
		t.Fatalf("SearchSubmitted = %q", st.SearchSubmitted.Peek())
	}
	if _, ok := tt.Find("Search Suggestions"); ok {
		t.Fatal("Search Suggestions stayed open after submit")
	}

	st.SearchResults.Set([]domain.Section{{Title: "Songs", Items: []domain.ShelfItem{{Kind: domain.KindSong, ID: "s1", Title: "Result Track"}}}})
	st.SearchSuggestions.Set([]string{"ambient beats"})
	tt.Advance(32 * time.Millisecond)
	mustClick(t, tt, "Clear")
	tt.Advance(32 * time.Millisecond)
	if st.SearchQuery.Peek() != "" || st.SearchSubmitted.Peek() != "" || len(st.SearchResults.Peek()) != 0 || len(st.SearchSuggestions.Peek()) != 0 || !tt.HasText("Recent Searches") {
		t.Fatal("Clear did not reset search state")
	}

	mustClick(t, tt, "Search YouTube Music")
	tt.Type("a")
	st.SearchResults.Set([]domain.Section{{Title: "Songs", Items: []domain.ShelfItem{{Kind: domain.KindSong, ID: "s2", Title: "Temp Track"}}}})
	tt.Advance(16 * time.Millisecond)
	tt.Key(0, ui.KeyBackspace)
	tt.Advance(32 * time.Millisecond)
	if st.SearchQuery.Peek() != "" || len(st.SearchResults.Peek()) != 0 {
		t.Fatal("backspace to empty did not clear SearchResults")
	}
	checkHygiene(t, tt)
}

func TestAuthDialogsSignInOutAndHistorySync(t *testing.T) {
	t.Run("sign_in_and_out", func(t *testing.T) {
		st := newFixtureStore(t)
		st.SetAuthStore(auth.NewStore(filepath.Join(t.TempDir(), "session.enc"), &testAuthSecrets{}))
		st.SetWebViewLoginFunc(func(_ *mygo.Window, _ func(string), onDone func(auth.WebViewLoginResult, error)) func() {
			go onDone(auth.WebViewLoginResult{CookieHeader: "SAPISID=ui-sap; SID=ui-sid"}, nil)
			return func() {}
		})
		tt := mountDesktop(st, 1220, 780)

		mustClick(t, tt, "Account")
		tt.Advance(250 * time.Millisecond)
		mustHaveTexts(t, tt, "signed-out dialog", "Sign in to YouTube Music", "Sign In")
		for _, forbidden := range []string{"Import from Desktop Browser", "Close browser processes before importing", "Browser Window (WebView)", "AES-256-GCM"} {
			if tt.HasText(forbidden) {
				t.Fatalf("unexpected UI text %q in signed-out auth dialog", forbidden)
			}
		}
		mustClick(t, tt, "Sign In")
		waitCond(t, tt, "signed in", st.IsSignedInPeek)
		tt.Advance(250 * time.Millisecond)
		if st.AuthDialog.Peek() {
			t.Fatal("AuthDialog stayed open after sign-in")
		}
		firstID := st.Account.Peek().ID
		mustClick(t, tt, "Account")
		tt.Advance(250 * time.Millisecond)
		mustHaveTexts(t, tt, "signed-in dialog", "Accounts", "Add Account", "Refresh", "Sign Out")
		for _, forbidden := range []string{"Connected via WebView · Saved securely"} {
			if tt.HasText(forbidden) {
				t.Fatalf("unexpected verbose text %q in signed-in auth dialog", forbidden)
			}
		}

		// Add a second account and switch back to the first.
		st.SetWebViewLoginFunc(func(_ *mygo.Window, _ func(string), onDone func(auth.WebViewLoginResult, error)) func() {
			go onDone(auth.WebViewLoginResult{CookieHeader: "SAPISID=ui-sap-2; SID=ui-sid-2", DataSyncID: "sync-ui-2"}, nil)
			return func() {}
		})
		mustClick(t, tt, "Add Account")
		waitCond(t, tt, "second account signed in", func() bool {
			return len(st.Accounts.Peek()) == 2 && st.Account.Peek() != nil && st.Account.Peek().ID != firstID
		})
		tt.Advance(250 * time.Millisecond)
		mustClick(t, tt, "Account")
		tt.Advance(250 * time.Millisecond)
		mustHaveTexts(t, tt, "multi-account dialog", "Accounts", "Switch Account")
		mustClick(t, tt, "Switch to YouTube Music Account")
		tt.Advance(250 * time.Millisecond)
		if got := st.Account.Peek(); got == nil || got.ID != firstID {
			t.Fatalf("expected switched back to first account %s, got %+v", firstID, got)
		}

		// Sign out both accounts back to signed-out state.
		mustClick(t, tt, "Account")
		tt.Advance(250 * time.Millisecond)
		mustClick(t, tt, "Sign Out")
		tt.Advance(250 * time.Millisecond)
		if !st.IsSignedInPeek() {
			t.Fatal("expected second saved account to remain active after first Sign Out")
		}
		mustClick(t, tt, "Sign Out")
		tt.Advance(250 * time.Millisecond)
		if st.IsSignedInPeek() || !tt.HasText("Sign in to YouTube Music") {
			t.Fatal("Sign Out failed")
		}
		checkHygiene(t, tt)
	})

	t.Run("history_sync_after_webview_sign_in", func(t *testing.T) {
		st := newFixtureStore(t)
		st.SetAuthStore(auth.NewStore(filepath.Join(t.TempDir(), "session.enc"), &testAuthSecrets{}))
		st.SetWebViewLoginFunc(func(_ *mygo.Window, _ func(string), onDone func(auth.WebViewLoginResult, error)) func() {
			go onDone(auth.WebViewLoginResult{CookieHeader: "SAPISID=ui-sap; SID=ui-sid"}, nil)
			return func() {}
		})
		st.SetHistoryFetcher(func(context.Context) (ytmusic.HistoryPage, error) {
			return ytmusic.HistoryPage{Tracks: []domain.Track{{ID: "remote-1", Title: "Remote Synced Anthem"}}}, nil
		})
		tt := mountDesktop(st, 1220, 780)
		mustClick(t, tt, "Account")
		tt.Advance(250 * time.Millisecond)
		mustClick(t, tt, "Sign In")
		waitCond(t, tt, "history synced", func() bool { return st.IsSignedInPeek() && st.HistorySyncedAt.Peek() != 0 })
		mustClick(t, tt, "Recently Played")
		tt.Advance(320 * time.Millisecond)
		mustHaveTexts(t, tt, "recent synced", "Sync History", "Remote Synced Anthem")
		checkHygiene(t, tt)
	})
}

func TestSidebarPlaylistsAndDialogs(t *testing.T) {
	st := newFixtureStore(t)
	st.Account.Set(&domain.AccountInfo{Name: "Alice", Source: "WebView"})
	st.UserPlaylists.Set([]domain.PlaylistSummary{
		{ID: "VLLM", PlaylistID: "LM", Title: "Liked Music", IsSystem: true},
		{ID: "VLPL_OWN", PlaylistID: "PL_OWN", Title: "My Mix", Author: "Alice", Editable: true},
		{ID: "VLPL_OTHER", PlaylistID: "PL_OTHER", Title: "Other Mix", Author: "Bob"},
	})
	tt := mountDesktop(st, 1220, 780)

	mustHaveTexts(t, tt, "sidebar playlists", "Favorites", "Playlists", "My Mix", "Other Mix")
	if tt.HasText("Liked Music") {
		t.Fatal("LM/Liked Music duplicated in sidebar")
	}
	mustClick(t, tt, "My Mix")
	tt.Advance(32 * time.Millisecond)
	if st.Route.Peek().Kind != domain.RoutePlaylist || st.Route.Peek().ID != "PL_OWN" || st.SidebarID.Peek() != state.SidebarPlaylistPrefix+"PL_OWN" {
		t.Fatalf("unexpected playlist route/sidebar: %+v / %q", st.Route.Peek(), st.SidebarID.Peek())
	}

	st.PlaylistData.Set(&domain.PlaylistDetail{ID: "VLPL_OWN", PlaylistID: "PL_OWN", Title: "My Mix", Author: "Alice", Description: "Night songs", Editable: true, Tracks: []domain.Track{{ID: "t1", Title: "Track One", SetVideoID: "S1"}, {ID: "t2", Title: "Track Two", SetVideoID: "S2"}}})
	tt.Advance(320 * time.Millisecond)
	mustHaveTexts(t, tt, "own playlist", "Edit", "Delete")
	mustClick(t, tt, "Edit")
	tt.Advance(250 * time.Millisecond)
	if !st.PlaylistEditOpen.Peek() || !tt.HasText("Edit Playlist") {
		t.Fatal("Edit Playlist dialog did not open")
	}
	mustClick(t, tt, "Delete Playlist")
	tt.Advance(32 * time.Millisecond)
	mustHaveTexts(t, tt, "delete confirm", "Confirm Delete", "Keep")
	mustClick(t, tt, "Keep")
	tt.Key(0, ui.KeyEscape)
	tt.Advance(250 * time.Millisecond)
	if st.PlaylistEditOpen.Peek() {
		t.Fatal("Edit dialog stayed open")
	}

	mustClick(t, tt, "New Playlist")
	tt.Advance(250 * time.Millisecond)
	mustClick(t, tt, "Playlist title")
	tt.Type("Late Night")
	if st.PlaylistCreateTitle.Peek() != "Late Night" {
		t.Fatalf("PlaylistCreateTitle = %q", st.PlaylistCreateTitle.Peek())
	}
	tt.Key(0, ui.KeyEscape)
	tt.Advance(32 * time.Millisecond)
	tt.Key(0, ui.KeyEscape)
	tt.Advance(250 * time.Millisecond)
	if st.PlaylistCreateOpen.Peek() {
		t.Fatal("Create dialog stayed open")
	}

	st.Navigate(domain.Route{Kind: domain.RoutePlaylist, ID: "PL_OTHER", Title: "Other Mix"})
	st.PlaylistData.Set(&domain.PlaylistDetail{ID: "VLPL_OTHER", PlaylistID: "PL_OTHER", Title: "Other Mix", Author: "Bob", Tracks: []domain.Track{{ID: "t3", Title: "Guest Track"}}})
	tt.Advance(320 * time.Millisecond)
	mustHaveTexts(t, tt, "other playlist", "In Library", "Add to Playlist")
	mustClick(t, tt, "Add to Playlist")
	tt.Advance(250 * time.Millisecond)
	mustHaveTexts(t, tt, "picker", "Copy all songs from Other Mix", "Your Playlists", "Add")
	tt.Key(0, ui.KeyEscape)
	tt.Advance(320 * time.Millisecond)
	checkHygiene(t, tt)
}

func TestFullViewIntegration(t *testing.T) {
	t.Run("lyrics_tabs_drag_and_dismiss", func(t *testing.T) {
		st := newFixtureStore(t)
		tt := mountDesktop(st, 1220, 780)
		tt.SetDark(true)
		mustClick(t, tt, "Full View")
		tt.Advance(320 * time.Millisecond)
		if !st.FullViewOpen.Peek() || !tt.HasText("First line under city lights") || !tt.DragRegionAt(ui.Point{X: 600, Y: 20}) {
			t.Fatal("Full View open/drag check failed")
		}
		if tt.DragRegionAt(mustFind(t, tt, "Close Full View").Center()) {
			t.Fatal("Close Full View must not be in drag region")
		}
		mustClick(t, tt, "Full View Up Next")
		tt.Advance(250 * time.Millisecond)
		if st.FullViewTab.Peek() != 1 || !tt.HasText("Playing Next") {
			t.Fatal("Full View Up Next tab failed")
		}
		mustClick(t, tt, "Full View Lyrics")
		tt.Advance(250 * time.Millisecond)
		if st.FullViewTab.Peek() != 0 || !tt.HasText("Second line fades into dawn") {
			t.Fatal("Full View Lyrics tab failed")
		}
		tt.Key(0, ui.KeyEscape)
		tt.Advance(250 * time.Millisecond)
		if st.FullViewOpen.Peek() {
			t.Fatal("Escape failed to close Full View")
		}
		mustClick(t, tt, "Open Full View")
		tt.Advance(250 * time.Millisecond)
		mustClick(t, tt, "Close Full View")
		tt.Advance(250 * time.Millisecond)
		if st.FullViewOpen.Peek() {
			t.Fatal("Close Full View failed")
		}
		for i := range 3 {
			mustClick(t, tt, "Full View")
			st.PositionSec.Set(float64(i * 4))
			tt.Advance(250 * time.Millisecond)
			if !st.FullViewOpen.Peek() {
				t.Fatalf("cycle %d did not open", i)
			}
			tt.Key(0, ui.KeyEscape)
			tt.Advance(250 * time.Millisecond)
			if st.FullViewOpen.Peek() {
				t.Fatalf("cycle %d did not close", i)
			}
		}
		checkHygiene(t, tt)
	})

	t.Run("responsive_resize", func(t *testing.T) {
		st := newFixtureStore(t)
		tt := mountDesktop(st, 1220, 780)
		tt.SetDark(true)
		mustClick(t, tt, "Full View")
		tt.Advance(320 * time.Millisecond)
		lineMid, scrubMid := mustFind(t, tt, "First line under city lights"), mustFind(t, tt, "Full View Playback Position")

		tt.Resize(1920, 1080)
		tt.Advance(120 * time.Millisecond)
		lineLarge, scrubLarge := mustFind(t, tt, "First line under city lights"), mustFind(t, tt, "Full View Playback Position")
		if lineLarge.H <= lineMid.H*1.15 || scrubLarge.X <= scrubMid.X+40 {
			t.Fatalf("1920x1080 scaling failed: line=%v->%v scrubX=%v->%v", lineMid.H, lineLarge.H, scrubMid.X, scrubLarge.X)
		}

		tt.Resize(760, 520)
		tt.Advance(120 * time.Millisecond)
		lineSmall, scrubSmall, volSmall := mustFind(t, tt, "First line under city lights"), mustFind(t, tt, "Full View Playback Position"), mustFind(t, tt, "Full View Volume")
		if lineSmall.H >= lineMid.H*0.85 || scrubSmall.X >= scrubMid.X || scrubSmall.X < 36 || volSmall.Y+volSmall.H > 520 {
			t.Fatalf("760x520 scaling failed: line=%v scrub=%+v vol=%+v", lineSmall.H, scrubSmall, volSmall)
		}
		checkHygiene(t, tt)
	})

	t.Run("exit_keeps_cover_background_color", func(t *testing.T) {
		img := image.NewRGBA(image.Rect(0, 0, 16, 16))
		for y := range 16 {
			for x := range 16 {
				img.SetRGBA(x, y, color.RGBA{R: 30, G: 230, B: 110, A: 255})
			}
		}
		var pngBuf bytes.Buffer
		_ = png.Encode(&pngBuf, img)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(pngBuf.Bytes())
		}))
		defer srv.Close()
		lib := storage.NewStore(filepath.Join(t.TempDir(), "library.json"))
		t.Cleanup(lib.Close)
		art := artwork.NewCacheWithDir(t.TempDir())
		done := make(chan *ui.Bitmap, 1)
		art.Fetch(srv.URL+"/cover.png", func(bmp *ui.Bitmap) { done <- bmp })
		select {
		case bmp := <-done:
			if bmp == nil {
				t.Fatal("nil cover bitmap")
			}
		case <-time.After(5 * time.Second):
			t.Fatal("timed out fetching cover bitmap")
		}
		st := state.NewStore(nil, nil, art, lib, domain.LibrarySnapshot{Volume: 0.75})
		st.CurrentTrack.Set(&domain.Track{ID: "green-cover", Title: "Emerald Sky", Artists: []domain.ArtistRef{{ID: "UC1", Name: "Test Artist"}}, Thumbnail: srv.URL + "/cover.png", DurationSec: 200})
		tt := mountDesktop(st, 1220, 780)
		tt.SetDark(true)
		st.OpenFullView(0)
		tt.Advance(350 * time.Millisecond)
		if px := tt.Image().RGBAAt(24, 300); int(px.G) <= int(px.R)+25 {
			t.Fatalf("expected green-tinted backdrop open, got %v", px)
		}
		st.CloseFullView()
		tt.Advance(48 * time.Millisecond)
		if px := tt.Image().RGBAAt(24, 300); int(px.G) <= int(px.R)+15 {
			t.Fatalf("expected green-tinted backdrop during exit, got %v", px)
		}
		tt.Advance(220 * time.Millisecond)
		if st.FullViewOpen.Peek() {
			t.Fatal("FullViewOpen still true")
		}
		checkHygiene(t, tt)
	})
}

func TestSettingsPageCategoriesAndSpotifyView(t *testing.T) {
	st := newFixtureStore(t)
	st.SetIntegrationsStore(integrations.NewStore(filepath.Join(t.TempDir(), "integrations.enc"), &testAuthSecrets{}))
	st.RestoreIntegrations()
	defer st.CloseIntegrations()

	tt := mountDesktop(st, 1220, 780)
	mustClick(t, tt, "Settings")
	tt.Advance(250 * time.Millisecond)
	mustHaveTexts(t, tt, "general", "Appearance", "Dark")
	mustClick(t, tt, "Dark")
	tt.Advance(100 * time.Millisecond)
	if st.Appearance.Peek() != "dark" {
		t.Fatalf("Appearance = %q", st.Appearance.Peek())
	}

	mustClick(t, tt, "Playback & Lyrics")
	tt.Advance(100 * time.Millisecond)
	mustHaveTexts(t, tt, "playback", "Blur unfocused lyrics", "Lyrics Provider Order")
	mustClick(t, tt, "Blur unfocused lyrics")
	tt.Advance(100 * time.Millisecond)
	if st.LyricsBlur.Peek() {
		t.Fatal("expected LyricsBlur=false")
	}
	tt.Scroll(ui.Point{X: 600, Y: 400}, 0, 420)
	tt.Advance(60 * time.Millisecond)
	mustClick(t, tt, "Move BetterLyrics up")
	tt.Advance(100 * time.Millisecond)
	if got := st.LyricsProviderOrder.Peek(); len(got) == 0 || got[0] != "betterlyrics" {
		t.Fatalf("provider order after move = %v", got)
	}
	mustClick(t, tt, "Reset Order")
	tt.Advance(100 * time.Millisecond)
	if got := st.LyricsProviderOrder.Peek(); len(got) == 0 || got[0] != "lrc.red" {
		t.Fatalf("provider order after reset = %v", got)
	}
	tt.Scroll(ui.Point{X: 600, Y: 400}, 0, -420)
	tt.Advance(60 * time.Millisecond)

	mustClick(t, tt, "Integrations")
	tt.Advance(150 * time.Millisecond)
	mustHaveTexts(t, tt, "integrations", "Discord Rich Presence", "Sign in with Spotify")
	for _, forbidden := range []string{"Last.fm", "ListenBrainz", "Discord Application ID", "Import from Desktop Browser", "Close browser processes before importing"} {
		if tt.HasText(forbidden) {
			t.Fatalf("unexpected UI text %q in Settings Integrations", forbidden)
		}
	}
	mustClick(t, tt, "Enable Discord Rich Presence")
	tt.Advance(100 * time.Millisecond)
	if !st.DiscordEnabled.Peek() {
		t.Fatal("expected DiscordEnabled=true")
	}

	mustClick(t, tt, "Storage & Cache")
	tt.Advance(100 * time.Millisecond)
	mustHaveTexts(t, tt, "storage", "Disk Caches", "Page Cache")

	mustClick(t, tt, "Spotify")
	tt.Advance(250 * time.Millisecond)
	mustHaveTexts(t, tt, "spotify", "Import Public Playlist", "Connect Spotify for Personal Playlists")
	checkHygiene(t, tt)
}

func TestPlayerAudioQualityBadgeAndPopover(t *testing.T) {
	st := newFixtureStore(t)
	tt := mountDesktop(st, 1220, 780)
	if _, ok := tt.Find("Audio Quality"); ok {
		t.Fatal("expected Audio Quality hidden when zero")
	}
	st.AudioQuality.Set(domain.AudioQuality{Tier: domain.AudioQualityHigh, Codec: "AAC-LC", Container: "MP4", BitrateKbps: 256, SampleRateHz: 44100, Channels: 2, Source: "YouTube Music", Transport: "Direct", Itag: 141})
	tt.Advance(64 * time.Millisecond)
	if _, ok := tt.Find("Audio Quality"); ok {
		t.Fatal("expected compact badge hidden for non-lossless")
	}
	mustClick(t, tt, "Full View")
	tt.Advance(320 * time.Millisecond)
	mustHaveTexts(t, tt, "fv badge", "AAC · 256 kbps")
	mustClick(t, tt, "Full View Audio Quality")
	tt.Advance(220 * time.Millisecond)
	mustHaveTexts(t, tt, "yt popover", "High Quality", "AAC-LC (MP4)", "256 kbps", "44.1 kHz", "YouTube Music", "itag 141")
	tt.Key(0, ui.KeyEscape)
	tt.Advance(220 * time.Millisecond)
	tt.Key(0, ui.KeyEscape)
	tt.Advance(250 * time.Millisecond)

	st.AudioQuality.Set(domain.AudioQuality{Tier: domain.AudioQualityHiRes, Codec: "FLAC", Container: "FLAC", BitrateKbps: 2840, SampleRateHz: 96000, BitDepth: 24, Channels: 2, Lossless: true, Source: "Monochrome", Transport: "Direct"})
	tt.Advance(64 * time.Millisecond)
	var titleRect ui.Rect
	for _, a := range tt.AccessAll() {
		if a.Name == "Midnight Drive" && a.Bounds.Y >= 600 {
			titleRect = a.Bounds
			break
		}
	}
	badgeRect, moreRect, progRect := mustFind(t, tt, "Audio Quality"), mustFind(t, tt, "More Options"), mustFind(t, tt, "Playback Position")
	if !(titleRect.X < badgeRect.X && badgeRect.X < moreRect.X && moreRect.Y+moreRect.H <= progRect.Y+1) {
		t.Fatalf("badge layout failed: title=%+v badge=%+v more=%+v prog=%+v", titleRect, badgeRect, moreRect, progRect)
	}
	mustClick(t, tt, "Audio Quality")
	tt.Advance(220 * time.Millisecond)
	mustHaveTexts(t, tt, "pb hi-res", "Hi-Res Lossless", "24-bit", "96 kHz", "2,840 kbps", "Monochrome")
	tt.Key(0, ui.KeyEscape)
	tt.Advance(220 * time.Millisecond)
	if tt.HasText("Hi-Res Lossless") {
		t.Fatal("popover did not close")
	}

	mustClick(t, tt, "Full View")
	tt.Advance(320 * time.Millisecond)
	mustHaveTexts(t, tt, "fv hi-res badge", "Hi-Res · 24-bit/96 kHz")
	mustClick(t, tt, "Full View Audio Quality")
	tt.Advance(220 * time.Millisecond)
	mustHaveTexts(t, tt, "fv hi-res popover", "Hi-Res Lossless", "24-bit", "96 kHz", "2,840 kbps", "Monochrome")
	tt.Key(0, ui.KeyEscape)
	tt.Advance(220 * time.Millisecond)
	if tt.HasText("Hi-Res Lossless") || !st.FullViewOpen.Peek() {
		t.Fatal("first Escape should close popover and keep Full View open")
	}
	tt.Key(0, ui.KeyEscape)
	tt.Advance(250 * time.Millisecond)
	if st.FullViewOpen.Peek() {
		t.Fatal("second Escape should close Full View")
	}
	checkHygiene(t, tt)
}

func TestSurfacesDoNotClickThrough(t *testing.T) {
	st := newFixtureStore(t)
	tiles := make([]domain.ShelfItem, 80)
	for i := range tiles {
		tiles[i] = domain.ShelfItem{Kind: domain.KindBrowseLink, ID: fmt.Sprintf("mood-%02d", i), BrowseParams: fmt.Sprintf("params-%02d", i), Title: fmt.Sprintf("Mood Tile %02d", i)}
	}
	st.BrowseData.Set(domain.BrowseData{Title: "Home", Sections: []domain.Section{{Title: "Browse Moods", Items: tiles}}})
	curID, wasFav := st.CurrentTrack.Peek().ID, st.IsFavoritePeek(st.CurrentTrack.Peek().ID)
	tt := mountDesktop(st, 1220, 780)
	tt.Advance(32 * time.Millisecond)

	var titlePt ui.Point
	foundUnderDock := false
	for range 6 {
		for _, a := range tt.AccessAll() {
			if a.Name == "Midnight Drive" && a.Bounds.Y >= 600 {
				titlePt = a.Bounds.Center()
				for _, b := range tt.AccessAll() {
					if len(b.Name) >= 9 && b.Name[:9] == "Mood Tile" && b.Bounds.Contains(titlePt) {
						foundUnderDock = true
						break
					}
				}
			}
		}
		if foundUnderDock {
			break
		}
		tt.Scroll(ui.Point{X: 700, Y: 380}, 0, 120)
		tt.Advance(32 * time.Millisecond)
	}
	if !foundUnderDock {
		t.Fatal("expected mood tile behind PlayerBar title")
	}
	tt.ClickAt(titlePt)
	tt.Advance(64 * time.Millisecond)
	if st.Route.Peek().Kind != domain.RouteHome {
		t.Fatalf("PlayerBar clicked through: %+v", st.Route.Peek())
	}

	var clearTile ui.Rect
	for _, a := range tt.AccessAll() {
		if len(a.Name) >= 9 && a.Name[:9] == "Mood Tile" && a.Bounds.Y >= 140 && a.Bounds.Y+a.Bounds.H <= 620 {
			clearTile = a.Bounds
			break
		}
	}
	if clearTile.W == 0 {
		t.Fatal("missing unobstructed mood tile")
	}
	tt.ClickAt(clearTile.Center())
	tt.Advance(64 * time.Millisecond)
	if st.Route.Peek().Kind != domain.RouteBrowse {
		t.Fatalf("tile click did not navigate: %+v", st.Route.Peek())
	}
	mustClick(t, tt, "Back")
	tt.Advance(64 * time.Millisecond)

	tt.Scroll(ui.Point{X: 700, Y: 380}, 0, 260)
	tt.Advance(64 * time.Millisecond)
	tog := mustFind(t, tt, "Toggle Sidebar")
	collapsed := st.SidebarCollapsed.Peek()
	tt.ClickAt(ui.Point{X: tog.X - 2, Y: tog.Y + tog.H/2})
	tt.ClickAt(ui.Point{X: tog.X + tog.W + 1, Y: tog.Y + tog.H/2})
	tt.Advance(64 * time.Millisecond)
	if st.SidebarCollapsed.Peek() != collapsed || st.Route.Peek().Kind != domain.RouteHome {
		t.Fatal("TopBar glass island clicked through")
	}

	lyricsRect := mustFind(t, tt, "Lyrics")
	favRect, ok := tt.Find("Add to Favorites")
	if !ok {
		favRect = mustFind(t, tt, "Remove from Favorites")
	}
	chartsRect, settingsRect := mustFind(t, tt, "Charts"), mustFind(t, tt, "Settings")
	var homeTile ui.Rect
	for _, a := range tt.AccessAll() {
		if len(a.Name) >= 9 && a.Name[:9] == "Mood Tile" && a.Bounds.Y >= 140 && a.Bounds.Y+a.Bounds.H <= 620 {
			homeTile = a.Bounds
			break
		}
	}
	mustClick(t, tt, "Full View")
	tt.Advance(320 * time.Millisecond)
	for _, pt := range []ui.Point{lyricsRect.Center(), favRect.Center(), chartsRect.Center(), settingsRect.Center(), homeTile.Center()} {
		tt.ClickAt(pt)
		tt.Advance(64 * time.Millisecond)
		if !st.FullViewOpen.Peek() || st.InspectorOpen.Peek() || st.Route.Peek().Kind != domain.RouteHome || st.IsFavoritePeek(curID) != wasFav {
			t.Fatalf("FullView clicked through at %+v", pt)
		}
	}
	mustClick(t, tt, "Close Full View")
	tt.Advance(250 * time.Millisecond)

	st.AudioQuality.Set(domain.AudioQuality{Tier: domain.AudioQualityLossless, Codec: "FLAC", Container: "FLAC", SampleRateHz: 44100, BitDepth: 16, Channels: 2, Lossless: true, Source: "Monochrome", Transport: "Direct"})
	tt.Advance(64 * time.Millisecond)
	mustClick(t, tt, "Audio Quality")
	tt.Advance(220 * time.Millisecond)
	tt.ClickAt(mustFind(t, tt, "Audio Quality Details").Center())
	tt.Advance(64 * time.Millisecond)
	if !tt.HasText("FLAC") {
		t.Fatal("inside click closed popover")
	}
	tt.ClickAt(settingsRect.Center())
	tt.Advance(220 * time.Millisecond)
	if tt.HasText("FLAC") || st.Route.Peek().Kind != domain.RouteHome {
		t.Fatal("outside click did not dismiss and swallow")
	}
	checkHygiene(t, tt)
}

func TestQueueDragShuffleAndRestartUI(t *testing.T) {
	t.Run("inspector_shuffle_unplayed", func(t *testing.T) {
		st, eng, _, _ := newEngineStore(t)
		tt := mountDesktop(st, 1220, 780)
		tracks := makeTracks("q", "Queue Song", 5)
		eng.PlayTracks(tracks, 0, false)
		tt.Advance(32 * time.Millisecond)
		mustClick(t, tt, "Up Next")
		tt.Advance(320 * time.Millisecond)
		mustClick(t, tt, "Shuffle")
		tt.Advance(32 * time.Millisecond)
		q := st.Queue.Peek()
		for _, tr := range q[1:] {
			mustHaveTexts(t, tt, "shuffled upcoming", tr.Title)
		}
		visited := map[string]bool{q[0].ID: true}
		for step := 1; step < len(tracks); step++ {
			mustClick(t, tt, "Next Track")
			tt.Advance(32 * time.Millisecond)
			cur := st.CurrentTrack.Peek()
			if st.QueueIndex.Peek() != step || cur == nil || visited[cur.ID] {
				t.Fatalf("step %d invalid: idx=%d cur=%+v", step, st.QueueIndex.Peek(), cur)
			}
			visited[cur.ID] = true
			for _, rem := range st.Queue.Peek()[step+1:] {
				mustHaveTexts(t, tt, "remaining", rem.Title)
			}
		}
		checkHygiene(t, tt)
	})

	t.Run("drag_reorder_and_shuffle", func(t *testing.T) {
		st, eng, _, _ := newEngineStore(t)
		tt := mountDesktop(st, 1220, 780)
		eng.PlayTracks(makeTracks("q", "Queue Song", 5), 0, false)
		tt.Advance(32 * time.Millisecond)
		mustClick(t, tt, "Up Next")
		tt.Advance(320 * time.Millisecond)
		dragRow(tt, mustFind(t, tt, "Queue Song 04"), mustFind(t, tt, "Queue Song 02"))
		wantReordered := []string{"q01", "q04", "q02", "q03", "q05"}
		if got := queueTrackIDs(st.Queue.Peek()); !slices.Equal(got, wantReordered) {
			t.Fatalf("inspector drag got %v, want %v", got, wantReordered)
		}
		mustClick(t, tt, "Shuffle")
		tt.Advance(320 * time.Millisecond)
		if slices.Equal(queueTrackIDs(st.Queue.Peek())[1:], wantReordered[1:]) {
			t.Fatal("Shuffle ON did not reorder upcoming")
		}
		mustClick(t, tt, "Next Track")
		tt.Advance(64 * time.Millisecond)
		playedPrefix := queueTrackIDs(st.Queue.Peek())[:2]
		played := map[string]bool{playedPrefix[0]: true, playedPrefix[1]: true}
		mustClick(t, tt, "Shuffle")
		tt.Advance(320 * time.Millisecond)
		var wantRem []string
		for _, id := range wantReordered {
			if !played[id] {
				wantRem = append(wantRem, id)
			}
		}
		if got := queueTrackIDs(st.Queue.Peek()); !slices.Equal(got[:2], playedPrefix) || !slices.Equal(got[2:], wantRem) {
			t.Fatalf("unshuffle got %v, want prefix %v rem %v", got, playedPrefix, wantRem)
		}

		st.ToggleInspectorTab(0)
		tt.Advance(250 * time.Millisecond)
		st.OpenFullView(1)
		tt.Advance(350 * time.Millisecond)
		beforeFV := st.Queue.Peek()
		fvLast, ok1 := findFullViewRow(tt, beforeFV[len(beforeFV)-1].Title)
		fvFirst, ok2 := findFullViewRow(tt, beforeFV[2].Title)
		if !ok1 || !ok2 {
			t.Fatal("missing Full View queue rows")
		}
		dragRow(tt, fvLast, fvFirst)
		if st.Queue.Peek()[2].ID != beforeFV[len(beforeFV)-1].ID {
			t.Fatalf("Full View drag failed: %v", queueTrackIDs(st.Queue.Peek()))
		}
		checkHygiene(t, tt)
	})

	t.Run("long_list_viewport_and_restart", func(t *testing.T) {
		st, eng, lib, libPath := newEngineStore(t)
		tt := mountDesktop(st, 1220, 780)
		tracks := makeTracks("lt", "Long Track", 20)
		eng.PlayTracks(tracks, 0, false)
		st.OpenFullView(1)
		tt.Advance(350 * time.Millisecond)
		for i := range 5 {
			wantShuf := i%2 == 0
			mustClick(t, tt, "Full View Shuffle")
			tt.Advance(350 * time.Millisecond)
			if st.Shuffle.Peek() != wantShuf {
				t.Fatalf("toggle %d Shuffle=%v", i, st.Shuffle.Peek())
			}
			rect, ok := findFullViewRow(tt, st.Queue.Peek()[1].Title)
			if !ok || rect.Y >= 320 {
				t.Fatalf("toggle %d first upcoming row hidden/scrolled: ok=%v rect=%+v", i, ok, rect)
			}
		}
		shufBefore := slices.Clone(st.Queue.Peek())
		clicked := shufBefore[5]
		skipped := queueTrackIDs(shufBefore[1:5])
		hRect, ok := findFullViewRow(tt, clicked.Title)
		if !ok {
			t.Fatal("missing clicked track row")
		}
		tt.ClickAt(hRect.Center())
		tt.Advance(320 * time.Millisecond)
		afterClick := st.Queue.Peek()
		if st.QueueIndex.Peek() != 1 || st.CurrentTrack.Peek().ID != clicked.ID {
			t.Fatal("clicking shuffled upcoming failed")
		}
		upSet := map[string]bool{}
		for _, tr := range afterClick[2:] {
			upSet[tr.ID] = true
		}
		for _, id := range skipped {
			if !upSet[id] {
				t.Fatalf("skipped track %s lost", id)
			}
		}
		mustClick(t, tt, "Full View Shuffle")
		tt.Advance(350 * time.Millisecond)
		var wantRem []string
		for _, tr := range tracks {
			if tr.ID != shufBefore[0].ID && tr.ID != clicked.ID {
				wantRem = append(wantRem, tr.ID)
			}
		}
		afterUnshuf := st.Queue.Peek()
		if !slices.Equal(queueTrackIDs(afterUnshuf[2:]), wantRem) {
			t.Fatalf("unshuffle remaining mismatch")
		}
		if r, ok := findFullViewRow(tt, afterUnshuf[2].Title); !ok || r.Y >= 320 {
			t.Fatalf("first unplayed row not visible near top: ok=%v rect=%+v", ok, r)
		}

		mustClick(t, tt, "Full View Shuffle")
		tt.Advance(100 * time.Millisecond)
		st.FlushPlayback()
		lib.Close()
		reloaded := storage.NewStore(libPath).Load()
		if !reloaded.Shuffle || len(reloaded.UnshuffledOrder) != len(tracks) {
			t.Fatalf("restart snapshot missing UnshuffledOrder")
		}
		eng2 := player.NewEngine(nil, nil, reloaded)
		t.Cleanup(eng2.Close)
		eng2.ToggleShuffle()
		if !slices.Equal(queueTrackIDs(eng2.Snapshot().Queue[2:]), wantRem) {
			t.Fatal("after restart unshuffle mismatch")
		}
		checkHygiene(t, tt)
	})
}

func TestLosslessManualUpgradeButtonAndSettingsMode(t *testing.T) {
	st := newFixtureStore(t)
	st.SetIntegrationsStore(integrations.NewStore(filepath.Join(t.TempDir(), "integrations.enc"), &testAuthSecrets{}))
	st.RestoreIntegrations()
	defer st.CloseIntegrations()
	tt := mountDesktop(st, 1220, 780)

	mustClick(t, tt, "Settings")
	tt.Advance(200 * time.Millisecond)
	mustClick(t, tt, "Integrations")
	tt.Advance(150 * time.Millisecond)
	if st.LosslessMode.Peek() != domain.LosslessModeManual {
		t.Fatalf("default LosslessMode = %q", st.LosslessMode.Peek())
	}
	mustHaveTexts(t, tt, "lossless tabs", "Disable", "Manual", "Enable")
	tt.Scroll(ui.Point{X: 600, Y: 400}, 0, 260)
	tt.Advance(80 * time.Millisecond)
	for _, tc := range []struct {
		lbl  string
		want string
	}{{"Disable", domain.LosslessModeDisable}, {"Enable", domain.LosslessModeEnable}, {"Manual", domain.LosslessModeManual}} {
		mustClick(t, tt, tc.lbl)
		tt.Advance(80 * time.Millisecond)
		if st.LosslessMode.Peek() != tc.want {
			t.Fatalf("LosslessMode = %q, want %q", st.LosslessMode.Peek(), tc.want)
		}
	}

	tr := domain.Track{ID: "up1", Title: "Upgrade Song", Artists: []domain.ArtistRef{{Name: "Artist"}}, DurationSec: 180}
	st.CurrentTrack.Set(&tr)
	st.AudioQuality.Set(domain.AudioQuality{Tier: domain.AudioQualityHigh, Codec: "AAC-LC", Container: "MP4", BitrateKbps: 256, SampleRateHz: 44100, Channels: 2, Source: "YouTube Music"})
	st.LosslessConnected.Set(true)
	st.CurrentTrackLosslessAvailable.Set(true)
	tt.Advance(100 * time.Millisecond)
	mustClick(t, tt, "Audio Quality")
	tt.Advance(220 * time.Millisecond)
	mustHaveTexts(t, tt, "upgrade", "Upgrade to Lossless")
	mustClick(t, tt, "Upgrade to Lossless")
	tt.Advance(220 * time.Millisecond)
	if !st.IsTrackLosslessSaved(tr.ID) || tt.HasText("Upgrade to Lossless") {
		t.Fatal("upgrade click failed")
	}

	st.AudioQuality.Set(domain.AudioQuality{Tier: domain.AudioQualityLossless, Codec: "FLAC", Container: "FLAC", SampleRateHz: 44100, BitDepth: 16, Channels: 2, Lossless: true, Source: "Monochrome"})
	tt.Advance(100 * time.Millisecond)
	mustClick(t, tt, "Audio Quality")
	tt.Advance(220 * time.Millisecond)
	mustHaveTexts(t, tt, "downgrade", "Use YouTube Music")
	mustClick(t, tt, "Use YouTube Music")
	tt.Advance(220 * time.Millisecond)
	if st.IsTrackLosslessSaved(tr.ID) {
		t.Fatal("downgrade click failed")
	}
	checkHygiene(t, tt)
}

func TestEqualizerAndLoudnessUI(t *testing.T) {
	lib := storage.NewStore(filepath.Join(t.TempDir(), "library.json"))
	defer lib.Close()
	st := state.NewStore(nil, nil, nil, lib, domain.LibrarySnapshot{Volume: 0.8})
	defer st.CloseIntegrations()
	st.CurrentTrack.Set(&domain.Track{ID: "eqTrack1", Title: "Equalizer Test Song"})
	tt := mountDesktop(st, 1200, 780)
	defer tt.Close()

	st.OpenSettings(4)
	tt.Advance(120 * time.Millisecond)
	mustHaveTexts(t, tt, "eq tab", "Enable Equalizer", "Loudness Normalization")
	if pad := mustFind(t, tt, "Equalizer Tone Pad"); pad.W <= 0 || pad.H <= 0 || pad.W-pad.H > 1 || pad.H-pad.W > 1 {
		t.Fatalf("Tone Pad not square: %.1fx%.1f", pad.W, pad.H)
	}
	mustClick(t, tt, "Enable Equalizer")
	tt.Advance(80 * time.Millisecond)
	mustClick(t, tt, "Focused")
	tt.Advance(80 * time.Millisecond)
	mustClick(t, tt, "Manual")
	tt.Advance(100 * time.Millisecond)
	if !st.GlobalEqualizer.Peek().Enabled || !st.GlobalEqualizer.Peek().Focused || st.GlobalEqualizer.Peek().Mode != domain.EqualizerModeManual {
		t.Fatal("EQ toggles did not apply")
	}
	mustClick(t, tt, "Equalizer Preset")
	tt.Advance(100 * time.Millisecond)
	mustClick(t, tt, "Bass Boost")
	tt.Advance(100 * time.Millisecond)
	if domain.MatchEqualizerPreset(st.GlobalEqualizer.Peek().Bands) != "Bass Boost" {
		t.Fatal("Bass Boost preset failed")
	}
	mustClick(t, tt, "Reset Equalizer Bands")
	tt.Advance(80 * time.Millisecond)
	if domain.MatchEqualizerPreset(st.GlobalEqualizer.Peek().Bands) != "Flat" {
		t.Fatal("reset to Flat failed")
	}

	mustClick(t, tt, "This Song")
	tt.Advance(80 * time.Millisecond)
	mustClick(t, tt, "Equalizer Preset")
	tt.Advance(100 * time.Millisecond)
	mustClick(t, tt, "Rock")
	tt.Advance(100 * time.Millisecond)
	if !st.CurrentTrackHasCustomEq.Peek() || !st.TrackHasCustomEqualizer("eqTrack1") {
		t.Fatal("per-song EQ save failed")
	}
	mustClick(t, tt, "Reset to Global")
	tt.Advance(80 * time.Millisecond)
	if st.CurrentTrackHasCustomEq.Peek() {
		t.Fatal("Reset to Global failed")
	}

	tt.Scroll(ui.Point{X: 600, Y: 400}, 0, 420)
	tt.Advance(80 * time.Millisecond)
	mustClick(t, tt, "Loudness Normalization")
	tt.Advance(100 * time.Millisecond)
	tt.Scroll(ui.Point{X: 600, Y: 400}, 0, 200)
	tt.Advance(80 * time.Millisecond)
	mustClick(t, tt, "Quiet (-16)")
	tt.Advance(80 * time.Millisecond)
	if !st.LoudnessNormalization.Peek() || st.LoudnessTargetLUFS.Peek() != -16.0 {
		t.Fatal("Loudness controls failed")
	}

	st.Navigate(domain.Route{Kind: domain.RouteHome, Title: "Home"})
	tt.Advance(100 * time.Millisecond)
	mustClick(t, tt, "Equalizer")
	tt.Advance(120 * time.Millisecond)
	mustClick(t, tt, "Dynamic")
	tt.Advance(100 * time.Millisecond)
	if pad := mustFind(t, tt, "Equalizer Tone Pad"); pad.W <= 0 || pad.H <= 0 || pad.W-pad.H > 1 || pad.H-pad.W > 1 {
		t.Fatalf("dialog Tone Pad not square: %.1fx%.1f", pad.W, pad.H)
	}
	if !st.EqualizerDialogOpen.Peek() || tt.HasText("Loudness Normalization") || tt.HasText("Balance") {
		t.Fatal("EqualizerDialog contents invalid")
	}
	mustClick(t, tt, "Close Equalizer")
	tt.Advance(120 * time.Millisecond)
	if st.EqualizerDialogOpen.Peek() {
		t.Fatal("EqualizerDialog stayed open")
	}
	checkHygiene(t, tt)
}
