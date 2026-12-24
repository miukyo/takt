package cache

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const pruneIntervalWrites = 16

// DefaultDir returns the per-user cache directory for a Takt subsystem namespace.
func DefaultDir(namespace string) string {
	base, err := os.UserCacheDir()
	if err != nil || strings.TrimSpace(base) == "" {
		base = filepath.Join(os.TempDir(), "takt-cache")
	} else {
		base = filepath.Join(base, "takt")
	}
	ns := strings.TrimSpace(namespace)
	if ns == "" {
		return base
	}
	return filepath.Join(base, ns)
}

// DiskCache is a bounded, TTL-aware flat-file cache keyed by SHA-256 hash.
type DiskCache struct {
	dir      string
	maxBytes int64
	ttl      time.Duration

	writes  atomic.Uint64
	pruning atomic.Bool
	mu      sync.Mutex
}

// NewDiskCache creates a DiskCache rooted at dir with size and age limits.
// It returns nil if dir is empty or cannot be created.
func NewDiskCache(dir string, maxBytes int64, ttl time.Duration) *DiskCache {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return nil
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil
	}
	return &DiskCache{
		dir:      dir,
		maxBytes: maxBytes,
		ttl:      ttl,
	}
}

// Dir returns the cache directory path.
func (c *DiskCache) Dir() string {
	if c == nil {
		return ""
	}
	return c.dir
}

// KeyPath returns the backing file path for key.
func (c *DiskCache) KeyPath(key string) string {
	sum := sha256.Sum256([]byte(key))
	return filepath.Join(c.dir, hex.EncodeToString(sum[:])+".bin")
}

// Get reads the cached payload for key if present and unexpired.
func (c *DiskCache) Get(key string) ([]byte, bool) {
	if c == nil || key == "" {
		return nil, false
	}
	p := c.KeyPath(key)
	info, err := os.Stat(p)
	if err != nil || info.IsDir() {
		return nil, false
	}
	if c.ttl > 0 && time.Since(info.ModTime()) > c.ttl {
		_ = os.Remove(p)
		return nil, false
	}
	data, err := os.ReadFile(p)
	if err != nil || len(data) == 0 {
		return nil, false
	}
	// Refresh mtime infrequently so reads keep hot entries alive without churn.
	if time.Since(info.ModTime()) > time.Hour {
		now := time.Now()
		_ = os.Chtimes(p, now, now)
	}
	return data, true
}

// Put writes data atomically for key and schedules periodic pruning.
func (c *DiskCache) Put(key string, data []byte) error {
	if c == nil || key == "" || len(data) == 0 {
		return nil
	}
	if err := os.MkdirAll(c.dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(c.dir, ".tmp-*")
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
	dst := c.KeyPath(key)
	if err := os.Rename(tmpName, dst); err != nil {
		// Windows rejects Rename over an existing file in some cases.
		_ = os.Remove(dst)
		if err2 := os.Rename(tmpName, dst); err2 != nil {
			_ = os.Remove(tmpName)
			return err2
		}
	}
	if c.writes.Add(1)%pruneIntervalWrites == 0 {
		c.schedulePrune()
	}
	return nil
}

// Delete removes key from disk if present.
func (c *DiskCache) Delete(key string) {
	if c == nil || key == "" {
		return
	}
	_ = os.Remove(c.KeyPath(key))
}

func (c *DiskCache) schedulePrune() {
	if !c.pruning.CompareAndSwap(false, true) {
		return
	}
	go func() {
		defer c.pruning.Store(false)
		c.Prune()
	}()
}

// Prune removes expired entries and trims oldest files down to 85% of maxBytes.
func (c *DiskCache) Prune() {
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

// CleanDir removes all regular files in dir (best-effort, ignoring missing dir).
func CleanDir(dir string) {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, de := range entries {
		if de.IsDir() {
			continue
		}
		_ = os.Remove(filepath.Join(dir, de.Name()))
	}
}

// DirSize returns the total size in bytes of regular files directly inside dir.
func DirSize(dir string) int64 {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return 0
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0
	}
	var total int64
	for _, de := range entries {
		if de.IsDir() {
			continue
		}
		if info, err := de.Info(); err == nil {
			total += info.Size()
		}
	}
	return total
}
