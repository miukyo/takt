package state

import (
	"slices"
	"time"

	"takt/internal/domain"
	"takt/internal/storage"
)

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
	s.maybeSync(force, s.HistorySyncing, s.HistorySyncedAt, s.SyncHistory)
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
	gen, ctx, cancel := s.historySync.begin(20 * time.Second)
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
			if !s.historySync.current(gen) {
				return
			}
			s.HistorySyncing.Set(false)
			if err != nil {
				s.handleSyncErr(err, s.HistorySyncErr,
					"Sign in again to sync YouTube Music history.",
					"Could not sync YouTube Music history.")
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
	s.sessionRecent = nil
	s.historyMu.Unlock()
	s.historySync.reset()
	s.HistorySyncing.Set(false)
	s.HistorySyncErr.Set("")
	s.HistorySyncedAt.Set(0)
}
