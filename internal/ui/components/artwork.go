package components

import (
	"sync/atomic"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"takt/internal/artwork"
	"takt/internal/ui/icons"
	"takt/internal/ui/theme"
	"takt/plugins/squircleglass"
)

// Artwork renders a cached squircle (or circular for artists) thumbnail using a
// zero-ClipPath GPU shader with a calm fallback.
func Artwork(cache *artwork.Cache, rawURL string, size, radius float32, circular bool) ui.Element {
	var initial *ui.Bitmap
	hasCached := false
	if cache != nil && rawURL != "" {
		if bmp, ok := cache.Get(rawURL); ok {
			initial = bmp
			hasCached = true
		}
	}
	src := ui.NewSignal[*ui.Bitmap](initial)
	if cache != nil && rawURL != "" && !hasCached {
		c := ui.Current()
		var alive atomic.Bool
		alive.Store(true)
		ui.OnCleanup(func() { alive.Store(false) })
		cache.Fetch(rawURL, func(bmp *ui.Bitmap) {
			if !alive.Load() {
				return
			}
			c.Post(func() {
				if alive.Load() {
					src.Set(bmp)
				}
			})
		})
	}
	return artworkFrame(cache, func() string { return rawURL }, src, size, radius, nil, circular, icons.MusicNote)
}

// Avatar renders a cached circular account avatar with a user icon fallback.
func Avatar(cache *artwork.Cache, rawURL string, size float32) ui.Element {
	var initial *ui.Bitmap
	hasCached := false
	if cache != nil && rawURL != "" {
		if bmp, ok := cache.Get(rawURL); ok {
			initial = bmp
			hasCached = true
		}
	}
	src := ui.NewSignal[*ui.Bitmap](initial)
	if cache != nil && rawURL != "" && !hasCached {
		c := ui.Current()
		var alive atomic.Bool
		alive.Store(true)
		ui.OnCleanup(func() { alive.Store(false) })
		cache.Fetch(rawURL, func(bmp *ui.Bitmap) {
			if !alive.Load() {
				return
			}
			c.Post(func() {
				if alive.Load() {
					src.Set(bmp)
				}
			})
		})
	}
	return artworkFrame(cache, func() string { return rawURL }, src, size, size/2, nil, true, icons.User)
}

// LiveAvatar renders a circular account avatar that updates whenever urlFn changes.
func LiveAvatar(cache *artwork.Cache, urlFn func() string, size float32) ui.Element {
	var initial *ui.Bitmap
	u0 := ui.Untrack(urlFn)
	hasInitial := false
	if cache != nil && u0 != "" {
		if bmp, ok := cache.Get(u0); ok {
			initial = bmp
			hasInitial = true
		}
	}
	src := ui.NewSignal[*ui.Bitmap](initial)
	activeURL := u0
	c := ui.Current()
	var alive atomic.Bool
	alive.Store(true)
	var reqID atomic.Uint64
	ui.OnCleanup(func() { alive.Store(false) })

	load := func(u string) {
		id := reqID.Add(1)
		activeURL = u
		if cache == nil || u == "" {
			src.Set(nil)
			return
		}
		if bmp, ok := cache.Get(u); ok {
			src.Set(bmp)
			return
		}
		src.Set(nil)
		cache.Fetch(u, func(bmp *ui.Bitmap) {
			if !alive.Load() || reqID.Load() != id {
				return
			}
			c.Post(func() {
				if alive.Load() && reqID.Load() == id {
					src.Set(bmp)
				}
			})
		})
	}
	if cache != nil && u0 != "" && !hasInitial {
		id := reqID.Add(1)
		cache.Fetch(u0, func(bmp *ui.Bitmap) {
			if !alive.Load() || reqID.Load() != id {
				return
			}
			c.Post(func() {
				if alive.Load() && reqID.Load() == id {
					src.Set(bmp)
				}
			})
		})
	}
	ui.Watch(urlFn, func(u, _ string) {
		load(u)
	})

	return artworkFrame(cache, func() string { return activeURL }, src, size, size/2, nil, true, icons.User)
}

// ArtworkDims defines the square pixel size and corner radius for a reactive artwork frame.
type ArtworkDims struct {
	Size   float32
	Radius float32
}

func liveArtworkSource(cache *artwork.Cache, urlFn func() string) (*ui.Signal[*ui.Bitmap], func() string) {
	var initial *ui.Bitmap
	u0 := ui.Untrack(urlFn)
	hasInitial := false
	if cache != nil && u0 != "" {
		if bmp, ok := cache.Get(u0); ok {
			initial = bmp
			hasInitial = true
		}
	}
	src := ui.NewSignal[*ui.Bitmap](initial)
	activeURL := u0
	c := ui.Current()
	var alive atomic.Bool
	alive.Store(true)
	var reqID atomic.Uint64
	ui.OnCleanup(func() { alive.Store(false) })

	load := func(u string) {
		id := reqID.Add(1)
		activeURL = u
		if cache == nil || u == "" {
			src.Set(nil)
			return
		}
		if bmp, ok := cache.Get(u); ok {
			src.Set(bmp)
			return
		}
		src.Set(nil)
		cache.Fetch(u, func(bmp *ui.Bitmap) {
			if !alive.Load() || reqID.Load() != id {
				return
			}
			c.Post(func() {
				if alive.Load() && reqID.Load() == id {
					src.Set(bmp)
				}
			})
		})
	}
	if cache != nil && u0 != "" && !hasInitial {
		id := reqID.Add(1)
		cache.Fetch(u0, func(bmp *ui.Bitmap) {
			if !alive.Load() || reqID.Load() != id {
				return
			}
			c.Post(func() {
				if alive.Load() && reqID.Load() == id {
					src.Set(bmp)
				}
			})
		})
	}
	ui.Watch(urlFn, func(u, _ string) {
		load(u)
	})
	return src, func() string { return activeURL }
}

// LiveArtwork renders a squircle artwork frame that updates whenever urlFn changes.
func LiveArtwork(cache *artwork.Cache, urlFn func() string, size, radius float32) ui.Element {
	src, getURL := liveArtworkSource(cache, urlFn)
	return artworkFrame(cache, getURL, src, size, radius, nil, false, icons.MusicNote)
}

// LiveArtworkDynamic renders a squircle artwork frame whose image and dimensions react to urlFn and dims.
func LiveArtworkDynamic(cache *artwork.Cache, urlFn func() string, dims ui.Reader[ArtworkDims]) ui.Element {
	src, getURL := liveArtworkSource(cache, urlFn)
	return artworkFrame(cache, getURL, src, 0, 0, dims, false, icons.MusicNote)
}

func artworkFrame(cache *artwork.Cache, getURL func() string, src *ui.Signal[*ui.Bitmap], size, radius float32, dims ui.Reader[ArtworkDims], circular bool, fallbackIcon *ui.SVG) ui.Element {
	if fallbackIcon == nil {
		fallbackIcon = icons.MusicNote
	}
	var frame ui.Element
	if dims != nil {
		frame = ui.Box().Style(
			s.Dynamic(func() s.Attr {
				d := dims.Get()
				return s.Of(s.Width(d.Size), s.Height(d.Size))
			}),
			s.Align(s.Center),
			s.Justify(s.Center),
			s.NoShrink(true),
		)
	} else {
		frame = ui.Box().Style(
			s.Width(size),
			s.Height(size),
			s.Align(s.Center),
			s.Justify(s.Center),
			s.NoShrink(true),
		)
	}

	c := ui.Current()
	var alive atomic.Bool
	alive.Store(true)
	ui.OnCleanup(func() { alive.Store(false) })

	var (
		initialized  bool
		prev         *ui.Bitmap
		lastReleased *ui.Bitmap
		fadeStart    time.Time
		fading       bool
	)

	frame.Draw(func(p *ui.Painter, r ui.Rect) {
		img := src.Peek()
		if !initialized {
			initialized = true
			prev = img
		} else if img != prev {
			prev = img
			if img != nil && !p.Preferences().ReduceMotion {
				fadeStart = p.Now()
				fading = true
			} else {
				fading = false
			}
		}

		alpha := float32(1)
		if fading {
			k := float32(p.Now().Sub(fadeStart)) / float32(180*time.Millisecond)
			if k >= 1 {
				fading = false
			} else {
				alpha = ui.EaseOut(max(k, 0))
				p.RepaintNext()
			}
		}

		drawRadius := radius
		if dims != nil {
			drawRadius = dims.Peek().Radius
		}
		bg := p.Theme().Resolve(theme.ArtPlaceholder)
		squircleglass.PaintImageAlpha(p, r, img, bg, drawRadius, circular, alpha)

		if img != nil && cache != nil && img != lastReleased && getURL != nil {
			lastReleased = img
			u := getURL()
			if u != "" {
				bmp := img
				c.Post(func() {
					if alive.Load() {
						cache.ReleaseBitmapPixels(u, bmp)
					}
				})
			}
		}
	})

	ui.Effect(func() {
		src.Get()
		if dims != nil {
			dims.Get()
		}
		frame.Repaint()
	})

	return frame.Children(func() {
		ui.Show(
			func() bool { return src.Get() == nil },
			func() {
				if dims != nil {
					ui.Icon(fallbackIcon).Style(
						s.Dynamic(func() s.Attr {
							sz := max(dims.Get().Size*0.36, 14)
							return s.Of(s.Width(sz), s.Height(sz))
						}),
						s.TextColor(s.Palette.TextMuted),
					)
				} else {
					iconSize := max(size*0.36, 14)
					ui.Icon(fallbackIcon).Style(s.Width(iconSize), s.Height(iconSize), s.TextColor(s.Palette.TextMuted))
				}
			},
		)
	})
}
