package cache

import (
	"bytes"
	"compress/zlib"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	pruneIntervalWrites  = 16
	minCompressBytes     = 128
	maxDecompressedBytes = 32 << 20
)

var (
	compressedMagic = [...]byte{'T', 'K', 'Z', 0x01}
	zlibWriterPool  = sync.Pool{
		New: func() any {
			w, _ := zlib.NewWriterLevel(io.Discard, zlib.DefaultCompression)
			return w
		},
	}
)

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
	writeMu sync.RWMutex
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
	plain, ok := decodePayload(data)
	if !ok {
		_ = os.Remove(p)
		return nil, false
	}
	// Refresh mtime infrequently so reads keep hot entries alive without churn.
	if time.Since(info.ModTime()) > time.Hour {
		now := time.Now()
		_ = os.Chtimes(p, now, now)
	}
	return plain, true
}

// Put writes data atomically for key (compressing when worthwhile) and schedules periodic pruning.
func (c *DiskCache) Put(key string, data []byte) error {
	if c == nil || key == "" || len(data) == 0 {
		return nil
	}
	payload, _ := encodePayload(data)
	if len(payload) == 0 {
		return io.ErrShortWrite
	}
	c.writeMu.RLock()
	if err := os.MkdirAll(c.dir, 0o755); err != nil {
		c.writeMu.RUnlock()
		return err
	}
	tmp, err := os.CreateTemp(c.dir, ".tmp-*")
	if err != nil {
		c.writeMu.RUnlock()
		return err
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(payload); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		c.writeMu.RUnlock()
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		c.writeMu.RUnlock()
		return err
	}
	dst := c.KeyPath(key)
	if err := os.Rename(tmpName, dst); err != nil {
		// Windows rejects Rename over an existing file in some cases.
		_ = os.Remove(dst)
		if err2 := os.Rename(tmpName, dst); err2 != nil {
			_ = os.Remove(tmpName)
			c.writeMu.RUnlock()
			return err2
		}
	}
	c.writeMu.RUnlock()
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
	c.writeMu.RLock()
	_ = os.Remove(c.KeyPath(key))
	c.writeMu.RUnlock()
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
		if sz >= minCompressBytes && sz <= maxDecompressedBytes {
			hdr := peekFileHeader(p)
			if len(hdr) > 0 && !bytes.HasPrefix(hdr, compressedMagic[:]) && !isAlreadyCompressed(hdr) {
				if newSize, ok := c.compressLegacyFile(p, info.ModTime()); ok {
					sz = newSize
				}
			}
		}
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

func isAlreadyCompressed(data []byte) bool {
	switch {
	case len(data) >= 3 && data[0] == 0xff && data[1] == 0xd8 && data[2] == 0xff:
		return true // JPEG
	case len(data) >= 8 && bytes.Equal(data[:8], []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}):
		return true // PNG
	case len(data) >= 12 && bytes.Equal(data[:4], []byte("RIFF")) && bytes.Equal(data[8:12], []byte("WEBP")):
		return true // WebP
	case len(data) >= 6 && (bytes.Equal(data[:6], []byte("GIF87a")) || bytes.Equal(data[:6], []byte("GIF89a"))):
		return true // GIF
	case len(data) >= 2 && data[0] == 0x1f && data[1] == 0x8b:
		return true // Gzip
	case len(data) >= 4 && bytes.Equal(data[:4], []byte{0x28, 0xb5, 0x2f, 0xfd}):
		return true // Zstd
	case len(data) >= 4 && bytes.Equal(data[:4], []byte("fLaC")):
		return true // FLAC
	case len(data) >= 4 && bytes.Equal(data[:4], []byte("OggS")):
		return true // Ogg
	default:
		return false
	}
}

func encodePayload(data []byte) ([]byte, bool) {
	mustWrap := bytes.HasPrefix(data, compressedMagic[:])
	if !mustWrap && (len(data) < minCompressBytes || isAlreadyCompressed(data)) {
		return data, false
	}
	var buf bytes.Buffer
	buf.Write(compressedMagic[:])
	zw := zlibWriterPool.Get().(*zlib.Writer)
	zw.Reset(&buf)
	_, wErr := zw.Write(data)
	cErr := zw.Close()
	zw.Reset(io.Discard)
	zlibWriterPool.Put(zw)
	if wErr != nil || cErr != nil {
		if mustWrap {
			return nil, false
		}
		return data, false
	}
	out := buf.Bytes()
	if !mustWrap && len(out) >= len(data) {
		return data, false
	}
	return out, true
}

func decodePayload(data []byte) ([]byte, bool) {
	if !bytes.HasPrefix(data, compressedMagic[:]) {
		return data, true
	}
	zr, err := zlib.NewReader(bytes.NewReader(data[len(compressedMagic):]))
	if err != nil {
		return nil, false
	}
	plain, rErr := io.ReadAll(io.LimitReader(zr, maxDecompressedBytes+1))
	cErr := zr.Close()
	if rErr != nil || cErr != nil || len(plain) == 0 || int64(len(plain)) > maxDecompressedBytes {
		return nil, false
	}
	return plain, true
}

func peekFileHeader(path string) []byte {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	var hdr [12]byte
	n, _ := io.ReadFull(f, hdr[:])
	_ = f.Close()
	if n <= 0 {
		return nil
	}
	return hdr[:n]
}

func (c *DiskCache) compressLegacyFile(path string, modTime time.Time) (int64, bool) {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()

	curInfo, err := os.Stat(path)
	if err != nil || curInfo.IsDir() || !curInfo.ModTime().Equal(modTime) {
		return 0, false
	}
	raw, err := os.ReadFile(path)
	if err != nil || len(raw) < minCompressBytes || bytes.HasPrefix(raw, compressedMagic[:]) || isAlreadyCompressed(raw) {
		return 0, false
	}
	encoded, ok := encodePayload(raw)
	if !ok || len(encoded) >= len(raw) {
		return 0, false
	}
	tmp, err := os.CreateTemp(c.dir, ".tmp-*")
	if err != nil {
		return 0, false
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(encoded); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return 0, false
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return 0, false
	}
	_ = os.Chtimes(tmpName, modTime, modTime)
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
		return 0, false
	}
	return int64(len(encoded)), true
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
