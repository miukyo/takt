package components

import (
	"sync/atomic"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"takt/internal/state"
	"takt/plugins/squircleglass"
)

// CoverBackdrop renders a static heavily blurred GPU cover-art background with
// smooth track-change crossfading, shared by Desktop FullView and Mobile NowPlaying.
func CoverBackdrop(st *state.Store) {
	c := ui.Current()
	var (
		alive      atomic.Bool
		reqID      atomic.Uint64
		curBmp     atomic.Pointer[ui.Bitmap]
		prevBmp    atomic.Pointer[ui.Bitmap]
		fadeStart  time.Time
		fadeActive bool
	)
	alive.Store(true)
	ui.OnCleanup(func() {
		// Keep curBmp/prevBmp intact while exit transition paints;
		// they are released once the exiting node is removed at animation end.
		alive.Store(false)
	})

	bg := ui.Box().Style(
		s.Position(s.Absolute),
		s.Top(0),
		s.Right(0),
		s.Bottom(0),
		s.Left(0),
	).PassThrough(true)

	applyBitmap := func(bmp *ui.Bitmap) {
		old := curBmp.Load()
		if old != nil && old != bmp {
			prevBmp.Store(old)
			fadeStart = time.Now()
			fadeActive = true
		} else if old == nil {
			fadeActive = false
		}
		curBmp.Store(bmp)
		bg.Repaint()
	}

	urlFn := func() string {
		if tr := st.CurrentTrack.Get(); tr != nil {
			return tr.Thumbnail
		}
		return ""
	}
	loadArt := func(u string) {
		id := reqID.Add(1)
		if st.Art == nil || u == "" {
			applyBitmap(nil)
			return
		}
		if bmp, ok := st.Art.Get(u); ok {
			applyBitmap(bmp)
			return
		}
		st.Art.Fetch(u, func(bmp *ui.Bitmap) {
			if !alive.Load() || reqID.Load() != id {
				return
			}
			c.Post(func() {
				if alive.Load() && reqID.Load() == id {
					applyBitmap(bmp)
				}
			})
		})
	}
	loadArt(ui.Untrack(urlFn))
	ui.Watch(urlFn, func(u, _ string) {
		loadArt(u)
	})

	bg.Draw(func(p *ui.Painter, r ui.Rect) {
		rm := p.ReduceMotion()
		now := p.Now()

		cf := float32(1.0)
		prev := prevBmp.Load()
		if rm && prev != nil {
			fadeActive = false
			prevBmp.Store(nil)
			prev = nil
		} else if fadeActive && prev != nil {
			k := float32(now.Sub(fadeStart)) / float32(650*time.Millisecond)
			if k >= 1 {
				cf = 1.0
				fadeActive = false
				prevBmp.Store(nil)
				prev = nil
			} else if k > 0 {
				cf = ui.EaseOut(k)
			} else {
				cf = 0
			}
		}

		squircleglass.PaintCoverBackground(p, r, curBmp.Load(), prev, cf, 0)
		if !rm && fadeActive && prev != nil {
			p.AnimationFrameRate(30)
		}
	})
}
