package artwork

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func makeTestPNG(w, h int) []byte {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.Set(x, y, color.RGBA{R: 120, G: 80, B: 200, A: 255})
		}
	}
	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return buf.Bytes()
}

func makeTestJPEG(w, h int) []byte {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.Set(x, y, color.RGBA{R: 200, G: 120, B: 60, A: 255})
		}
	}
	var buf bytes.Buffer
	_ = jpeg.Encode(&buf, img, &jpeg.Options{Quality: 90})
	return buf.Bytes()
}

func TestCacheDiskHitScalesAndNowPlaying(t *testing.T) {
	var hits atomic.Int32
	pngBytes := makeTestPNG(600, 600)
	jpgBytes := makeTestJPEG(64, 64)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.URL.Path == "/cover.jpg" {
			w.Header().Set("Content-Type", "image/jpeg")
			_, _ = w.Write(jpgBytes)
			return
		}
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(pngBytes)
	}))
	defer srv.Close()

	dir := t.TempDir()
	c1 := NewCacheWithDir(dir)
	resCh := make(chan struct{ w, h float32 }, 1)
	c1.Fetch(srv.URL+"/cover.png", func(bmp *ui.Bitmap) {
		if bmp != nil {
			w, h := ui.ImageSize(bmp)
			resCh <- struct{ w, h float32 }{w, h}
		}
	})
	select {
	case sz := <-resCh:
		if sz.w > defaultMaxSide || sz.h > defaultMaxSide {
			t.Fatalf("expected scaled <= %d, got %vx%v", defaultMaxSide, sz.w, sz.h)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for artwork fetch")
	}
	if hits.Load() != 1 {
		t.Fatalf("expected 1 HTTP hit, got %d", hits.Load())
	}

	c2 := NewCacheWithDir(dir)
	resCh2 := make(chan struct{}, 1)
	c2.Fetch(srv.URL+"/cover.png", func(bmp *ui.Bitmap) {
		if bmp != nil {
			resCh2 <- struct{}{}
		}
	})
	select {
	case <-resCh2:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for disk-cached artwork fetch")
	}
	if hits.Load() != 1 {
		t.Fatalf("expected disk cache hit with 1 total HTTP request, got %d", hits.Load())
	}

	np := c2.FetchNowPlayingBytes(context.Background(), srv.URL+"/cover.png")
	if len(np) == 0 {
		t.Fatal("expected NowPlaying bytes from disk cache")
	}
	if hits.Load() != 1 {
		t.Fatalf("expected FetchNowPlayingBytes to reuse disk cache, got %d hits", hits.Load())
	}

	npJPG := c2.FetchNowPlayingBytes(context.Background(), srv.URL+"/cover.jpg")
	if !bytes.Equal(npJPG, jpgBytes) {
		t.Fatal("expected JPEG NowPlaying bytes passed through unchanged")
	}
}

func TestCacheWebPDecode(t *testing.T) {
	// Minimal valid 1x1 lossless WebP (VP8L) image bytes.
	webp1x1 := []byte{
		0x52, 0x49, 0x46, 0x46, 0x1a, 0x00, 0x00, 0x00,
		0x57, 0x45, 0x42, 0x50, 0x56, 0x50, 0x38, 0x4c,
		0x0d, 0x00, 0x00, 0x00, 0x2f, 0x00, 0x00, 0x00,
		0x10, 0x07, 0x10, 0x11, 0x11, 0x88, 0x88, 0xfe,
		0x07, 0x00,
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/webp")
		_, _ = w.Write(webp1x1)
	}))
	defer srv.Close()

	c := NewCacheWithDir(t.TempDir())
	ch := make(chan struct{ w, h float32 }, 1)
	c.Fetch(srv.URL+"/tiny.webp", func(bmp *ui.Bitmap) {
		if bmp != nil {
			w, h := ui.ImageSize(bmp)
			ch <- struct{ w, h float32 }{w, h}
		}
	})
	select {
	case sz := <-ch:
		if sz.w != 1 || sz.h != 1 {
			t.Fatalf("expected 1x1 webp, got %vx%v", sz.w, sz.h)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out decoding webp")
	}
	np := c.FetchNowPlayingBytes(context.Background(), srv.URL+"/tiny.webp")
	if len(np) < 2 || np[0] != 0xff || np[1] != 0xd8 {
		t.Fatalf("expected transcoded JPEG header, got %x", np[:min(len(np), 4)])
	}
}
