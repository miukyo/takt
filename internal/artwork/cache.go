package artwork

import (
	"bytes"
	"container/list"
	"context"
	"image"
	_ "image/gif"
	"image/jpeg"
	"image/png"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"
	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp"

	"takt/internal/cache"
)

const (
	defaultMaxEntries   = 36
	defaultDiskMaxBytes = 96 << 20
	defaultDiskTTL      = 14 * 24 * time.Hour
	defaultMaxSide      = 1080
	maxImageBytes       = 8 * 1024 * 1024
	maxConcurrent       = 6
)

type entry struct {
	key      string
	bitmap   *ui.Bitmap
	released bool
}

// Cache downloads, disk-caches, decodes (including pure-Go WebP), and LRU-caches album artwork bitmaps.
type Cache struct {
	hc         *http.Client
	disk       *cache.DiskCache
	maxEntries int
	sem        chan struct{}

	mu       sync.Mutex
	items    map[string]*list.Element
	order    *list.List
	inFlight map[string][]func(*ui.Bitmap)
}

// NewCache creates a bounded artwork cache backed by the default per-user disk cache.
func NewCache() *Cache {
	return NewCacheWithDir(cache.DefaultDir("artwork"))
}

// NewCacheWithDir creates a bounded artwork cache backed by dir (in-memory only if dir is empty).
func NewCacheWithDir(dir string) *Cache {
	return &Cache{
		hc:         &http.Client{Timeout: 15 * time.Second},
		disk:       cache.NewDiskCache(dir, defaultDiskMaxBytes, defaultDiskTTL),
		maxEntries: defaultMaxEntries,
		sem:        make(chan struct{}, maxConcurrent),
		items:      make(map[string]*list.Element),
		order:      list.New(),
		inFlight:   make(map[string][]func(*ui.Bitmap)),
	}
}

// Get returns a cached bitmap immediately without performing I/O.
func (c *Cache) Get(rawURL string) (*ui.Bitmap, bool) {
	url := strings.TrimSpace(rawURL)
	if c == nil || url == "" {
		return nil, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if el, ok := c.items[url]; ok {
		c.order.MoveToFront(el)
		return el.Value.(*entry).bitmap, true
	}
	return nil, false
}

// Prune removes expired entries, compacts legacy files, and enforces the disk cache limit.
func (c *Cache) Prune() {
	if c == nil || c.disk == nil {
		return
	}
	c.disk.Prune()
}

// ClearCache drops all in-memory artwork bitmaps and removes cached artwork files on disk.
func (c *Cache) ClearCache() {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.items = make(map[string]*list.Element)
	c.order.Init()
	c.mu.Unlock()
	if c.disk != nil {
		cache.CleanDir(c.disk.Dir())
	}
}

// Fetch asynchronously loads (disk cache first, then HTTP) and decodes rawURL,
// calling onLoaded when complete. Concurrent requests for the same URL are coalesced.
func (c *Cache) Fetch(rawURL string, onLoaded func(*ui.Bitmap)) {
	url := strings.TrimSpace(rawURL)
	if c == nil || url == "" {
		return
	}
	if bmp, ok := c.Get(url); ok {
		if onLoaded != nil {
			onLoaded(bmp)
		}
		return
	}

	c.mu.Lock()
	if waiters, pending := c.inFlight[url]; pending {
		if onLoaded != nil {
			c.inFlight[url] = append(waiters, onLoaded)
		}
		c.mu.Unlock()
		return
	}
	if onLoaded != nil {
		c.inFlight[url] = []func(*ui.Bitmap){onLoaded}
	} else {
		c.inFlight[url] = []func(*ui.Bitmap){}
	}
	c.mu.Unlock()

	go c.loadAndNotify(url)
}

func (c *Cache) loadAndNotify(url string) {
	c.sem <- struct{}{}
	bmp, err := c.loadBitmap(context.Background(), url)
	<-c.sem

	var waiters []func(*ui.Bitmap)
	c.mu.Lock()
	waiters = c.inFlight[url]
	delete(c.inFlight, url)
	if err == nil && bmp != nil {
		c.putLocked(url, bmp)
	}
	c.mu.Unlock()

	if err == nil && bmp != nil {
		for _, fn := range waiters {
			if fn != nil {
				fn(bmp)
			}
		}
	}
}

func (c *Cache) loadBitmap(ctx context.Context, url string) (*ui.Bitmap, error) {
	if data, ok := c.disk.Get(url); ok {
		bmp, err := ui.DecodeBitmapScaled(data, defaultMaxSide)
		if err == nil {
			return bmp, nil
		}
		c.disk.Delete(url)
	}
	data, err := c.downloadBytes(ctx, url)
	if err != nil {
		return nil, err
	}
	bmp, err := ui.DecodeBitmapScaled(data, defaultMaxSide)
	if err != nil {
		return nil, err
	}
	_ = c.disk.Put(url, shrinkArtworkForCache(data))
	return bmp, nil
}

// ReleaseBitmapPixels drops CPU-side pixels of bmp once it has been drawn/uploaded,
// restoring them from the disk cache if the renderer ever requests them again.
// Must be called on the UI thread after first paint.
func (c *Cache) ReleaseBitmapPixels(rawURL string, bmp *ui.Bitmap) {
	url := strings.TrimSpace(rawURL)
	if c == nil || c.disk == nil || url == "" || bmp == nil {
		return
	}
	c.mu.Lock()
	el, ok := c.items[url]
	if !ok {
		c.mu.Unlock()
		return
	}
	e := el.Value.(*entry)
	if e.bitmap != bmp || e.released {
		c.mu.Unlock()
		return
	}
	e.released = true
	disk := c.disk
	c.mu.Unlock()

	bmp.ReleasePixelsWith(func() (image.Image, error) {
		data, ok := disk.Get(url)
		if !ok {
			return nil, os.ErrNotExist
		}
		img, _, err := image.Decode(bytes.NewReader(data))
		if err != nil {
			return nil, err
		}
		return img, nil
	})
}

// FetchNowPlayingBytes returns PNG or JPEG artwork bytes suitable for mygo.NowPlayingInfo.Artwork.
// Reads from the disk cache when available and transcodes WebP to JPEG on demand without retaining bytes in RAM.
func (c *Cache) FetchNowPlayingBytes(ctx context.Context, rawURL string) []byte {
	url := strings.TrimSpace(rawURL)
	if c == nil || url == "" {
		return nil
	}
	var raw []byte
	if data, ok := c.disk.Get(url); ok {
		raw = data
	} else {
		downloaded, err := c.downloadBytes(ctx, url)
		if err != nil {
			return nil
		}
		raw = shrinkArtworkForCache(downloaded)
		_ = c.disk.Put(url, raw)
	}
	return toNowPlayingBytes(raw)
}

func (c *Cache) downloadBytes(ctx context.Context, url string) ([]byte, error) {
	if !strings.HasPrefix(url, "https://") && !strings.HasPrefix(url, "http://") {
		return nil, io.ErrUnexpectedEOF
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (compatible; Takt/1.0)")
	resp, err := c.hc.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, io.ErrUnexpectedEOF
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxImageBytes+1))
	if err != nil || len(data) == 0 || len(data) > maxImageBytes {
		return nil, io.ErrUnexpectedEOF
	}
	return data, nil
}

func (c *Cache) putLocked(key string, bmp *ui.Bitmap) {
	if el, ok := c.items[key]; ok {
		e := el.Value.(*entry)
		if e.bitmap != bmp {
			e.bitmap = bmp
			e.released = false
		}
		c.order.MoveToFront(el)
		return
	}
	e := &entry{key: key, bitmap: bmp}
	el := c.order.PushFront(e)
	c.items[key] = el
	for c.order.Len() > c.maxEntries {
		back := c.order.Back()
		if back == nil {
			break
		}
		c.order.Remove(back)
		delete(c.items, back.Value.(*entry).key)
	}
}

func isOpaqueImage(img image.Image) bool {
	if oq, ok := img.(interface{ Opaque() bool }); ok {
		return oq.Opaque()
	}
	return false
}

func shrinkArtworkForCache(data []byte) []byte {
	if len(data) == 0 {
		return data
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 || max(cfg.Width, cfg.Height) <= defaultMaxSide {
		return data
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return data
	}
	w, h := cfg.Width, cfg.Height
	if w >= h {
		h = max(1, (h*defaultMaxSide+w/2)/w)
		w = defaultMaxSide
	} else {
		w = max(1, (w*defaultMaxSide+h/2)/h)
		h = defaultMaxSide
	}
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.BiLinear.Scale(dst, dst.Bounds(), img, img.Bounds(), draw.Src, nil)

	var buf bytes.Buffer
	if isOpaqueImage(img) {
		if err := jpeg.Encode(&buf, dst, &jpeg.Options{Quality: 82}); err != nil {
			return data
		}
	} else {
		enc := png.Encoder{CompressionLevel: png.BestCompression}
		if err := enc.Encode(&buf, dst); err != nil {
			return data
		}
	}
	if buf.Len() > 0 && buf.Len() < len(data) {
		return buf.Bytes()
	}
	return data
}

func toNowPlayingBytes(raw []byte) []byte {
	if len(raw) == 0 {
		return nil
	}
	_, format, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil {
		return nil
	}
	switch strings.ToLower(format) {
	case "jpeg", "jpg", "png":
		return raw
	default:
		img, _, err := image.Decode(bytes.NewReader(raw))
		if err != nil {
			return nil
		}
		var buf bytes.Buffer
		if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 85}); err != nil {
			return nil
		}
		return buf.Bytes()
	}
}
