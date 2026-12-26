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

type testAuthSecrets struct {
	items map[string][]byte
}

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

func (s *testAuthSecrets) Delete(key string) error {
	delete(s.items, key)
	return nil
}

func newFixtureStore(t *testing.T) *state.Store {
	t.Helper()
	lib := storage.NewStore(filepath.Join(t.TempDir(), "library.json"))
	t.Cleanup(lib.Close)
	track1 := domain.Track{
		ID:          "dQw4w9WgXcQ",
		Title:       "Midnight Drive",
		Artists:     []domain.ArtistRef{{ID: "UC1", Name: "Neon Pulse"}},
		Album:       &domain.AlbumRef{ID: "MPRE1", Name: "After Hours"},
		DurationSec: 215,
	}
	track2 := domain.Track{
		ID:          "abc12345678",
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
	st := state.NewStore(nil, nil, nil, lib, snap)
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

func TestAppNavigationInspectorAndThemes(t *testing.T) {
	st := newFixtureStore(t)
	tt := ui.NewTester(appui.AppView(st), 1220, 780)
	tt.SetDark(false)
	tt.Advance(32 * time.Millisecond)

	if !tt.HasText("Home") || !tt.HasText("Quick Picks") || !tt.HasText("Midnight Drive") {
		t.Fatalf("home view missing expected text, got: %q", tt.Texts())
	}

	// Dark mode switch should render without errors or untracked reads.
	tt.SetDark(true)
	tt.Advance(32 * time.Millisecond)

	// Navigate to Search and type a query.
	if err := tt.Click("Search"); err != nil {
		t.Fatalf("click Search: %v", err)
	}
	tt.Advance(32 * time.Millisecond)
	if !tt.HasText("Recent Searches") {
		t.Fatalf("expected recent searches, got: %q", tt.Texts())
	}
	if err := tt.Click("Search YouTube Music"); err != nil {
		t.Fatalf("focus search field: %v", err)
	}
	tt.Type("miles davis")
	if st.SearchQuery.Peek() != "miles davis" {
		t.Fatalf("search query = %q, want %q", st.SearchQuery.Peek(), "miles davis")
	}

	// Navigate to Favorites, toggle heart off, then verify empty state appears.
	if err := tt.Click("Favorites"); err != nil {
		t.Fatalf("click Favorites: %v", err)
	}
	tt.Advance(32 * time.Millisecond)
	if !tt.HasText("Midnight Drive") {
		t.Fatalf("expected favorite track, got: %q", tt.Texts())
	}
	if err := tt.Click("Remove Favorite Midnight Drive"); err != nil {
		t.Fatalf("click Remove Favorite: %v", err)
	}
	tt.Advance(32 * time.Millisecond)
	if len(st.Favorites.Peek()) != 0 || !tt.HasText("No Favorites Yet") {
		t.Fatalf("expected empty favorites state, count=%d texts=%q", len(st.Favorites.Peek()), tt.Texts())
	}

	// Navigate to Recently Played and YouTube Music Library sections (Albums signed out).
	if err := tt.Click("Recently Played"); err != nil {
		t.Fatalf("click Recently Played: %v", err)
	}
	tt.Advance(32 * time.Millisecond)
	if !tt.HasText("Quiet Rain") {
		t.Fatalf("expected recent track Quiet Rain, got: %q", tt.Texts())
	}
	if err := tt.Click("Albums"); err != nil {
		t.Fatalf("click Albums: %v", err)
	}
	tt.Advance(32 * time.Millisecond)
	if !tt.HasText("Sign In for Albums") {
		t.Fatalf("expected sign-in prompt for Albums when signed out, got: %q", tt.Texts())
	}

	// Open Inspector on Up Next, then switch to Lyrics.
	if err := tt.Click("Up Next"); err != nil {
		t.Fatalf("click Up Next: %v", err)
	}
	tt.Advance(32 * time.Millisecond)
	if !st.InspectorOpen.Peek() || !tt.HasText("Playing Next") {
		t.Fatalf("expected inspector queue open, texts=%q", tt.Texts())
	}
	if err := tt.Click("Lyrics"); err != nil {
		t.Fatalf("click Lyrics tab: %v", err)
	}
	tt.Advance(32 * time.Millisecond)
	if !tt.HasText("First line under city lights") {
		t.Fatalf("expected synced lyrics, texts=%q", tt.Texts())
	}

	// Let view/dialog/inspector transitions settle fully before checking tracking hygiene.
	tt.Advance(320 * time.Millisecond)

	if u := tt.Untracked(); len(u) > 0 {
		t.Errorf("untracked signal reads: %v", u)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Errorf("static effects: %v", se)
	}
}

func TestAppCompactWidthAutoCollapsesSidebar(t *testing.T) {
	st := newFixtureStore(t)
	tt := ui.NewTester(appui.AppView(st), 740, 540)
	tt.Advance(32 * time.Millisecond)

	if !tt.HasText("Quick Picks") {
		t.Fatalf("compact view missing content, texts=%q", tt.Texts())
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Errorf("untracked signal reads in compact view: %v", u)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Errorf("static effects in compact view: %v", se)
	}
}

func TestSpacebarInTextInputsAndMenuAccelerator(t *testing.T) {
	st := newFixtureStore(t)
	menu := appui.BuildMenu(st)
	var walk func(items []*mygo.MenuItem)
	walk = func(items []*mygo.MenuItem) {
		for _, it := range items {
			if it == nil {
				continue
			}
			if it.Accelerator == "Space" {
				t.Errorf("menu item %q must not capture bare Space accelerator", it.Label)
			}
			if len(it.Submenu) > 0 {
				walk(it.Submenu)
			}
		}
	}
	walk(menu.Items())

	tt := ui.NewTester(appui.AppView(st), 1220, 780)
	tt.Advance(32 * time.Millisecond)

	// Spacebar inside Search field.
	if err := tt.Click("Search"); err != nil {
		t.Fatalf("click Search: %v", err)
	}
	tt.Advance(32 * time.Millisecond)
	if err := tt.Click("Search YouTube Music"); err != nil {
		t.Fatalf("focus Search field: %v", err)
	}
	tt.Type("hello")
	tt.Key(0, ui.KeySpace) // must not be swallowed by shortcut while input is focused
	tt.Type(" ")
	tt.Type("world")
	if got := st.SearchQuery.Peek(); got != "hello world" {
		t.Fatalf("SearchQuery = %q, want %q", got, "hello world")
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Errorf("untracked signal reads: %v", u)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Errorf("static effects: %v", se)
	}
}

func TestDetailBrowseAndSidebarCollapse(t *testing.T) {
	st := newFixtureStore(t)
	tt := ui.NewTester(appui.AppView(st), 1220, 780)
	tt.Advance(32 * time.Millisecond)

	// Opening an album must not highlight any sidebar item.
	if err := tt.Click("After Hours"); err != nil {
		t.Fatalf("click After Hours album: %v", err)
	}
	tt.Advance(32 * time.Millisecond)
	if got := st.Route.Peek().Kind; got != domain.RouteAlbum {
		t.Fatalf("Route.Kind = %v, want RouteAlbum", got)
	}
	if got := st.SidebarID.Peek(); got != "" {
		t.Fatalf("SidebarID on album = %q, want empty", got)
	}

	// Open an artist with a "See All" Songs section and click "See All Songs".
	st.Navigate(domain.Route{Kind: domain.RouteArtist, ID: "UC1", Title: "Neon Pulse"})
	st.ArtistData.Set(&domain.ArtistDetail{
		ID:   "UC1",
		Name: "Neon Pulse",
		Sections: []domain.Section{
			{
				Title: "Songs",
				More:  &domain.BrowseLink{ID: "VL_SONGS", Params: "songs-params"},
				Items: []domain.ShelfItem{
					{Kind: domain.KindSong, ID: "s1", Title: "Track One"},
				},
			},
		},
	})
	tt.Advance(32 * time.Millisecond)
	if got := st.SidebarID.Peek(); got != "" {
		t.Fatalf("SidebarID on artist = %q, want empty", got)
	}
	if err := tt.Click("See All Songs"); err != nil {
		t.Fatalf("click See All Songs: %v", err)
	}
	tt.Advance(32 * time.Millisecond)
	if got := st.Route.Peek().Kind; got != domain.RouteBrowse {
		t.Fatalf("after See All Route.Kind = %v, want RouteBrowse", got)
	}
	if got := st.SidebarID.Peek(); got != "" {
		t.Fatalf("after See All SidebarID = %q, want empty", got)
	}

	// Going back returns to the artist page with no sidebar highlight.
	if err := tt.Click("Back"); err != nil {
		t.Fatalf("click Back: %v", err)
	}
	tt.Advance(32 * time.Millisecond)
	if got := st.Route.Peek().Kind; got != domain.RouteArtist {
		t.Fatalf("after Back Route.Kind = %v, want RouteArtist", got)
	}
	if got := st.SidebarID.Peek(); got != "" {
		t.Fatalf("after Back SidebarID = %q, want empty", got)
	}

	// Toggle sidebar collapse and expand cleanly across animation frames.
	if err := tt.Click("Toggle Sidebar"); err != nil {
		t.Fatalf("click Toggle Sidebar (collapse): %v", err)
	}
	tt.Advance(100 * time.Millisecond)
	if !st.SidebarCollapsed.Peek() {
		t.Fatalf("expected SidebarCollapsed = true after click")
	}
	tt.Advance(260 * time.Millisecond)

	if err := tt.Click("Toggle Sidebar"); err != nil {
		t.Fatalf("click Toggle Sidebar (expand): %v", err)
	}
	tt.Advance(360 * time.Millisecond)
	if st.SidebarCollapsed.Peek() {
		t.Fatalf("expected SidebarCollapsed = false after second click")
	}

	// Toggle right inspector open, resize mid-open/settled, and close cleanly across animation frames.
	if err := tt.Click("Up Next"); err != nil {
		t.Fatalf("click Up Next (open inspector): %v", err)
	}
	tt.Frame()
	if !st.InspectorOpen.Peek() {
		t.Fatalf("expected InspectorOpen = true after click")
	}
	tt.Advance(64 * time.Millisecond)
	tt.Resize(1360, 820)
	tt.Frame()
	tt.Advance(300 * time.Millisecond)
	if !tt.HasText("Playing Next") {
		t.Fatalf("expected right inspector content after open + resize, texts=%q", tt.Texts())
	}
	for _, lbl := range []string{"Toggle Sidebar", "Back", "Quick Search"} {
		if _, ok := tt.Find(lbl); !ok {
			t.Fatalf("expected TopBar button %q while inspector is open", lbl)
		}
	}
	tt.Resize(1220, 780)
	tt.Frame()

	st.ToggleInspectorTab(0)
	tt.Frame()
	tt.Advance(64 * time.Millisecond)
	tt.Advance(300 * time.Millisecond)
	if st.InspectorOpen.Peek() {
		t.Fatalf("expected InspectorOpen = false after toggle")
	}
	if err := tt.Click("Quick Search"); err != nil {
		t.Fatalf("click Quick Search after inspector closed: %v", err)
	}
	tt.Frame()
	if got := st.Route.Peek().Kind; got != domain.RouteSearch {
		t.Fatalf("after Quick Search Route.Kind = %v, want RouteSearch", got)
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Errorf("untracked signal reads: %v", u)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Errorf("static effects: %v", se)
	}
}

func TestBrowseAndDetailLoadingTransitionAndLoadMore(t *testing.T) {
	st := newFixtureStore(t)
	tt := ui.NewTester(appui.AppView(st), 1220, 780)
	tt.Advance(32 * time.Millisecond)

	// Simulate Charts loading: chips and sections must be hidden while LoadingView shows.
	st.BrowseData.Set(domain.BrowseData{Title: "Charts"})
	st.BrowseHasMore.Set(false)
	st.BrowseLoading.Set(true)
	st.Navigate(domain.Route{Kind: domain.RouteCharts, Title: "Charts"})
	tt.Frame()
	if !tt.HasText("Loading from YouTube Music…") {
		t.Fatalf("expected browse LoadingView while loading, texts=%q", tt.Texts())
	}
	if tt.HasText("Quick Picks") {
		t.Fatalf("stale Quick Picks remained visible while loading Charts")
	}

	// Finish loading with chips, sections, and Load More enabled; content enters cleanly.
	st.BrowseData.Set(domain.BrowseData{
		Title: "Charts",
		Chips: []domain.BrowseLink{{Title: "Global", Params: "global"}},
		Sections: []domain.Section{
			{Title: "Top Songs", Items: []domain.ShelfItem{{Kind: domain.KindSong, ID: "c1", Title: "Chart Hit"}}},
		},
	})
	st.BrowseHasMore.Set(true)
	st.BrowseLoading.Set(false)
	tt.Frame()
	tt.Advance(300 * time.Millisecond)
	if !tt.HasText("Global") || !tt.HasText("Top Songs") || !tt.HasText("Chart Hit") || !tt.HasText("Load More") {
		t.Fatalf("expected loaded Charts content and Load More button, texts=%q", tt.Texts())
	}

	// Simulate BrowseLoadingMore state.
	st.BrowseLoadingMore.Set(true)
	tt.Frame()
	if !tt.HasText("Loading more…") {
		t.Fatalf("expected Loading more… indicator, texts=%q", tt.Texts())
	}
	st.BrowseLoadingMore.Set(false)

	// Detail loading -> loaded animation path.
	st.DetailLoading.Set(true)
	st.Navigate(domain.Route{Kind: domain.RouteAlbum, ID: "MPRE2", Title: "Night Album"})
	tt.Frame()
	if !tt.HasText("Loading…") {
		t.Fatalf("expected detail LoadingView while loading, texts=%q", tt.Texts())
	}
	st.AlbumData.Set(&domain.AlbumDetail{ID: "MPRE2", Title: "Night Album"})
	st.DetailLoading.Set(false)
	tt.Frame()
	tt.Advance(300 * time.Millisecond)
	if !tt.HasText("Night Album") {
		t.Fatalf("expected loaded album detail content, texts=%q", tt.Texts())
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Errorf("untracked signal reads: %v", u)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Errorf("static effects: %v", se)
	}
}

func TestPlayerBarLayoutAndSearchSuggestionsClear(t *testing.T) {
	st := newFixtureStore(t)
	barTrack := domain.Track{
		ID:          "bar-anthem-1",
		Title:       "Player Dock Anthem",
		Artists:     []domain.ArtistRef{{ID: "UC9", Name: "Dock Artist"}},
		Album:       &domain.AlbumRef{ID: "MPRE_BAR", Name: "Dock Album"},
		DurationSec: 215,
	}
	st.CurrentTrack.Set(&barTrack)
	tt := ui.NewTester(appui.AppView(st), 1220, 780)
	tt.Advance(32 * time.Millisecond)

	// PlayerBar layout: controls on the left, artwork + details + More Options above progress bar in middle, Like + Lyrics + Up Next + Volume on the right.
	playRect, ok := tt.Find("Play")
	if !ok {
		t.Fatal("missing Play button in PlayerBar")
	}
	var titleRect ui.Rect
	foundTitle := false
	for _, a := range tt.AccessAll() {
		if a.Name == "Player Dock Anthem" && a.Bounds.Y >= 600 {
			titleRect = a.Bounds
			foundTitle = true
			break
		}
	}
	if !foundTitle {
		t.Fatal("missing Player Dock Anthem title in PlayerBar")
	}
	moreRect, ok := tt.Find("More Options")
	if !ok {
		t.Fatal("missing More Options button in PlayerBar")
	}
	progRect, ok := tt.Find("Playback Position")
	if !ok {
		t.Fatal("missing Playback Position meter in PlayerBar")
	}
	likeLabel := "Add to Favorites"
	likeRect, ok := tt.Find(likeLabel)
	if !ok {
		likeLabel = "Remove from Favorites"
		likeRect, ok = tt.Find(likeLabel)
		if !ok {
			t.Fatal("expected Favorites toggle in PlayerBar")
		}
	}
	lyricsRect, ok := tt.Find("Lyrics")
	if !ok {
		t.Fatal("missing Lyrics button in PlayerBar")
	}
	volRect, ok := tt.Find("Volume")
	if !ok {
		t.Fatal("missing Volume meter in PlayerBar")
	}
	if !(playRect.X < progRect.X && progRect.X < volRect.X) {
		t.Fatalf("expected Play.X < Progress.X < Volume.X; got play=%.1f prog=%.1f vol=%.1f", playRect.X, progRect.X, volRect.X)
	}
	if !(progRect.Y >= titleRect.Y+titleRect.H && progRect.X < titleRect.X) {
		t.Fatalf("expected progress bar underneath cover and details (prog.Y >= title.Bottom && prog.X < title.X); got prog=%+v title=%+v", progRect, titleRect)
	}
	if !(titleRect.X < moreRect.X && moreRect.X+moreRect.W <= progRect.X+progRect.W+1 && moreRect.Y+moreRect.H <= progRect.Y+1) {
		t.Fatalf("expected More Options on right side of song details above progress bar; got title=%+v more=%+v prog=%+v", titleRect, moreRect, progRect)
	}
	if !(progRect.X+progRect.W < likeRect.X && likeRect.X < lyricsRect.X && lyricsRect.X < volRect.X) {
		t.Fatalf("expected Like in right control cluster (prog.Right < like.X < lyrics.X < vol.X); got prog=%+v like=%+v lyrics=%+v vol=%+v", progRect, likeRect, lyricsRect, volRect)
	}
	if err := tt.Click(likeLabel); err != nil {
		t.Fatalf("click %s: %v", likeLabel, err)
	}
	tt.Advance(32 * time.Millisecond)
	if !st.IsFavoritePeek(barTrack.ID) {
		t.Fatalf("expected clicking %s to favorite %s", likeLabel, barTrack.ID)
	}

	// Open TrackRow "More Actions" in-window styled menu and dismiss with Escape.
	if err := tt.Click("More Actions"); err != nil {
		t.Fatalf("click More Actions: %v", err)
	}
	tt.Advance(220 * time.Millisecond)
	if !tt.HasText("Play Next") || !tt.HasText("Add to Queue") {
		t.Fatalf("expected in-window TrackRow menu items, texts=%q", tt.Texts())
	}
	tt.Key(0, ui.KeyEscape)
	tt.Advance(32 * time.Millisecond)

	// Open PlayerBar "More Options" menu above the dock and navigate to artist.
	if err := tt.Click("More Options"); err != nil {
		t.Fatalf("click More Options: %v", err)
	}
	tt.Advance(220 * time.Millisecond)
	for _, want := range []string{"Start Radio", "Go to Album", "Go to Artist", "Copy YouTube Music Link"} {
		if !tt.HasText(want) {
			t.Fatalf("expected More Options menu item %q, texts=%q", want, tt.Texts())
		}
	}
	itemRect, ok := tt.Find("Start Radio")
	if !ok {
		t.Fatal("missing Start Radio item bounds")
	}
	if itemRect.Y >= moreRect.Y {
		t.Fatalf("expected More Options menu above button (item.Y < more.Y); got item=%+v more=%+v", itemRect, moreRect)
	}
	if err := tt.Click("Go to Artist"); err != nil {
		t.Fatalf("click Go to Artist: %v", err)
	}
	tt.Advance(32 * time.Millisecond)
	if got := st.Route.Peek(); got.Kind != domain.RouteArtist || got.ID != "UC9" {
		t.Fatalf("after Go to Artist route = %+v, want RouteArtist UC9", got)
	}
	if tt.HasText("Start Radio") {
		t.Fatal("expected More Options menu dismissed after selecting item")
	}

	// Navigate to Search and verify title & input sit on the same row with input on the right.
	if err := tt.Click("Search"); err != nil {
		t.Fatalf("click Search: %v", err)
	}
	tt.Advance(320 * time.Millisecond)
	titleRect, ok = tt.Find("Search")
	if !ok {
		t.Fatalf("missing Search title, texts=%q", tt.Texts())
	}
	inputRect, ok := tt.Find("Search YouTube Music")
	if !ok {
		t.Fatalf("missing Search YouTube Music input, texts=%q", tt.Texts())
	}
	// Note: "Search" matches the sidebar button or heading; inspect the Search input lies right of heading if heading found.
	if titleRect.X < 250 {
		// Find the Search heading text node via all nodes by using a narrower check on Search input vs right edge.
		if inputRect.X+inputRect.W < 900 {
			t.Fatalf("expected Search input aligned to the right side of header row, got inputRect=%+v", inputRect)
		}
	} else {
		if inputRect.X <= titleRect.X {
			t.Fatalf("expected inputRect.X > titleRect.X, got input=%+v title=%+v", inputRect, titleRect)
		}
		if inputRect.Y+inputRect.H <= titleRect.Y || titleRect.Y+titleRect.H <= inputRect.Y {
			t.Fatalf("expected input and Search title to overlap vertically, got input=%+v title=%+v", inputRect, titleRect)
		}
	}

	// Focus input, type "ambient", verify matching recent suggestion dropdown appears.
	if err := tt.Click("Search YouTube Music"); err != nil {
		t.Fatalf("focus Search input: %v", err)
	}
	tt.Type("ambient")
	tt.Advance(32 * time.Millisecond)
	if _, ok := tt.Find("Search Suggestions"); !ok {
		t.Fatalf("expected Search Suggestions popover visible, texts=%q", tt.Texts())
	}
	if !tt.HasText("ambient synth") {
		t.Fatalf("expected matching recent suggestion ambient synth, texts=%q", tt.Texts())
	}

	// Provide live suggestions and verify Down + Enter submits the highlighted suggestion.
	st.SearchSuggestions.Set([]string{"ambient beats", "ambient piano"})
	tt.Advance(32 * time.Millisecond)
	if !tt.HasText("ambient beats") || !tt.HasText("ambient piano") {
		t.Fatalf("expected live suggestions visible, texts=%q", tt.Texts())
	}
	tt.Key(0, ui.KeyDown)
	tt.Advance(16 * time.Millisecond)
	tt.Key(0, ui.KeyEnter)
	tt.Advance(32 * time.Millisecond)
	if got := st.SearchSubmitted.Peek(); got != "ambient beats" {
		t.Fatalf("SearchSubmitted = %q, want %q", got, "ambient beats")
	}
	if _, ok := tt.Find("Search Suggestions"); ok {
		t.Fatal("expected Search Suggestions dismissed after submitting")
	}

	// Populate results and click Clear -> clears query, results, suggestions, and restores Recent Searches.
	st.SearchResults.Set([]domain.Section{
		{Title: "Songs", Items: []domain.ShelfItem{{Kind: domain.KindSong, ID: "s1", Title: "Result Track"}}},
	})
	st.SearchSuggestions.Set([]string{"ambient beats"})
	tt.Advance(32 * time.Millisecond)
	if err := tt.Click("Clear"); err != nil {
		t.Fatalf("click Clear: %v", err)
	}
	tt.Advance(32 * time.Millisecond)
	if st.SearchQuery.Peek() != "" || st.SearchSubmitted.Peek() != "" || len(st.SearchResults.Peek()) != 0 || len(st.SearchSuggestions.Peek()) != 0 {
		t.Fatalf("expected search fully cleared after Clear button, query=%q submitted=%q results=%d suggestions=%d",
			st.SearchQuery.Peek(), st.SearchSubmitted.Peek(), len(st.SearchResults.Peek()), len(st.SearchSuggestions.Peek()))
	}
	if !tt.HasText("Recent Searches") {
		t.Fatalf("expected Recent Searches restored after Clear, texts=%q", tt.Texts())
	}

	// Typing and backspacing to empty also clears SearchResults.
	if err := tt.Click("Search YouTube Music"); err != nil {
		t.Fatalf("re-focus Search input: %v", err)
	}
	tt.Type("a")
	st.SearchResults.Set([]domain.Section{
		{Title: "Songs", Items: []domain.ShelfItem{{Kind: domain.KindSong, ID: "s2", Title: "Temp Track"}}},
	})
	tt.Advance(16 * time.Millisecond)
	tt.Key(0, ui.KeyBackspace)
	tt.Advance(32 * time.Millisecond)
	if st.SearchQuery.Peek() != "" || len(st.SearchResults.Peek()) != 0 {
		t.Fatalf("expected backspacing to empty to clear results, query=%q results=%d", st.SearchQuery.Peek(), len(st.SearchResults.Peek()))
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Errorf("untracked signal reads: %v", u)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Errorf("static effects: %v", se)
	}
}

func TestAuthDialogSignInAndSignOutFlow(t *testing.T) {
	st := newFixtureStore(t)
	authStore := auth.NewStore(filepath.Join(t.TempDir(), "session.enc"), &testAuthSecrets{})
	st.SetAuthStore(authStore)

	profile := domain.BrowserProfile{
		ID:               "firefox-default",
		Browser:          "firefox",
		Profile:          "default-release",
		FilePath:         "firefox-default",
		IsDefaultProfile: true,
		Label:            "Firefox · default-release",
	}
	st.SetBrowserReaders(
		func(context.Context) []domain.BrowserProfile { return []domain.BrowserProfile{profile} },
		func(context.Context, string) (string, string, error) {
			return "SAPISID=ui-sap; SID=ui-sid", profile.Label, nil
		},
	)
	st.SetWebViewLoginFunc(func(_ *mygo.Window, _ func(string), _ func(auth.WebViewLoginResult, error)) func() {
		return func() {}
	})

	tt := ui.NewTester(appui.AppView(st), 1220, 780)
	tt.Advance(32 * time.Millisecond)

	if err := tt.Click("Account"); err != nil {
		t.Fatalf("click Account: %v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for !tt.HasText(profile.Label) && time.Now().Before(deadline) {
		tt.Advance(25 * time.Millisecond)
		time.Sleep(10 * time.Millisecond)
	}

	for _, want := range []string{
		"Sign in to YouTube Music",
		"Sign In",
		"Import from Desktop Browser",
		profile.Label,
		"Cookies are encrypted with AES-256-GCM using your OS credential store.",
	} {
		if !tt.HasText(want) {
			t.Fatalf("expected %q in signed-out AuthDialog, texts=%q", want, tt.Texts())
		}
	}

	if err := tt.Click(profile.Label); err != nil {
		t.Fatalf("click browser profile %q: %v", profile.Label, err)
	}
	deadline = time.Now().Add(2 * time.Second)
	for !st.IsSignedInPeek() && time.Now().Before(deadline) {
		tt.Advance(25 * time.Millisecond)
		time.Sleep(10 * time.Millisecond)
	}
	tt.Advance(250 * time.Millisecond)
	if !st.IsSignedInPeek() {
		t.Fatalf("expected signed-in state after importing profile, err=%q", st.AuthErr.Peek())
	}
	if st.AuthDialog.Peek() {
		t.Fatal("expected AuthDialog closed after successful sign-in")
	}

	// Re-open Account dialog and verify signed-in state + Sign Out.
	if err := tt.Click("Account"); err != nil {
		t.Fatalf("re-click Account: %v", err)
	}
	tt.Advance(250 * time.Millisecond)
	for _, want := range []string{"YouTube Music Account", "Connected via Firefox · default-release · Saved securely", "Sign Out"} {
		if !tt.HasText(want) {
			t.Fatalf("expected %q in signed-in AuthDialog, texts=%q", want, tt.Texts())
		}
	}
	if err := tt.Click("Sign Out"); err != nil {
		t.Fatalf("click Sign Out: %v", err)
	}
	tt.Advance(250 * time.Millisecond)
	if st.IsSignedInPeek() {
		t.Fatal("expected signed-out state after clicking Sign Out")
	}
	if !tt.HasText("Sign in to YouTube Music") {
		t.Fatalf("expected signed-out AuthDialog after Sign Out, texts=%q", tt.Texts())
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Errorf("untracked signal reads: %v", u)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Errorf("static effects: %v", se)
	}
}
func TestShuffleQueueInInspectorPreservesUnplayedSongs(t *testing.T) {
	dir := t.TempDir()

	lib := storage.NewStore(filepath.Join(dir, "library.json"))
	t.Cleanup(lib.Close)
	snap := domain.LibrarySnapshot{Volume: 0.75}
	eng := player.NewEngine(nil, nil, snap)
	st := state.NewStore(nil, eng, nil, lib, snap)
	t.Cleanup(eng.Close)

	tt := ui.NewTester(appui.AppView(st), 1220, 780)
	tt.Advance(32 * time.Millisecond)

	tracks := []domain.Track{
		{ID: "q1", Title: "Queue Song One"},
		{ID: "q2", Title: "Queue Song Two"},
		{ID: "q3", Title: "Queue Song Three"},
		{ID: "q4", Title: "Queue Song Four"},
		{ID: "q5", Title: "Queue Song Five"},
	}
	eng.PlayTracks(tracks, 0, false)
	tt.Advance(32 * time.Millisecond)

	if err := tt.Click("Up Next"); err != nil {
		t.Fatalf("click Up Next: %v", err)
	}
	tt.Advance(320 * time.Millisecond)
	if err := tt.Click("Shuffle"); err != nil {
		t.Fatalf("click Shuffle: %v", err)
	}
	tt.Advance(32 * time.Millisecond)
	if !st.Shuffle.Peek() {
		t.Fatal("expected Shuffle enabled")
	}

	q := st.Queue.Peek()
	if len(q) != len(tracks) {
		t.Fatalf("queue len = %d, want %d", len(q), len(tracks))
	}
	for _, tr := range q[1:] {
		if !tt.HasText(tr.Title) {
			t.Fatalf("expected unplayed track %q visible in Playing Next UI, texts=%q", tr.Title, tt.Texts())
		}
	}

	visited := map[string]bool{q[0].ID: true}
	for step := 1; step < len(tracks); step++ {
		if err := tt.Click("Next Track"); err != nil {
			t.Fatalf("step %d click Next Track: %v", step, err)
		}
		tt.Advance(32 * time.Millisecond)
		curIdx := st.QueueIndex.Peek()
		curQ := st.Queue.Peek()
		if curIdx != step {
			t.Fatalf("step %d: QueueIndex = %d, want %d", step, curIdx, step)
		}
		curTrack := st.CurrentTrack.Peek()
		if curTrack == nil || visited[curTrack.ID] {
			t.Fatalf("step %d: duplicate or nil track %+v", step, curTrack)
		}
		visited[curTrack.ID] = true
		for _, rem := range curQ[curIdx+1:] {
			if !tt.HasText(rem.Title) {
				t.Fatalf("step %d: expected unplayed track %q visible in Playing Next UI, texts=%q", step, rem.Title, tt.Texts())
			}
		}
	}
	if len(visited) != len(tracks) {
		t.Fatalf("visited %d tracks, want %d", len(visited), len(tracks))
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Errorf("untracked signal reads: %v", u)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Errorf("static effects: %v", se)
	}
}

func TestAuthCloseBrowserUtilityAndHistorySyncUI(t *testing.T) {
	st := newFixtureStore(t)
	authStore := auth.NewStore(filepath.Join(t.TempDir(), "session.enc"), &testAuthSecrets{})
	st.SetAuthStore(authStore)

	profile := domain.BrowserProfile{
		ID:               `C:\chrome\Default\Network\Cookies`,
		Browser:          "chrome",
		Profile:          "Default",
		FilePath:         `C:\chrome\Default\Network\Cookies`,
		IsDefaultProfile: true,
		Label:            "Google Chrome · Default",
	}

	closed := false
	st.SetCloseBrowserFunc(func(_ context.Context, browser, _ string) error {
		if browser != "chrome" {
			return fmt.Errorf("unexpected browser %s", browser)
		}
		closed = true
		return nil
	})
	st.SetBrowserReaders(
		func(context.Context) []domain.BrowserProfile { return []domain.BrowserProfile{profile} },
		func(context.Context, string) (string, string, error) {
			if !closed {
				return "", profile.Label, fmt.Errorf("Google Chrome · Default's cookie database is currently locked. Close Google Chrome · Default completely and try again.")
			}
			return "SAPISID=ui-sap; SID=ui-sid", profile.Label, nil
		},
	)
	st.SetHistoryFetcher(func(context.Context) (ytmusic.HistoryPage, error) {
		return ytmusic.HistoryPage{
			Tracks: []domain.Track{
				{ID: "remote-1", Title: "Remote Synced Anthem"},
			},
		}, nil
	})

	tt := ui.NewTester(appui.AppView(st), 1220, 780)
	tt.Advance(32 * time.Millisecond)

	if err := tt.Click("Account"); err != nil {
		t.Fatalf("click Account: %v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for !tt.HasText(profile.Label) && time.Now().Before(deadline) {
		tt.Advance(25 * time.Millisecond)
		time.Sleep(10 * time.Millisecond)
	}
	if !tt.HasText("Close browser processes before importing") {
		t.Fatalf("expected close-browser toggle label, texts=%q", tt.Texts())
	}

	// Clicking locked Chrome profile shows "Close Google Chrome & Retry".
	if err := tt.Click(profile.Label); err != nil {
		t.Fatalf("click chrome profile: %v", err)
	}
	deadline = time.Now().Add(2 * time.Second)
	for !tt.HasText("Close Google Chrome & Retry") && time.Now().Before(deadline) {
		tt.Advance(25 * time.Millisecond)
		time.Sleep(10 * time.Millisecond)
	}
	if !tt.HasText("Close Google Chrome & Retry") {
		t.Fatalf("expected Close Google Chrome & Retry button, texts=%q", tt.Texts())
	}

	if err := tt.Click("Close Google Chrome & Retry"); err != nil {
		t.Fatalf("click Close Google Chrome & Retry: %v", err)
	}
	deadline = time.Now().Add(2 * time.Second)
	for (!st.IsSignedInPeek() || st.HistorySyncedAt.Peek() == 0) && time.Now().Before(deadline) {
		tt.Advance(25 * time.Millisecond)
		time.Sleep(10 * time.Millisecond)
	}
	if !closed || !st.IsSignedInPeek() {
		t.Fatalf("expected browser closed and signed in; closed=%v signedIn=%v err=%q", closed, st.IsSignedInPeek(), st.AuthErr.Peek())
	}

	// Navigate to Recently Played and verify Sync History control + synced track appear.
	if err := tt.Click("Recently Played"); err != nil {
		t.Fatalf("click Recently Played: %v", err)
	}
	tt.Advance(320 * time.Millisecond)
	for _, want := range []string{"Sync History", "Remote Synced Anthem"} {
		if !tt.HasText(want) {
			t.Fatalf("expected %q in Recently Played view, texts=%q", want, tt.Texts())
		}
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Errorf("untracked signal reads: %v", u)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Errorf("static effects: %v", se)
	}
}

func TestSidebarPlaylistsAndDialogs(t *testing.T) {
	st := newFixtureStore(t)
	st.Account.Set(&domain.AccountInfo{Name: "Alice", Source: "WebView"})
	st.UserPlaylists.Set([]domain.PlaylistSummary{
		{ID: "VLLM", PlaylistID: "LM", Title: "Liked Music", IsSystem: true},
		{ID: "VLPL_OWN", PlaylistID: "PL_OWN", Title: "My Mix", Author: "Alice", Editable: true},
		{ID: "VLPL_OTHER", PlaylistID: "PL_OTHER", Title: "Other Mix", Author: "Bob", Editable: false},
	})

	tt := ui.NewTester(appui.AppView(st), 1220, 780)
	tt.Advance(32 * time.Millisecond)

	// Sidebar shows Favorites (Liked Music) and synced playlists, without duplicating "Liked Music".
	for _, want := range []string{"Favorites", "Playlists", "My Mix", "Other Mix"} {
		if !tt.HasText(want) {
			t.Fatalf("expected %q in sidebar, texts=%q", want, tt.Texts())
		}
	}
	if tt.HasText("Liked Music") {
		t.Fatalf("expected LM/Liked Music excluded from sidebar to avoid duplicating Favorites, texts=%q", tt.Texts())
	}

	// Click "My Mix" in sidebar -> navigates to RoutePlaylist and highlights pl:PL_OWN.
	if err := tt.Click("My Mix"); err != nil {
		t.Fatalf("click My Mix: %v", err)
	}
	tt.Advance(32 * time.Millisecond)
	if got := st.Route.Peek(); got.Kind != domain.RoutePlaylist || got.ID != "PL_OWN" {
		t.Fatalf("route after clicking My Mix = %+v, want RoutePlaylist PL_OWN", got)
	}
	if got := st.SidebarID.Peek(); got != state.SidebarPlaylistPrefix+"PL_OWN" {
		t.Fatalf("SidebarID = %q, want %q", got, state.SidebarPlaylistPrefix+"PL_OWN")
	}

	// Editable playlist renders Edit and Delete buttons + Edit dialog with 2-step delete confirm.
	st.PlaylistData.Set(&domain.PlaylistDetail{
		ID:          "VLPL_OWN",
		PlaylistID:  "PL_OWN",
		Title:       "My Mix",
		Author:      "Alice",
		Description: "Night songs",
		Editable:    true,
		Tracks: []domain.Track{
			{ID: "t1", Title: "Track One", SetVideoID: "S1"},
			{ID: "t2", Title: "Track Two", SetVideoID: "S2"},
		},
	})
	tt.Advance(320 * time.Millisecond)
	if !tt.HasText("Edit") || !tt.HasText("Delete") {
		t.Fatalf("expected Edit and Delete actions on editable playlist, texts=%q", tt.Texts())
	}
	if err := tt.Click("Edit"); err != nil {
		t.Fatalf("click Edit: %v", err)
	}
	tt.Advance(250 * time.Millisecond)
	if !st.PlaylistEditOpen.Peek() || !tt.HasText("Edit Playlist") {
		t.Fatalf("expected Edit Playlist dialog open, texts=%q", tt.Texts())
	}
	if err := tt.Click("Delete Playlist"); err != nil {
		t.Fatalf("click Delete Playlist: %v", err)
	}
	tt.Advance(32 * time.Millisecond)
	if !tt.HasText("Confirm Delete") || !tt.HasText("Keep") {
		t.Fatalf("expected 2-step Confirm Delete/Keep buttons, texts=%q", tt.Texts())
	}
	if err := tt.Click("Keep"); err != nil {
		t.Fatalf("click Keep: %v", err)
	}
	tt.Key(0, ui.KeyEscape)
	tt.Advance(250 * time.Millisecond)
	if st.PlaylistEditOpen.Peek() {
		t.Fatal("expected Edit Playlist dialog closed after Escape")
	}

	// Clicking New Playlist (+) opens create dialog and supports typing spaces.
	if err := tt.Click("New Playlist"); err != nil {
		t.Fatalf("click New Playlist: %v", err)
	}
	tt.Advance(250 * time.Millisecond)
	if !st.PlaylistCreateOpen.Peek() {
		t.Fatal("expected PlaylistCreateOpen = true")
	}
	if err := tt.Click("Playlist title"); err != nil {
		t.Fatalf("focus Playlist title input: %v", err)
	}
	tt.Type("Late Night")
	if got := st.PlaylistCreateTitle.Peek(); got != "Late Night" {
		t.Fatalf("PlaylistCreateTitle = %q, want %q", got, "Late Night")
	}
	// First Escape clears the non-empty Clearable input; second Escape closes the dialog.
	tt.Key(0, ui.KeyEscape)
	tt.Advance(32 * time.Millisecond)
	tt.Key(0, ui.KeyEscape)
	tt.Advance(250 * time.Millisecond)
	if st.PlaylistCreateOpen.Peek() {
		t.Fatal("expected PlaylistCreateOpen = false after closing dialog")
	}

	// Other user's playlist renders In Library & Add to Playlist; picker lists only editable playlists.
	st.Navigate(domain.Route{Kind: domain.RoutePlaylist, ID: "PL_OTHER", Title: "Other Mix"})
	st.PlaylistData.Set(&domain.PlaylistDetail{
		ID:         "VLPL_OTHER",
		PlaylistID: "PL_OTHER",
		Title:      "Other Mix",
		Author:     "Bob",
		Editable:   false,
		Tracks:     []domain.Track{{ID: "t3", Title: "Guest Track"}},
	})
	tt.Advance(320 * time.Millisecond)
	if !tt.HasText("In Library") || !tt.HasText("Add to Playlist") {
		t.Fatalf("expected In Library and Add to Playlist on other user's playlist, texts=%q", tt.Texts())
	}
	if err := tt.Click("Add to Playlist"); err != nil {
		t.Fatalf("click Add to Playlist: %v", err)
	}
	tt.Advance(250 * time.Millisecond)
	if !st.PlaylistPickerOpen.Peek() || !tt.HasText("Copy all songs from Other Mix") {
		t.Fatalf("expected PlaylistPickerDialog open for Other Mix, texts=%q", tt.Texts())
	}
	if !tt.HasText("Your Playlists") || !tt.HasText("Add") {
		t.Fatalf("expected editable playlists inside picker, texts=%q", tt.Texts())
	}
	tt.Key(0, ui.KeyEscape)
	tt.Advance(320 * time.Millisecond)

	if u := tt.Untracked(); len(u) > 0 {
		t.Errorf("untracked signal reads: %v", u)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Errorf("static effects: %v", se)
	}
}

func TestFullViewAndAmLyricsIntegration(t *testing.T) {
	st := newFixtureStore(t)
	tt := ui.NewTester(appui.AppView(st), 1220, 780)
	tt.SetDark(true)
	tt.Advance(32 * time.Millisecond)

	// Open Full View via PlayerBar button.
	if err := tt.Click("Full View"); err != nil {
		t.Fatalf("click Full View: %v", err)
	}
	tt.Advance(320 * time.Millisecond)
	if !st.FullViewOpen.Peek() {
		t.Fatal("expected FullViewOpen = true")
	}
	if !tt.HasText("First line under city lights") {
		t.Fatalf("expected am-lyrics lines in Full View, texts=%q", tt.Texts())
	}
	if !tt.DragRegionAt(ui.Point{X: 600, Y: 20}) {
		t.Fatal("expected an open area in the Full View title bar to drag the window")
	}
	closeButton, ok := tt.Find("Close Full View")
	if !ok {
		t.Fatal("missing Close Full View button")
	}
	if tt.DragRegionAt(closeButton.Center()) {
		t.Fatal("Close Full View button must not be part of the window drag region")
	}

	// Switch Full View right column to Up Next and back to Lyrics.
	if err := tt.Click("Full View Up Next"); err != nil {
		t.Fatalf("click Full View Up Next: %v", err)
	}
	tt.Advance(250 * time.Millisecond)
	if st.FullViewTab.Peek() != 1 || !tt.HasText("Playing Next") {
		t.Fatalf("expected Full View Up Next tab open, tab=%d texts=%q", st.FullViewTab.Peek(), tt.Texts())
	}
	if err := tt.Click("Full View Lyrics"); err != nil {
		t.Fatalf("click Full View Lyrics: %v", err)
	}
	tt.Advance(250 * time.Millisecond)
	if st.FullViewTab.Peek() != 0 || !tt.HasText("Second line fades into dawn") {
		t.Fatalf("expected Full View Lyrics tab restored, texts=%q", tt.Texts())
	}

	// Dismiss via Escape shortcut, reopen, then dismiss via Close Full View button.
	tt.Key(0, ui.KeyEscape)
	tt.Advance(250 * time.Millisecond)
	if st.FullViewOpen.Peek() {
		t.Fatal("expected Escape to close Full View")
	}
	if err := tt.Click("Open Full View"); err != nil {
		t.Fatalf("click Open Full View artwork: %v", err)
	}
	tt.Advance(250 * time.Millisecond)
	if !st.FullViewOpen.Peek() {
		t.Fatal("expected FullViewOpen = true after clicking artwork")
	}
	if err := tt.Click("Close Full View"); err != nil {
		t.Fatalf("click Close Full View: %v", err)
	}
	tt.Advance(250 * time.Millisecond)
	if st.FullViewOpen.Peek() {
		t.Fatal("expected Close Full View to close Full View")
	}

	// Repeatedly open/close Full View while advancing playback position across synced lyric lines.
	for i := range 3 {
		if err := tt.Click("Full View"); err != nil {
			t.Fatalf("cycle %d click Full View: %v", i, err)
		}
		st.PositionSec.Set(float64(i * 4))
		tt.Advance(250 * time.Millisecond)
		if !st.FullViewOpen.Peek() {
			t.Fatalf("cycle %d expected FullViewOpen = true", i)
		}
		tt.Key(0, ui.KeyEscape)
		tt.Advance(250 * time.Millisecond)
		if st.FullViewOpen.Peek() {
			t.Fatalf("cycle %d expected FullViewOpen = false", i)
		}
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Errorf("untracked signal reads: %v", u)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Errorf("static effects: %v", se)
	}
}

func TestSettingsPageCategoriesAndSpotifyView(t *testing.T) {
	st := newFixtureStore(t)
	integStore := integrations.NewStore(filepath.Join(t.TempDir(), "integrations.enc"), &testAuthSecrets{})
	st.SetIntegrationsStore(integStore)
	st.RestoreIntegrations()
	defer st.CloseIntegrations()

	st.SetBrowserReaders(
		func(context.Context) []domain.BrowserProfile { return nil },
		func(context.Context, string) (string, string, error) { return "", "", nil },
	)

	tt := ui.NewTester(appui.AppView(st), 1220, 780)
	tt.Advance(32 * time.Millisecond)

	// Open dedicated Settings page from TopBar / Sidebar.
	if err := tt.Click("Settings"); err != nil {
		t.Fatalf("click Settings: %v", err)
	}
	tt.Advance(250 * time.Millisecond)
	if st.Route.Peek().Kind != domain.RouteSettings || !tt.HasText("Appearance") || !tt.HasText("Dark") {
		t.Fatalf("expected Settings page General category, route=%+v texts=%q", st.Route.Peek(), tt.Texts())
	}

	// Switch Appearance to Dark.
	if err := tt.Click("Dark"); err != nil {
		t.Fatalf("click Dark theme: %v", err)
	}
	tt.Advance(100 * time.Millisecond)
	if st.Appearance.Peek() != "dark" {
		t.Fatalf("expected Appearance='dark', got %q", st.Appearance.Peek())
	}

	// Switch to Playback & Lyrics and toggle Blur unfocused lyrics off.
	if err := tt.Click("Playback & Lyrics"); err != nil {
		t.Fatalf("click Playback & Lyrics tab: %v", err)
	}
	tt.Advance(100 * time.Millisecond)
	if !tt.HasText("Blur unfocused lyrics") {
		t.Fatalf("expected Blur unfocused lyrics toggle, texts=%q", tt.Texts())
	}
	if err := tt.Click("Blur unfocused lyrics"); err != nil {
		t.Fatalf("click Blur unfocused lyrics: %v", err)
	}
	tt.Advance(100 * time.Millisecond)
	if st.LyricsBlur.Peek() {
		t.Fatal("expected LyricsBlur = false after toggling off")
	}
	if !tt.HasText("Lyrics Provider Order") {
		t.Fatalf("expected Lyrics Provider Order section, texts=%q", tt.Texts())
	}
	tt.Scroll(ui.Point{X: 600, Y: 400}, 0, 420)
	tt.Advance(60 * time.Millisecond)
	if err := tt.Click("Move BetterLyrics up"); err != nil {
		t.Fatalf("click Move BetterLyrics up: %v", err)
	}
	tt.Advance(100 * time.Millisecond)
	if got := st.LyricsProviderOrder.Peek(); len(got) == 0 || got[0] != "betterlyrics" {
		t.Fatalf("expected betterlyrics first after moving up, got %v", got)
	}
	if err := tt.Click("Reset Order"); err != nil {
		t.Fatalf("click Reset Order: %v", err)
	}
	tt.Advance(100 * time.Millisecond)
	if got := st.LyricsProviderOrder.Peek(); len(got) == 0 || got[0] != "lrc.red" {
		t.Fatalf("expected lrc.red first after Reset Order, got %v", got)
	}
	tt.Scroll(ui.Point{X: 600, Y: 400}, 0, -420)
	tt.Advance(60 * time.Millisecond)

	// Switch to Integrations: verify Discord & Spotify present, Last.fm/ListenBrainz/AppID absent.
	if err := tt.Click("Integrations"); err != nil {
		t.Fatalf("click Integrations tab: %v", err)
	}
	tt.Advance(150 * time.Millisecond)
	if !tt.HasText("Discord Rich Presence") || !tt.HasText("Sign in with WebView") {
		t.Fatalf("expected Discord Rich Presence and Spotify WebView card, texts=%q", tt.Texts())
	}
	for _, forbidden := range []string{"Last.fm", "ListenBrainz", "Discord Application ID"} {
		if tt.HasText(forbidden) {
			t.Fatalf("unexpected UI text %q in Settings Integrations", forbidden)
		}
	}
	// Toggle Discord Rich Presence ON — must apply & persist immediately with no Save button.
	if err := tt.Click("Enable Discord Rich Presence"); err != nil {
		t.Fatalf("click Enable Discord Rich Presence: %v", err)
	}
	tt.Advance(100 * time.Millisecond)
	if !st.DiscordEnabled.Peek() {
		t.Fatal("expected DiscordEnabled = true immediately after toggling")
	}

	// Switch to Storage & Cache.
	if err := tt.Click("Storage & Cache"); err != nil {
		t.Fatalf("click Storage & Cache tab: %v", err)
	}
	tt.Advance(100 * time.Millisecond)
	if !tt.HasText("Disk Caches") {
		t.Fatalf("expected Disk Caches section, texts=%q", tt.Texts())
	}

	// Navigate to Spotify view from sidebar.
	if err := tt.Click("Spotify"); err != nil {
		t.Fatalf("click Spotify sidebar item: %v", err)
	}
	tt.Advance(250 * time.Millisecond)
	if !tt.HasText("Import Public Playlist") || !tt.HasText("Connect Spotify for Personal Playlists") {
		t.Fatalf("expected Spotify hub sections, texts=%q", tt.Texts())
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Errorf("untracked signal reads: %v", u)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Errorf("static effects: %v", se)
	}
}

func TestPlayerAudioQualityBadgeAndPopover(t *testing.T) {
	st := newFixtureStore(t)
	tt := ui.NewTester(appui.AppView(st), 1220, 780)
	tt.Advance(32 * time.Millisecond)

	// Badge is hidden when AudioQuality is zero.
	if _, ok := tt.Find("Audio Quality"); ok {
		t.Fatal("expected Audio Quality badge hidden when quality is unknown")
	}

	// Set YouTube Music AAC-LC 256 kbps quality (itag 141).
	st.AudioQuality.Set(domain.AudioQuality{
		Tier:         domain.AudioQualityHigh,
		Codec:        "AAC-LC",
		Container:    "MP4",
		BitrateKbps:  256,
		SampleRateHz: 44100,
		Channels:     2,
		Lossless:     false,
		Source:       "YouTube Music",
		Transport:    "Direct",
		Itag:         141,
	})
	tt.Advance(64 * time.Millisecond)

	// Compact PlayerBar hides non-lossless badges when no upgrade is available.
	if _, ok := tt.Find("Audio Quality"); ok {
		t.Fatalf("expected compact PlayerBar Audio Quality hidden for non-lossless track, texts=%q", tt.Texts())
	}

	// Open Full View to verify the expanded non-lossless badge and popover details.
	if err := tt.Click("Full View"); err != nil {
		t.Fatalf("click Full View: %v", err)
	}
	tt.Advance(320 * time.Millisecond)
	if !tt.HasText("AAC · 256 kbps") {
		t.Fatalf("expected expanded Full View badge 'AAC · 256 kbps', texts=%q", tt.Texts())
	}
	if err := tt.Click("Full View Audio Quality"); err != nil {
		t.Fatalf("click Full View Audio Quality badge: %v", err)
	}
	tt.Advance(220 * time.Millisecond)
	for _, want := range []string{"High Quality", "AAC-LC (MP4)", "256 kbps", "44.1 kHz", "YouTube Music", "itag 141"} {
		if !tt.HasText(want) {
			t.Fatalf("expected %q in Audio Quality popover, texts=%q", want, tt.Texts())
		}
	}
	tt.Key(0, ui.KeyEscape)
	tt.Advance(220 * time.Millisecond)
	if tt.HasText("AAC-LC (MP4)") {
		t.Fatal("expected Audio Quality popover dismissed on Escape")
	}
	tt.Key(0, ui.KeyEscape)
	tt.Advance(250 * time.Millisecond)
	if st.FullViewOpen.Peek() {
		t.Fatal("expected Full View closed after second Escape")
	}

	// Switch to Monochrome Hi-Res FLAC (24-bit/96 kHz, 2,840 kbps).
	st.AudioQuality.Set(domain.AudioQuality{
		Tier:         domain.AudioQualityHiRes,
		Codec:        "FLAC",
		Container:    "FLAC",
		BitrateKbps:  2840,
		SampleRateHz: 96000,
		BitDepth:     24,
		Channels:     2,
		Lossless:     true,
		Source:       "Monochrome",
		Transport:    "Direct",
	})
	tt.Advance(64 * time.Millisecond)

	// Verify PlayerBar layout invariants for the compact lossless icon badge.
	var titleRect ui.Rect
	foundTitle := false
	for _, a := range tt.AccessAll() {
		if a.Name == "Midnight Drive" && a.Bounds.Y >= 600 {
			titleRect = a.Bounds
			foundTitle = true
			break
		}
	}
	if !foundTitle {
		t.Fatal("missing Midnight Drive title in PlayerBar")
	}
	badgeRect, ok := tt.Find("Audio Quality")
	if !ok {
		t.Fatal("missing Audio Quality badge in PlayerBar")
	}
	moreRect, ok := tt.Find("More Options")
	if !ok {
		t.Fatal("missing More Options button in PlayerBar")
	}
	progRect, ok := tt.Find("Playback Position")
	if !ok {
		t.Fatal("missing Playback Position meter in PlayerBar")
	}
	if !(titleRect.X < badgeRect.X && badgeRect.X < moreRect.X) {
		t.Fatalf("expected title.X < badge.X < more.X; got title=%+v badge=%+v more=%+v", titleRect, badgeRect, moreRect)
	}
	if !(moreRect.Y+moreRect.H <= progRect.Y+1) {
		t.Fatalf("expected More Options above Playback Position; got more=%+v prog=%+v", moreRect, progRect)
	}

	// Open compact PlayerBar popover and verify Hi-Res details.
	if err := tt.Click("Audio Quality"); err != nil {
		t.Fatalf("click Audio Quality badge: %v", err)
	}
	tt.Advance(220 * time.Millisecond)
	for _, want := range []string{"Hi-Res Lossless", "24-bit", "96 kHz", "2,840 kbps", "Monochrome"} {
		if !tt.HasText(want) {
			t.Fatalf("expected %q in PlayerBar Audio Quality popover, texts=%q", want, tt.Texts())
		}
	}
	tt.Key(0, ui.KeyEscape)
	tt.Advance(220 * time.Millisecond)
	if tt.HasText("Hi-Res Lossless") {
		t.Fatal("expected PlayerBar Audio Quality popover dismissed on Escape")
	}

	// Open Full View and inspect expanded badge and popover.
	if err := tt.Click("Full View"); err != nil {
		t.Fatalf("click Full View: %v", err)
	}
	tt.Advance(320 * time.Millisecond)
	if !tt.HasText("Hi-Res · 24-bit/96 kHz") {
		t.Fatalf("expected expanded Full View badge 'Hi-Res · 24-bit/96 kHz', texts=%q", tt.Texts())
	}
	if err := tt.Click("Full View Audio Quality"); err != nil {
		t.Fatalf("click Full View Audio Quality badge: %v", err)
	}
	tt.Advance(220 * time.Millisecond)
	for _, want := range []string{"Hi-Res Lossless", "24-bit", "96 kHz", "2,840 kbps", "Monochrome"} {
		if !tt.HasText(want) {
			t.Fatalf("expected %q in Full View Audio Quality popover, texts=%q", want, tt.Texts())
		}
	}

	// First Escape must close popover while keeping Full View open.
	tt.Key(0, ui.KeyEscape)
	tt.Advance(220 * time.Millisecond)
	if tt.HasText("Hi-Res Lossless") {
		t.Fatal("expected Full View Audio Quality popover closed after first Escape")
	}
	if !st.FullViewOpen.Peek() {
		t.Fatal("expected Full View to remain open after first Escape dismissed popover")
	}

	// Second Escape closes Full View.
	tt.Key(0, ui.KeyEscape)
	tt.Advance(250 * time.Millisecond)
	if st.FullViewOpen.Peek() {
		t.Fatal("expected Full View closed after second Escape")
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Errorf("untracked signal reads: %v", u)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Errorf("static effects: %v", se)
	}
}

func TestSurfacesDoNotClickThrough(t *testing.T) {
	st := newFixtureStore(t)
	tiles := make([]domain.ShelfItem, 0, 80)
	for i := range 80 {
		tiles = append(tiles, domain.ShelfItem{
			Kind:         domain.KindBrowseLink,
			ID:           fmt.Sprintf("mood-%02d", i),
			BrowseParams: fmt.Sprintf("params-%02d", i),
			Title:        fmt.Sprintf("Mood Tile %02d", i),
		})
	}
	st.BrowseData.Set(domain.BrowseData{
		Title: "Home",
		Sections: []domain.Section{
			{Title: "Browse Moods", Items: tiles},
		},
	})
	curID := st.CurrentTrack.Peek().ID
	wasFav := st.IsFavoritePeek(curID)

	tt := ui.NewTester(appui.AppView(st), 1220, 780)
	tt.Advance(64 * time.Millisecond)

	centerOf := func(r ui.Rect) ui.Point {
		return ui.Point{X: r.X + r.W/2, Y: r.Y + r.H/2}
	}
	findInBar := func(name string, minY float32) (ui.Rect, bool) {
		for _, a := range tt.AccessAll() {
			if a.Name == name && a.Bounds.Y >= minY {
				return a.Bounds, true
			}
		}
		return ui.Rect{}, false
	}
	findOverlappingTile := func(pt ui.Point) (string, bool) {
		for _, a := range tt.AccessAll() {
			if len(a.Name) >= 9 && a.Name[:9] == "Mood Tile" && a.Bounds.Contains(pt) {
				return a.Name, true
			}
		}
		return "", false
	}

	// 1. PlayerBar dock blocks clicks on non-button track title space over scrolling tiles.
	var titlePt ui.Point
	var foundUnderDock bool
	for range 6 {
		if r, ok := findInBar("Midnight Drive", 600); ok {
			titlePt = centerOf(r)
			if _, hit := findOverlappingTile(titlePt); hit {
				foundUnderDock = true
				break
			}
		}
		tt.Scroll(ui.Point{X: 700, Y: 380}, 0, 120)
		tt.Advance(32 * time.Millisecond)
	}
	if !foundUnderDock {
		t.Fatalf("expected a mood tile positioned directly behind PlayerBar title at %+v", titlePt)
	}
	tt.ClickAt(titlePt)
	tt.Advance(64 * time.Millisecond)
	if st.Route.Peek().Kind != domain.RouteHome {
		t.Fatalf("clicking PlayerBar title clicked through to route %+v", st.Route.Peek())
	}

	// Verify an unobstructed tile outside floating chrome still navigates normally.
	var clearTile ui.Rect
	for _, a := range tt.AccessAll() {
		if len(a.Name) >= 9 && a.Name[:9] == "Mood Tile" && a.Bounds.Y >= 140 && a.Bounds.Y+a.Bounds.H <= 620 {
			clearTile = a.Bounds
			break
		}
	}
	if clearTile.W == 0 {
		t.Fatal("expected a visible unobstructed mood tile in Home viewport")
	}
	tt.ClickAt(centerOf(clearTile))
	tt.Advance(64 * time.Millisecond)
	if st.Route.Peek().Kind != domain.RouteBrowse {
		t.Fatalf("expected visible mood tile click to navigate to RouteBrowse, got %+v", st.Route.Peek())
	}
	if err := tt.Click("Back"); err != nil {
		t.Fatalf("click Back: %v", err)
	}
	tt.Advance(64 * time.Millisecond)
	if st.Route.Peek().Kind != domain.RouteHome {
		t.Fatalf("expected Back to return to RouteHome, got %+v", st.Route.Peek())
	}

	// 2. TopBar glass island blocks clicks inside its non-button gaps/padding over scrolled tiles.
	tt.Scroll(ui.Point{X: 700, Y: 380}, 0, 260)
	tt.Advance(64 * time.Millisecond)
	toggleRect, ok := tt.Find("Toggle Sidebar")
	if !ok {
		t.Fatal("missing Toggle Sidebar button")
	}
	islandGapPt := ui.Point{X: toggleRect.X + toggleRect.W + 1, Y: toggleRect.Y + toggleRect.H/2}
	islandPadPt := ui.Point{X: toggleRect.X - 2, Y: toggleRect.Y + toggleRect.H/2}
	sidebarWasCollapsed := st.SidebarCollapsed.Peek()
	tt.ClickAt(islandPadPt)
	tt.ClickAt(islandGapPt)
	tt.Advance(64 * time.Millisecond)
	if st.SidebarCollapsed.Peek() != sidebarWasCollapsed {
		t.Fatalf("clicking TopBar island padding/gap toggled SidebarCollapsed to %v", st.SidebarCollapsed.Peek())
	}
	if st.Route.Peek().Kind != domain.RouteHome {
		t.Fatalf("clicking TopBar island padding/gap clicked through to route %+v", st.Route.Peek())
	}

	// 3. FullView overlay blocks clicks to PlayerBar, Sidebar, TopBar, and Home tiles behind it.
	lyricsRect, ok := tt.Find("Lyrics")
	if !ok {
		t.Fatal("missing Lyrics button in PlayerBar")
	}
	favLabel := "Add to Favorites"
	favRect, ok := tt.Find(favLabel)
	if !ok {
		favLabel = "Remove from Favorites"
		favRect, ok = tt.Find(favLabel)
		if !ok {
			t.Fatalf("missing %s button in PlayerBar", favLabel)
		}
	}
	chartsRect, ok := tt.Find("Charts")
	if !ok {
		t.Fatal("missing Charts button in Sidebar")
	}
	settingsRect, ok := tt.Find("Settings")
	if !ok {
		t.Fatal("missing Settings button in TopBar")
	}
	var homeTileRect ui.Rect
	for _, a := range tt.AccessAll() {
		if len(a.Name) >= 9 && a.Name[:9] == "Mood Tile" && a.Bounds.Y >= 140 && a.Bounds.Y+a.Bounds.H <= 620 {
			homeTileRect = a.Bounds
			break
		}
	}
	if homeTileRect.W == 0 {
		t.Fatal("expected a visible Home mood tile before opening FullView")
	}

	if err := tt.Click("Full View"); err != nil {
		t.Fatalf("click Full View: %v", err)
	}
	tt.Advance(320 * time.Millisecond)
	if !st.FullViewOpen.Peek() {
		t.Fatal("expected FullViewOpen = true")
	}
	for _, target := range []struct {
		name string
		pt   ui.Point
	}{
		{"PlayerBar Lyrics", centerOf(lyricsRect)},
		{"PlayerBar Favorite", centerOf(favRect)},
		{"Sidebar Charts", centerOf(chartsRect)},
		{"TopBar Settings", centerOf(settingsRect)},
		{"Home Mood Tile", centerOf(homeTileRect)},
	} {
		tt.ClickAt(target.pt)
		tt.Advance(64 * time.Millisecond)
		if !st.FullViewOpen.Peek() {
			t.Fatalf("clicking FullView over %s unexpectedly closed FullView", target.name)
		}
		if st.InspectorOpen.Peek() {
			t.Fatalf("clicking FullView over %s clicked through to open Inspector", target.name)
		}
		if st.Route.Peek().Kind != domain.RouteHome {
			t.Fatalf("clicking FullView over %s clicked through to route %+v", target.name, st.Route.Peek())
		}
		if st.IsFavoritePeek(curID) != wasFav {
			t.Fatalf("clicking FullView over %s clicked through to toggle favorite", target.name)
		}
	}
	if err := tt.Click("Close Full View"); err != nil {
		t.Fatalf("click Close Full View: %v", err)
	}
	tt.Advance(250 * time.Millisecond)
	if st.FullViewOpen.Peek() {
		t.Fatal("expected FullViewOpen = false after Close Full View")
	}

	// 4. AudioQualityBadge popover keeps open on inside click and swallows outside click.
	st.AudioQuality.Set(domain.AudioQuality{
		Tier:         domain.AudioQualityLossless,
		Codec:        "FLAC",
		Container:    "FLAC",
		SampleRateHz: 44100,
		BitDepth:     16,
		Channels:     2,
		Lossless:     true,
		Source:       "Monochrome",
		Transport:    "Direct",
	})
	tt.Advance(64 * time.Millisecond)
	if err := tt.Click("Audio Quality"); err != nil {
		t.Fatalf("click Audio Quality: %v", err)
	}
	tt.Advance(220 * time.Millisecond)
	if !tt.HasText("FLAC") {
		t.Fatalf("expected Audio Quality popover open, texts=%q", tt.Texts())
	}
	detailRect, ok := tt.Find("Audio Quality Details")
	if !ok {
		t.Fatal("missing Audio Quality Details popover bounds")
	}
	tt.ClickAt(centerOf(detailRect))
	tt.Advance(64 * time.Millisecond)
	if !tt.HasText("FLAC") {
		t.Fatal("expected clicking inside Audio Quality popover to keep it open")
	}
	tt.ClickAt(centerOf(settingsRect))
	tt.Advance(220 * time.Millisecond)
	if tt.HasText("FLAC") {
		t.Fatal("expected outside click to dismiss Audio Quality popover")
	}
	if st.Route.Peek().Kind != domain.RouteHome {
		t.Fatalf("expected outside click dismissing Audio Quality popover to be swallowed, got route %+v", st.Route.Peek())
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Errorf("untracked signal reads: %v", u)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Errorf("static effects: %v", se)
	}
}

func TestQueueDragReorderAndShuffleUI(t *testing.T) {
	dir := t.TempDir()
	lib := storage.NewStore(filepath.Join(dir, "library.json"))
	t.Cleanup(lib.Close)
	snap := domain.LibrarySnapshot{Volume: 0.75}
	eng := player.NewEngine(nil, nil, snap)
	st := state.NewStore(nil, eng, nil, lib, snap)
	t.Cleanup(eng.Close)

	tt := ui.NewTester(appui.AppView(st), 1220, 780)
	tt.Advance(32 * time.Millisecond)

	tracks := []domain.Track{
		{ID: "q1", Title: "Queue Song One"},
		{ID: "q2", Title: "Queue Song Two"},
		{ID: "q3", Title: "Queue Song Three"},
		{ID: "q4", Title: "Queue Song Four"},
		{ID: "q5", Title: "Queue Song Five"},
	}
	eng.PlayTracks(tracks, 0, false)
	tt.Advance(32 * time.Millisecond)

	if err := tt.Click("Up Next"); err != nil {
		t.Fatalf("click Up Next: %v", err)
	}
	tt.Advance(320 * time.Millisecond)

	queueIDs := func() []string {
		q := st.Queue.Peek()
		out := make([]string, len(q))
		for i, tr := range q {
			out[i] = tr.ID
		}
		return out
	}

	// Drag Queue Song Four above Queue Song Two (whole row is draggable in QueueList).
	h4, ok := tt.Find("Queue Song Four")
	if !ok {
		t.Fatalf("missing row for Queue Song Four; texts=%q", tt.Texts())
	}
	h2, ok := tt.Find("Queue Song Two")
	if !ok {
		t.Fatalf("missing row for Queue Song Two; texts=%q", tt.Texts())
	}
	from := h4.Center()
	to := ui.Point{X: h2.Center().X, Y: h2.Y + 2}
	tt.Press(from, 0)
	tt.MoveTo(ui.Point{X: from.X, Y: from.Y - 12})
	tt.MoveTo(to)
	tt.Release(to)
	tt.Advance(320 * time.Millisecond)

	wantReordered := []string{"q1", "q4", "q2", "q3", "q5"}
	if got := queueIDs(); !slices.Equal(got, wantReordered) {
		t.Fatalf("queue after Inspector drag = %v, want %v", got, wantReordered)
	}

	// Shuffle ON reorders upcoming tracks in UI; advancing once and turning Shuffle OFF
	// keeps played tracks in place and restores unplayed tracks to wantReordered.
	if err := tt.Click("Shuffle"); err != nil {
		t.Fatalf("click Shuffle ON: %v", err)
	}
	tt.Advance(320 * time.Millisecond)
	if !st.Shuffle.Peek() {
		t.Fatal("expected Shuffle enabled")
	}
	shufIDs := queueIDs()
	if slices.Equal(shufIDs[1:], wantReordered[1:]) {
		t.Fatalf("expected shuffled upcoming order different from %v, got %v", wantReordered[1:], shufIDs[1:])
	}

	if err := tt.Click("Next Track"); err != nil {
		t.Fatalf("click Next Track: %v", err)
	}
	tt.Advance(64 * time.Millisecond)
	playedPrefix := queueIDs()[:2]
	playedSet := map[string]bool{playedPrefix[0]: true, playedPrefix[1]: true}

	if err := tt.Click("Shuffle"); err != nil {
		t.Fatalf("click Shuffle OFF: %v", err)
	}
	tt.Advance(320 * time.Millisecond)
	if st.Shuffle.Peek() {
		t.Fatal("expected Shuffle disabled")
	}
	afterUnshuf := queueIDs()
	if !slices.Equal(afterUnshuf[:2], playedPrefix) {
		t.Fatalf("played prefix changed on unshuffle: got %v want %v", afterUnshuf[:2], playedPrefix)
	}
	var wantRem []string
	for _, id := range wantReordered {
		if !playedSet[id] {
			wantRem = append(wantRem, id)
		}
	}
	if !slices.Equal(afterUnshuf[2:], wantRem) {
		t.Fatalf("unshuffled remaining = %v, want %v", afterUnshuf[2:], wantRem)
	}

	// Close Inspector, open Full View Up Next, and drag the last remaining track above the first remaining track.
	st.ToggleInspectorTab(0)
	tt.Advance(250 * time.Millisecond)
	st.OpenFullView(1)
	tt.Advance(350 * time.Millisecond)
	beforeFV := st.Queue.Peek()
	firstUpTitle := beforeFV[2].Title
	lastUpTitle := beforeFV[len(beforeFV)-1].Title
	findFullViewRow := func(label string) (ui.Rect, bool) {
		var best ui.Rect
		found := false
		for _, a := range tt.AccessAll() {
			if a.Name == label && a.Role == ui.RoleButton && a.Bounds.X >= 0 && a.Bounds.X < 1220 && a.Bounds.W > 0 {
				best = a.Bounds
				found = true
				break
			}
		}
		return best, found
	}
	fvLast, ok := findFullViewRow(lastUpTitle)
	if !ok {
		t.Fatalf("missing Full View row for %q; texts=%q", lastUpTitle, tt.Texts())
	}
	fvFirst, ok := findFullViewRow(firstUpTitle)
	if !ok {
		t.Fatalf("missing Full View row for %q; texts=%q", firstUpTitle, tt.Texts())
	}
	fvFrom := fvLast.Center()
	fvTo := ui.Point{X: fvFirst.Center().X, Y: fvFirst.Y + 2}
	tt.Press(fvFrom, 0)
	tt.MoveTo(ui.Point{X: fvFrom.X, Y: fvFrom.Y - 12})
	tt.MoveTo(fvTo)
	tt.Release(fvTo)
	tt.Advance(320 * time.Millisecond)

	afterFV := queueIDs()
	if afterFV[2] != beforeFV[len(beforeFV)-1].ID {
		t.Fatalf("expected Full View drag to move %s to first upcoming slot, got %v", beforeFV[len(beforeFV)-1].ID, afterFV)
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Errorf("untracked signal reads: %v", u)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Errorf("static effects: %v", se)
	}
}

func TestQueueShuffleLongListViewportAndRestartRestore(t *testing.T) {
	dir := t.TempDir()
	libPath := filepath.Join(dir, "library.json")
	lib := storage.NewStore(libPath)
	t.Cleanup(lib.Close)
	snap := domain.LibrarySnapshot{Volume: 0.75}
	eng := player.NewEngine(nil, nil, snap)
	st := state.NewStore(nil, eng, nil, lib, snap)
	t.Cleanup(eng.Close)

	tt := ui.NewTester(appui.AppView(st), 1220, 780)
	tt.Advance(32 * time.Millisecond)

	tracks := make([]domain.Track, 20)
	for i := range tracks {
		tracks[i] = domain.Track{
			ID:    fmt.Sprintf("lt%02d", i+1),
			Title: fmt.Sprintf("Long Track %02d", i+1),
		}
	}
	eng.PlayTracks(tracks, 0, false)
	st.OpenFullView(1)
	tt.Advance(350 * time.Millisecond)

	queueIDs := func(q []domain.Track) []string {
		out := make([]string, len(q))
		for i, tr := range q {
			out[i] = tr.ID
		}
		return out
	}

	findFullViewRow := func(label string) (ui.Rect, bool) {
		for _, a := range tt.AccessAll() {
			if a.Name == label && a.Role == ui.RoleButton && a.Bounds.X >= 0 && a.Bounds.X < 1220 && a.Bounds.W > 0 {
				return a.Bounds, true
			}
		}
		return ui.Rect{}, false
	}

	// Cycle Full View Shuffle ON/OFF 5 times on a scrollable 20-track queue:
	// the true first upcoming row (Queue[1]) must stay visible near the top every time.
	for i := range 5 {
		wantShuf := i%2 == 0
		if err := tt.Click("Full View Shuffle"); err != nil {
			t.Fatalf("toggle %d click Full View Shuffle: %v", i, err)
		}
		tt.Advance(350 * time.Millisecond)
		if got := st.Shuffle.Peek(); got != wantShuf {
			t.Fatalf("toggle %d: Shuffle = %v, want %v", i, got, wantShuf)
		}
		q := st.Queue.Peek()
		firstUpLabel := q[1].Title
		rect, ok := findFullViewRow(firstUpLabel)
		if !ok {
			t.Fatalf("toggle %d (shuffle=%v): first upcoming row %q missing/scrolled out of view", i, wantShuf, firstUpLabel)
		}
		if rect.Y >= 320 {
			t.Fatalf("toggle %d (shuffle=%v): first upcoming row %q scrolled down to Y=%.1f, want < 320", i, wantShuf, firstUpLabel, rect.Y)
		}
	}

	// Shuffle is ON after 5 toggles. Click upcoming track at Queue[5]; skipped tracks must stay upcoming.
	shufBefore := slices.Clone(st.Queue.Peek())
	clicked := shufBefore[5]
	skippedIDs := queueIDs(shufBefore[1:5])
	hRect, ok := findFullViewRow(clicked.Title)
	if !ok {
		t.Fatalf("missing row for clicked upcoming track %q", clicked.Title)
	}
	tt.ClickAt(hRect.Center())
	tt.Advance(320 * time.Millisecond)
	if gotIdx := st.QueueIndex.Peek(); gotIdx != 1 {
		t.Fatalf("after clicking shuffled upcoming track, QueueIndex = %d, want 1", gotIdx)
	}
	if cur := st.CurrentTrack.Peek(); cur == nil || cur.ID != clicked.ID {
		t.Fatalf("after clicking shuffled upcoming track, Current = %+v, want %s", cur, clicked.ID)
	}
	afterClick := st.Queue.Peek()
	upcomingSet := map[string]bool{}
	for _, tr := range afterClick[2:] {
		upcomingSet[tr.ID] = true
	}
	for _, id := range skippedIDs {
		if !upcomingSet[id] {
			t.Fatalf("skipped unplayed track %s missing from Queue[2:]: %v", id, queueIDs(afterClick[2:]))
		}
	}

	// Disable Shuffle: all 18 unplayed tracks must return in exact initial order with Queue[2] visible near top.
	if err := tt.Click("Full View Shuffle"); err != nil {
		t.Fatalf("click Full View Shuffle OFF: %v", err)
	}
	tt.Advance(350 * time.Millisecond)
	afterUnshuf := st.Queue.Peek()
	var wantRem []string
	for _, tr := range tracks {
		if tr.ID != shufBefore[0].ID && tr.ID != clicked.ID {
			wantRem = append(wantRem, tr.ID)
		}
	}
	if !slices.Equal(queueIDs(afterUnshuf[2:]), wantRem) {
		t.Fatalf("unshuffled remaining = %v, want %v", queueIDs(afterUnshuf[2:]), wantRem)
	}
	firstRemRect, ok := findFullViewRow(afterUnshuf[2].Title)
	if !ok || firstRemRect.Y >= 320 {
		t.Fatalf("expected first unplayed track %q visible near top after Shuffle OFF, ok=%v rect=%+v", afterUnshuf[2].Title, ok, firstRemRect)
	}

	// Turn Shuffle ON again, persist to disk, rebuild Engine+Store from disk, and verify Shuffle OFF restores initial order.
	if err := tt.Click("Full View Shuffle"); err != nil {
		t.Fatalf("click Full View Shuffle ON before restart: %v", err)
	}
	tt.Advance(100 * time.Millisecond)
	st.FlushPlayback()
	lib.Close()

	reloaded := storage.NewStore(libPath).Load()
	if !reloaded.Shuffle || len(reloaded.UnshuffledOrder) != len(tracks) {
		t.Fatalf("expected persisted Shuffle=true with UnshuffledOrder len=%d, got shuffle=%v order=%v", len(tracks), reloaded.Shuffle, reloaded.UnshuffledOrder)
	}
	lib2 := storage.NewStore(libPath)
	t.Cleanup(lib2.Close)
	eng2 := player.NewEngine(nil, nil, reloaded)
	t.Cleanup(eng2.Close)
	eng2.ToggleShuffle()
	restoredAfterRestart := eng2.Snapshot()
	if !slices.Equal(queueIDs(restoredAfterRestart.Queue[2:]), wantRem) {
		t.Fatalf("after restart unshuffle remaining = %v, want %v", queueIDs(restoredAfterRestart.Queue[2:]), wantRem)
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Errorf("untracked signal reads: %v", u)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Errorf("static effects: %v", se)
	}
}

func TestLosslessManualUpgradeButtonAndSettingsMode(t *testing.T) {
	st := newFixtureStore(t)
	integStore := integrations.NewStore(filepath.Join(t.TempDir(), "integrations.enc"), &testAuthSecrets{})
	st.SetIntegrationsStore(integStore)
	st.RestoreIntegrations()
	defer st.CloseIntegrations()

	tt := ui.NewTester(appui.AppView(st), 1220, 780)
	tt.Advance(32 * time.Millisecond)

	// Open Settings -> Integrations and verify Disable / Manual / Enable tabs defaulting to Manual.
	if err := tt.Click("Settings"); err != nil {
		t.Fatalf("click Settings: %v", err)
	}
	tt.Advance(200 * time.Millisecond)
	if err := tt.Click("Integrations"); err != nil {
		t.Fatalf("click Integrations: %v", err)
	}
	tt.Advance(150 * time.Millisecond)
	if st.LosslessMode.Peek() != domain.LosslessModeManual {
		t.Fatalf("default LosslessMode = %q, want manual", st.LosslessMode.Peek())
	}
	for _, label := range []string{"Disable", "Manual", "Enable"} {
		if !tt.HasText(label) {
			t.Fatalf("missing lossless mode tab %q, texts=%q", label, tt.Texts())
		}
	}
	tt.Scroll(ui.Point{X: 600, Y: 400}, 0, 260)
	tt.Advance(80 * time.Millisecond)
	if err := tt.Click("Disable"); err != nil {
		t.Fatalf("click Disable: %v", err)
	}
	tt.Advance(80 * time.Millisecond)
	if st.LosslessMode.Peek() != domain.LosslessModeDisable {
		t.Fatalf("expected LosslessMode=disable, got %q", st.LosslessMode.Peek())
	}
	if err := tt.Click("Enable"); err != nil {
		t.Fatalf("click Enable: %v", err)
	}
	tt.Advance(80 * time.Millisecond)
	if st.LosslessMode.Peek() != domain.LosslessModeEnable {
		t.Fatalf("expected LosslessMode=enable, got %q", st.LosslessMode.Peek())
	}
	if err := tt.Click("Manual"); err != nil {
		t.Fatalf("click Manual: %v", err)
	}
	tt.Advance(80 * time.Millisecond)
	if st.LosslessMode.Peek() != domain.LosslessModeManual {
		t.Fatalf("expected LosslessMode=manual, got %q", st.LosslessMode.Peek())
	}

	// Simulate YouTube Music playback with Monochrome connected and track available for upgrade.
	tr := domain.Track{ID: "up1", Title: "Upgrade Song", Artists: []domain.ArtistRef{{Name: "Artist"}}, DurationSec: 180}
	st.CurrentTrack.Set(&tr)
	st.AudioQuality.Set(domain.AudioQuality{
		Tier:         domain.AudioQualityHigh,
		Codec:        "AAC-LC",
		Container:    "MP4",
		BitrateKbps:  256,
		SampleRateHz: 44100,
		Channels:     2,
		Lossless:     false,
		Source:       "YouTube Music",
	})
	st.LosslessConnected.Set(true)
	st.CurrentTrackLosslessAvailable.Set(true)
	tt.Advance(100 * time.Millisecond)

	if err := tt.Click("Audio Quality"); err != nil {
		t.Fatalf("click Audio Quality upgrade icon: %v", err)
	}
	tt.Advance(220 * time.Millisecond)
	if !tt.HasText("Upgrade to Lossless") {
		t.Fatalf("expected Upgrade to Lossless button in popover, texts=%q", tt.Texts())
	}
	if err := tt.Click("Upgrade to Lossless"); err != nil {
		t.Fatalf("click Upgrade to Lossless: %v", err)
	}
	tt.Advance(220 * time.Millisecond)
	if !st.IsTrackLosslessSaved(tr.ID) {
		t.Fatal("expected up1 saved in losslessTracks after clicking Upgrade to Lossless")
	}
	if tt.HasText("Upgrade to Lossless") {
		t.Fatal("expected popover closed after clicking Upgrade to Lossless")
	}

	// When playing lossless in Manual mode, popover shows Use YouTube Music downgrade button.
	st.AudioQuality.Set(domain.AudioQuality{
		Tier:         domain.AudioQualityLossless,
		Codec:        "FLAC",
		Container:    "FLAC",
		SampleRateHz: 44100,
		BitDepth:     16,
		Channels:     2,
		Lossless:     true,
		Source:       "Monochrome",
	})
	tt.Advance(100 * time.Millisecond)
	if err := tt.Click("Audio Quality"); err != nil {
		t.Fatalf("click Audio Quality lossless icon: %v", err)
	}
	tt.Advance(220 * time.Millisecond)
	if !tt.HasText("Use YouTube Music") {
		t.Fatalf("expected Use YouTube Music button in popover, texts=%q", tt.Texts())
	}
	if err := tt.Click("Use YouTube Music"); err != nil {
		t.Fatalf("click Use YouTube Music: %v", err)
	}
	tt.Advance(220 * time.Millisecond)
	if st.IsTrackLosslessSaved(tr.ID) {
		t.Fatal("expected up1 removed from losslessTracks after clicking Use YouTube Music")
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Errorf("untracked signal reads: %v", u)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Errorf("static effects: %v", se)
	}
}

func TestEqualizerAndLoudnessUI(t *testing.T) {
	lib := storage.NewStore(filepath.Join(t.TempDir(), "library.json"))
	defer lib.Close()
	st := state.NewStore(nil, nil, nil, lib, domain.LibrarySnapshot{Volume: 0.8})
	defer st.CloseIntegrations()
	st.CurrentTrack.Set(&domain.Track{
		ID:    "eqTrack1",
		Title: "Equalizer Test Song",
	})

	tt := ui.NewTester(appui.AppView(st), 1200, 780)
	defer tt.Close()
	tt.Advance(100 * time.Millisecond)

	// Open Settings -> Equalizer tab.
	st.OpenSettings(4)
	tt.Advance(120 * time.Millisecond)
	if !tt.HasText("Enable Equalizer") || !tt.HasText("Loudness Normalization") {
		t.Fatalf("expected Equalizer settings tab contents, texts=%q", tt.Texts())
	}
	if pad, ok := tt.Find("Equalizer Tone Pad"); !ok {
		t.Fatalf("expected Equalizer Tone Pad in Dynamic mode, texts=%q", tt.Texts())
	} else {
		if pad.W <= 0 || pad.H <= 0 || pad.W-pad.H > 1 || pad.H-pad.W > 1 {
			t.Fatalf("expected 1:1 square Tone Pad in Settings, got %.1fx%.1f", pad.W, pad.H)
		}
	}

	// Enable Equalizer, switch to Focused, then Manual, pick Bass Boost, then Reset.
	if err := tt.Click("Enable Equalizer"); err != nil {
		t.Fatalf("click Enable Equalizer: %v", err)
	}
	tt.Advance(80 * time.Millisecond)
	if !st.GlobalEqualizer.Peek().Enabled {
		t.Fatal("expected GlobalEqualizer enabled")
	}

	if err := tt.Click("Focused"); err != nil {
		t.Fatalf("click Focused: %v", err)
	}
	tt.Advance(80 * time.Millisecond)
	if !st.GlobalEqualizer.Peek().Focused {
		t.Fatal("expected GlobalEqualizer Focused=true")
	}

	if err := tt.Click("Manual"); err != nil {
		t.Fatalf("click Manual mode: %v", err)
	}
	tt.Advance(100 * time.Millisecond)
	if st.GlobalEqualizer.Peek().Mode != domain.EqualizerModeManual {
		t.Fatalf("expected manual mode, got %q", st.GlobalEqualizer.Peek().Mode)
	}

	if err := tt.Click("Equalizer Preset"); err != nil {
		t.Fatalf("click Equalizer Preset: %v", err)
	}
	tt.Advance(100 * time.Millisecond)
	if err := tt.Click("Bass Boost"); err != nil {
		t.Fatalf("click Bass Boost preset: %v", err)
	}
	tt.Advance(100 * time.Millisecond)
	if got := domain.MatchEqualizerPreset(st.GlobalEqualizer.Peek().Bands); got != "Bass Boost" {
		t.Fatalf("expected Bass Boost preset, got %q (%v)", got, st.GlobalEqualizer.Peek().Bands)
	}

	if err := tt.Click("Reset Equalizer Bands"); err != nil {
		t.Fatalf("click Reset Equalizer Bands: %v", err)
	}
	tt.Advance(80 * time.Millisecond)
	if got := domain.MatchEqualizerPreset(st.GlobalEqualizer.Peek().Bands); got != "Flat" {
		t.Fatalf("expected Flat after reset, got %q", got)
	}

	// Switch scope to This Song, customize a preset, verify saved, and Reset to Global.
	if err := tt.Click("This Song"); err != nil {
		t.Fatalf("click This Song scope: %v", err)
	}
	tt.Advance(80 * time.Millisecond)
	if err := tt.Click("Equalizer Preset"); err != nil {
		t.Fatalf("click Equalizer Preset for song: %v", err)
	}
	tt.Advance(100 * time.Millisecond)
	if err := tt.Click("Rock"); err != nil {
		t.Fatalf("click Rock preset for song: %v", err)
	}
	tt.Advance(100 * time.Millisecond)
	if !st.CurrentTrackHasCustomEq.Peek() || !st.TrackHasCustomEqualizer("eqTrack1") {
		t.Fatal("expected eqTrack1 saved with custom EQ")
	}
	if err := tt.Click("Reset to Global"); err != nil {
		t.Fatalf("click Reset to Global: %v", err)
	}
	tt.Advance(80 * time.Millisecond)
	if st.CurrentTrackHasCustomEq.Peek() {
		t.Fatal("expected eqTrack1 custom EQ cleared after Reset to Global")
	}

	// Scroll down to Loudness Normalization, toggle it, and choose Quiet (-16).
	tt.Scroll(ui.Point{X: 600, Y: 400}, 0, 420)
	tt.Advance(80 * time.Millisecond)
	if err := tt.Click("Loudness Normalization"); err != nil {
		t.Fatalf("click Loudness Normalization: %v", err)
	}
	tt.Advance(100 * time.Millisecond)
	if !st.LoudnessNormalization.Peek() {
		t.Fatal("expected LoudnessNormalization enabled")
	}
	tt.Scroll(ui.Point{X: 600, Y: 400}, 0, 200)
	tt.Advance(80 * time.Millisecond)
	if err := tt.Click("Quiet (-16)"); err != nil {
		t.Fatalf("click Quiet (-16): %v", err)
	}
	tt.Advance(80 * time.Millisecond)
	if st.LoudnessTargetLUFS.Peek() != -16.0 {
		t.Fatalf("expected LoudnessTargetLUFS -16.0, got %v", st.LoudnessTargetLUFS.Peek())
	}

	// Navigate away from Settings so dialog checks reflect only EqualizerDialog contents.
	st.Navigate(domain.Route{Kind: domain.RouteHome, Title: "Home"})
	tt.Advance(100 * time.Millisecond)

	// Open compact equalizer-only EqualizerDialog via PlayerBar button.
	if err := tt.Click("Equalizer"); err != nil {
		t.Fatalf("click PlayerBar Equalizer: %v", err)
	}
	tt.Advance(120 * time.Millisecond)
	if !st.EqualizerDialogOpen.Peek() {
		t.Fatal("expected EqualizerDialogOpen=true")
	}
	// Switch dialog to Dynamic mode and confirm square Tone Pad + no Loudness/Balance inside dialog.
	if err := tt.Click("Dynamic"); err != nil {
		t.Fatalf("click Dynamic in dialog: %v", err)
	}
	tt.Advance(100 * time.Millisecond)
	if pad, ok := tt.Find("Equalizer Tone Pad"); !ok {
		t.Fatalf("expected Equalizer Tone Pad in compact dialog, texts=%q", tt.Texts())
	} else {
		if pad.W <= 0 || pad.H <= 0 || pad.W-pad.H > 1 || pad.H-pad.W > 1 {
			t.Fatalf("expected 1:1 square Tone Pad in dialog, got %.1fx%.1f", pad.W, pad.H)
		}
	}
	if tt.HasText("Loudness Normalization") || tt.HasText("Balance") {
		t.Fatalf("expected EqualizerDialog to exclude Loudness Normalization and Balance, texts=%q", tt.Texts())
	}
	if err := tt.Click("Close Equalizer"); err != nil {
		t.Fatalf("click Close Equalizer: %v", err)
	}
	tt.Advance(120 * time.Millisecond)
	if st.EqualizerDialogOpen.Peek() {
		t.Fatal("expected EqualizerDialogOpen=false after close")
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Errorf("untracked signal reads: %v", u)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Errorf("static effects: %v", se)
	}
}

func TestFullViewResponsiveResize(t *testing.T) {
	st := newFixtureStore(t)
	tt := ui.NewTester(appui.AppView(st), 1220, 780)
	tt.SetDark(true)
	tt.Advance(32 * time.Millisecond)

	if err := tt.Click("Full View"); err != nil {
		t.Fatalf("click Full View: %v", err)
	}
	tt.Advance(320 * time.Millisecond)

	lineMid, ok := tt.Find("First line under city lights")
	if !ok {
		t.Fatalf("missing lyric line at 1220x780, texts=%q", tt.Texts())
	}
	scrubberMid, ok := tt.Find("Full View Playback Position")
	if !ok {
		t.Fatalf("missing scrubber at 1220x780, texts=%q", tt.Texts())
	}

	tt.Resize(1920, 1080)
	tt.Advance(120 * time.Millisecond)
	lineLarge, ok := tt.Find("First line under city lights")
	if !ok {
		t.Fatalf("missing lyric line at 1920x1080, texts=%q", tt.Texts())
	}
	scrubberLarge, ok := tt.Find("Full View Playback Position")
	if !ok {
		t.Fatalf("missing scrubber at 1920x1080, texts=%q", tt.Texts())
	}
	if lineLarge.H <= lineMid.H*1.15 {
		t.Fatalf("expected lyric line height to grow at 1920x1080 (mid=%.1f large=%.1f)", lineMid.H, lineLarge.H)
	}
	if scrubberLarge.X <= scrubberMid.X+40 {
		t.Fatalf("expected left column to shift right at 1920x1080 (midX=%.1f largeX=%.1f)", scrubberMid.X, scrubberLarge.X)
	}

	tt.Resize(760, 520)
	tt.Advance(120 * time.Millisecond)
	lineSmall, ok := tt.Find("First line under city lights")
	if !ok {
		t.Fatalf("missing lyric line at 760x520, texts=%q", tt.Texts())
	}
	scrubberSmall, ok := tt.Find("Full View Playback Position")
	if !ok {
		t.Fatalf("missing scrubber at 760x520, texts=%q", tt.Texts())
	}
	volSmall, ok := tt.Find("Full View Volume")
	if !ok {
		t.Fatalf("missing volume control at 760x520, texts=%q", tt.Texts())
	}
	if lineSmall.H >= lineMid.H*0.85 {
		t.Fatalf("expected lyric line height to shrink at 760x520 (mid=%.1f small=%.1f)", lineMid.H, lineSmall.H)
	}
	if scrubberSmall.X >= scrubberMid.X || scrubberSmall.X < 36 {
		t.Fatalf("unexpected scrubber X at 760x520: smallX=%.1f midX=%.1f", scrubberSmall.X, scrubberMid.X)
	}
	if volSmall.Y+volSmall.H > 520 {
		t.Fatalf("expected volume control inside 760x520 viewport, bottom=%.1f", volSmall.Y+volSmall.H)
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Errorf("untracked signal reads: %v", u)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Errorf("static effects: %v", se)
	}
}

func TestFullViewExitKeepsCoverBackgroundColor(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 16, 16))
	for y := range 16 {
		for x := range 16 {
			img.SetRGBA(x, y, color.RGBA{R: 30, G: 230, B: 110, A: 255})
		}
	}
	var pngBuf bytes.Buffer
	if err := png.Encode(&pngBuf, img); err != nil {
		t.Fatalf("encode cover png: %v", err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(pngBuf.Bytes())
	}))
	defer srv.Close()

	lib := storage.NewStore(filepath.Join(t.TempDir(), "library.json"))
	t.Cleanup(lib.Close)
	art := artwork.NewCacheWithDir(t.TempDir())
	done := make(chan *ui.Bitmap, 1)
	art.Fetch(srv.URL+"/cover.png", func(bmp *ui.Bitmap) {
		done <- bmp
	})
	select {
	case bmp := <-done:
		if bmp == nil {
			t.Fatal("expected decoded cover bitmap")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out fetching cover bitmap")
	}

	st := state.NewStore(nil, nil, art, lib, domain.LibrarySnapshot{Volume: 0.75})
	st.CurrentTrack.Set(&domain.Track{
		ID:          "green-cover",
		Title:       "Emerald Sky",
		Artists:     []domain.ArtistRef{{ID: "UC1", Name: "Test Artist"}},
		Thumbnail:   srv.URL + "/cover.png",
		DurationSec: 200,
	})

	tt := ui.NewTester(appui.AppView(st), 1220, 780)
	tt.SetDark(true)
	tt.Advance(32 * time.Millisecond)

	st.OpenFullView(0)
	tt.Advance(350 * time.Millisecond)
	openPx := tt.Image().RGBAAt(24, 300)
	if int(openPx.G) <= int(openPx.R)+25 {
		t.Fatalf("expected green-tinted cover backdrop while Full View is open, got %v", openPx)
	}

	st.CloseFullView()
	tt.Advance(48 * time.Millisecond)
	exitPx := tt.Image().RGBAAt(24, 300)
	if int(exitPx.G) <= int(exitPx.R)+15 {
		t.Fatalf("expected cover backdrop to stay green-tinted during Full View exit transition, got %v (open=%v)", exitPx, openPx)
	}

	tt.Advance(220 * time.Millisecond)
	if st.FullViewOpen.Peek() {
		t.Fatal("expected FullViewOpen = false after exit completes")
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Errorf("untracked signal reads: %v", u)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Errorf("static effects: %v", se)
	}
}
