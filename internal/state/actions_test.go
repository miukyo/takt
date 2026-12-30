package state

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/miukyo/innertubex/pages"

	"takt/internal/auth"
	"takt/internal/domain"
	"takt/internal/player"
	"takt/internal/storage"
	"takt/internal/ytmusic"
)

type testSecretBackend struct {
	data map[string][]byte
}

func (b *testSecretBackend) Get(key string) ([]byte, error) {
	v, ok := b.data[key]
	if !ok {
		return nil, auth.ErrNotFound
	}
	return bytes.Clone(v), nil
}

func (b *testSecretBackend) Set(key string, value []byte) error {
	if b.data == nil {
		b.data = make(map[string][]byte)
	}
	b.data[key] = bytes.Clone(value)
	return nil
}

func (b *testSecretBackend) Delete(key string) error {
	delete(b.data, key)
	return nil
}

func TestSidebarIDForRoute(t *testing.T) {
	cases := []struct {
		route domain.Route
		want  string
	}{
		{domain.Route{Kind: domain.RouteHome}, "home"},
		{domain.Route{Kind: domain.RouteCharts}, "charts"},
		{domain.Route{Kind: domain.RouteMoods}, "moods"},
		{domain.Route{Kind: domain.RouteSearch}, "search"},
		{domain.Route{Kind: domain.RouteFavorites}, "favorites"},
		{domain.Route{Kind: domain.RouteRecent}, "recent"},
		{domain.Route{Kind: domain.RouteLibraryAlbums}, "lib-albums"},
		{domain.Route{Kind: domain.RouteLibraryArtists}, "lib-artists"},
		{domain.Route{Kind: domain.RouteLibrarySongs}, "lib-songs"},
		{domain.Route{Kind: domain.RouteLibraryPlaylists}, "lib-playlists"},
		{domain.Route{Kind: domain.RouteBrowse, ID: "VL1", Title: "Songs"}, ""},
		{domain.Route{Kind: domain.RouteAlbum, ID: "MPRE1"}, ""},
		{domain.Route{Kind: domain.RouteArtist, ID: "UC1"}, ""},
		{domain.Route{Kind: domain.RoutePlaylist, ID: "PL1"}, ""},
		{domain.Route{Kind: domain.RoutePodcast, ID: "POD1"}, ""},
		{domain.Route{Kind: domain.RouteKind(999)}, ""},
	}
	for _, tc := range cases {
		if got := SidebarIDForRoute(tc.route); got != tc.want {
			t.Errorf("SidebarIDForRoute(%v) = %q, want %q", tc.route.Kind, got, tc.want)
		}
	}
}

func TestArtistSeeAllAndDetailSidebarHighlights(t *testing.T) {
	st := NewStore(nil, nil, nil, nil, domain.LibrarySnapshot{})

	for _, kind := range []domain.RouteKind{
		domain.RouteAlbum,
		domain.RouteArtist,
		domain.RoutePlaylist,
		domain.RoutePodcast,
	} {
		st.Navigate(domain.Route{Kind: kind, ID: fmt.Sprintf("id-%d", kind), Title: fmt.Sprintf("route-%d", kind)})
		if got := st.SidebarID.Peek(); got != "" {
			t.Fatalf("detail route %v set SidebarID = %q, want empty", kind, got)
		}
	}

	// Simulate clicking "See All" from an Artist page to open RouteBrowse.
	st.Navigate(domain.Route{Kind: domain.RouteArtist, ID: "UC1", Title: "Artist"})
	browse := domain.Route{Kind: domain.RouteBrowse, ID: "VL_SONGS", Params: "params-1", Title: "Songs"}
	st.Navigate(browse)
	if got := st.Route.Peek(); got != browse {
		t.Fatalf("Route = %+v, want %+v", got, browse)
	}
	if got := st.SidebarID.Peek(); got != "" {
		t.Fatalf("SidebarID on RouteBrowse = %q, want empty", got)
	}

	// Empty sidebar ID must not hijack navigation.
	st.SelectSidebar("")
	if got := st.Route.Peek(); got != browse {
		t.Fatalf("SelectSidebar(\"\") changed Route to %+v, want %+v", got, browse)
	}

	// Going back returns to the artist page with no sidebar highlight.
	st.GoBack()
	if got := st.Route.Peek().Kind; got != domain.RouteArtist {
		t.Fatalf("after GoBack Route.Kind = %v, want %v", got, domain.RouteArtist)
	}
	if got := st.SidebarID.Peek(); got != "" {
		t.Fatalf("after GoBack SidebarID = %q, want empty", got)
	}
}

func TestHomeFeedCache(t *testing.T) {
	st := NewStore(nil, nil, nil, nil, domain.LibrarySnapshot{})
	st.InitPageCache(t.TempDir())
	defer st.ClosePageCache()
	homeData := domain.BrowseData{
		Title: "Home",
		Sections: []domain.Section{
			{Title: "Quick Picks", Items: []domain.ShelfItem{{Kind: domain.KindSong, ID: "v1", Title: "Song 1"}}},
		},
	}
	relaxData := domain.BrowseData{
		Title:      "Home",
		ActiveChip: "relax-1",
		Sections: []domain.Section{
			{Title: "Chill Mix", Items: []domain.ShelfItem{{Kind: domain.KindSong, ID: "v2", Title: "Song 2"}}},
		},
	}
	st.setCachedHomeEntry("", homeData, &pages.PageContinuation{Token: "next-home"})
	st.setCachedHomeEntry("relax-1", relaxData, nil)

	// Leaving Home and overwriting BrowseData, then returning should restore cache immediately.
	st.Navigate(domain.Route{Kind: domain.RouteCharts, Title: "Charts"})
	st.BrowseData.Set(domain.BrowseData{Title: "Charts"})
	st.BrowseLoading.Set(true)
	st.BrowseLoadingMore.Set(true)
	st.BrowseErr.Set("stale error")

	st.Navigate(domain.Route{Kind: domain.RouteHome, Title: "Home"})
	if st.BrowseLoading.Peek() {
		t.Fatal("expected cached Home navigation to clear BrowseLoading")
	}
	if st.BrowseLoadingMore.Peek() {
		t.Fatal("expected cached Home navigation to clear BrowseLoadingMore")
	}
	if !st.BrowseHasMore.Peek() {
		t.Fatal("expected cached Home navigation to restore BrowseHasMore")
	}
	if st.BrowseErr.Peek() != "" {
		t.Fatalf("expected cached Home navigation to clear BrowseErr, got %q", st.BrowseErr.Peek())
	}
	got := st.BrowseData.Peek()
	if got.Title != "Home" || len(got.Sections) != 1 || got.Sections[0].Title != "Quick Picks" {
		t.Fatalf("cached Home BrowseData = %+v, want Quick Picks", got)
	}

	// Selecting a cached Home chip also serves from cache immediately and updates BrowseHasMore.
	st.SelectHomeChip(domain.BrowseLink{Title: "Relax", Params: "relax-1"})
	if st.BrowseHasMore.Peek() {
		t.Fatal("expected cached Home chip without continuation to clear BrowseHasMore")
	}
	got = st.BrowseData.Peek()
	if len(got.Sections) != 1 || got.Sections[0].Title != "Chill Mix" {
		t.Fatalf("cached Home chip BrowseData = %+v, want Chill Mix", got)
	}
}

func TestClearSearchResetsStateAndSuggestions(t *testing.T) {
	st := NewStore(nil, nil, nil, nil, domain.LibrarySnapshot{})
	st.SearchQuery.Set("ambient")
	st.SearchSubmitted.Set("ambient")
	st.SearchResults.Set([]domain.Section{
		{Title: "Songs", Items: []domain.ShelfItem{{Kind: domain.KindSong, ID: "v1", Title: "Song"}}},
	})
	st.SearchLoading.Set(true)
	st.SearchLoadingMore.Set(true)
	st.SearchErr.Set("boom")
	st.SearchHasMore.Set(true)
	st.SearchSuggestions.Set([]string{"ambient beats", "ambient jazz"})

	st.ClearSearch()

	if st.SearchQuery.Peek() != "" {
		t.Fatalf("SearchQuery = %q, want empty", st.SearchQuery.Peek())
	}
	if st.SearchSubmitted.Peek() != "" {
		t.Fatalf("SearchSubmitted = %q, want empty", st.SearchSubmitted.Peek())
	}
	if len(st.SearchResults.Peek()) != 0 {
		t.Fatalf("SearchResults len = %d, want 0", len(st.SearchResults.Peek()))
	}
	if st.SearchLoading.Peek() || st.SearchLoadingMore.Peek() {
		t.Fatal("expected SearchLoading and SearchLoadingMore cleared")
	}
	if st.SearchErr.Peek() != "" {
		t.Fatalf("SearchErr = %q, want empty", st.SearchErr.Peek())
	}
	if st.SearchHasMore.Peek() {
		t.Fatal("expected SearchHasMore cleared")
	}
	if len(st.SearchSuggestions.Peek()) != 0 {
		t.Fatalf("SearchSuggestions len = %d, want 0", len(st.SearchSuggestions.Peek()))
	}
}

func TestAuthSignInRestoreAndSignOut(t *testing.T) {
	sessionPath := filepath.Join(t.TempDir(), "session.enc")
	secrets := &testSecretBackend{}
	authStore := auth.NewStore(sessionPath, secrets)

	st := NewStore(nil, nil, nil, nil, domain.LibrarySnapshot{})
	st.InitPageCache(t.TempDir())
	defer st.ClosePageCache()
	st.SetPoster(func(fn func()) { fn() }, nil)
	st.SetAuthStore(authStore)
	st.setCachedHomeEntry("", domain.BrowseData{Title: "Home"}, nil)

	st.SetWebViewLoginFunc(func(_ *mygo.Window, _ func(string), onDone func(auth.WebViewLoginResult, error)) func() {
		go onDone(auth.WebViewLoginResult{CookieHeader: "SAPISID=test-sap; SID=test-sid"}, nil)
		return func() {}
	})

	st.SignInWithWebView()
	deadline := time.Now().Add(2 * time.Second)
	for !st.IsSignedInPeek() && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if !st.IsSignedInPeek() {
		t.Fatalf("expected signed-in state after SignInWithWebView, err=%q", st.AuthErr.Peek())
	}
	if acct := st.Account.Peek(); acct == nil || acct.Source != "WebView" {
		t.Fatalf("unexpected account after sign-in: %+v", acct)
	}
	if _, ok := st.GetCachedHome(""); ok {
		t.Fatal("expected homeCache cleared after sign-in")
	}

	// Restore into a fresh Store backed by the same encrypted store and secret backend.
	restored := NewStore(nil, nil, nil, nil, domain.LibrarySnapshot{})
	restored.InitPageCache(t.TempDir())
	defer restored.ClosePageCache()
	restored.SetAuthStore(auth.NewStore(sessionPath, secrets))
	restored.RestoreSavedSession()
	if !restored.IsSignedInPeek() {
		t.Fatal("expected RestoreSavedSession to restore signed-in account")
	}
	if got := restored.Account.Peek(); got == nil || got.Source != "WebView" {
		t.Fatalf("unexpected restored account: %+v", got)
	}

	// SignOut clears account, home cache, and encrypted session on disk.
	restored.setCachedHomeEntry("", domain.BrowseData{Title: "Authed Home"}, nil)
	restored.SignOut()
	if restored.IsSignedInPeek() {
		t.Fatal("expected signed-out state after SignOut")
	}
	if _, ok := restored.GetCachedHome(""); ok {
		t.Fatal("expected homeCache cleared after SignOut")
	}
	if _, ok, err := authStore.Load(); err != nil || ok {
		t.Fatalf("expected encrypted session cleared after SignOut, ok=%v err=%v", ok, err)
	}
}

func TestHistorySyncAndMerge(t *testing.T) {
	st := NewStore(nil, nil, nil, nil, domain.LibrarySnapshot{
		Recent: []domain.Track{{ID: "old1", Title: "Old Persisted"}},
	})
	st.SetPoster(func(fn func()) { fn() }, nil)
	st.Account.Set(&domain.AccountInfo{Name: "Tester", Source: "WebView"})
	st.RecordRecent(domain.Track{ID: "sess1", Title: "Session Track"})

	st.SetHistoryFetcher(func(context.Context) (ytmusic.HistoryPage, error) {
		return ytmusic.HistoryPage{
			Tracks: []domain.Track{
				{ID: "rem1", Title: "Remote One"},
				{ID: "sess1", Title: "Session Track Dup"},
				{ID: "rem2", Title: "Remote Two"},
			},
		}, nil
	})

	st.SyncHistory()
	deadline := time.Now().Add(2 * time.Second)
	for st.HistorySyncedAt.Peek() == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if st.HistorySyncedAt.Peek() == 0 {
		t.Fatalf("expected HistorySyncedAt set, err=%q", st.HistorySyncErr.Peek())
	}
	got := st.Recent.Peek()
	wantIDs := []string{"sess1", "rem1", "rem2", "old1"}
	if len(got) != len(wantIDs) {
		t.Fatalf("len(Recent) = %d, want %d (%+v)", len(got), len(wantIDs), got)
	}
	for i, w := range wantIDs {
		if got[i].ID != w {
			t.Fatalf("Recent[%d].ID = %q, want %q", i, got[i].ID, w)
		}
	}
}

func TestPlaylistSyncSidebarAndSignOut(t *testing.T) {
	st := NewStore(nil, nil, nil, nil, domain.LibrarySnapshot{})
	st.SetPoster(func(fn func()) { fn() }, nil)
	st.Account.Set(&domain.AccountInfo{Name: "Tester", Source: "WebView"})
	st.SetPlaylistsFetcher(func(_ context.Context, acct string) ([]domain.PlaylistSummary, error) {
		if acct != "Tester" {
			t.Fatalf("fetcher acct = %q, want Tester", acct)
		}
		return []domain.PlaylistSummary{
			{ID: "VLLM", PlaylistID: "LM", Title: "Liked Music", IsSystem: true},
			{ID: "VLPL_OWN", PlaylistID: "PL_OWN", Title: "My Mix", Author: "Tester", Editable: true},
			{ID: "VLPL_OTHER", PlaylistID: "PL_OTHER", Title: "Other Mix", Author: "Bob", Editable: false},
		}, nil
	})

	st.SyncPlaylists()
	deadline := time.Now().Add(2 * time.Second)
	for st.PlaylistsSyncedAt.Peek() == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if st.PlaylistsSyncedAt.Peek() == 0 {
		t.Fatalf("expected PlaylistsSyncedAt set, err=%q", st.PlaylistsSyncErr.Peek())
	}
	if len(st.SidebarPlaylistsPeek()) != 2 {
		t.Fatalf("len(SidebarPlaylists) = %d, want 2 (LM excluded because Favorites is Liked Music): %+v", len(st.SidebarPlaylistsPeek()), st.SidebarPlaylistsPeek())
	}
	if editable := st.EditablePlaylists(); len(editable) != 1 || editable[0].PlaylistID != "PL_OWN" {
		t.Fatalf("EditablePlaylists = %+v, want only PL_OWN", editable)
	}
	if !st.IsPlaylistInLibraryPeek("VLPL_OTHER") {
		t.Fatal("expected VLPL_OTHER normalized match in library")
	}

	st.SelectSidebar(SidebarPlaylistPrefix + "PL_OWN")
	if got := st.Route.Peek(); got.Kind != domain.RoutePlaylist || got.ID != "PL_OWN" || got.Title != "My Mix" {
		t.Fatalf("SelectSidebar route = %+v, want RoutePlaylist PL_OWN My Mix", got)
	}
	if got := st.SidebarID.Peek(); got != "pl:PL_OWN" {
		t.Fatalf("SidebarID = %q, want pl:PL_OWN", got)
	}

	// Unknown playlist does not highlight a sidebar item.
	st.Navigate(domain.Route{Kind: domain.RoutePlaylist, ID: "PL_UNKNOWN", Title: "Unknown"})
	if got := st.SidebarID.Peek(); got != "" {
		t.Fatalf("SidebarID on unknown playlist = %q, want empty", got)
	}

	// SignOut clears synced playlists and closes playlist dialogs.
	st.PlaylistCreateOpen.Set(true)
	st.PlaylistEditOpen.Set(true)
	st.PlaylistPickerOpen.Set(true)
	st.SignOut()
	if len(st.UserPlaylists.Peek()) != 0 || st.PlaylistsSyncedAt.Peek() != 0 {
		t.Fatal("expected synced playlists cleared on SignOut")
	}
	if st.PlaylistCreateOpen.Peek() || st.PlaylistEditOpen.Peek() || st.PlaylistPickerOpen.Peek() {
		t.Fatal("expected playlist dialogs closed on SignOut")
	}
}

func TestComputeMoveSuccessor(t *testing.T) {
	tracks := []domain.Track{
		{ID: "v1", SetVideoID: "S1"},
		{ID: "v2", SetVideoID: "S2"},
		{ID: "v3", SetVideoID: "S3"},
	}

	target, succ, err := computeMoveSuccessor(tracks, 2, -1)
	if err != nil || target != 1 || succ == nil || *succ != "S2" {
		t.Fatalf("move up 2->1 = (%d, %v, %v), want (1, S2, nil)", target, succ, err)
	}
	target, succ, err = computeMoveSuccessor(tracks, 0, 1)
	if err != nil || target != 1 || succ == nil || *succ != "S3" {
		t.Fatalf("move down 0->1 = (%d, %v, %v), want (1, S3, nil)", target, succ, err)
	}
	target, succ, err = computeMoveSuccessor(tracks, 1, 1)
	if err != nil || target != 2 || succ != nil {
		t.Fatalf("move down 1->2 = (%d, %v, %v), want (2, nil, nil)", target, succ, err)
	}
	if _, _, err := computeMoveSuccessor(tracks, 0, -1); err == nil {
		t.Fatal("expected error moving first track up")
	}
	if _, _, err := computeMoveSuccessor(tracks, 2, 1); err == nil {
		t.Fatal("expected error moving last track down")
	}
	if _, _, err := computeMoveSuccessor(tracks, 1, 2); err == nil {
		t.Fatal("expected error for invalid delta")
	}
	noSet := []domain.Track{{ID: "a"}, {ID: "b"}}
	if _, _, err := computeMoveSuccessor(noSet, 0, 1); err == nil {
		t.Fatal("expected error when setVideoId missing")
	}
}

func TestFavoritesLikedMusicSyncAndToggle(t *testing.T) {
	st := NewStore(nil, nil, nil, nil, domain.LibrarySnapshot{})
	st.SetPoster(func(fn func()) { fn() }, nil)

	// Signed-out toggle updates Favorites locally without remote mutators.
	tr1 := domain.Track{ID: "t1", Title: "Song One"}
	tr2 := domain.Track{ID: "t2", Title: "Song Two"}
	st.ToggleFavorite(tr1)
	if !st.IsFavoritePeek("t1") {
		t.Fatal("expected t1 in local Favorites")
	}

	// Redirect RoutePlaylist("LM") to RouteFavorites.
	st.Navigate(domain.Route{Kind: domain.RoutePlaylist, ID: "VLLM", Title: "Liked Music"})
	if got := st.Route.Peek(); got.Kind != domain.RouteFavorites {
		t.Fatalf("Navigate(VLLM) route = %+v, want RouteFavorites", got)
	}

	// Signed-in sync pulls remote Liked Music and deduplicates.
	st.Account.Set(&domain.AccountInfo{Name: "Tester", Source: "WebView"})
	st.SetFavoritesFetcher(func(context.Context) ([]domain.Track, error) {
		return []domain.Track{tr2, tr2}, nil
	})
	var likedIDs, unlikedIDs []string
	failUnlike := false
	st.SetLikeMutators(
		func(_ context.Context, id string) error {
			likedIDs = append(likedIDs, id)
			return nil
		},
		func(_ context.Context, id string) error {
			unlikedIDs = append(unlikedIDs, id)
			if failUnlike {
				return errors.New("network down")
			}
			return nil
		},
	)

	st.SyncFavorites()
	deadline := time.Now().Add(2 * time.Second)
	for st.FavoritesSyncedAt.Peek() == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if got := st.Favorites.Peek(); len(got) != 1 || got[0].ID != "t2" {
		t.Fatalf("Favorites after sync = %+v, want only t2", got)
	}

	// Like t1 remotely.
	st.ToggleFavorite(tr1)
	deadline = time.Now().Add(2 * time.Second)
	for len(likedIDs) == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if len(likedIDs) != 1 || likedIDs[0] != "t1" || !st.IsFavoritePeek("t1") {
		t.Fatalf("expected t1 liked remotely, likedIDs=%v isFav=%v", likedIDs, st.IsFavoritePeek("t1"))
	}

	// Unlike t1 with failure -> optimistic removal rolls back cleanly.
	failUnlike = true
	st.ToggleFavorite(tr1)
	deadline = time.Now().Add(2 * time.Second)
	for !st.IsFavoritePeek("t1") && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if len(unlikedIDs) != 1 || unlikedIDs[0] != "t1" || !st.IsFavoritePeek("t1") {
		t.Fatalf("expected failed unlike to roll back t1, unlikedIDs=%v isFav=%v", unlikedIDs, st.IsFavoritePeek("t1"))
	}

	// SignOut resets favorites sync status.
	st.SignOut()
	if st.FavoritesSyncedAt.Peek() != 0 || st.FavoritesSyncing.Peek() {
		t.Fatal("expected Favorites sync reset on SignOut")
	}
}

func TestPlaybackQueueAndPositionPersistAcrossRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "library.json")
	lib := storage.NewStore(path)
	saved := domain.LibrarySnapshot{Volume: 0.65}
	eng := player.NewEngine(nil, nil, saved)
	st := NewStore(nil, eng, nil, lib, saved)
	st.SetPoster(func(fn func()) { fn() }, nil)

	tracks := []domain.Track{
		{ID: "a", Title: "First", DurationSec: 180},
		{ID: "b", Title: "Second", DurationSec: 200},
		{ID: "c", Title: "Third", DurationSec: 220},
	}
	eng.PlayTracks(tracks, 1, false)
	if tr := st.CurrentTrack.Peek(); tr == nil || tr.ID != "b" || st.QueueIndex.Peek() != 1 || len(st.Queue.Peek()) != 3 {
		t.Fatalf("state did not observe playing queue: track=%+v index=%d queue=%+v", tr, st.QueueIndex.Peek(), st.Queue.Peek())
	}
	lib.Close()
	eng.Close()

	loaded := storage.NewStore(path).Load()
	if len(loaded.Queue) != 3 || loaded.Queue[0].ID != "a" || loaded.Queue[1].ID != "b" || loaded.Queue[2].ID != "c" || loaded.QueueIndex != 1 {
		t.Fatalf("queue was not persisted: %+v", loaded)
	}

	// Reopen with the saved queue and seek while still in the restored paused state.
	eng2 := player.NewEngine(nil, nil, loaded)
	lib2 := storage.NewStore(path)
	st2 := NewStore(nil, eng2, nil, lib2, loaded)
	st2.SetPoster(func(fn func()) { fn() }, nil)
	if tr := st2.CurrentTrack.Peek(); tr == nil || tr.ID != "b" {
		t.Fatalf("restored state current track = %+v, want b", tr)
	}
	if st2.Playing.Peek() || st2.QueueIndex.Peek() != 1 || st2.DurationSec.Peek() != 200 {
		t.Fatalf("unexpected restored playback state: playing=%v index=%d duration=%v", st2.Playing.Peek(), st2.QueueIndex.Peek(), st2.DurationSec.Peek())
	}
	eng2.Seek(42 * time.Second)
	if st2.PositionSec.Peek() != 42 {
		t.Fatalf("restored seek position = %v, want 42", st2.PositionSec.Peek())
	}
	st2.FlushPlayback()
	lib2.Close()
	eng2.Close()

	loaded2 := storage.NewStore(path).Load()
	if loaded2.QueueIndex != 1 || len(loaded2.Queue) != 3 || loaded2.PlaybackPositionMs != 42000 {
		t.Fatalf("playback position was not persisted: %+v", loaded2)
	}
	eng3 := player.NewEngine(nil, nil, loaded2)
	defer eng3.Close()
	snap := eng3.Snapshot()
	if snap.Current == nil || snap.Current.ID != "b" || snap.Position != 42*time.Second || snap.Playing {
		t.Fatalf("engine did not restore queue/position paused: %+v", snap)
	}
}

func TestLibrarySyncAndMutations(t *testing.T) {
	st := NewStore(nil, nil, nil, nil, domain.LibrarySnapshot{})
	st.SetPoster(func(fn func()) { fn() }, nil)

	alb := domain.LibraryAlbum{ID: "MPRE1", PlaylistID: "OLAK5uy_alb1", Title: "Night Album"}
	art := domain.LibraryArtist{ID: "MPLAUCart1", Name: "Echo Artist"}
	song := domain.Track{ID: "sng1", Title: "Library Song"}

	// Signed-out toggle opens auth dialog without mutating library lists.
	st.ToggleAlbumLibrary(alb)
	if !st.AuthDialog.Peek() || len(st.LibraryAlbums.Peek()) != 0 {
		t.Fatalf("expected signed-out ToggleAlbumLibrary to open AuthDialog")
	}
	st.CloseAuthDialog()

	// Sign in and sync all three library collections.
	st.Account.Set(&domain.AccountInfo{Name: "Tester", Source: "WebView"})
	st.SetLibraryFetchers(
		func(context.Context) ([]domain.LibraryAlbum, error) { return []domain.LibraryAlbum{alb}, nil },
		func(context.Context) ([]domain.LibraryArtist, error) {
			return []domain.LibraryArtist{{ID: "UCart1", Name: "Echo Artist", Subscribed: true}}, nil
		},
		func(context.Context) ([]domain.Track, error) { return []domain.Track{song, song}, nil },
	)

	var subIDs, unsubIDs, addAlbIDs, remAlbIDs, editTokens []string
	failUnsub := true
	st.SetLibraryMutators(
		func(_ context.Context, id string) error { subIDs = append(subIDs, id); return nil },
		func(_ context.Context, id string) error {
			unsubIDs = append(unsubIDs, id)
			if failUnsub {
				return errors.New("boom")
			}
			return nil
		},
		func(_ context.Context, plID string) error { addAlbIDs = append(addAlbIDs, plID); return nil },
		func(_ context.Context, plID string) error { remAlbIDs = append(remAlbIDs, plID); return nil },
		func(_ context.Context, tok string) error { editTokens = append(editTokens, tok); return nil },
		func(_ context.Context, _ string) (string, string, error) { return "TOK_ADD", "TOK_REM", nil },
	)

	st.SyncLibrary()
	deadline := time.Now().Add(2 * time.Second)
	for st.LibrarySyncedAt.Peek() == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if !st.IsAlbumInLibraryPeek("MPRE1", "") {
		t.Fatal("expected album in library after sync")
	}
	if !st.IsArtistSubscribedPeek("MPLAUCart1") {
		t.Fatal("expected artist subscribed after sync (MPLAUC normalized)")
	}
	if len(st.LibrarySongs.Peek()) != 1 || !st.IsSongInLibraryPeek("sng1") {
		t.Fatalf("expected deduplicated library song, got %+v", st.LibrarySongs.Peek())
	}

	// Failed unsubscribe rolls back to subscribed.
	st.ToggleArtistSubscription(art)
	deadline = time.Now().Add(2 * time.Second)
	for !st.IsArtistSubscribedPeek("UCart1") && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if len(unsubIDs) != 1 || unsubIDs[0] != "UCart1" || !st.IsArtistSubscribedPeek("UCart1") {
		t.Fatalf("expected failed unsubscribe rollback, unsubIDs=%v sub=%v", unsubIDs, st.IsArtistSubscribedPeek("UCart1"))
	}

	// Remove then re-add album.
	st.ToggleAlbumLibrary(alb)
	deadline = time.Now().Add(2 * time.Second)
	for len(remAlbIDs) == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if st.IsAlbumInLibraryPeek("MPRE1", "") || remAlbIDs[0] != "OLAK5uy_alb1" {
		t.Fatalf("expected album removed, remAlbIDs=%v", remAlbIDs)
	}
	st.ToggleAlbumLibrary(alb)
	deadline = time.Now().Add(2 * time.Second)
	for len(addAlbIDs) == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if !st.IsAlbumInLibraryPeek("MPRE1", "") || addAlbIDs[0] != "OLAK5uy_alb1" {
		t.Fatalf("expected album re-added, addAlbIDs=%v", addAlbIDs)
	}

	// Remove song resolves token and calls feedback.
	st.ToggleSongLibrary(song)
	deadline = time.Now().Add(2 * time.Second)
	for len(editTokens) == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if len(editTokens) != 1 || editTokens[0] != "TOK_REM" || st.IsSongInLibraryPeek("sng1") {
		t.Fatalf("expected song removed with TOK_REM, tokens=%v", editTokens)
	}

	// Subscribe new artist.
	failUnsub = false
	st.ToggleArtistSubscription(domain.LibraryArtist{ID: "UCnew", Name: "New Artist"})
	deadline = time.Now().Add(2 * time.Second)
	for len(subIDs) == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if len(subIDs) != 1 || subIDs[0] != "UCnew" || !st.IsArtistSubscribedPeek("UCnew") {
		t.Fatalf("expected UCnew subscribed, subIDs=%v", subIDs)
	}

	// SignOut clears synced library collections.
	st.SignOut()
	if len(st.LibraryAlbums.Peek()) != 0 || len(st.LibraryArtists.Peek()) != 0 || len(st.LibrarySongs.Peek()) != 0 || st.LibrarySyncedAt.Peek() != 0 {
		t.Fatal("expected library collections cleared on SignOut")
	}
}

func TestLoadBrowseDeadlineExceededClearsSpinnerAndSetsError(t *testing.T) {
	hc := &http.Client{Transport: stateRoundTripFunc(func(r *http.Request) (*http.Response, error) {
		<-r.Context().Done()
		return nil, r.Context().Err()
	})}
	yt := ytmusic.NewClientWithHTTP(hc)
	defer yt.Close()

	st := NewStore(yt, nil, nil, nil, domain.LibrarySnapshot{})
	st.navTimeout = 40 * time.Millisecond
	st.SetPoster(func(fn func()) { fn() }, nil)

	st.loadBrowse(domain.Route{Kind: domain.RouteHome, Title: "Home"}, true)
	deadline := time.Now().Add(2 * time.Second)
	for st.BrowseLoading.Peek() && time.Now().Before(deadline) {
		time.Sleep(15 * time.Millisecond)
	}
	if st.BrowseLoading.Peek() {
		t.Fatal("expected BrowseLoading=false on DeadlineExceeded")
	}
	if !strings.Contains(st.BrowseErr.Peek(), "Unable to load content") {
		t.Fatalf("BrowseErr = %q, want Unable to load content", st.BrowseErr.Peek())
	}

	// Verify Canceled does not overwrite BrowseErr for a superseded load.
	startedCh := make(chan struct{})
	var startOnce, blockOnce sync.Once
	blockCh := make(chan struct{})
	hc2 := &http.Client{Transport: stateRoundTripFunc(func(r *http.Request) (*http.Response, error) {
		if !strings.Contains(r.URL.Path, "youtubei/v1/browse") {
			return fakeJSONResponse(http.StatusOK, ")]}'\n[]", nil), nil
		}
		startOnce.Do(func() { close(startedCh) })
		<-r.Context().Done()
		blockOnce.Do(func() { close(blockCh) })
		return nil, r.Context().Err()
	})}
	yt2 := ytmusic.NewClientWithHTTP(hc2)
	defer yt2.Close()
	st2 := NewStore(yt2, nil, nil, nil, domain.LibrarySnapshot{})
	st2.SetPoster(func(fn func()) { fn() }, nil)
	st2.loadBrowse(domain.Route{Kind: domain.RouteHome, Title: "Home"}, true)
	select {
	case <-startedCh:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for request start")
	}
	st2.cancelMu.Lock()
	cancel := st2.navCancel
	st2.cancelMu.Unlock()
	cancel()
	select {
	case <-blockCh:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for canceled request")
	}
	time.Sleep(30 * time.Millisecond)
	if st2.BrowseErr.Peek() != "" {
		t.Fatalf("expected silent return on context.Canceled, got BrowseErr=%q", st2.BrowseErr.Peek())
	}
}
