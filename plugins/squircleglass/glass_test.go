package squircleglass

import (
	"image"
	"testing"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestSquirclePathGeometry(t *testing.T) {
	r := ui.Rect{X: 0, Y: 0, W: 100, H: 100}
	radius := float32(30)
	p := SquirclePath(r, radius)

	b := p.Bounds()
	if b.W < 99 || b.H < 99 {
		t.Fatalf("unexpected bounds: %+v", b)
	}
	if !p.Contains(50, 50) {
		t.Errorf("center (50,50) should be inside squircle")
	}
	if p.Contains(0.5, 0.5) {
		t.Errorf("far corner (0.5,0.5) should be outside squircle")
	}
	// On a card-like ratio (30/50 = 0.6), adaptive exponent ~2.66 stays fuller than a circular arc.
	// Circle 45° point: 30 - 30*0.7071 = 8.79; adaptive squircle: ~6.87.
	if !p.Contains(7.5, 7.5) {
		t.Errorf("point (7.5,7.5) should be inside adaptive squircle corner")
	}

	// On a full-radius bar (h=76, r=38), adaptive curve cuts deeper than shallow n=4.2.
	bar := ui.Rect{X: 0, Y: 0, W: 400, H: 76}
	barAdaptive := SquirclePath(bar, 38)
	// Shallow n=4.2 at 45° sits at ~5.79, whereas adaptive (~2.2) sits at ~10.27.
	// So (7.5, 7.5) is outside the deeply rounded adaptive bar corner!
	if barAdaptive.Contains(7.5, 7.5) {
		t.Errorf("point (7.5,7.5) should be outside deeply rounded adaptive bar corner")
	}
	if !barAdaptive.Contains(12, 12) {
		t.Errorf("point (12,12) should be inside deeply rounded adaptive bar corner")
	}
	if eff := EffectiveExponent(164, 164, 24, DefaultExponent); eff <= 2.9 {
		t.Errorf("card exponent = %v, expected > 2.9", eff)
	}
	if eff := EffectiveExponent(400, 76, 38, DefaultExponent); eff >= 2.25 {
		t.Errorf("bar full-radius exponent = %v, expected ~2.2", eff)
	}
}

func TestGlassRenderingLightDarkAndReduceTransparency(t *testing.T) {
	makeView := func() func() {
		return func() {
			ui.Box().Style(
				style.Width(200),
				style.Height(120),
				style.Position(style.Relative),
			).Children(func() {
				// Split red/blue backdrop.
				ui.Row().Style(style.Width(200), style.Height(120)).Children(func() {
					ui.Box().Style(style.Width(100), style.Height(120), style.Background(style.RGB(220, 40, 60)))
					ui.Box().Style(style.Width(100), style.Height(120), style.Background(style.RGB(30, 80, 220)))
				})
				// Floating squircle glass pane.
				ui.Box().Style(
					style.Position(style.Absolute),
					style.Left(20),
					style.Top(20),
					style.Width(160),
					style.Height(80),
				).Material(Glass{
					CornerRadius: 28,
					BlurRadius:   12,
					BottomGlow:   1.0,
				})
			})
		}
	}

	lum := func(r, g, b uint8) float32 {
		return 0.2126*float32(r) + 0.7152*float32(g) + 0.0722*float32(b)
	}

	for _, tc := range []struct {
		name               string
		dark               bool
		reduceTransparency bool
		highContrast       bool
	}{
		{"light", false, false, false},
		{"dark", true, false, false},
		{"dark_reduce_transparency", true, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tt := ui.NewTester(makeView(), 200, 120)
			tt.SetDark(tc.dark)
			tt.SetPreferences(ui.Preferences{
				ReduceTransparency: tc.reduceTransparency,
				HighContrast:       tc.highContrast,
			})
			img := tt.Image()

			corner := img.RGBAAt(21, 21)
			if corner.R < 200 || corner.B > 80 {
				t.Errorf("corner outside squircle = %v, want backdrop red", corner)
			}

			if !tc.reduceTransparency {
				mid := img.RGBAAt(100, 60)
				if mid.R < 20 || mid.B < 20 {
					t.Errorf("center seam = %v, expected blended red+blue blur", mid)
				}
				midInterior := img.RGBAAt(60, 56)
				botInterior := img.RGBAAt(60, 96)
				if lum(botInterior.R, botInterior.G, botInterior.B) <= lum(midInterior.R, midInterior.G, midInterior.B) {
					t.Errorf("expected bottom inner glow brighter than middle: mid=%v bot=%v", midInterior, botInterior)
				}
			}

			if u := tt.Untracked(); len(u) > 0 {
				t.Errorf("untracked reads: %v", u)
			}
			if se := tt.StaticEffects(); len(se) > 0 {
				t.Errorf("static effects: %v", se)
			}
		})
	}
}

func TestSurfaceRendering(t *testing.T) {
	focused := ui.NewSignal(false)
	view := func() {
		ui.Box().Style(
			style.Width(160),
			style.Height(60),
			style.Padding(10),
			style.Background(style.RGB(20, 20, 24)),
		).Children(func() {
			box := ui.Box().Style(style.Width(140), style.Height(40)).Material(Surface{
				CornerRadius: 16,
				Fill:         style.RGB(36, 36, 44),
				Border:       style.RGBA(255, 255, 255, 0.14),
				FocusBorder:  style.RGB(217, 38, 73),
				BottomGlow:   0.5,
				Focused:      focused.Peek,
			})
			ui.Effect(func() {
				focused.Get()
				box.Repaint()
			})
		})
	}
	tt := ui.NewTester(view, 160, 60)
	tt.SetDark(true)
	img := tt.Image()
	center := img.RGBAAt(80, 30)
	if center.R < 25 || center.B < 35 {
		t.Errorf("unfocused surface center = %v", center)
	}
	focused.Set(true)
	tt.Frame()
	img2 := tt.Image()
	edge := img2.RGBAAt(80, 10)
	if edge.R <= edge.B {
		t.Errorf("focused border pixel = %v, expected crimson focus tint", edge)
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Errorf("untracked reads: %v", u)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Errorf("static effects: %v", se)
	}

	t.Run("transparent_border_draws_no_rim", func(t *testing.T) {
		noBorderView := func() {
			ui.Box().Style(
				style.Width(160),
				style.Height(60),
				style.Padding(10),
				style.Background(style.RGB(20, 20, 24)),
			).Children(func() {
				ui.Box().Style(style.Width(140), style.Height(40)).Material(Surface{
					CornerRadius: 16,
					Fill:         style.RGB(36, 36, 44),
					Border:       style.Transparent,
					BottomGlow:   0,
				})
			})
		}
		nt := ui.NewTester(noBorderView, 160, 60)
		nt.SetDark(true)
		nimg := nt.Image()
		topEdge := nimg.RGBAAt(80, 10)
		fillCenter := nimg.RGBAAt(80, 30)
		if topEdge != fillCenter {
			t.Errorf("expected no border rim when Border is transparent: topEdge=%v fillCenter=%v", topEdge, fillCenter)
		}
	})
}

func TestPaintImageSquircleAndCircular(t *testing.T) {
	solid := image.NewRGBA(image.Rect(0, 0, 8, 8))
	for i := 0; i < len(solid.Pix); i += 4 {
		solid.Pix[i], solid.Pix[i+1], solid.Pix[i+2], solid.Pix[i+3] = 220, 40, 80, 255
	}
	bmp := ui.NewBitmap(solid)

	for _, circular := range []bool{false, true} {
		view := func() {
			ui.Box().Style(
				style.Width(100),
				style.Height(100),
				style.Background(style.RGB(15, 15, 20)),
			).Draw(func(p *ui.Painter, r ui.Rect) {
				PaintImage(p, ui.Rect{X: 10, Y: 10, W: 80, H: 80}, bmp, style.RGB(40, 40, 48), 22, circular)
			})
		}
		tt := ui.NewTester(view, 100, 100)
		img := tt.Image()
		center := img.RGBAAt(50, 50)
		if center.R < 200 || center.G > 60 {
			t.Errorf("circular=%v center = %v, want image color", circular, center)
		}
		corner := img.RGBAAt(11, 11)
		if corner.R > 40 {
			t.Errorf("circular=%v corner = %v, expected background outside mask", circular, corner)
		}
		if u := tt.Untracked(); len(u) > 0 {
			t.Errorf("circular=%v untracked reads: %v", circular, u)
		}
		if se := tt.StaticEffects(); len(se) > 0 {
			t.Errorf("circular=%v static effects: %v", circular, se)
		}
	}
}

func TestPaintMeter(t *testing.T) {
	view := func() {
		ui.Box().Style(
			style.Width(200),
			style.Height(30),
			style.Background(style.RGB(20, 20, 26)),
		).Draw(func(p *ui.Painter, r ui.Rect) {
			PaintMeter(p, ui.Rect{X: 10, Y: 5, W: 180, H: 20}, MeterStyle{
				Value:       0.4,
				TrackHeight: 8,
				KnobSize:    12,
				ShowKnob:    true,
				TrackBg:     style.RGBA(255, 255, 255, 0.14),
				TrackRim:    style.RGBA(255, 255, 255, 0.16),
				FillFrom:    style.RGB(217, 38, 73),
				FillTo:      style.RGB(255, 102, 130),
				KnobFill:    style.RGB(255, 255, 255),
				KnobBorder:  style.RGBA(0, 0, 0, 0.2),
			})
		})
	}
	tt := ui.NewTester(view, 200, 30)
	img := tt.Image()
	left := img.RGBAAt(40, 15)
	right := img.RGBAAt(160, 15)
	if left.R <= left.B || left.R < 180 {
		t.Errorf("filled left pixel = %v, want crimson accent", left)
	}
	if right.R > 80 {
		t.Errorf("unfilled right pixel = %v, want muted groove", right)
	}
	// Knob is centered at x = 10 + 180*0.4 = 82, y = 15, with height 12 and width 21 (1.75x).
	// Horizontal offset +8 is inside the wider capsule; vertical offset +8 is outside.
	knobCenter := img.RGBAAt(82, 15)
	knobHoriz := img.RGBAAt(90, 15)
	knobVert := img.RGBAAt(82, 23)
	if knobCenter.R < 200 || knobCenter.G < 200 || knobCenter.B < 200 {
		t.Errorf("knob center pixel = %v, want bright white pill", knobCenter)
	}
	if knobHoriz.R < 200 || knobHoriz.G < 200 || knobHoriz.B < 200 {
		t.Errorf("knob horizontal wing pixel (90,15) = %v, expected wide white pill", knobHoriz)
	}
	if knobVert.R > 120 && knobVert.G > 120 && knobVert.B > 120 {
		t.Errorf("knob vertical offset pixel (82,23) = %v, expected outside capsule height", knobVert)
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Errorf("untracked reads: %v", u)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Errorf("static effects: %v", se)
	}
}

func TestPaintImageAlphaAndInteractiveGlass(t *testing.T) {
	solid := image.NewRGBA(image.Rect(0, 0, 8, 8))
	for i := 0; i < len(solid.Pix); i += 4 {
		solid.Pix[i], solid.Pix[i+1], solid.Pix[i+2], solid.Pix[i+3] = 220, 40, 80, 255
	}
	bmp := ui.NewBitmap(solid)

	for _, tc := range []struct {
		name  string
		alpha float32
		wantR uint8
		min   bool
	}{
		{"zero_shows_placeholder", 0.0, 60, false},
		{"one_shows_image", 1.0, 200, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			view := func() {
				ui.Box().Style(style.Width(80), style.Height(80)).Draw(func(p *ui.Painter, r ui.Rect) {
					PaintImageAlpha(p, ui.Rect{W: 80, H: 80}, bmp, style.RGB(40, 40, 48), 18, false, tc.alpha)
				})
			}
			tt := ui.NewTester(view, 80, 80)
			px := tt.Image().RGBAAt(40, 40)
			if tc.min && px.R < tc.wantR {
				t.Errorf("alpha=%v center=%v, want R>=%d", tc.alpha, px, tc.wantR)
			}
			if !tc.min && px.R > tc.wantR {
				t.Errorf("alpha=%v center=%v, want R<=%d", tc.alpha, px, tc.wantR)
			}
		})
	}

	t.Run("interactive_glass_attach_material", func(t *testing.T) {
		var attached ui.Material
		view := func() {
			ui.Box().Style(style.Width(120), style.Height(60)).Children(func() {
				el := ui.Box().Style(style.Width(100), style.Height(40))
				attached = (Glass{CornerRadius: 20, Interactive: true}).AttachMaterial(el)
				el.Material(attached)
			})
		}
		tt := ui.NewTester(view, 120, 60)
		tt.Frame()
		if _, ok := attached.(*interactiveGlass); !ok {
			t.Fatalf("expected *interactiveGlass from AttachMaterial, got %T", attached)
		}
		if u := tt.Untracked(); len(u) > 0 {
			t.Errorf("untracked reads: %v", u)
		}
		if se := tt.StaticEffects(); len(se) > 0 {
			t.Errorf("static effects: %v", se)
		}
	})
}

func TestPaintCoverBackground(t *testing.T) {
	red := image.NewRGBA(image.Rect(0, 0, 8, 8))
	blue := image.NewRGBA(image.Rect(0, 0, 8, 8))
	for i := 0; i < len(red.Pix); i += 4 {
		red.Pix[i], red.Pix[i+1], red.Pix[i+2], red.Pix[i+3] = 220, 40, 60, 255
		blue.Pix[i], blue.Pix[i+1], blue.Pix[i+2], blue.Pix[i+3] = 30, 80, 230, 255
	}
	curBmp := ui.NewBitmap(red)
	prevBmp := ui.NewBitmap(blue)

	t.Run("crossfade_bitmaps", func(t *testing.T) {
		view := func() {
			ui.Box().Style(style.Width(120), style.Height(80)).Draw(func(p *ui.Painter, r ui.Rect) {
				PaintCoverBackground(p, r, curBmp, prevBmp, 0.5, 1.2)
			})
		}
		tt := ui.NewTester(view, 120, 80)
		px := tt.Image().RGBAAt(60, 40)
		if px.A != 255 {
			t.Fatalf("expected opaque pixel, got %v", px)
		}
		if u := tt.Untracked(); len(u) > 0 {
			t.Errorf("untracked reads: %v", u)
		}
		if se := tt.StaticEffects(); len(se) > 0 {
			t.Errorf("static effects: %v", se)
		}
	})

	t.Run("nil_fallback", func(t *testing.T) {
		view := func() {
			ui.Box().Style(style.Width(120), style.Height(80)).Draw(func(p *ui.Painter, r ui.Rect) {
				PaintCoverBackground(p, r, nil, nil, 1.0, 0.4)
			})
		}
		tt := ui.NewTester(view, 120, 80)
		px := tt.Image().RGBAAt(60, 40)
		if px.A != 255 {
			t.Fatalf("expected opaque fallback pixel, got %v", px)
		}
	})
}

func TestPaintCoverBackgroundBlursSharpEdge(t *testing.T) {
	split := image.NewRGBA(image.Rect(0, 0, 32, 32))
	for y := 0; y < 32; y++ {
		for x := 0; x < 32; x++ {
			v := uint8(0)
			if x >= 16 {
				v = 255
			}
			i := split.PixOffset(x, y)
			split.Pix[i], split.Pix[i+1], split.Pix[i+2], split.Pix[i+3] = v, v, v, 255
		}
	}
	bmp := ui.NewBitmap(split)
	view := func() {
		ui.Box().Style(style.Width(160), style.Height(80)).Draw(func(p *ui.Painter, r ui.Rect) {
			PaintCoverBackground(p, r, bmp, nil, 1.0, 0.0)
		})
	}
	tt := ui.NewTester(view, 160, 80)
	img := tt.Image()
	left := img.RGBAAt(78, 40)
	right := img.RGBAAt(82, 40)
	diff := int(right.R) - int(left.R)
	if diff < 0 {
		diff = -diff
	}
	if diff > 16 {
		t.Fatalf("expected heavily blurred transition across cover center, left=%v right=%v diff=%d", left, right, diff)
	}
}

func TestCoverBackgroundSlotReuseAndClear(t *testing.T) {
	ClearCoverBackgroundCache()
	bitmaps := make([]*ui.Bitmap, 10)
	for i := range bitmaps {
		im := image.NewRGBA(image.Rect(0, 0, 12, 12))
		r := uint8(20 + i*20)
		b := uint8(240 - i*20)
		for p := 0; p < len(im.Pix); p += 4 {
			im.Pix[p], im.Pix[p+1], im.Pix[p+2], im.Pix[p+3] = r, 60, b, 255
		}
		bitmaps[i] = ui.NewBitmap(im)
	}
	cur := ui.NewSignal(0)
	view := func() {
		ui.Box().Style(style.Width(80), style.Height(80)).Draw(func(p *ui.Painter, r ui.Rect) {
			idx := cur.Get()
			var prev *ui.Bitmap
			if idx > 0 {
				prev = bitmaps[idx-1]
			}
			PaintCoverBackground(p, r, bitmaps[idx], prev, 0.5, 0)
		})
	}
	tt := ui.NewTester(view, 80, 80)
	for i := range bitmaps {
		cur.Set(i)
		img := tt.Image()
		if px := img.RGBAAt(40, 40); px.A != 255 {
			t.Fatalf("bitmap %d expected opaque center pixel, got %v", i, px)
		}
		if n := coverBlurCanvasCount(); n > 2 {
			t.Fatalf("expected <= 2 reusable cover blur canvases, got %d", n)
		}
	}
	ClearCoverBackgroundCache()
	if n := coverBlurCanvasCount(); n != 0 {
		t.Fatalf("expected 0 cover blur canvases after ClearCoverBackgroundCache, got %d", n)
	}
}

func TestPaintCoverBackgroundNoGhosting(t *testing.T) {
	ClearCoverBackgroundCache()
	spot := image.NewRGBA(image.Rect(0, 0, 64, 64))
	for y := 0; y < 64; y++ {
		for x := 0; x < 64; x++ {
			i := spot.PixOffset(x, y)
			if x >= 30 && x < 34 && y >= 30 && y < 34 {
				spot.Pix[i], spot.Pix[i+1], spot.Pix[i+2], spot.Pix[i+3] = 255, 255, 255, 255
			} else {
				spot.Pix[i], spot.Pix[i+1], spot.Pix[i+2], spot.Pix[i+3] = 0, 0, 0, 255
			}
		}
	}
	bmp := ui.NewBitmap(spot)
	view := func() {
		ui.Box().Style(style.Width(128), style.Height(128)).Draw(func(p *ui.Painter, r ui.Rect) {
			PaintCoverBackground(p, r, bmp, nil, 1.0, 0.0)
		})
	}
	tt := ui.NewTester(view, 128, 128)
	img := tt.Image()
	prev := int(img.RGBAAt(64, 64).R)
	for dx := 4; dx <= 56; dx += 4 {
		cur := int(img.RGBAAt(64+dx, 64).R)
		if cur > prev+1 {
			t.Fatalf("detected secondary ghost peak at dx=%d (prev=%d cur=%d)", dx, prev, cur)
		}
		prev = cur
	}
}

func TestGlassAndSurfaceBlockClickThrough(t *testing.T) {
	t.Run("glass_blocks_click_and_hover_and_keeps_child_clickable", func(t *testing.T) {
		underClicks := 0
		underHovered := false
		childClicks := 0
		view := func() {
			ui.Box().Style(
				style.Width(200),
				style.Height(120),
				style.Position(style.Relative),
			).Children(func() {
				ui.ButtonBase().
					Style(style.Width(200), style.Height(120)).
					Label("Behind").
					OnHover(func(in bool) { underHovered = in }).
					OnClick(func() { underClicks++ })
				ui.Box().
					Style(
						style.Position(style.Absolute),
						style.Left(20),
						style.Top(20),
						style.Width(140),
						style.Height(80),
					).
					Material(Glass{CornerRadius: 20}).
					Children(func() {
						ui.ButtonBase().
							Style(
								style.Position(style.Absolute),
								style.Left(20),
								style.Top(20),
								style.Width(60),
								style.Height(40),
							).
							Label("Inside").
							OnClick(func() { childClicks++ })
					})
			})
		}

		tt := ui.NewTester(view, 200, 120)
		// Before any Image() paint, glass must still block hover and click.
		tt.MoveTo(ui.Point{X: 130, Y: 60})
		tt.Frame()
		if underHovered {
			t.Fatal("expected underlying button not hovered through glass before paint")
		}
		tt.ClickAt(ui.Point{X: 130, Y: 60})
		tt.Frame()
		if underClicks != 0 {
			t.Fatalf("expected glass to block click before paint, got underClicks=%d", underClicks)
		}

		// After paint, glass must still block clicks.
		_ = tt.Image()
		tt.ClickAt(ui.Point{X: 130, Y: 60})
		tt.Frame()
		if underClicks != 0 {
			t.Fatalf("expected glass to block click after paint, got underClicks=%d", underClicks)
		}

		// Outside glass remains clickable.
		tt.ClickAt(ui.Point{X: 10, Y: 10})
		tt.Frame()
		if underClicks != 1 {
			t.Fatalf("expected click outside glass to hit underlying button, got underClicks=%d", underClicks)
		}

		// Child button inside glass remains clickable and does not click through.
		tt.ClickAt(ui.Point{X: 70, Y: 60})
		tt.Frame()
		if childClicks != 1 || underClicks != 1 {
			t.Fatalf("expected child button click only, got childClicks=%d underClicks=%d", childClicks, underClicks)
		}

		if u := tt.Untracked(); len(u) > 0 {
			t.Errorf("untracked reads: %v", u)
		}
		if se := tt.StaticEffects(); len(se) > 0 {
			t.Errorf("static effects: %v", se)
		}
	})

	t.Run("glass_passthrough_opt_out", func(t *testing.T) {
		underClicks := 0
		view := func() {
			ui.Box().Style(
				style.Width(200),
				style.Height(120),
				style.Position(style.Relative),
			).Children(func() {
				ui.ButtonBase().
					Style(style.Width(200), style.Height(120)).
					Label("Behind").
					OnClick(func() { underClicks++ })
				ui.Box().
					Style(
						style.Position(style.Absolute),
						style.Left(20),
						style.Top(20),
						style.Width(140),
						style.Height(80),
					).
					Material(Glass{CornerRadius: 20}).
					PassThrough(true)
			})
		}

		tt := ui.NewTester(view, 200, 120)
		tt.ClickAt(ui.Point{X: 90, Y: 60})
		tt.Frame()
		if underClicks != 1 {
			t.Fatalf("expected PassThrough(true) glass to let click through, got underClicks=%d", underClicks)
		}
	})

	t.Run("surface_blocks_overlay_respects_passthrough_and_bubbles_to_parent", func(t *testing.T) {
		overlayUnderClicks := 0
		passUnderClicks := 0
		parentClicks := 0
		view := func() {
			ui.Row().Style(style.Width(300), style.Height(100)).Children(func() {
				// 1. Floating Surface over button blocks clicks.
				ui.Box().Style(style.Width(100), style.Height(100), style.Position(style.Relative)).Children(func() {
					ui.ButtonBase().
						Style(style.Width(100), style.Height(100)).
						OnClick(func() { overlayUnderClicks++ })
					ui.Box().
						Style(style.Position(style.Absolute), style.Left(10), style.Top(10), style.Width(80), style.Height(80)).
						Material(Surface{CornerRadius: 16, Fill: style.RGB(40, 40, 48)})
				})
				// 2. PassThrough Surface lets clicks reach underlying button.
				ui.Box().Style(style.Width(100), style.Height(100), style.Position(style.Relative)).Children(func() {
					ui.ButtonBase().
						Style(style.Width(100), style.Height(100)).
						OnClick(func() { passUnderClicks++ })
					ui.Box().
						Style(style.Position(style.Absolute), style.Left(10), style.Top(10), style.Width(80), style.Height(80)).
						Material(Surface{CornerRadius: 16, Fill: style.RGB(40, 40, 48)}).
						PassThrough(true)
				})
				// 3. Nested Surface inside clickable parent button still activates parent.
				ui.ButtonBase().
					Style(style.Width(100), style.Height(100)).
					OnClick(func() { parentClicks++ }).
					Children(func() {
						ui.Box().
							Style(style.Width(80), style.Height(80)).
							Material(Surface{CornerRadius: 16, Fill: style.RGB(40, 40, 48)})
					})
			})
		}

		tt := ui.NewTester(view, 300, 100)
		tt.ClickAt(ui.Point{X: 50, Y: 50})
		tt.ClickAt(ui.Point{X: 5, Y: 5})
		tt.ClickAt(ui.Point{X: 150, Y: 50})
		tt.ClickAt(ui.Point{X: 250, Y: 50})
		tt.Frame()
		if overlayUnderClicks != 1 {
			t.Fatalf("expected Surface overlay to block (50,50) and allow (5,5), got overlayUnderClicks=%d", overlayUnderClicks)
		}
		if passUnderClicks != 1 {
			t.Fatalf("expected PassThrough Surface to let click through, got passUnderClicks=%d", passUnderClicks)
		}
		if parentClicks != 1 {
			t.Fatalf("expected nested Surface inside button to activate parent, got parentClicks=%d", parentClicks)
		}
		if u := tt.Untracked(); len(u) > 0 {
			t.Errorf("untracked reads: %v", u)
		}
		if se := tt.StaticEffects(); len(se) > 0 {
			t.Errorf("static effects: %v", se)
		}
	})
}

func TestSurfaceSplitStripe(t *testing.T) {
	stripeColor := style.RGB(200, 60, 80)
	bodyColor := style.RGB(80, 40, 120)
	bgColor := style.RGB(10, 10, 14)

	view := func() {
		ui.Box().Style(
			style.Width(160),
			style.Height(86),
			style.Background(bgColor),
		).Children(func() {
			ui.Box().Style(
				style.Width(160),
				style.Height(86),
			).Material(Surface{
				CornerRadius: 16,
				Fill:         bodyColor,
				StripeFrac:   0.26,
				StripeFill:   stripeColor,
				Border:       style.Transparent,
				BottomGlow:   0,
			})
		})
	}
	tt := ui.NewTester(view, 160, 86)
	tt.SetDark(true)
	img := tt.Image()

	left := img.RGBAAt(12, 43)
	if left.R < 180 || left.G > 80 {
		t.Errorf("stripe pixel (12,43) = %v, want stripe %v", left, stripeColor)
	}
	right := img.RGBAAt(100, 43)
	if right.B < 100 || right.R > 100 {
		t.Errorf("body pixel (100,43) = %v, want body %v", right, bodyColor)
	}
	corner := img.RGBAAt(1, 1)
	if corner.R > 25 || corner.G > 25 || corner.B > 25 {
		t.Errorf("outer corner (1,1) = %v, want background %v", corner, bgColor)
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Errorf("untracked reads: %v", u)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Errorf("static effects: %v", se)
	}
}
