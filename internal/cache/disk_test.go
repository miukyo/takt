package cache

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestDiskCachePutGetOverwriteAndDelete(t *testing.T) {
	dir := t.TempDir()
	c := NewDiskCache(dir, 1024*1024, time.Hour)
	if c == nil {
		t.Fatal("expected DiskCache")
	}
	if _, ok := c.Get("missing"); ok {
		t.Fatal("expected miss for absent key")
	}
	if err := c.Put("k1", []byte("hello")); err != nil {
		t.Fatalf("Put k1: %v", err)
	}
	got, ok := c.Get("k1")
	if !ok || !bytes.Equal(got, []byte("hello")) {
		t.Fatalf("Get k1 = (%q, %v)", got, ok)
	}
	if err := c.Put("k1", []byte("updated")); err != nil {
		t.Fatalf("Put k1 overwrite: %v", err)
	}
	got, ok = c.Get("k1")
	if !ok || !bytes.Equal(got, []byte("updated")) {
		t.Fatalf("Get k1 after overwrite = (%q, %v)", got, ok)
	}
	c.Delete("k1")
	if _, ok := c.Get("k1"); ok {
		t.Fatal("expected miss after Delete")
	}
}

func TestDiskCacheTTLExpiry(t *testing.T) {
	dir := t.TempDir()
	c := NewDiskCache(dir, 1024*1024, time.Minute)
	if err := c.Put("old", []byte("data")); err != nil {
		t.Fatalf("Put: %v", err)
	}
	past := time.Now().Add(-2 * time.Minute)
	if err := os.Chtimes(c.KeyPath("old"), past, past); err != nil {
		t.Fatalf("Chtimes: %v", err)
	}
	if _, ok := c.Get("old"); ok {
		t.Fatal("expected expired entry to miss")
	}
	if _, err := os.Stat(c.KeyPath("old")); !os.IsNotExist(err) {
		t.Fatalf("expected expired file removed, stat err = %v", err)
	}
}

func TestDiskCachePruneEvictsOldestTo85Percent(t *testing.T) {
	dir := t.TempDir()
	c := NewDiskCache(dir, 100, time.Hour)
	base := time.Now().Add(-10 * time.Minute)
	for i := range 6 {
		key := fmt.Sprintf("item-%d", i)
		if err := c.Put(key, bytes.Repeat([]byte{'a' + byte(i)}, 20)); err != nil {
			t.Fatalf("Put %s: %v", key, err)
		}
		ts := base.Add(time.Duration(i) * time.Minute)
		if err := os.Chtimes(c.KeyPath(key), ts, ts); err != nil {
			t.Fatalf("Chtimes %s: %v", key, err)
		}
	}
	c.Prune()

	// Total was 120 bytes, maxBytes=100, target=85 -> evict 2 oldest (40 bytes), leave 80 bytes.
	for i := range 2 {
		if _, ok := c.Get(fmt.Sprintf("item-%d", i)); ok {
			t.Fatalf("expected item-%d evicted", i)
		}
	}
	for i := 2; i < 6; i++ {
		if _, ok := c.Get(fmt.Sprintf("item-%d", i)); !ok {
			t.Fatalf("expected item-%d kept", i)
		}
	}
}

func TestCleanDir(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "stale.tmp")
	if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	CleanDir(dir)
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("expected empty dir after CleanDir, got %d entries", len(entries))
	}
	// Missing dir must not panic.
	CleanDir(filepath.Join(dir, "does-not-exist"))
}

func TestDiskCacheAutoCompressionAndLegacyMigration(t *testing.T) {
	dir := t.TempDir()
	c := NewDiskCache(dir, 1024*1024, time.Hour)

	// 1. Compressible JSON payload is stored compressed and round-trips identically.
	jsonPayload := bytes.Repeat([]byte(`{"line":"hello world","startMs":1000,"endMs":2500},`), 20)
	if err := c.Put("json", jsonPayload); err != nil {
		t.Fatalf("Put json: %v", err)
	}
	rawDisk, err := os.ReadFile(c.KeyPath("json"))
	if err != nil {
		t.Fatalf("ReadFile json: %v", err)
	}
	if !bytes.HasPrefix(rawDisk, compressedMagic[:]) {
		t.Fatalf("expected compressed magic prefix on disk, got %x", rawDisk[:min(len(rawDisk), 8)])
	}
	if len(rawDisk) >= len(jsonPayload)/2 {
		t.Fatalf("expected <50%% size on disk, got %d vs %d", len(rawDisk), len(jsonPayload))
	}
	if got, ok := c.Get("json"); !ok || !bytes.Equal(got, jsonPayload) {
		t.Fatalf("Get json mismatch: ok=%v len=%d want=%d", ok, len(got), len(jsonPayload))
	}

	// 2. Already-compressed JPEG-prefixed high-entropy data stays raw on disk.
	jpg := make([]byte, 512)
	copy(jpg, []byte{0xff, 0xd8, 0xff, 0xe0})
	var state uint32 = 123456789
	for i := 4; i < len(jpg); i++ {
		state = state*1664525 + 1013904223
		jpg[i] = byte(state >> 24)
	}
	if err := c.Put("jpg", jpg); err != nil {
		t.Fatalf("Put jpg: %v", err)
	}
	rawJPG, err := os.ReadFile(c.KeyPath("jpg"))
	if err != nil {
		t.Fatalf("ReadFile jpg: %v", err)
	}
	if !bytes.Equal(rawJPG, jpg) {
		t.Fatal("expected JPEG payload stored raw without wrapper")
	}
	if got, ok := c.Get("jpg"); !ok || !bytes.Equal(got, jpg) {
		t.Fatalf("Get jpg mismatch: ok=%v", ok)
	}

	// 3. Raw payload starting with compressedMagic still round-trips unchanged.
	magicPayload := append(append([]byte{}, compressedMagic[:]...), bytes.Repeat([]byte("raw-magic-payload-"), 12)...)
	if err := c.Put("magic", magicPayload); err != nil {
		t.Fatalf("Put magic: %v", err)
	}
	if got, ok := c.Get("magic"); !ok || !bytes.Equal(got, magicPayload) {
		t.Fatalf("Get magic mismatch: ok=%v len=%d want=%d", ok, len(got), len(magicPayload))
	}

	// 4. Legacy uncompressed JSON file is readable before Prune and compacted in place preserving mtime.
	legacyPath := c.KeyPath("legacy")
	legacyData := bytes.Repeat([]byte(`{"provider":"LRCLIB","text":"legacy lyric line"},`), 20)
	if err := os.WriteFile(legacyPath, legacyData, 0o600); err != nil {
		t.Fatalf("WriteFile legacy: %v", err)
	}
	past := time.Now().Add(-20 * time.Minute).Truncate(time.Second)
	if err := os.Chtimes(legacyPath, past, past); err != nil {
		t.Fatalf("Chtimes legacy: %v", err)
	}
	if got, ok := c.Get("legacy"); !ok || !bytes.Equal(got, legacyData) {
		t.Fatalf("Get legacy before Prune failed: ok=%v", ok)
	}
	c.Prune()
	compacted, err := os.ReadFile(legacyPath)
	if err != nil {
		t.Fatalf("ReadFile legacy after Prune: %v", err)
	}
	if !bytes.HasPrefix(compacted, compressedMagic[:]) || len(compacted) >= len(legacyData) {
		t.Fatalf("expected legacy file compressed on Prune: len=%d orig=%d", len(compacted), len(legacyData))
	}
	info, err := os.Stat(legacyPath)
	if err != nil || !info.ModTime().Equal(past) {
		t.Fatalf("expected mtime preserved (%v), got (%v, %v)", past, info.ModTime(), err)
	}
	if got, ok := c.Get("legacy"); !ok || !bytes.Equal(got, legacyData) {
		t.Fatalf("Get legacy after Prune failed: ok=%v", ok)
	}

	// 5. Corrupted TKZ file misses and is deleted.
	corruptPath := c.KeyPath("corrupt")
	corrupt := append(append([]byte{}, compressedMagic[:]...), []byte("not-valid-zlib")...)
	if err := os.WriteFile(corruptPath, corrupt, 0o600); err != nil {
		t.Fatalf("WriteFile corrupt: %v", err)
	}
	if _, ok := c.Get("corrupt"); ok {
		t.Fatal("expected corrupt entry to miss")
	}
	if _, err := os.Stat(corruptPath); !os.IsNotExist(err) {
		t.Fatalf("expected corrupt file removed, stat err = %v", err)
	}
}
