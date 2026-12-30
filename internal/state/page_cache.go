package state

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/miukyo/innertubex/pages"

	"takt/internal/cache"
	"takt/internal/domain"
)

const (
	pageCacheDiskMaxBytes  = 32 << 20
	pageCacheDiskTTL       = 14 * 24 * time.Hour
	pageRefreshQueueCap    = 32
	pageRefreshWorkers     = 2
	pageRefreshCooldown    = 30 * time.Second
	pageRefreshJobTimeout  = 20 * time.Second
	libPlaylistsCacheKey   = "lib:playlists"
	libAlbumsCacheKey      = "lib:albums"
	libArtistsCacheKey     = "lib:artists"
	libSongsCacheKey       = "lib:songs"
	libSpotifyPlaylistsKey = "lib:spotify-playlists"
)

type pageDiskEnvelope struct {
	Data json.RawMessage         `json:"d"`
	Cont *pages.PageContinuation `json:"c,omitempty"`
}

type pageRefreshJob struct {
	key     string
	epoch   uint64
	fetch   func(context.Context) (any, *pages.PageContinuation, error)
	onFresh func(any)
}

// pageCache implements disk-only stale-while-revalidate caching with a
// compressed DiskCache and a bounded background refresh queue.
type pageCache struct {
	disk *cache.DiskCache

	ioMu sync.RWMutex

	mu         sync.Mutex
	queued     map[string]struct{}
	lastQueued map[string]time.Time
	queue      chan pageRefreshJob
	workerCtx  context.Context
	cancel     context.CancelFunc
	started    bool
	wg         sync.WaitGroup

	closed atomic.Bool
	epoch  atomic.Uint64
}

func newPageCache(dir string) *pageCache {
	ctx, cancel := context.WithCancel(context.Background())
	var disk *cache.DiskCache
	if strings.TrimSpace(dir) != "" {
		disk = cache.NewDiskCache(dir, pageCacheDiskMaxBytes, pageCacheDiskTTL)
	}
	return &pageCache{
		disk:       disk,
		queued:     make(map[string]struct{}),
		lastQueued: make(map[string]time.Time),
		queue:      make(chan pageRefreshJob, pageRefreshQueueCap),
		workerCtx:  ctx,
		cancel:     cancel,
	}
}

func (pc *pageCache) Dir() string {
	if pc == nil || pc.disk == nil {
		return ""
	}
	return pc.disk.Dir()
}

func (pc *pageCache) Epoch() uint64 {
	if pc == nil {
		return 0
	}
	return pc.epoch.Load()
}

func (pc *pageCache) HasKey(key string) bool {
	if pc == nil || key == "" || pc.disk == nil {
		return false
	}
	info, err := os.Stat(pc.disk.KeyPath(key))
	return err == nil && !info.IsDir()
}

func (pc *pageCache) Get(key string, dst any) (*pages.PageContinuation, bool) {
	if pc == nil || key == "" || pc.disk == nil {
		return nil, false
	}
	raw, ok := pc.disk.Get(key)
	if !ok || len(raw) == 0 {
		return nil, false
	}
	var env pageDiskEnvelope
	if json.Unmarshal(raw, &env) == nil && len(env.Data) > 0 {
		if dst != nil && json.Unmarshal(env.Data, dst) != nil {
			pc.Delete(key)
			return nil, false
		}
		return env.Cont, true
	}
	// Backwards-compatible fallback for legacy raw JSON entries without envelope.
	if dst != nil && json.Unmarshal(raw, dst) != nil {
		pc.Delete(key)
		return nil, false
	}
	return nil, true
}

func (pc *pageCache) Put(key string, val any, cont *pages.PageContinuation) {
	if pc == nil {
		return
	}
	pc.PutEpoch(pc.epoch.Load(), key, val, cont)
}

func (pc *pageCache) PutEpoch(epoch uint64, key string, val any, cont *pages.PageContinuation) {
	if pc == nil || key == "" || val == nil || pc.disk == nil || pc.closed.Load() || pc.epoch.Load() != epoch {
		return
	}
	data, err := json.Marshal(val)
	if err != nil || len(data) == 0 {
		return
	}
	payload, err := json.Marshal(pageDiskEnvelope{Data: data, Cont: cont})
	if err != nil || len(payload) == 0 {
		return
	}
	pc.ioMu.RLock()
	defer pc.ioMu.RUnlock()
	if pc.closed.Load() || pc.epoch.Load() != epoch {
		return
	}
	_ = pc.disk.Put(key, payload)
}

func (pc *pageCache) Delete(key string) {
	if pc == nil || key == "" {
		return
	}
	pc.mu.Lock()
	delete(pc.lastQueued, key)
	pc.mu.Unlock()
	if pc.disk == nil {
		return
	}
	pc.ioMu.RLock()
	defer pc.ioMu.RUnlock()
	_ = os.Remove(pc.disk.KeyPath(key))
}

func (pc *pageCache) Clear() {
	if pc == nil {
		return
	}
	pc.epoch.Add(1)
	pc.mu.Lock()
	clear(pc.queued)
	clear(pc.lastQueued)
	pc.mu.Unlock()
	if pc.disk == nil {
		return
	}
	pc.ioMu.Lock()
	defer pc.ioMu.Unlock()
	cache.CleanDir(pc.disk.Dir())
}

func (pc *pageCache) Prune() {
	if pc == nil || pc.disk == nil {
		return
	}
	pc.disk.Prune()
}

func (pc *pageCache) Close() {
	if pc == nil {
		return
	}
	if !pc.closed.Swap(true) && pc.cancel != nil {
		pc.cancel()
	}
	pc.wg.Wait()
	pc.ioMu.Lock()
	pc.ioMu.Unlock()
}

// Enqueue queues a silent background refresh for key, deduplicating in-flight jobs
// and enforcing a per-key cooldown so rapid navigation does not spam requests.
func (pc *pageCache) Enqueue(key string, fetch func(context.Context) (any, *pages.PageContinuation, error), onFresh func(any)) {
	if pc == nil || key == "" || fetch == nil {
		return
	}
	pc.mu.Lock()
	if pc.closed.Load() {
		pc.mu.Unlock()
		return
	}
	if _, pending := pc.queued[key]; pending {
		pc.mu.Unlock()
		return
	}
	if last, ok := pc.lastQueued[key]; ok && time.Since(last) < pageRefreshCooldown {
		pc.mu.Unlock()
		return
	}
	if !pc.started {
		pc.started = true
		for range pageRefreshWorkers {
			pc.wg.Add(1)
			go pc.worker()
		}
	}
	job := pageRefreshJob{
		key:     key,
		epoch:   pc.epoch.Load(),
		fetch:   fetch,
		onFresh: onFresh,
	}
	select {
	case pc.queue <- job:
		pc.queued[key] = struct{}{}
		pc.lastQueued[key] = time.Now()
	default:
	}
	pc.mu.Unlock()
}

func (pc *pageCache) worker() {
	defer pc.wg.Done()
	for {
		select {
		case <-pc.workerCtx.Done():
			return
		case job := <-pc.queue:
			func() {
				defer func() {
					pc.mu.Lock()
					delete(pc.queued, job.key)
					pc.mu.Unlock()
				}()
				if pc.epoch.Load() != job.epoch || pc.workerCtx.Err() != nil {
					return
				}
				ctx, cancel := context.WithTimeout(pc.workerCtx, pageRefreshJobTimeout)
				defer cancel()
				val, cont, err := job.fetch(ctx)
				if err != nil || val == nil || pc.epoch.Load() != job.epoch || pc.workerCtx.Err() != nil {
					return
				}
				pc.PutEpoch(job.epoch, job.key, val, cont)
				if job.onFresh != nil && pc.epoch.Load() == job.epoch {
					job.onFresh(val)
				}
			}()
		}
	}
}

func routeKindKey(kind domain.RouteKind) string {
	switch kind {
	case domain.RouteHome:
		return "home"
	case domain.RouteCharts:
		return "charts"
	case domain.RouteMoods:
		return "moods"
	case domain.RouteBrowse:
		return "browse"
	case domain.RouteAlbum:
		return "album"
	case domain.RouteArtist:
		return "artist"
	case domain.RoutePlaylist:
		return "playlist"
	case domain.RoutePodcast:
		return "podcast"
	default:
		return ""
	}
}

func browseCacheKey(r domain.Route) string {
	return "browse:" + routeKindKey(r.Kind) + ":" + r.ID + ":" + r.Params
}

func detailCacheKey(r domain.Route) string {
	id := r.ID
	if r.Kind == domain.RoutePlaylist {
		id = domain.NormalizePlaylistID(id)
	}
	return "detail:" + routeKindKey(r.Kind) + ":" + id
}

func spotifyPlaylistCacheKey(id string) string {
	return "spotify:playlist:" + strings.TrimSpace(id)
}
