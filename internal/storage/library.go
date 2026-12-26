package storage

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"takt/internal/domain"
)

const (
	MaxRecentTracks   = 100
	MaxRecentSearches = 15
)

// Store persists user library state and playback preferences as JSON on disk.
type Store struct {
	path string

	mu      sync.Mutex
	writeMu sync.Mutex
	version uint64
	dirty   bool
	closed  bool
	saved   chan struct{}
	snap    domain.LibrarySnapshot
}

// NewDefaultStore creates a Store rooted in os.UserConfigDir()/takt/library.json.
func NewDefaultStore() *Store {
	dir, err := os.UserConfigDir()
	if err != nil || dir == "" {
		dir = "."
	}
	return NewStore(filepath.Join(dir, "takt", "library.json"))
}

// NewStore creates a Store writing to an explicit file path.
func NewStore(path string) *Store {
	return &Store{
		path: path,
		snap: defaultSnapshot(),
	}
}

func defaultSnapshot() domain.LibrarySnapshot {
	return domain.LibrarySnapshot{
		Volume:             0.85,
		Favorites:          []domain.Track{},
		Recent:             []domain.Track{},
		RecentSearches:     []string{},
		Queue:              []domain.Track{},
		Equalizer:          domain.DefaultEqualizerSettings(),
		LoudnessTargetLUFS: domain.DefaultLoudnessTargetLUFS,
	}
}

// Path returns the backing JSON file path.
func (s *Store) Path() string { return s.path }

// Load reads and normalizes the snapshot from disk. Missing or corrupt files return defaults.
func (s *Store) Load() domain.LibrarySnapshot {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()

	data, err := os.ReadFile(s.path)
	if err != nil {
		s.snap = defaultSnapshot()
		return cloneSnapshot(s.snap)
	}
	var loaded domain.LibrarySnapshot
	if err := json.Unmarshal(data, &loaded); err != nil {
		s.snap = defaultSnapshot()
		return cloneSnapshot(s.snap)
	}
	loaded = normalizeSnapshot(loaded)
	s.snap = loaded
	return cloneSnapshot(s.snap)
}

// SaveAsync schedules an atomic background write of snap without blocking the caller.
func (s *Store) SaveAsync(snap domain.LibrarySnapshot) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.snap = normalizeSnapshot(snap)
	s.version++
	s.dirty = true
	if s.saved == nil {
		s.saved = make(chan struct{})
		go s.flushLoop()
	}
	s.mu.Unlock()
}

// Close stops accepting asynchronous writes and waits for any pending write to finish.
func (s *Store) Close() {
	s.mu.Lock()
	s.closed = true
	ch := s.saved
	s.mu.Unlock()
	if ch != nil {
		<-ch
	}
}

// SaveSync writes snap immediately and atomically to disk.
func (s *Store) SaveSync(snap domain.LibrarySnapshot) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	s.mu.Lock()
	s.snap = normalizeSnapshot(snap)
	s.version++
	toWrite := cloneSnapshot(s.snap)
	s.dirty = false
	s.mu.Unlock()
	return writeAtomic(s.path, toWrite)
}

func (s *Store) flushLoop() {
	for {
		s.mu.Lock()
		if !s.dirty {
			ch := s.saved
			s.saved = nil
			close(ch)
			s.mu.Unlock()
			return
		}
		toWrite := cloneSnapshot(s.snap)
		version := s.version
		s.dirty = false
		s.mu.Unlock()

		s.writeMu.Lock()
		s.mu.Lock()
		stale := s.version != version
		s.mu.Unlock()
		if !stale {
			_ = writeAtomic(s.path, toWrite)
		}
		s.writeMu.Unlock()
	}
}

func normalizeSnapshot(in domain.LibrarySnapshot) domain.LibrarySnapshot {
	out := cloneSnapshot(in)
	if out.Favorites == nil {
		out.Favorites = []domain.Track{}
	}
	if out.Recent == nil {
		out.Recent = []domain.Track{}
	}
	if len(out.Recent) > MaxRecentTracks {
		out.Recent = out.Recent[:MaxRecentTracks]
	}
	if out.RecentSearches == nil {
		out.RecentSearches = []string{}
	}
	if len(out.RecentSearches) > MaxRecentSearches {
		out.RecentSearches = out.RecentSearches[:MaxRecentSearches]
	}
	if out.Queue == nil {
		out.Queue = []domain.Track{}
	}
	if len(out.Queue) == 0 {
		out.QueueIndex = 0
		out.PlaybackPositionMs = 0
		out.UnshuffledOrder = nil
	} else {
		if out.QueueIndex < 0 {
			out.QueueIndex = 0
		} else if out.QueueIndex >= len(out.Queue) {
			out.QueueIndex = len(out.Queue) - 1
		}
		if out.PlaybackPositionMs < 0 {
			out.PlaybackPositionMs = 0
		}
		if !out.Shuffle || !isValidPermutation(out.UnshuffledOrder, len(out.Queue)) {
			out.UnshuffledOrder = nil
		}
	}
	if len(out.LyricsSources) > 0 {
		clean := make(map[string]string, len(out.LyricsSources))
		for k, v := range out.LyricsSources {
			tk := strings.TrimSpace(k)
			tv := strings.TrimSpace(v)
			if tk == "" || tv == "" {
				continue
			}
			clean[tk] = tv
		}
		if len(clean) == 0 {
			out.LyricsSources = nil
		} else {
			out.LyricsSources = clean
		}
	} else {
		out.LyricsSources = nil
	}
	if len(out.LosslessTracks) > 0 {
		seen := make(map[string]struct{}, len(out.LosslessTracks))
		clean := make([]string, 0, len(out.LosslessTracks))
		for _, id := range out.LosslessTracks {
			id = strings.TrimSpace(id)
			if id == "" {
				continue
			}
			if _, dup := seen[id]; dup {
				continue
			}
			seen[id] = struct{}{}
			clean = append(clean, id)
		}
		if len(clean) == 0 {
			out.LosslessTracks = nil
		} else {
			out.LosslessTracks = clean
		}
	} else {
		out.LosslessTracks = nil
	}
	out.Equalizer = out.Equalizer.Normalized()
	if len(out.TrackEqualizers) > 0 {
		clean := make(map[string]domain.EqualizerSettings, len(out.TrackEqualizers))
		for k, v := range out.TrackEqualizers {
			tk := strings.TrimSpace(k)
			if tk == "" {
				continue
			}
			clean[tk] = v.Normalized()
		}
		if len(clean) == 0 {
			out.TrackEqualizers = nil
		} else {
			out.TrackEqualizers = clean
		}
	} else {
		out.TrackEqualizers = nil
	}
	out.LoudnessTargetLUFS = domain.NormalizeLoudnessTargetLUFS(out.LoudnessTargetLUFS)
	if out.Volume < 0 || out.Volume > 1 {
		out.Volume = 0.85
	}
	// Preserve an explicitly saved 0 volume only if the JSON had favorites/recent/etc.;
	// otherwise default is handled by defaultSnapshot.
	return out
}

func cloneSnapshot(in domain.LibrarySnapshot) domain.LibrarySnapshot {
	out := in
	if in.Favorites != nil {
		out.Favorites = make([]domain.Track, len(in.Favorites))
		copy(out.Favorites, in.Favorites)
	}
	if in.Recent != nil {
		out.Recent = make([]domain.Track, len(in.Recent))
		copy(out.Recent, in.Recent)
	}
	if in.RecentSearches != nil {
		out.RecentSearches = make([]string, len(in.RecentSearches))
		copy(out.RecentSearches, in.RecentSearches)
	}
	if in.Queue != nil {
		out.Queue = make([]domain.Track, len(in.Queue))
		copy(out.Queue, in.Queue)
	}
	if in.UnshuffledOrder != nil {
		out.UnshuffledOrder = make([]int, len(in.UnshuffledOrder))
		copy(out.UnshuffledOrder, in.UnshuffledOrder)
	}
	if in.LyricsProviderOrder != nil {
		out.LyricsProviderOrder = make([]string, len(in.LyricsProviderOrder))
		copy(out.LyricsProviderOrder, in.LyricsProviderOrder)
	}
	if len(in.LyricsSources) > 0 {
		out.LyricsSources = make(map[string]string, len(in.LyricsSources))
		for k, v := range in.LyricsSources {
			out.LyricsSources[k] = v
		}
	} else {
		out.LyricsSources = nil
	}
	if len(in.LosslessTracks) > 0 {
		out.LosslessTracks = make([]string, len(in.LosslessTracks))
		copy(out.LosslessTracks, in.LosslessTracks)
	} else {
		out.LosslessTracks = nil
	}
	if len(in.TrackEqualizers) > 0 {
		out.TrackEqualizers = make(map[string]domain.EqualizerSettings, len(in.TrackEqualizers))
		for k, v := range in.TrackEqualizers {
			out.TrackEqualizers[k] = v
		}
	} else {
		out.TrackEqualizers = nil
	}
	return out
}

func isValidPermutation(order []int, n int) bool {
	if n <= 0 || len(order) != n {
		return false
	}
	seen := make([]bool, n)
	for _, idx := range order {
		if idx < 0 || idx >= n || seen[idx] {
			return false
		}
		seen[idx] = true
	}
	return true
}

func writeAtomic(path string, snap domain.LibrarySnapshot) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(snap, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".takt-lib-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		// On Windows os.Rename may fail if destination exists on older filesystems; replace safely.
		_ = os.Remove(path)
		if err2 := os.Rename(tmpName, path); err2 != nil {
			_ = os.Remove(tmpName)
			return err2
		}
	}
	return nil
}
