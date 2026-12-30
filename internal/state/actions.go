package state

import (
	"context"
	"errors"
	"io"
	"net"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/miukyo/innertubex"
	"github.com/miukyo/innertubex/pages"

	"takt/internal/domain"
	"takt/internal/integrations/spotify"
	"takt/internal/storage"
	"takt/internal/ytmusic"
	"takt/plugins/amlyrics"
)

const transientLoadRetryDelay = 350 * time.Millisecond

func isTransientLoadError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, innertubex.ErrSessionChanged) ||
		errors.Is(err, io.EOF) ||
		errors.Is(err, io.ErrUnexpectedEOF) ||
		errors.Is(err, syscall.ECONNRESET) {
		return true
	}
	var netErr net.Error
	if errors.As(err, &netErr) {
		return true
	}
	var statusErr *innertubex.HTTPStatusError
	if errors.As(err, &statusErr) {
		return statusErr.StatusCode == 429 || statusErr.StatusCode >= 500
	}
	return false
}

func waitLoadRetry(ctx context.Context) bool {
	t := time.NewTimer(transientLoadRetryDelay)
	defer t.Stop()
	select {
	case <-t.C:
		return true
	case <-ctx.Done():
		return false
	}
}

// LoadInitial fetches the initial route once when the app opens (using SWR cache when available).
func (s *Store) LoadInitial() {
	if s.YT == nil {
		return
	}
	if !s.loadedInit.CompareAndSwap(false, true) {
		return
	}
	s.loadRoute(s.Route.Peek(), false)
}

// LoadInitialCachedOnly synchronously paints the cached initial route without starting
// an unauthenticated network fetch (used on launch while auth restores off the main thread).
func (s *Store) LoadInitialCachedOnly() bool {
	r := s.Route.Peek()
	switch r.Kind {
	case domain.RouteHome, domain.RouteCharts, domain.RouteMoods, domain.RouteBrowse:
		var cached domain.BrowseData
		cont, ok := s.pages.Get(browseCacheKey(r), &cached)
		if !ok {
			return false
		}
		s.cancelMu.Lock()
		s.browseCont = cont
		s.cancelMu.Unlock()
		s.BrowseLoadingMore.Set(false)
		s.BrowseErr.Set("")
		s.BrowseHasMore.Set(cont != nil)
		s.BrowseData.Set(cached)
		s.BrowseLoading.Set(false)
		return true
	default:
		return false
	}
}

// SidebarIDForRoute returns the sidebar highlight ID corresponding to route.
func SidebarIDForRoute(r domain.Route) string {
	switch r.Kind {
	case domain.RouteHome:
		return "home"
	case domain.RouteCharts:
		return "charts"
	case domain.RouteMoods:
		return "moods"
	case domain.RouteSearch:
		return "search"
	case domain.RouteFavorites:
		return "favorites"
	case domain.RouteRecent:
		return "recent"
	case domain.RouteLibraryAlbums:
		return "lib-albums"
	case domain.RouteLibraryArtists:
		return "lib-artists"
	case domain.RouteLibrarySongs:
		return "lib-songs"
	case domain.RouteLibraryPlaylists:
		return "lib-playlists"
	case domain.RouteSpotify, domain.RouteSpotifyPlaylist:
		return "spotify"
	case domain.RouteSettings:
		return "settings"
	default:
		return ""
	}
}

func (s *Store) sidebarIDForRoute(r domain.Route) string {
	if r.Kind == domain.RoutePlaylist {
		norm := domain.NormalizePlaylistID(r.ID)
		if norm != "" {
			for _, pl := range s.SidebarPlaylistsPeek() {
				if domain.NormalizePlaylistID(pl.PlaylistID) == norm || domain.NormalizePlaylistID(pl.ID) == norm {
					return SidebarPlaylistPrefix + norm
				}
			}
		}
	}
	return SidebarIDForRoute(r)
}

// SelectSidebar navigates to the root route corresponding to a sidebar item ID.
func (s *Store) SelectSidebar(id string) {
	cur := s.Route.Peek()
	var target domain.Route
	if strings.HasPrefix(id, SidebarPlaylistPrefix) {
		plID := domain.NormalizePlaylistID(strings.TrimPrefix(id, SidebarPlaylistPrefix))
		if plID == "" {
			return
		}
		title := "Playlist"
		for _, pl := range s.SidebarPlaylistsPeek() {
			if domain.NormalizePlaylistID(pl.PlaylistID) == plID || domain.NormalizePlaylistID(pl.ID) == plID {
				title = pl.Title
				break
			}
		}
		target = domain.Route{Kind: domain.RoutePlaylist, ID: plID, Title: title}
	} else {
		switch id {
		case "home":
			target = domain.Route{Kind: domain.RouteHome, Title: "Home"}
		case "charts":
			target = domain.Route{Kind: domain.RouteCharts, Title: "Charts"}
		case "moods":
			target = domain.Route{Kind: domain.RouteMoods, Title: "Moods & Genres"}
		case "search":
			target = domain.Route{Kind: domain.RouteSearch, Title: "Search"}
		case "favorites":
			target = domain.Route{Kind: domain.RouteFavorites, Title: "Favorites"}
		case "recent":
			target = domain.Route{Kind: domain.RouteRecent, Title: "Recently Played"}
		case "lib-albums":
			target = domain.Route{Kind: domain.RouteLibraryAlbums, Title: "Albums"}
		case "lib-artists":
			target = domain.Route{Kind: domain.RouteLibraryArtists, Title: "Artists"}
		case "lib-songs":
			target = domain.Route{Kind: domain.RouteLibrarySongs, Title: "Songs"}
		case "lib-playlists":
			target = domain.Route{Kind: domain.RouteLibraryPlaylists, Title: "Playlists"}
		case "spotify":
			target = domain.Route{Kind: domain.RouteSpotify, Title: "Spotify"}
		case "settings":
			target = domain.Route{Kind: domain.RouteSettings, Title: "Settings"}
		default:
			return
		}
	}
	if cur.Kind == target.Kind && cur.ID == target.ID && cur.Params == target.Params {
		return
	}
	s.Navigate(target)
}

// Navigate pushes route onto the history stack, updates UI route signals, and loads data.
func (s *Store) Navigate(route domain.Route) {
	if route.Kind == domain.RoutePlaylist && strings.EqualFold(domain.NormalizePlaylistID(route.ID), "LM") {
		route = domain.Route{Kind: domain.RouteFavorites, Title: "Favorites"}
	}
	hist := slices.Clone(s.History.Peek())
	idx := s.HistoryIdx.Peek()
	if idx >= 0 && idx < len(hist) && hist[idx] == route {
		s.loadRoute(route, false)
		return
	}
	if idx+1 < len(hist) {
		hist = hist[:idx+1]
	}
	hist = append(hist, route)
	s.History.Set(hist)
	s.HistoryIdx.Set(len(hist) - 1)
	s.SidebarID.Set(s.sidebarIDForRoute(route))
	switch route.Kind {
	case domain.RouteFavorites, domain.RouteRecent,
		domain.RouteLibraryAlbums, domain.RouteLibraryArtists,
		domain.RouteLibrarySongs, domain.RouteLibraryPlaylists:
		s.LibraryFilter.Set("")
	}
	s.loadRoute(route, false)
	s.Route.Set(route)
}

// GoBack steps backward in navigation history.
func (s *Store) GoBack() {
	idx := s.HistoryIdx.Peek()
	hist := s.History.Peek()
	if idx <= 0 || idx-1 >= len(hist) {
		return
	}
	idx--
	target := hist[idx]
	s.HistoryIdx.Set(idx)
	s.SidebarID.Set(s.sidebarIDForRoute(target))
	s.loadRoute(target, false)
	s.Route.Set(target)
}

// GoForward steps forward in navigation history.
func (s *Store) GoForward() {
	idx := s.HistoryIdx.Peek()
	hist := s.History.Peek()
	if idx+1 >= len(hist) {
		return
	}
	idx++
	target := hist[idx]
	s.HistoryIdx.Set(idx)
	s.SidebarID.Set(s.sidebarIDForRoute(target))
	s.loadRoute(target, false)
	s.Route.Set(target)
}

// RefreshCurrent reloads data for the currently active view.
func (s *Store) RefreshCurrent() {
	r := s.Route.Peek()
	if r.Kind == domain.RouteSearch {
		if q := strings.TrimSpace(s.SearchQuery.Peek()); q != "" {
			s.RunSearch(q)
		}
		return
	}
	if r.Kind == domain.RouteRecent && s.IsSignedInPeek() {
		s.SyncHistory()
		return
	}
	if r.Kind == domain.RouteLibrary && s.IsSignedInPeek() {
		s.SyncFavorites()
		s.SyncLibrary()
		s.SyncPlaylists()
		return
	}
	if r.Kind == domain.RouteFavorites && s.IsSignedInPeek() {
		s.SyncFavorites()
		return
	}
	if r.Kind == domain.RouteLibraryPlaylists && s.IsSignedInPeek() {
		s.SyncPlaylists()
		return
	}
	if (r.Kind == domain.RouteLibraryAlbums || r.Kind == domain.RouteLibraryArtists || r.Kind == domain.RouteLibrarySongs) && s.IsSignedInPeek() {
		s.SyncLibrary()
		return
	}
	if s.IsSignedInPeek() && r.Kind == domain.RoutePlaylist {
		s.SyncPlaylists()
	}
	s.loadRoute(r, true)
}

// SelectHomeChip reloads the active browse view filtered by chip.Params.
func (s *Store) SelectHomeChip(chip domain.BrowseLink) {
	cur := s.Route.Peek()
	params := chip.Params
	if s.BrowseData.Peek().ActiveChip == params {
		params = ""
	}
	next := cur
	next.Params = params
	s.loadRoute(next, false)
	s.Route.Set(next)
}

func (s *Store) loadRoute(r domain.Route, forceRefresh bool) {
	switch r.Kind {
	case domain.RouteHome, domain.RouteCharts, domain.RouteMoods, domain.RouteBrowse:
		s.loadBrowse(r, forceRefresh)
	case domain.RouteAlbum, domain.RouteArtist, domain.RoutePlaylist, domain.RoutePodcast:
		if s.YT == nil {
			return
		}
		s.loadDetail(r, forceRefresh)
	case domain.RouteLibrary:
		if s.IsSignedInPeek() {
			s.MaybeSyncFavorites(forceRefresh)
			s.MaybeSyncLibrary(forceRefresh)
			s.MaybeSyncPlaylists(forceRefresh)
		}
	case domain.RouteRecent:
		if s.IsSignedInPeek() {
			s.MaybeSyncHistory(forceRefresh)
		}
	case domain.RouteFavorites:
		if s.IsSignedInPeek() {
			s.MaybeSyncFavorites(forceRefresh)
		}
	case domain.RouteLibraryAlbums, domain.RouteLibraryArtists, domain.RouteLibrarySongs:
		if s.IsSignedInPeek() {
			s.MaybeSyncLibrary(forceRefresh)
		}
	case domain.RouteLibraryPlaylists:
		if s.IsSignedInPeek() {
			s.MaybeSyncPlaylists(forceRefresh)
		}
	case domain.RouteSpotify:
		if s.SpotifyConnected.Peek() && (forceRefresh || len(s.SpotifyPlaylists.Peek()) == 0) {
			s.SyncSpotifyLibrary()
		}
	case domain.RouteSpotifyPlaylist:
		if r.ID != "" {
			s.loadSpotifyPlaylist(r.ID, r.Title, forceRefresh)
		}
	case domain.RouteSettings:
		s.RefreshCacheSizes()
	}
}

func (s *Store) cancelNavCtx() {
	s.cancelMu.Lock()
	if s.navCancel != nil {
		s.navCancel()
		s.navCancel = nil
	}
	s.navGen.Add(1)
	s.cancelMu.Unlock()
}

func (s *Store) resetNavCtx() (uint64, context.Context) {
	s.cancelMu.Lock()
	if s.navCancel != nil {
		s.navCancel()
	}
	timeout := s.navTimeout
	if timeout <= 0 {
		timeout = 25 * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	s.navCancel = cancel
	gen := s.navGen.Add(1)
	s.cancelMu.Unlock()
	return gen, ctx
}

func (s *Store) fetchBrowsePage(ctx context.Context, r domain.Route) (domain.BrowseData, *pages.PageContinuation, error) {
	switch r.Kind {
	case domain.RouteHome:
		return s.YT.Home(ctx, r.Params)
	case domain.RouteCharts:
		return s.YT.Charts(ctx, r.Params)
	case domain.RouteMoods:
		return s.YT.MoodsAndGenres(ctx)
	case domain.RouteBrowse:
		return s.YT.Browse(ctx, r.ID, r.Params, r.Title)
	default:
		return domain.BrowseData{}, nil, nil
	}
}

func (s *Store) enqueueBrowseRefresh(r domain.Route) {
	if s.YT == nil {
		return
	}
	key := browseCacheKey(r)
	s.pages.Enqueue(key, func(ctx context.Context) (any, *pages.PageContinuation, error) {
		data, cont, err := s.fetchBrowsePage(ctx, r)
		if err != nil {
			return nil, nil, err
		}
		return data, cont, nil
	}, nil)
}

func (s *Store) loadBrowse(r domain.Route, forceRefresh bool) {
	key := browseCacheKey(r)
	if !forceRefresh {
		var cached domain.BrowseData
		if cont, ok := s.pages.Get(key, &cached); ok {
			s.cancelNavCtx()
			s.cancelMu.Lock()
			s.browseCont = cont
			s.cancelMu.Unlock()
			s.BrowseLoadingMore.Set(false)
			s.BrowseErr.Set("")
			s.BrowseHasMore.Set(cont != nil)
			s.BrowseData.Set(cached)
			s.BrowseLoading.Set(false)
			// Queue a silent background update so the next visit shows fresh content.
			s.enqueueBrowseRefresh(r)
			return
		}
	}
	if s.YT == nil {
		return
	}
	gen, ctx := s.resetNavCtx()
	s.cancelMu.Lock()
	s.browseCont = nil
	s.cancelMu.Unlock()
	fallbackTitle := r.Title
	if fallbackTitle == "" && r.Kind == domain.RouteHome {
		fallbackTitle = "Home"
	}
	s.BrowseData.Set(domain.BrowseData{Title: fallbackTitle, ActiveChip: r.Params})
	s.BrowseHasMore.Set(false)
	s.BrowseLoadingMore.Set(false)
	s.BrowseLoading.Set(true)
	s.BrowseErr.Set("")

	epoch := s.pages.Epoch()
	go func() {
		data, cont, err := s.fetchBrowsePage(ctx, r)
		if err != nil && ctx.Err() == nil && isTransientLoadError(err) && waitLoadRetry(ctx) {
			data, cont, err = s.fetchBrowsePage(ctx, r)
		}
		if errors.Is(ctx.Err(), context.Canceled) && err != nil {
			return
		}
		if err == nil && gen == s.navGen.Load() {
			s.pages.PutEpoch(epoch, key, data, cont)
		}
		s.Post(func() {
			if gen != s.navGen.Load() {
				return
			}
			if err != nil {
				s.BrowseErr.Set("Unable to load content. Check your connection and try again.")
				s.BrowseLoading.Set(false)
				return
			}
			s.cancelMu.Lock()
			s.browseCont = cont
			s.cancelMu.Unlock()
			s.BrowseHasMore.Set(cont != nil)
			s.BrowseData.Set(data)
			s.BrowseLoading.Set(false)
		})
	}()
}

// LoadMoreBrowse fetches and appends the next page of sections for the active browse/Home view.
func (s *Store) LoadMoreBrowse() {
	if s.YT == nil || s.BrowseLoadingMore.Peek() {
		return
	}
	s.cancelMu.Lock()
	cont := s.browseCont
	gen := s.navGen.Load()
	s.cancelMu.Unlock()
	if cont == nil {
		return
	}
	route := s.Route.Peek()
	s.BrowseLoadingMore.Set(true)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)

	go func() {
		defer cancel()
		sections, nextCont, err := s.YT.MoreBrowseSections(ctx, *cont)
		s.Post(func() {
			if gen != s.navGen.Load() {
				return
			}
			s.BrowseLoadingMore.Set(false)
			if err != nil {
				s.Toast("Could not load more sections.")
				return
			}
			s.cancelMu.Lock()
			s.browseCont = nextCont
			s.cancelMu.Unlock()
			s.BrowseHasMore.Set(nextCont != nil)
			if len(sections) == 0 {
				return
			}
			cur := s.BrowseData.Peek()
			cur.Sections = ytmusic.MergeUniqueSections(cur.Sections, sections)
			cur.HasMore = nextCont != nil
			s.BrowseData.Set(cur)
			s.pages.Put(browseCacheKey(route), cur, nextCont)
		})
	}()
}

func (s *Store) fetchDetailPage(ctx context.Context, r domain.Route) (any, error) {
	switch r.Kind {
	case domain.RouteAlbum:
		return s.YT.Album(ctx, r.ID)
	case domain.RouteArtist:
		return s.YT.Artist(ctx, r.ID)
	case domain.RoutePlaylist:
		return s.YT.Playlist(ctx, r.ID)
	case domain.RoutePodcast:
		return s.YT.Podcast(ctx, r.ID)
	default:
		return nil, nil
	}
}

func (s *Store) applyDetailData(r domain.Route, val any) {
	s.AlbumData.Set(nil)
	s.ArtistData.Set(nil)
	s.PlaylistData.Set(nil)
	s.PodcastData.Set(nil)
	switch v := val.(type) {
	case *domain.AlbumDetail:
		s.AlbumData.Set(v)
	case *domain.ArtistDetail:
		s.ArtistData.Set(v)
	case *domain.PlaylistDetail:
		if v != nil {
			cp := *v
			cp.Editable = s.ResolvePlaylistEditable(&cp)
			s.PlaylistData.Set(&cp)
		}
	case *domain.PodcastDetail:
		s.PodcastData.Set(v)
	}
}

func (s *Store) getCachedDetail(r domain.Route) (any, bool) {
	key := detailCacheKey(r)
	switch r.Kind {
	case domain.RouteAlbum:
		var alb domain.AlbumDetail
		if _, ok := s.pages.Get(key, &alb); ok {
			return &alb, true
		}
	case domain.RouteArtist:
		var art domain.ArtistDetail
		if _, ok := s.pages.Get(key, &art); ok {
			return &art, true
		}
	case domain.RoutePlaylist:
		var pl domain.PlaylistDetail
		if _, ok := s.pages.Get(key, &pl); ok {
			return &pl, true
		}
	case domain.RoutePodcast:
		var pod domain.PodcastDetail
		if _, ok := s.pages.Get(key, &pod); ok {
			return &pod, true
		}
	}
	return nil, false
}

func (s *Store) enqueueDetailRefresh(r domain.Route) {
	if s.YT == nil {
		return
	}
	key := detailCacheKey(r)
	s.pages.Enqueue(key, func(ctx context.Context) (any, *pages.PageContinuation, error) {
		val, err := s.fetchDetailPage(ctx, r)
		if err != nil {
			return nil, nil, err
		}
		return val, nil, nil
	}, nil)
}

func (s *Store) loadDetail(r domain.Route, forceRefresh bool) {
	key := detailCacheKey(r)
	if !forceRefresh {
		if cached, ok := s.getCachedDetail(r); ok {
			s.cancelNavCtx()
			s.DetailErr.Set("")
			s.applyDetailData(r, cached)
			s.DetailLoading.Set(false)
			s.enqueueDetailRefresh(r)
			return
		}
	}
	gen, ctx := s.resetNavCtx()
	s.DetailLoading.Set(true)
	s.DetailErr.Set("")
	s.AlbumData.Set(nil)
	s.ArtistData.Set(nil)
	s.PlaylistData.Set(nil)
	s.PodcastData.Set(nil)

	epoch := s.pages.Epoch()
	go func() {
		val, err := s.fetchDetailPage(ctx, r)
		if err != nil && ctx.Err() == nil && isTransientLoadError(err) && waitLoadRetry(ctx) {
			val, err = s.fetchDetailPage(ctx, r)
		}
		if errors.Is(ctx.Err(), context.Canceled) && err != nil {
			return
		}
		if err == nil && val != nil && gen == s.navGen.Load() {
			s.pages.PutEpoch(epoch, key, val, nil)
		}
		s.Post(func() {
			if gen != s.navGen.Load() {
				return
			}
			if err != nil {
				s.DetailErr.Set("Unable to load details. Please try again.")
				s.DetailLoading.Set(false)
				return
			}
			s.applyDetailData(r, val)
			s.DetailLoading.Set(false)
		})
	}()
}

func (s *Store) cancelSearchCtx() {
	s.cancelMu.Lock()
	if s.searchCancel != nil {
		s.searchCancel()
		s.searchCancel = nil
	}
	s.searchCont = nil
	s.searchGen.Add(1)
	s.cancelMu.Unlock()
}

func (s *Store) cancelSuggestCtx() {
	s.cancelMu.Lock()
	if s.suggestCancel != nil {
		s.suggestCancel()
		s.suggestCancel = nil
	}
	s.suggestGen.Add(1)
	s.cancelMu.Unlock()
}

// ClearSuggestions cancels any in-flight suggestion lookup and clears current suggestions.
func (s *Store) ClearSuggestions() {
	s.cancelSuggestCtx()
	if len(s.SearchSuggestions.Peek()) > 0 {
		s.SearchSuggestions.Set([]string{})
	}
}

// ClearSearch cancels pending search/suggestion requests and resets search state and results.
func (s *Store) ClearSearch() {
	s.cancelSearchCtx()
	s.cancelSuggestCtx()
	if s.SearchQuery.Peek() != "" {
		s.SearchQuery.Set("")
	}
	if s.SearchSubmitted.Peek() != "" {
		s.SearchSubmitted.Set("")
	}
	if len(s.SearchResults.Peek()) > 0 {
		s.SearchResults.Set([]domain.Section{})
	}
	if s.SearchLoading.Peek() {
		s.SearchLoading.Set(false)
	}
	if s.SearchLoadingMore.Peek() {
		s.SearchLoadingMore.Set(false)
	}
	if s.SearchErr.Peek() != "" {
		s.SearchErr.Set("")
	}
	if s.SearchHasMore.Peek() {
		s.SearchHasMore.Set(false)
	}
	if len(s.SearchSuggestions.Peek()) > 0 {
		s.SearchSuggestions.Set([]string{})
	}
}

// FetchSearchSuggestions loads live autocomplete suggestions for rawQuery from YouTube Music.
func (s *Store) FetchSearchSuggestions(rawQuery string) {
	q := strings.TrimSpace(rawQuery)
	if q == "" {
		s.ClearSuggestions()
		return
	}
	if s.YT == nil {
		return
	}
	s.cancelMu.Lock()
	if s.suggestCancel != nil {
		s.suggestCancel()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	s.suggestCancel = cancel
	gen := s.suggestGen.Add(1)
	s.cancelMu.Unlock()

	go func() {
		defer cancel()
		items, err := s.YT.Suggestions(ctx, q)
		if ctx.Err() != nil || err != nil {
			return
		}
		if len(items) > 8 {
			items = items[:8]
		}
		s.Post(func() {
			if gen != s.suggestGen.Load() || strings.TrimSpace(s.SearchQuery.Peek()) != q {
				return
			}
			s.SearchSuggestions.Set(items)
		})
	}()
}

// RunSearch queries YouTube Music and records the query in recent search history.
func (s *Store) RunSearch(rawQuery string) {
	q := strings.TrimSpace(rawQuery)
	if q == "" {
		return
	}
	s.ClearSuggestions()
	s.SearchSubmitted.Set(q)
	s.SearchQuery.Set(q)
	s.recordSearch(q)
	if s.Route.Peek().Kind != domain.RouteSearch {
		s.Navigate(domain.Route{Kind: domain.RouteSearch, Title: "Search"})
	}
	if s.YT == nil {
		return
	}

	s.cancelMu.Lock()
	if s.searchCancel != nil {
		s.searchCancel()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	s.searchCancel = cancel
	gen := s.searchGen.Add(1)
	s.searchCont = nil
	s.cancelMu.Unlock()

	scope := ytmusic.SearchScope(s.SearchScope.Peek())
	s.SearchResults.Set([]domain.Section{})
	s.SearchLoadingMore.Set(false)
	s.SearchLoading.Set(true)
	s.SearchErr.Set("")
	s.SearchHasMore.Set(false)

	go func() {
		res, err := s.YT.Search(ctx, q, scope)
		if err != nil && ctx.Err() == nil && isTransientLoadError(err) && waitLoadRetry(ctx) {
			res, err = s.YT.Search(ctx, q, scope)
		}
		if errors.Is(ctx.Err(), context.Canceled) && err != nil {
			return
		}
		s.Post(func() {
			if gen != s.searchGen.Load() {
				return
			}
			if err != nil {
				s.SearchErr.Set("Search failed. Check your connection and try again.")
				s.SearchLoading.Set(false)
				return
			}
			s.cancelMu.Lock()
			s.searchCont = res.Continuation
			s.cancelMu.Unlock()
			s.SearchResults.Set(res.Sections)
			s.SearchHasMore.Set(res.Continuation != nil)
			s.SearchLoading.Set(false)
		})
	}()
}

// LoadMoreSearch appends the next page of search results if a continuation cursor exists.
func (s *Store) LoadMoreSearch() {
	if s.YT == nil || s.SearchLoadingMore.Peek() {
		return
	}
	s.cancelMu.Lock()
	cont := s.searchCont
	gen := s.searchGen.Load()
	s.cancelMu.Unlock()
	if cont == nil {
		return
	}
	s.SearchLoadingMore.Set(true)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)

	go func() {
		defer cancel()
		items, nextCont, err := s.YT.MoreSearch(ctx, *cont)
		s.Post(func() {
			if gen != s.searchGen.Load() {
				return
			}
			s.SearchLoadingMore.Set(false)
			if err != nil {
				s.Toast("Could not load more results.")
				return
			}
			s.cancelMu.Lock()
			s.searchCont = nextCont
			s.cancelMu.Unlock()
			s.SearchHasMore.Set(nextCont != nil)
			if len(items) == 0 {
				return
			}
			secs := slices.Clone(s.SearchResults.Peek())
			if len(secs) > 0 && (s.SearchScope.Peek() != int(ytmusic.ScopeAll) || (allTrackItems(secs[len(secs)-1].Items) && allTrackItems(items))) {
				last := secs[len(secs)-1]
				merged := make([]domain.ShelfItem, 0, len(last.Items)+len(items))
				merged = append(merged, last.Items...)
				merged = append(merged, items...)
				last.Items = merged
				secs[len(secs)-1] = last
			} else {
				secs = append(secs, domain.Section{Title: "More Results", Items: items})
			}
			s.SearchResults.Set(secs)
		})
	}()
}

func allTrackItems(items []domain.ShelfItem) bool {
	if len(items) == 0 {
		return false
	}
	for _, it := range items {
		if it.Kind != domain.KindSong && it.Kind != domain.KindEpisode {
			return false
		}
	}
	return true
}

// ClearRecentSearches clears saved search history.
func (s *Store) ClearRecentSearches() {
	s.RecentSearches.Set([]string{})
	s.persistCurrent()
}

func (s *Store) recordSearch(q string) {
	cur := s.RecentSearches.Peek()
	next := make([]string, 0, len(cur)+1)
	next = append(next, q)
	for _, existing := range cur {
		if !strings.EqualFold(existing, q) {
			next = append(next, existing)
		}
		if len(next) >= storage.MaxRecentSearches {
			break
		}
	}
	s.RecentSearches.Set(next)
	s.persistCurrent()
}

// OpenShelfItem plays songs/episodes directly or navigates into entity detail views.
func (s *Store) OpenShelfItem(item domain.ShelfItem) {
	switch item.Kind {
	case domain.KindSong, domain.KindEpisode:
		if s.Player != nil && (item.Track != nil || item.ID != "") {
			s.Player.PlayTrack(item.ToTrack(), true)
		}
	case domain.KindAlbum:
		s.Navigate(domain.Route{Kind: domain.RouteAlbum, ID: item.ID, Title: item.Title})
	case domain.KindArtist:
		s.Navigate(domain.Route{Kind: domain.RouteArtist, ID: item.ID, Title: item.Title})
	case domain.KindPlaylist:
		id := item.PlaylistID
		if id == "" {
			id = item.ID
		}
		s.Navigate(domain.Route{Kind: domain.RoutePlaylist, ID: id, Title: item.Title})
	case domain.KindPodcast:
		s.Navigate(domain.Route{Kind: domain.RoutePodcast, ID: item.ID, Title: item.Title})
	case domain.KindBrowseLink:
		s.Navigate(domain.Route{Kind: domain.RouteBrowse, ID: item.ID, Params: item.BrowseParams, Title: item.Title})
	}
}

// OpenPastedURL parses a pasted URL or ID and either plays it or navigates to its page.
func (s *Store) OpenPastedURL(raw string) bool {
	if spotify.IsSpotifyURL(raw) {
		if id, ok := spotify.ParseSpotifyPlaylistURL(raw); ok {
			s.OpenURLDialog.Set(false)
			s.OpenURLInput.Set("")
			s.Navigate(domain.Route{Kind: domain.RouteSpotifyPlaylist, ID: id, Title: "Spotify Playlist"})
			return true
		}
		s.Toast("Enter a valid Spotify playlist link.")
		return false
	}
	target, ok := ytmusic.ParseInputURL(raw)
	if !ok {
		s.Toast("Enter a valid YouTube Music link or ID.")
		return false
	}
	s.OpenURLDialog.Set(false)
	s.OpenURLInput.Set("")
	if target.IsVideo {
		if s.Player != nil {
			s.Player.PlayTrack(domain.Track{
				ID:    target.VideoID,
				Title: target.VideoID,
			}, true)
		}
		return true
	}
	s.Navigate(target.Route)
	return true
}

// ToggleFavorite adds or removes track from Favorites (YouTube Music Liked Music when signed in) and persists changes.
func (s *Store) ToggleFavorite(track domain.Track) {
	if track.ID == "" {
		return
	}
	cur := s.Favorites.Peek()
	idx := -1
	for i, t := range cur {
		if t.ID == track.ID {
			idx = i
			break
		}
	}
	removing := idx >= 0
	var next []domain.Track
	if removing {
		next = slices.Delete(slices.Clone(cur), idx, idx+1)
	} else {
		next = make([]domain.Track, 0, len(cur)+1)
		next = append(next, track)
		next = append(next, cur...)
	}
	s.Favorites.Set(next)
	s.persistCurrent()

	if !s.IsSignedInPeek() {
		if removing {
			s.Toast("Removed from Favorites")
		} else {
			s.Toast("Added to Favorites")
		}
		return
	}

	s.favoritesMu.Lock()
	var mutator func(context.Context, string) error
	if removing {
		mutator = s.unlikeVideoFn
		if mutator == nil && s.YT != nil {
			mutator = s.YT.UnlikeVideo
		}
	} else {
		mutator = s.likeVideoFn
		if mutator == nil && s.YT != nil {
			mutator = s.YT.LikeVideo
		}
	}
	if mutator == nil {
		s.favoritesMu.Unlock()
		if removing {
			s.Toast("Removed from Favorites")
		} else {
			s.Toast("Added to Favorites")
		}
		return
	}
	if s.favToggleGen == nil {
		s.favToggleGen = make(map[string]uint64)
	}
	gen := s.favToggleGen[track.ID] + 1
	s.favToggleGen[track.ID] = gen
	s.favoritesMu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	go func() {
		defer cancel()
		err := mutator(ctx, track.ID)
		s.Post(func() {
			s.favoritesMu.Lock()
			latest := s.favToggleGen[track.ID] == gen
			s.favoritesMu.Unlock()
			if !latest {
				return
			}
			if err != nil {
				curFav := s.Favorites.Peek()
				if removing {
					found := false
					for _, t := range curFav {
						if t.ID == track.ID {
							found = true
							break
						}
					}
					if !found {
						rb := make([]domain.Track, 0, len(curFav)+1)
						rb = append(rb, track)
						rb = append(rb, curFav...)
						s.Favorites.Set(rb)
						s.persistCurrent()
					}
				} else {
					for i, t := range curFav {
						if t.ID == track.ID {
							rb := slices.Delete(slices.Clone(curFav), i, i+1)
							s.Favorites.Set(rb)
							s.persistCurrent()
							break
						}
					}
				}
				s.Toast("Could not update Liked Music on YouTube Music.")
				return
			}
			if removing {
				s.Toast("Removed from Liked Music")
			} else {
				s.Toast("Added to Liked Music")
			}
		})
	}()
}

// RecordRecent prepends track to Recently Played and persists changes.
func (s *Store) RecordRecent(track domain.Track) {
	if track.ID == "" {
		return
	}
	s.historyMu.Lock()
	sessNext := make([]domain.Track, 0, len(s.sessionRecent)+1)
	sessNext = append(sessNext, track)
	for _, existing := range s.sessionRecent {
		if existing.ID != track.ID {
			sessNext = append(sessNext, existing)
		}
		if len(sessNext) >= storage.MaxRecentTracks {
			break
		}
	}
	s.sessionRecent = sessNext
	s.historyMu.Unlock()

	cur := s.Recent.Peek()
	next := make([]domain.Track, 0, len(cur)+1)
	next = append(next, track)
	for _, existing := range cur {
		if existing.ID != track.ID {
			next = append(next, existing)
		}
		if len(next) >= storage.MaxRecentTracks {
			break
		}
	}
	s.Recent.Set(next)
	s.persistCurrent()
}

// LoadLyricsForTrack fetches word- or line-synced lyrics across am-lyrics providers
// with YouTube Music lyrics as a concurrent fallback.
func (s *Store) LoadLyricsForTrack(track domain.Track) {
	if track.ID == "" {
		return
	}
	fetcher := s.lyricsFetcher()
	if fetcher == nil && s.YT == nil {
		return
	}
	s.cancelMu.Lock()
	if s.lyricsCancel != nil {
		s.lyricsCancel()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	s.lyricsCancel = cancel
	gen := s.lyricsGen.Add(1)
	s.cancelMu.Unlock()

	s.cancelLyricsTransform()
	s.Lyrics.Set(domain.LyricsData{VideoID: track.ID, Loading: true})
	s.LyricsState.Set(amlyrics.State{VideoID: track.ID, Loading: true})

	albumName := ""
	if track.Album != nil {
		albumName = track.Album.Name
	}
	query := amlyrics.TrackQuery{
		VideoID:    track.ID,
		Title:      track.Title,
		Artist:     domain.JoinArtists(track.Artists),
		Album:      albumName,
		DurationMs: int64(track.DurationSec) * 1000,
	}
	var ytFallback func(context.Context) (domain.LyricsData, error)
	if s.YT != nil {
		ytFallback = func(fctx context.Context) (domain.LyricsData, error) {
			return s.YT.Lyrics(fctx, track.ID, "")
		}
	}

	go func() {
		defer cancel()
		var res amlyrics.State
		if fetcher != nil {
			res = fetcher.Fetch(ctx, query, ytFallback)
		} else {
			data, err := ytFallback(ctx)
			if err != nil {
				res = amlyrics.State{VideoID: track.ID, Err: "Lyrics unavailable for this track."}
			} else {
				res = amlyrics.FromDomainLyrics(data)
			}
		}
		if ctx.Err() != nil && len(res.Sources) == 0 {
			return
		}
		s.Post(func() {
			if gen != s.lyricsGen.Load() {
				return
			}
			s.setLyricsBaseSources(track.ID, res.Sources)
			res.Sources = cloneLyricsSourcesSlice(res.Sources)
			res.ActiveIndex = s.preferredLyricsSourceIndex(track.ID, res.Sources)
			s.LyricsState.Set(res)
			if src := res.Active(); src != nil {
				s.Lyrics.Set(domainLyricsFromSource(track.ID, src))
				if s.shouldAutoTranslateLyrics() {
					s.ApplyLyricsTranslations()
				}
			} else {
				errMsg := res.Err
				if errMsg == "" {
					errMsg = "Lyrics unavailable for this track."
				}
				s.Lyrics.Set(domain.LyricsData{VideoID: track.ID, Err: errMsg})
			}
		})
	}()
}

func domainLyricsFromSource(videoID string, src *amlyrics.SourceResult) domain.LyricsData {
	if src == nil {
		return domain.LyricsData{VideoID: videoID}
	}
	out := domain.LyricsData{
		VideoID: videoID,
		Source:  src.Provider,
		Plain:   src.PlainText,
	}
	if src.IsWordSynced || src.IsLineSynced {
		out.Synced = make([]domain.LyricLine, 0, len(src.Lines))
		for _, ln := range src.Lines {
			out.Synced = append(out.Synced, domain.LyricLine{
				Text:    ln.Text,
				StartMs: ln.StartMs,
				EndMs:   ln.EndMs,
			})
		}
	}
	return out
}

// ToggleInspectorTab toggles the right inspector panel on the specified tab (0=Queue, 1=Lyrics).
func (s *Store) ToggleInspectorTab(tab int) {
	if s.InspectorOpen.Peek() && s.InspectorTab.Peek() == tab {
		s.InspectorOpen.Set(false)
		return
	}
	s.InspectorTab.Set(tab)
	s.InspectorOpen.Set(true)
}

// CopyTrackLink copies the track's YouTube Music URL to the clipboard.
func (s *Store) CopyTrackLink(track domain.Track, c *ui.Context) {
	if track.ID == "" || c == nil {
		return
	}
	c.WriteClipboard("https://music.youtube.com/watch?v=" + track.ID)
	s.Toast("Copied Link")
}
