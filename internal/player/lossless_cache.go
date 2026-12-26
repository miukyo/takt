package player

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"takt/internal/cache"
)

const (
	defaultLosslessCacheMaxBytes = int64(512 << 20)
	defaultLosslessCacheTTL      = 14 * 24 * time.Hour
	maxLosslessCacheFileBytes    = int64(256 << 20)
	losslessCachePruneInterval   = 4
)

type cachedAudioFile struct {
	*os.File
	size int64
}

func (f *cachedAudioFile) Size() int64 { return f.size }

// LosslessAudioCache stores completed lossless audio files on disk with size and TTL limits.
type LosslessAudioCache struct {
	dir       string
	keyPrefix string
	maxBytes  int64
	ttl       time.Duration

	writes  atomic.Uint64
	pruning atomic.Bool
	mu      sync.Mutex
}

// NewLosslessAudioCache creates a bounded streaming disk cache rooted at dir.
// It returns nil if dir is empty or cannot be created.
func NewLosslessAudioCache(dir string) *LosslessAudioCache {
	return newAudioCache(dir, "v1|lossless|")
}

// NewYouTubeAudioCache creates a bounded streaming disk cache for YouTube audio rooted at dir.
// It returns nil if dir is empty or cannot be created.
func NewYouTubeAudioCache(dir string) *LosslessAudioCache {
	return newAudioCache(dir, "v1|yt|")
}

func newAudioCache(dir, keyPrefix string) *LosslessAudioCache {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return nil
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil
	}
	if keyPrefix == "" {
		keyPrefix = "v1|lossless|"
	}
	return &LosslessAudioCache{
		dir:       dir,
		keyPrefix: keyPrefix,
		maxBytes:  defaultLosslessCacheMaxBytes,
		ttl:       defaultLosslessCacheTTL,
	}
}

// Dir returns the cache directory path.
func (c *LosslessAudioCache) Dir() string {
	if c == nil {
		return ""
	}
	return c.dir
}

func (c *LosslessAudioCache) keyPath(trackID string) string {
	prefix := c.keyPrefix
	if prefix == "" {
		prefix = "v1|lossless|"
	}
	sum := sha256.Sum256([]byte(prefix + strings.TrimSpace(trackID)))
	return filepath.Join(c.dir, hex.EncodeToString(sum[:])+".audio")
}

// Has reports whether an unexpired cached lossless file exists for trackID.
func (c *LosslessAudioCache) Has(trackID string) bool {
	if c == nil || strings.TrimSpace(trackID) == "" {
		return false
	}
	p := c.keyPath(trackID)
	info, err := os.Stat(p)
	if err != nil || info.IsDir() || info.Size() <= 0 {
		return false
	}
	if c.ttl > 0 && time.Since(info.ModTime()) > c.ttl {
		_ = os.Remove(p)
		return false
	}
	return true
}

// Open opens a cached lossless file for streaming decode without buffering it in RAM.
func (c *LosslessAudioCache) Open(trackID string) (*cachedAudioFile, bool) {
	if c == nil || strings.TrimSpace(trackID) == "" {
		return nil, false
	}
	p := c.keyPath(trackID)
	info, err := os.Stat(p)
	if err != nil || info.IsDir() || info.Size() <= 0 {
		return nil, false
	}
	if c.ttl > 0 && time.Since(info.ModTime()) > c.ttl {
		_ = os.Remove(p)
		return nil, false
	}
	f, err := os.Open(p)
	if err != nil {
		return nil, false
	}
	if time.Since(info.ModTime()) > time.Hour {
		now := time.Now()
		_ = os.Chtimes(p, now, now)
	}
	return &cachedAudioFile{File: f, size: info.Size()}, true
}

// PutFromReader streams r into a temporary file and atomically commits it into the cache.
func (c *LosslessAudioCache) PutFromReader(trackID string, r io.Reader, expectedSize int64) error {
	if c == nil || strings.TrimSpace(trackID) == "" || r == nil {
		return nil
	}
	if expectedSize > maxLosslessCacheFileBytes {
		return errors.New("player: lossless file exceeds cache limit")
	}
	if err := os.MkdirAll(c.dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(c.dir, ".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
	}

	buf := make([]byte, 64*1024)
	var written int64
	for {
		n, rErr := r.Read(buf)
		if n > 0 {
			written += int64(n)
			if written > maxLosslessCacheFileBytes {
				cleanup()
				return errors.New("player: lossless file exceeds cache limit")
			}
			if _, wErr := tmp.Write(buf[:n]); wErr != nil {
				cleanup()
				return wErr
			}
		}
		if rErr != nil {
			if rErr == io.EOF {
				break
			}
			cleanup()
			return rErr
		}
	}
	if written <= 0 || (expectedSize > 0 && written != expectedSize) {
		cleanup()
		return io.ErrUnexpectedEOF
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	dst := c.keyPath(trackID)
	if err := os.Rename(tmpName, dst); err != nil {
		_ = os.Remove(dst)
		if err2 := os.Rename(tmpName, dst); err2 != nil {
			_ = os.Remove(tmpName)
			return err2
		}
	}
	if c.writes.Add(1)%losslessCachePruneInterval == 0 {
		c.schedulePrune()
	}
	return nil
}

// Delete removes the cached lossless file for trackID if present.
func (c *LosslessAudioCache) Delete(trackID string) {
	if c == nil || strings.TrimSpace(trackID) == "" {
		return
	}
	_ = os.Remove(c.keyPath(trackID))
}

// RetainOnly removes every cached audio file whose track ID is not in keepTrackIDs.
func (c *LosslessAudioCache) RetainOnly(keepTrackIDs map[string]struct{}) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()

	keepNames := make(map[string]struct{}, len(keepTrackIDs))
	for id := range keepTrackIDs {
		if strings.TrimSpace(id) == "" {
			continue
		}
		keepNames[filepath.Base(c.keyPath(id))] = struct{}{}
	}
	entries, err := os.ReadDir(c.dir)
	if err != nil {
		return
	}
	now := time.Now()
	for _, de := range entries {
		if de.IsDir() {
			continue
		}
		name := de.Name()
		if strings.HasPrefix(name, ".tmp-") {
			if info, err := de.Info(); err == nil && now.Sub(info.ModTime()) > 10*time.Minute {
				_ = os.Remove(filepath.Join(c.dir, name))
			}
			continue
		}
		if _, keep := keepNames[name]; keep {
			continue
		}
		_ = os.Remove(filepath.Join(c.dir, name))
	}
}

// Clear removes all cached lossless files from disk.
func (c *LosslessAudioCache) Clear() {
	if c == nil {
		return
	}
	cache.CleanDir(c.dir)
}

func (c *LosslessAudioCache) schedulePrune() {
	if !c.pruning.CompareAndSwap(false, true) {
		return
	}
	go func() {
		defer c.pruning.Store(false)
		c.Prune()
	}()
}

// Prune removes stale temp files, expired entries, and trims oldest audio files to 85% of maxBytes.
func (c *LosslessAudioCache) Prune() {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()

	entries, err := os.ReadDir(c.dir)
	if err != nil {
		return
	}
	type fileEntry struct {
		path    string
		size    int64
		modTime time.Time
	}
	var kept []fileEntry
	var total int64
	now := time.Now()
	for _, de := range entries {
		if de.IsDir() {
			continue
		}
		name := de.Name()
		if strings.HasPrefix(name, ".tmp-") {
			if info, err := de.Info(); err == nil && now.Sub(info.ModTime()) > 10*time.Minute {
				_ = os.Remove(filepath.Join(c.dir, name))
			}
			continue
		}
		info, err := de.Info()
		if err != nil {
			continue
		}
		p := filepath.Join(c.dir, name)
		if c.ttl > 0 && now.Sub(info.ModTime()) > c.ttl {
			_ = os.Remove(p)
			continue
		}
		sz := info.Size()
		kept = append(kept, fileEntry{path: p, size: sz, modTime: info.ModTime()})
		total += sz
	}
	if c.maxBytes <= 0 || total <= c.maxBytes {
		return
	}
	sort.Slice(kept, func(i, j int) bool {
		return kept[i].modTime.Before(kept[j].modTime)
	})
	target := c.maxBytes * 85 / 100
	for _, f := range kept {
		if total <= target {
			break
		}
		if err := os.Remove(f.path); err == nil {
			total -= f.size
		}
	}
}
