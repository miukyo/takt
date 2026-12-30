package components

import (
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"takt/internal/ui/theme"
	"takt/plugins/squircleglass"
)

// MeterOptions configures Takt's custom squircle Meter / ScrubMeter slider.
type MeterOptions struct {
	Label       string
	Accent      bool
	OnDark      bool
	Height      float32
	KnobSize    float32
	KnobWidth   float32
	TrackHeight float32
	Disabled    func() bool
	OnChange    func()
}

type localTween struct {
	from, to, v float32
	start       time.Time
	set         bool
}

func (t *localTween) at(target float32, d time.Duration, now time.Time, jump bool) float32 {
	if !t.set || jump {
		t.from, t.to, t.v, t.start, t.set = target, target, target, now, true
		return target
	}
	if target != t.to {
		t.from, t.to, t.start = t.v, target, now
	}
	k := float32(1)
	if d > 0 {
		k = min(max(float32(now.Sub(t.start))/float32(d), 0), 1)
	}
	t.v = t.from + (t.to-t.from)*ui.EaseOut(k)
	if k >= 1 {
		t.from, t.v = t.to, t.to
	}
	return t.v
}

func (t *localTween) moving() bool { return t.v != t.to }

// Meter renders a single-pass GPU squircle progress/volume meter built on ui.SliderBase
// with smooth hover expansion and gentle value gliding.
func Meter(value *ui.Signal[float64], opts MeterOptions) ui.Element {
	height := opts.Height
	if height <= 0 {
		height = 20
	}
	baseTrackH := opts.TrackHeight
	if baseTrackH <= 0 {
		baseTrackH = 6
	}

	sl := ui.SliderBase(value, 0, 1).Style(
		s.Height(height),
		s.Cursor(s.CursorPointer),
		s.Disabled(s.Opacity(0.45), s.Cursor(s.CursorDefault)),
	)
	if opts.Label != "" {
		sl.Label(opts.Label)
	}
	if opts.Disabled != nil {
		sl.Disabled(opts.Disabled)
	}
	if opts.OnChange != nil {
		sl.OnChange(opts.OnChange)
	}

	ui.Effect(func() {
		value.Get()
		sl.Repaint()
	})

	var engageTween, valTween localTween

	sl.Draw(func(p *ui.Painter, r ui.Rect) {
		if r.W <= 0 || r.H <= 0 {
			return
		}
		t := p.Theme()
		disabled := p.Disabled()
		pressed := p.Pressed() && !disabled
		hovered := theme.PainterHovered(p) && !disabled
		now := p.Now()
		reduceMotion := p.Preferences().ReduceMotion

		engTarget := float32(0)
		if hovered || pressed {
			engTarget = 1
		}
		eng := engageTween.at(engTarget, 140*time.Millisecond, now, reduceMotion)

		rawVal := min(max(float32(value.Peek()), 0), 1)
		dispVal := valTween.at(rawVal, 90*time.Millisecond, now, reduceMotion || pressed)

		if engageTween.moving() || valTween.moving() {
			p.RepaintNext()
		}

		th := baseTrackH + 2.0*eng

		trackBg := s.RGBA(0, 0, 0, 0.12)
		trackRim := s.RGBA(255, 255, 255, 0)
		// trackRim := s.RGBA(255, 255, 255, 0.45)
		if opts.OnDark {
			trackBg = s.RGBA(255, 255, 255, 0.22)
		} else if t.Dark {
			trackBg = s.RGBA(255, 255, 255, 0.12)
			// trackRim = s.RGBA(255, 255, 255, 0.14)
		}

		var fromC, toC s.Color
		if opts.OnDark {
			fromC = s.RGBA(255, 255, 255, 0.78)
			toC = s.Hex("#ffffff")
		} else if opts.Accent {
			if t.Dark {
				fromC = s.Hex("#d92649")
				toC = s.Hex("#ff6682")
			} else {
				fromC = s.Hex("#b81b39")
				toC = s.Hex("#e83558")
			}
		} else {
			if t.Dark {
				fromC = s.RGBA(235, 235, 245, 0.72)
				toC = s.RGBA(255, 255, 255, 0.96)
			} else {
				fromC = s.RGBA(48, 48, 56, 0.72)
				toC = s.RGBA(24, 24, 30, 0.94)
			}
		}

		idleH := opts.KnobSize
		if idleH == 0 {
			idleH = 10
		}
		hoverH := max(idleH+2.5, 12.5)
		if !opts.Accent {
			hoverH = max(idleH+2.0, 12.0)
		}
		knobH := idleH + (hoverH-idleH)*eng
		knobW := knobH * 1.5
		if opts.KnobWidth > 0 {
			if idleH > 0 {
				knobW = opts.KnobWidth * (knobH / idleH)
			} else {
				knobW = opts.KnobWidth * eng
			}
		}
		knobBorder := s.RGBA(255, 255, 255, 0)
		if !t.Dark && !opts.OnDark {
			knobBorder = s.RGBA(0, 0, 0, 0.14)
		}

		sk := !disabled

		if opts.KnobSize == -1 {
			knobH = 0
			knobW = 0
			sk = false
		}

		squircleglass.PaintMeter(p, r, squircleglass.MeterStyle{
			Value:       dispVal,
			TrackHeight: th,
			KnobWidth:   knobW,
			KnobHeight:  knobH,
			ShowKnob:    sk,
			TrackBg:     trackBg,
			TrackRim:    trackRim,
			FillFrom:    fromC,
			FillTo:      toC,
			KnobFill:    s.Hex("#ffffff"),
			KnobBorder:  knobBorder,
		})
	})

	return sl
}
