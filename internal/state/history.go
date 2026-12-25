package state

import (
	"context"
	"errors"
	"slices"
	"time"

	"takt/internal/domain"
	"takt/internal/storage"
	"takt/internal/ytmusic"
)

const historyAutoSyncCooldown = 60 * time.Second

// MergeHistoryTracks merges session-local plays, remote YouTube Music history,
// and persisted local recents, deduplicating by track ID while capping at maxLen.
func MergeHistoryTracks(sessionLocal, remote, persistedLocal []domain.Track, maxLen int) []domain.Track {
	if maxLen <= 0 {
		maxLen = storage.MaxRecentTracks
	}
	seen := make(map[string]struct{}, len(sessionLocal)+len(remote)+len(persistedLocal))
	out := make([]domain.Track, 0, min(len(sessionLocal)+len(remote)+len(persistedLocal), maxLen))
	appendUnique := func(list []domain.Track) {
		for _, tr := range list {
			if tr.ID == "" {
				continue
			}
			if _, dup := seen[tr.ID]; dup {
				continue
			}
			seen[tr.ID] = struct{}{}
			out = append(out, tr)
			if len(out) >= maxLen {
				return
			}
		}
	}
	appendUnique(sessionLocal)
	if len(out) < maxLen {
		appendUnique(remote)
	}
	if len(out) < maxLen {
		appendUnique(persistedLocal)
	}
	return out
}

// MaybeSyncHistory refreshes listening history from YouTube Music when signed in,
// throttling non-forced syncs to once per minute.
func (s *Store) MaybeSyncHistory(force bool) {
	if !s.IsSignedInPeek() || s.HistorySyncing.Peek() {
		return
	}
	if !force {
		if last := s.HistorySyncedAt.Peek(); last > 0 && time.Since(time.Unix(last, 0)) < historyAutoSyncCooldown {
			return
		}
	}
	s.SyncHistory()
}

// SyncHistory fetches remote YouTube Music listening history (FEmusic_history)
// and merges it with local Recently Played tracks.
func (s *Store) SyncHistory() {
	if !s.IsSignedInPeek() {
		return
	}
	s.historyMu.Lock()
	fetcher := s.historyFetchFn
	if fetcher == nil && s.YT != nil {
		fetcher = s.YT.History
	}
	if fetcher == nil {
		s.historyMu.Unlock()
		return
	}
	if s.historyCancel != nil {
		s.historyCancel()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	s.historyCancel = cancel
	gen := s.historyGen.Add(1)
	s.historyMu.Unlock()

	s.HistorySyncing.Set(true)
	s.HistorySyncErr.Set("")

	go func() {
		defer cancel()
		page, err := fetcher(ctx)
		if ctx.Err() != nil && err != nil {
			return
		}
		s.Post(func() {
			if gen != s.historyGen.Load() {
				return
			}
			s.HistorySyncing.Set(false)
			if err != nil {
				if errors.Is(err, ytmusic.ErrNotAuthenticated) {
					s.HistorySyncErr.Set("Sign in again to sync YouTube Music history.")
					s.maybeRecoverAuth()
				} else {
					s.HistorySyncErr.Set("Could not sync YouTube Music history.")
				}
				return
			}
			s.historyMu.Lock()
			sessionCopy := slices.Clone(s.sessionRecent)
			s.sessionRecent = nil
			s.historyMu.Unlock()

			merged := MergeHistoryTracks(sessionCopy, page.Tracks, s.Recent.Peek(), storage.MaxRecentTracks)
			s.Recent.Set(merged)
			s.HistorySyncErr.Set("")
			s.HistorySyncedAt.Set(time.Now().Unix())
			s.persistCurrent()
		})
	}()
}

// ResetHistorySync cancels any active history sync and clears sync status signals.
func (s *Store) ResetHistorySync() {
	s.historyMu.Lock()
	cancel := s.historyCancel
	s.historyCancel = nil
	s.sessionRecent = nil
	s.historyGen.Add(1)
	s.historyMu.Unlock()
	if cancel != nil {
		cancel()
	}
	s.HistorySyncing.Set(false)
	s.HistorySyncErr.Set("")
	s.HistorySyncedAt.Set(0)
}
