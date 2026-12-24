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
