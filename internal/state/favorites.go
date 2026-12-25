package state

import (
	"context"
	"errors"
	"time"

	"takt/internal/domain"
	"takt/internal/ytmusic"
)

const favoritesAutoSyncCooldown = 60 * time.Second

// SetFavoritesFetcher overrides the Liked Music fetcher (primarily for tests).
func (s *Store) SetFavoritesFetcher(fn func(context.Context) ([]domain.Track, error)) {
	s.favoritesMu.Lock()
	s.favoritesFetchFn = fn
	s.favoritesMu.Unlock()
}

// SetLikeMutators overrides LikeVideo/UnlikeVideo mutators (primarily for tests).
func (s *Store) SetLikeMutators(likeFn, unlikeFn func(context.Context, string) error) {
	s.favoritesMu.Lock()
	s.likeVideoFn = likeFn
	s.unlikeVideoFn = unlikeFn
	s.favoritesMu.Unlock()
}

// MaybeSyncFavorites refreshes Liked Music from YouTube Music when signed in,
// throttling non-forced syncs to once per minute.
func (s *Store) MaybeSyncFavorites(force bool) {
	if !s.IsSignedInPeek() || s.FavoritesSyncing.Peek() {
		return
	}
	if !force {
		if last := s.FavoritesSyncedAt.Peek(); last > 0 && time.Since(time.Unix(last, 0)) < favoritesAutoSyncCooldown {
			return
		}
	}
	s.SyncFavorites()
}

// SyncFavorites fetches remote YouTube Music Liked Music (VLLM) tracks into Favorites.
func (s *Store) SyncFavorites() {
	if !s.IsSignedInPeek() {
		return
	}
	s.favoritesMu.Lock()
	fetcher := s.favoritesFetchFn
	if fetcher == nil && s.YT != nil {
		fetcher = s.YT.LikedMusic
	}
	if fetcher == nil {
		s.favoritesMu.Unlock()
		return
	}
	if s.favoritesCancel != nil {
		s.favoritesCancel()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	s.favoritesCancel = cancel
	gen := s.favoritesGen.Add(1)
	s.favoritesMu.Unlock()

	s.FavoritesSyncing.Set(true)
	s.FavoritesSyncErr.Set("")

	go func() {
		defer cancel()
		tracks, err := fetcher(ctx)
		if ctx.Err() != nil && err != nil {
			return
		}
		s.Post(func() {
			if gen != s.favoritesGen.Load() {
				return
			}
			s.FavoritesSyncing.Set(false)
			if err != nil {
				if errors.Is(err, ytmusic.ErrNotAuthenticated) {
					s.FavoritesSyncErr.Set("Sign in again to sync Liked Music.")
					s.maybeRecoverAuth()
				} else {
					s.FavoritesSyncErr.Set("Could not sync Liked Music.")
				}
				return
			}
			deduped := dedupeTracks(tracks)
			s.Favorites.Set(deduped)
			s.FavoritesSyncErr.Set("")
			s.FavoritesSyncedAt.Set(time.Now().Unix())
			s.persistCurrent()
		})
	}()
}

// ResetFavoritesSync cancels any active Liked Music sync and clears sync status signals.
func (s *Store) ResetFavoritesSync() {
	s.favoritesMu.Lock()
	cancel := s.favoritesCancel
	s.favoritesCancel = nil
	clear(s.favToggleGen)
	s.favoritesGen.Add(1)
	s.favoritesMu.Unlock()
	if cancel != nil {
		cancel()
	}
	s.FavoritesSyncing.Set(false)
	s.FavoritesSyncErr.Set("")
	s.FavoritesSyncedAt.Set(0)
}

func dedupeTracks(tracks []domain.Track) []domain.Track {
	seen := make(map[string]struct{}, len(tracks))
	out := make([]domain.Track, 0, len(tracks))
	for _, tr := range tracks {
		if tr.ID == "" {
			continue
		}
		if _, dup := seen[tr.ID]; dup {
			continue
		}
		seen[tr.ID] = struct{}{}
		out = append(out, tr)
	}
	return out
}
