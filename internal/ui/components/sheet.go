package components

import (
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"takt/internal/ui/theme"
	"takt/plugins/squircleglass"
)

const sheetDragStartSlop = float32(6)

var (
	sheetSnapBackAnim = ui.Animation{
		Spring: ui.SpringOptions{Duration: 260 * time.Millisecond, Bounce: 0.0},
	}
	sheetGrabberColor = s.LightDark(s.RGBA(0, 0, 0, 0.22), s.RGBA(255, 255, 255, 0.28))
)

// SheetOptions configures a modal bottom sheet built on ui.DialogBase.
type SheetOptions struct {
	Label         string
	MaxWidth      float32
	CornerRadius  float32
	BackdropAlpha float32
	PaddingX      float32
	PaddingTop    float32
	PaddingBottom float32
	Gap           float32
	Flush         bool
	HideHandle    bool
	DisableDrag   bool
}

// Sheet renders a mobile modal bottom sheet with top squircle corners,
// a grabber pill, safe-area/IME bottom padding, inner scroll containment,
// swipe-down dismissal, backdrop tap dismissal, and Escape/Back shortcuts.
func Sheet(open *ui.Signal[bool], opts SheetOptions, content func()) {
	maxW := opts.MaxWidth
	if maxW <= 0 {
		maxW = 540
	}
	radius := opts.CornerRadius
	if radius <= 0 {
		radius = theme.RadiusSheet
	}
	backdropAlpha := opts.BackdropAlpha
	if backdropAlpha < 0 {
		backdropAlpha = 0
	} else if backdropAlpha == 0 {
		backdropAlpha = 0.36
	}

	var padX, padTop, padBottom, gap float32
	if !opts.Flush {
		padX = opts.PaddingX
		if padX <= 0 {
			padX = 20
		}
		padTop = opts.PaddingTop
		if padTop <= 0 {
			padTop = 6
			if opts.HideHandle {
				padTop = 18
			}
		}
		padBottom = opts.PaddingBottom
		if padBottom <= 0 {
			padBottom = 20
		}
		gap = opts.Gap
		if gap < 0 {
			gap = 0
		} else if gap == 0 {
			gap = 14
		}
	}

	c := ui.Current()
	safe := c.SafeArea()

	ui.DialogBase(open, func(backdrop, panel ui.Element) {
		backdrop.Style(
			s.Align(s.Center),
			s.Justify(s.End),
			s.Background(s.RGBA(0, 0, 0, backdropAlpha)),
		)

		dragY := ui.NewAnimated(0, sheetSnapBackAnim)

		panel.Style(
			s.Width(s.Fill),
			s.MaxWidth(maxW),
			s.Dynamic(func() s.Attr {
				sz := c.Size().Get()
				in := safe.Get()
				maxH := float32(640)
				if sz.Height > 0 {
					maxH = max(sz.Height-in.Top-16, 200)
				}
				botPad := in.Bottom
				if opts.Flush && botPad < 8 {
					botPad = 8
				}
				return s.Of(s.MaxHeight(maxH), s.Padding(0, 0, botPad, 0))
			}),
			s.Radius(radius, radius, 0, 0),
			s.Gap(0),
			s.Overflow(s.Clip),
			s.Cursor(s.CursorDefault),
			theme.BottomSheetMotion,
			ui.LivePose(ui.AnimatedPose{Y: dragY}),
		).Material(squircleglass.Glass{
			BlurRadius:    22,
			BottomGlow:    -1,
			BorderOpacity: 1.0,
		}).OverlayShortcut(0, ui.KeyBack, func() {
			open.Set(false)
		})

		if opts.Label != "" {
			panel.Label(opts.Label)
		}

		if !opts.DisableDrag {
			var (
				pulling  bool
				dragging bool
				startY   float32
				lastY    float32
				velY     float32
				lastAt   time.Time
			)
			panel.DragAxis(s.Vertical).OnPointer(func(ev ui.PointerEvent) {
				if ev.Button != 0 && ev.Kind != ui.PointerCancel {
					return
				}
				switch ev.Kind {
				case ui.PointerPress:
					pulling = true
					dragging = false
					startY = ev.Window.Y
					lastY = ev.Window.Y
					velY = 0
					lastAt = c.Now()
				case ui.PointerMove:
					if !pulling {
						return
					}
					dy := max(ev.Window.Y-startY, 0)
					if !dragging {
						if dy < sheetDragStartSlop {
							return
						}
						dragging = true
					}
					now := c.Now()
					if dt := now.Sub(lastAt).Seconds(); dt > 0.001 {
						inst := (ev.Window.Y - lastY) / float32(dt)
						velY = 0.65*velY + 0.35*inst
						lastY = ev.Window.Y
						lastAt = now
					}
					dragY.Jump(dy)
				case ui.PointerRelease:
					if !pulling {
						return
					}
					pulling = false
					if !dragging {
						return
					}
					dragging = false
					dy := max(ev.Window.Y-startY, 0)
					threshold := Clamp32(panel.Bounds().H*0.28, 64, 120)
					if dy > threshold || (dy > 24 && velY > 480) {
						open.Set(false)
						return
					}
					dragY.Set(0)
				case ui.PointerCancel:
					if !pulling {
						return
					}
					pulling = false
					dragging = false
					dragY.Set(0)
				}
			})
		}

		if !opts.HideHandle {
			ui.Box().Style(
				s.Width(s.Fill),
				s.Padding(10, 0, 6, 0),
				s.Align(s.Center),
				s.Justify(s.Center),
				s.NoShrink(true),
			).PassThrough(true).Children(func() {
				ui.Box().Style(s.Width(36), s.Height(4)).Material(squircleglass.Surface{
					CornerRadius: 2,
					Fill:         sheetGrabberColor,
					Border:       s.Transparent,
					BottomGlow:   0,
				}).PassThrough(true)
			})
		}

		theme.ApplyScrollbars(ui.ScrollView().Style(
			s.Width(s.Fill),
			s.Shrink(1),
			s.MinHeight(0),
		)).Children(func() {
			ui.Column().Style(
				s.Width(s.Fill),
				s.Padding(padTop, padX, padBottom, padX),
				s.Gap(gap),
			).Children(content)
		})
	})
}
