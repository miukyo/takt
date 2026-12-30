package state

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/miukyo/innertubex/pages"

	"takt/internal/domain"
	"takt/internal/ytmusic"
)

func TestPageCacheDiskRoundTripAndEpochGuard(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "pages")
	pc := newPageCache(dir)
	defer pc.Close()

	want := domain.BrowseData{
		Title: "Home",
		Sections: []domain.Section{
			{Title: "Quick Picks", Items: []domain.ShelfItem{{Kind: domain.KindSong, ID: "s1", Title: "Cached Song"}}},
		},
	}
	key := browseCacheKey(domain.Route{Kind: domain.RouteHome})
	pc.Put(key, want, &pages.PageContinuation{Token: "tok-1"})

	// Reopening from disk preserves payload and continuation across restarts.
	pc2 := newPageCache(dir)
	defer pc2.Close()
	if !pc2.HasKey(key) {
		t.Fatal("expected persisted key to exist after reopen")
	}
	var got domain.BrowseData
	cont, ok := pc2.Get(key, &got)
	if !ok {
		t.Fatal("expected disk cache hit after reopen")
	}
	if cont == nil || cont.Token != "tok-1" {
		t.Fatalf("expected persisted continuation tok-1, got %+v", cont)
	}
	if got.Title != want.Title || len(got.Sections) != 1 || got.Sections[0].Items[0].ID != "s1" {
		t.Fatalf("unexpected cached browse data: %+v", got)
	}

	// Deleting a disk file after clearing RAM immediately causes HasKey/Get to miss.
	diskOnlyKey := "browse:charts::"
	pc2.Put(diskOnlyKey, want, nil)
	if !pc2.HasKey(diskOnlyKey) {
		t.Fatal("expected diskOnlyKey to exist")
	}
	if err := os.Remove(pc2.disk.KeyPath(diskOnlyKey)); err != nil {
		t.Fatalf("remove diskOnlyKey: %v", err)
	}
	pc2.clearMem()
	if pc2.HasKey(diskOnlyKey) {
		t.Fatal("expected HasKey=false after deleting disk file and clearing RAM LRU")
	}
	if _, ok := pc2.Get(diskOnlyKey, &got); ok {
		t.Fatal("expected Get=false after deleting disk file and clearing RAM LRU")
	}

	// Clearing while a refresh job is in-flight must drop the stale write via epoch guard.
	started := make(chan struct{})
	release := make(chan struct{})
	var applied atomic.Bool
	pc2.Enqueue(key, func(context.Context) (any, *pages.PageContinuation, error) {
		close(started)
		<-release
		return domain.BrowseData{Title: "Stale"}, nil, nil
	}, func(any) {
		applied.Store(true)
	})

	<-started
	pc2.Clear()
	close(release)
	time.Sleep(50 * time.Millisecond)

	if applied.Load() {
		t.Fatal("expected in-flight refresh callback to be dropped after Clear")
	}
	if pc2.HasKey(key) {
		t.Fatal("expected cleared cache to remain empty after stale job completes")
	}
}

func TestPageCacheEnqueueDedupeAndCooldown(t *testing.T) {
	pc := newPageCache(t.TempDir())
	defer pc.Close()

	var calls atomic.Int32
	done := make(chan struct{}, 4)
	fetch := func(context.Context) (any, *pages.PageContinuation, error) {
		calls.Add(1)
		time.Sleep(30 * time.Millisecond)
		return domain.BrowseData{Title: "Fresh"}, nil, nil
	}
	onFresh := func(any) { done <- struct{}{} }

	pc.Enqueue("browse:home::", fetch, onFresh)
	pc.Enqueue("browse:home::", fetch, onFresh) // deduped while queued
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for background refresh")
	}
	pc.Enqueue("browse:home::", fetch, onFresh) // suppressed by cooldown
	time.Sleep(30 * time.Millisecond)

	if got := calls.Load(); got != 1 {
		t.Fatalf("expected 1 fetch due to dedupe+cooldown, got %d", got)
	}
}

func TestStoreLoadInitialCachedOnlyAndHydrateLibrary(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "pages")
	st1 := NewStore(nil, nil, nil, nil, domain.LibrarySnapshot{})
	st1.InitPageCache(dir)
	defer st1.ClosePageCache()

	homeRoute := domain.Route{Kind: domain.RouteHome, Title: "Home"}
	homeData := domain.BrowseData{
		Title: "Home",
		Sections: []domain.Section{
			{Title: "Hits", Items: []domain.ShelfItem{{Kind: domain.KindSong, ID: "t1", Title: "One"}}},
		},
	}
	st1.pages.Put(browseCacheKey(homeRoute), homeData, nil)
	st1.pages.Put(libPlaylistsCacheKey, []domain.PlaylistSummary{{ID: "VLPL1", PlaylistID: "PL1", Title: "Mix"}}, nil)
	st1.pages.Put(libAlbumsCacheKey, []domain.LibraryAlbum{{ID: "MPRE1", Title: "LP"}}, nil)
	st1.pages.Put(libArtistsCacheKey, []domain.LibraryArtist{{ID: "UC1", Name: "Ada"}}, nil)
	st1.pages.Put(libSongsCacheKey, []domain.Track{{ID: "s1", Title: "Track"}}, nil)

	albumRoute := domain.Route{Kind: domain.RouteAlbum, ID: "MPRE1", Title: "LP"}
	alb := domain.AlbumDetail{ID: "MPRE1", Title: "LP", Tracks: []domain.Track{{ID: "a1", Title: "Intro"}}}
	st1.pages.Put(detailCacheKey(albumRoute), alb, nil)

	// New store simulates cold restart.
	st2 := NewStore(nil, nil, nil, nil, domain.LibrarySnapshot{})
	st2.InitPageCache(dir)
	defer st2.ClosePageCache()

	if !st2.HasCachedRoute(homeRoute) {
		t.Fatal("expected HasCachedRoute(home) to return true from disk cache")
	}
	st2.LoadInitialCachedOnly()
	if got := st2.BrowseData.Peek(); got.Title != "Home" || len(got.Sections) != 1 || got.Sections[0].Title != "Hits" {
		t.Fatalf("LoadInitialCachedOnly BrowseData = %+v", got)
	}
	if st2.BrowseLoading.Peek() {
		t.Fatal("expected LoadInitialCachedOnly to clear BrowseLoading")
	}

	st2.hydrateCachedLibrary()
	if len(st2.UserPlaylists.Peek()) != 1 || st2.UserPlaylists.Peek()[0].PlaylistID != "PL1" {
		t.Fatalf("hydrated UserPlaylists = %+v", st2.UserPlaylists.Peek())
	}
	if len(st2.LibraryAlbums.Peek()) != 1 || len(st2.LibraryArtists.Peek()) != 1 || len(st2.LibrarySongs.Peek()) != 1 {
		t.Fatalf("hydrated library slices empty: albums=%d artists=%d songs=%d",
			len(st2.LibraryAlbums.Peek()), len(st2.LibraryArtists.Peek()), len(st2.LibrarySongs.Peek()))
	}

	gotDetail, ok := st2.getCachedDetail(albumRoute)
	gotAlb, isAlb := gotDetail.(*domain.AlbumDetail)
	if !ok || !isAlb || gotAlb.Title != "LP" {
		t.Fatalf("expected cached album detail, got (%v, %+v)", ok, gotDetail)
	}

	// Clearing page cache empties disk.
	st2.ClearPageCache()
	if st2.HasCachedRoute(homeRoute) {
		t.Fatal("expected ClearPageCache to remove cached home route")
	}
	raw, _ := json.Marshal(st2.PageCacheBytes.Peek())
	if string(raw) != "0" {
		t.Fatalf("expected PageCacheBytes=0 after ClearPageCache, got %s", raw)
	}
}

func TestStoreBrowseSWRQueueShowsLastCacheThenFreshNextVisit(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "pages")
	var serveV2 atomic.Bool
	homeBody := func(title string) string {
		return fmt.Sprintf(`{"contents":{"singleColumnBrowseResultsRenderer":{"tabs":[{"tabRenderer":{"selected":true,"content":{"sectionListRenderer":{"contents":[{"musicShelfRenderer":{"title":{"runs":[{"text":%q}]},"contents":[{"musicResponsiveListItemRenderer":{"flexColumns":[{"musicResponsiveListItemFlexColumnRenderer":{"text":{"runs":[{"text":"Song","navigationEndpoint":{"watchEndpoint":{"videoId":"vid11111111"}}}]}}},{"musicResponsiveListItemFlexColumnRenderer":{"text":{"runs":[{"text":"Artist"}]}}}]}}]}}]}}}}]}}}`, title)
	}
	hc := &http.Client{Transport: stateRoundTripFunc(func(r *http.Request) (*http.Response, error) {
		if serveV2.Load() {
			return fakeJSONResponse(http.StatusOK, homeBody("Shelf V2"), nil), nil
		}
		return fakeJSONResponse(http.StatusOK, homeBody("Shelf V1"), nil), nil
	})}
	yt := ytmusic.NewClientWithHTTP(hc)
	defer yt.Close()

	key := browseCacheKey(domain.Route{Kind: domain.RouteHome})

	// 1. First visit fetches and caches V1.
	st1 := NewStore(yt, nil, nil, nil, domain.LibrarySnapshot{})
	st1.InitPageCache(dir)
	st1.SetPoster(func(fn func()) { fn() }, nil)
	st1.LoadInitial()
	deadline := time.Now().Add(2 * time.Second)
	for st1.BrowseLoading.Peek() && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if got := st1.BrowseData.Peek(); len(got.Sections) == 0 || got.Sections[0].Title != "Shelf V1" {
		t.Fatalf("initial Home = %+v, want Shelf V1", got.Sections)
	}
	keyPath := st1.pages.disk.KeyPath(key)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(keyPath); err == nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if _, err := os.Stat(keyPath); err != nil {
		t.Fatalf("expected V1 cached on disk at %s: %v", keyPath, err)
	}
	st1.ClosePageCache()

	// 2. Restart shows V1 immediately while silently queuing V2 into disk cache without mutating live view.
	serveV2.Store(true)
	st2 := NewStore(yt, nil, nil, nil, domain.LibrarySnapshot{})
	st2.InitPageCache(dir)
	defer st2.ClosePageCache()
	st2.SetPoster(func(fn func()) { fn() }, nil)
	st2.LoadInitial()
	if st2.BrowseLoading.Peek() {
		t.Fatal("expected cached launch to leave BrowseLoading=false")
	}
	if got := st2.BrowseData.Peek(); len(got.Sections) == 0 || got.Sections[0].Title != "Shelf V1" {
		t.Fatalf("cached launch Home = %+v, want Shelf V1", got.Sections)
	}
	deadline = time.Now().Add(2 * time.Second)
	var cachedV2 bool
	for time.Now().Before(deadline) {
		var cached domain.BrowseData
		if _, ok := st2.pages.Get(key, &cached); ok && len(cached.Sections) > 0 && cached.Sections[0].Title == "Shelf V2" {
			cachedV2 = true
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !cachedV2 {
		t.Fatal("timed out waiting for background SWR refresh to cache Shelf V2")
	}
	if got := st2.BrowseData.Peek(); len(got.Sections) == 0 || got.Sections[0].Title != "Shelf V1" {
		t.Fatalf("background refresh must not overwrite active screen; got %+v", got.Sections)
	}

	// 3. Next visit / restart shows V2 immediately from cache.
	st3 := NewStore(nil, nil, nil, nil, domain.LibrarySnapshot{})
	st3.InitPageCache(dir)
	defer st3.ClosePageCache()
	st3.LoadInitialCachedOnly()
	if got := st3.BrowseData.Peek(); len(got.Sections) == 0 || got.Sections[0].Title != "Shelf V2" {
		t.Fatalf("next visit Home = %+v, want Shelf V2", got.Sections)
	}
}

func TestPageCacheHotMemoryLRUAndInvalidation(t *testing.T) {
	pc := newPageCache(filepath.Join(t.TempDir(), "pages"))
	defer pc.Close()

	want := domain.BrowseData{Title: "Hot"}
	hotKey := "browse:hot::"
	pc.Put(hotKey, want, &pages.PageContinuation{Token: "tok-hot"})
	if err := os.Remove(pc.disk.KeyPath(hotKey)); err != nil {
		t.Fatalf("remove hotKey disk file: %v", err)
	}

	// Served directly from RAM without hitting the removed disk file.
	if !pc.HasKey(hotKey) {
		t.Fatal("expected HasKey=true from hot memory LRU")
	}
	var got domain.BrowseData
	cont, ok := pc.Get(hotKey, &got)
	if !ok || got.Title != "Hot" || cont == nil || cont.Token != "tok-hot" {
		t.Fatalf("expected hot LRU hit, ok=%v got=%+v cont=%+v", ok, got, cont)
	}

	// Delete evicts from RAM immediately.
	pc.Delete(hotKey)
	if pc.HasKey(hotKey) {
		t.Fatal("expected Delete to evict from hot memory LRU")
	}

	// Exceeding pageCacheMemEntries evicts oldest entries from RAM.
	for i := range pageCacheMemEntries + 3 {
		k := fmt.Sprintf("browse:k%d::", i)
		pc.Put(k, domain.BrowseData{Title: fmt.Sprintf("P%d", i)}, nil)
	}
	pc.mu.Lock()
	memLen := pc.memOrder.Len()
	_, oldestInMem := pc.memItems["browse:k0::"]
	pc.mu.Unlock()
	if memLen != pageCacheMemEntries {
		t.Fatalf("expected mem LRU bounded at %d, got %d", pageCacheMemEntries, memLen)
	}
	if oldestInMem {
		t.Fatal("expected oldest entry evicted from hot memory LRU")
	}

	pc.Clear()
	pc.mu.Lock()
	memAfterClear := pc.memOrder.Len()
	pc.mu.Unlock()
	if memAfterClear != 0 {
		t.Fatalf("expected Clear to empty hot memory LRU, got %d", memAfterClear)
	}
}
