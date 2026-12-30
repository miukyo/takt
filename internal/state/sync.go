package state

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo/ui"

	"takt/internal/ytmusic"
)

const defaultAutoSyncCooldown = 60 * time.Second

// syncRunner coordinates cancellation, generation guards, cooldown throttling,
// and status signals shared across Favorites, History, Library, and Playlists sync.
type syncRunner struct {
	mu     sync.Mutex
	cancel context.CancelFunc
	gen    atomic.Uint64
}

func (sr *syncRunner) begin(timeout time.Duration) (uint64, context.Context, context.CancelFunc) {
	sr.mu.Lock()
	if sr.cancel != nil {
		sr.cancel()
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	sr.cancel = cancel
	gen := sr.gen.Add(1)
	sr.mu.Unlock()
	return gen, ctx, cancel
}

func (sr *syncRunner) reset() {
	sr.mu.Lock()
	cancel := sr.cancel
	sr.cancel = nil
	sr.gen.Add(1)
	sr.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (sr *syncRunner) current(gen uint64) bool {
	return sr.gen.Load() == gen
}

func (s *Store) maybeSync(force bool, syncing *ui.Signal[bool], syncedAt *ui.Signal[int64], start func()) {
	if !s.IsSignedInPeek() || syncing.Peek() {
		return
	}
	if !force {
		if last := syncedAt.Peek(); last > 0 && time.Since(time.Unix(last, 0)) < defaultAutoSyncCooldown {
			return
		}
	}
	start()
}

func (s *Store) handleSyncErr(err error, errSig *ui.Signal[string], authMsg, fallbackMsg string) {
	if errors.Is(err, ytmusic.ErrNotAuthenticated) {
		errSig.Set(authMsg)
		s.maybeRecoverAuth()
		return
	}
	errSig.Set(fallbackMsg)
}
