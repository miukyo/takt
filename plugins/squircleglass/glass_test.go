package squircleglass

import (
	"image"
	"testing"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func solidBitmap(w, h int, r, g, b uint8) *ui.Bitmap {
	im := image.NewRGBA(image.Rect(0, 0, w, h))
	for i := 0; i < len(im.Pix); i += 4 {
		im.Pix[i], im.Pix[i+1], im.Pix[i+2], im.Pix[i+3] = r, g, b, 255
	}
	return ui.NewBitmap(im)
}

func checkHygiene(t *testing.T, tt *ui.Tester) {
	t.Helper()
	if u := tt.Untracked(); len(u) > 0 {
		t.Errorf("untracked reads: %v", u)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Errorf("static effects: %v", se)
	}
}

func TestSquirclePathGeometry(t *testing.T) {
	p := SquirclePath(ui.Rect{W: 100, H: 100}, 30)
	if b := p.Bounds(); b.W < 99 || b.H < 99 {
		t.Fatalf("unexpected bounds: %+v", b)
	}
	if !p.Contains(50, 50) || p.Contains(0.5, 0.5) || !p.Contains(7.5, 7.5) {
		t.Errorf("unexpected squircle containment: center=%v far=%v corner=%v", p.Contains(50, 50), p.Contains(0.5, 0.5), p.Contains(7.5, 7.5))
	}

	bar := SquirclePath(ui.Rect{W: 400, H: 76}, 38)
	if bar.Contains(7.5, 7.5) || !bar.Contains(12, 12) {
		t.Errorf("unexpected adaptive bar containment: (7.5,7.5)=%v (12,12)=%v", bar.Contains(7.5, 7.5), bar.Contains(12, 12))
	}
	if eff := EffectiveExponent(164, 164, 24, DefaultExponent); eff <= 2.9 {
		t.Errorf("card exponent = %v, expected > 2.9", eff)
	}
	if eff := EffectiveExponent(400, 76, 38, DefaultExponent); eff >= 2.25 {
		t.Errorf("bar full-radius exponent = %v, expected ~2.2", eff)
	}

	rounded := SquirclePath(ui.Rect{X: 10, Y: 20, W: 120, H: 80}, 41)
	if b := rounded.Bounds(); b.X != 10 || b.Y != 20 || b.W != 120 || b.H != 80 {
		t.Errorf("overflow radius bounds = %+v, want full rounded-rectangle bounds", b)
	}
	if !rounded.Contains(15, 60) || rounded.Contains(11, 21) {
		t.Errorf("unexpected overflow rounded-rectangle containment: side=%v corner=%v", rounded.Contains(15, 60), rounded.Contains(11, 21))
	}
}

func TestGlassRenderingLightDarkAndReduceTransparency(t *testing.T) {
	makeView := func() func() {
		return func() {
			ui.Box().Style(style.Width(200), style.Height(120), style.Position(style.Relative)).Children(func() {
				ui.Row().Style(style.Width(200), style.Height(120)).Children(func() {
					ui.Box().Style(style.Width(100), style.Height(120), style.Background(style.RGB(220, 40, 60)))
					ui.Box().Style(style.Width(100), style.Height(120), style.Background(style.RGB(30, 80, 220)))
				})
				ui.Box().Style(style.Position(style.Absolute), style.Left(20), style.Top(20), style.Width(160), style.Height(80)).
					Material(Glass{CornerRadius: 28, BlurRadius: 12, BottomGlow: 1.0})
			})
		}
	}

	t.Run("overflow_radius_uses_circular_corners", func(t *testing.T) {
		bg := style.RGB(220, 40, 60)
		tt := ui.NewTester(func() {
			ui.Box().Style(style.Width(120), style.Height(80), style.Background(bg)).Children(func() {
				ui.Box().Style(style.Width(120), style.Height(80)).Material(Glass{
					CornerRadius: 41, Flat: true, BottomGlow: -1, BorderOpacity: -1,
				})
			})
		}, 120, 80)
		img := tt.Image()
		if outside := img.RGBAAt(1, 1); outside.R != 220 || outside.G != 40 || outside.B != 60 {
			t.Errorf("outside rounded corner = %v, want backdrop color", outside)
		}
		if side := img.RGBAAt(5, 40); side.R == 220 && side.G == 40 && side.B == 60 {
			t.Errorf("rounded side = %v, want glass rendering", side)
		}
		checkHygiene(t, tt)
	})

	for _, reduceTransparency := range []bool{false, true} {
		name := "top_only_corners_glass"
		if reduceTransparency {
			name = "top_only_corners_opaque"
		}
		t.Run(name, func(t *testing.T) {
			bg := style.RGB(220, 40, 60)
			const w, h = 160, 100
			tt := ui.NewTester(func() {
				ui.Box().Style(style.Width(w), style.Height(h), style.Background(bg)).Children(func() {
					ui.Box().Style(style.Width(w), style.Height(h), style.Radius(28, 28, 0, 0)).
						Material(Glass{CornerRadius: 0, Flat: true, BottomGlow: -1})
				})
			}, w, h)
			tt.SetDark(true)
			tt.SetPreferences(ui.Preferences{ReduceTransparency: reduceTransparency})
			img := tt.Image()
			for _, pt := range []struct {
				name string
				x, y int
			}{
				{"top_left", 1, 1},
				{"top_right", w - 2, 1},
			} {
				if px := img.RGBAAt(pt.x, pt.y); px.R != 220 || px.G != 40 || px.B != 60 {
					t.Errorf("%s (%d,%d) = %v, want backdrop %v", pt.name, pt.x, pt.y, px, bg)
				}
			}
			for _, pt := range []struct {
				name string
				x, y int
			}{
				{"bottom_left", 1, h - 2},
				{"bottom_right", w - 2, h - 2},
			} {
				if px := img.RGBAAt(pt.x, pt.y); px.R == 220 && px.G == 40 && px.B == 60 {
					t.Errorf("%s (%d,%d) = %v, want filled glass/surface corner", pt.name, pt.x, pt.y, px)
				}
			}
			checkHygiene(t, tt)
		})
	}
	lum := func(r, g, b uint8) float32 { return 0.2126*float32(r) + 0.7152*float32(g) + 0.0722*float32(b) }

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
			tt.SetPreferences(ui.Preferences{ReduceTransparency: tc.reduceTransparency, HighContrast: tc.highContrast})
			img := tt.Image()
			if corner := img.RGBAAt(21, 21); corner.R < 200 || corner.B > 80 {
				t.Errorf("corner outside squircle = %v, want backdrop red", corner)
			}
			if !tc.reduceTransparency {
				if mid := img.RGBAAt(100, 60); mid.R < 20 || mid.B < 20 {
					t.Errorf("center seam = %v, expected blended red+blue blur", mid)
				}
				midInt, botInt := img.RGBAAt(60, 56), img.RGBAAt(60, 96)
				if lum(botInt.R, botInt.G, botInt.B) <= lum(midInt.R, midInt.G, midInt.B) {
					t.Errorf("expected bottom inner glow brighter than middle: mid=%v bot=%v", midInt, botInt)
				}
			}
			checkHygiene(t, tt)
		})
	}
}

func TestSurfaceRendering(t *testing.T) {
	focused := ui.NewSignal(false)
	tt := ui.NewTester(func() {
		ui.Box().Style(style.Width(160), style.Height(60), style.Padding(10), style.Background(style.RGB(20, 20, 24))).Children(func() {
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
	}, 160, 60)
	tt.SetDark(true)
	if center := tt.Image().RGBAAt(80, 30); center.R < 25 || center.B < 35 {
		t.Errorf("unfocused surface center = %v", center)
	}
	focused.Set(true)
	tt.Frame()
	if edge := tt.Image().RGBAAt(80, 10); edge.R <= edge.B {
		t.Errorf("focused border pixel = %v, expected crimson focus tint", edge)
	}
	checkHygiene(t, tt)

	t.Run("transparent_border_draws_no_rim", func(t *testing.T) {
		nt := ui.NewTester(func() {
			ui.Box().Style(style.Width(160), style.Height(60), style.Padding(10), style.Background(style.RGB(20, 20, 24))).Children(func() {
				ui.Box().Style(style.Width(140), style.Height(40)).Material(Surface{
					CornerRadius: 16, Fill: style.RGB(36, 36, 44), Border: style.Transparent,
				})
			})
		}, 160, 60)
		nt.SetDark(true)
		nimg := nt.Image()
		if top, mid := nimg.RGBAAt(80, 10), nimg.RGBAAt(80, 30); top != mid {
			t.Errorf("expected no border rim when Border is transparent: top=%v fill=%v", top, mid)
		}
	})

	t.Run("split_stripe", func(t *testing.T) {
		stripe, body, bg := style.RGB(200, 60, 80), style.RGB(80, 40, 120), style.RGB(10, 10, 14)
		st := ui.NewTester(func() {
			ui.Box().Style(style.Width(160), style.Height(86), style.Background(bg)).Children(func() {
				ui.Box().Style(style.Width(160), style.Height(86)).Material(Surface{
					CornerRadius: 16, Fill: body, StripeFrac: 0.26, StripeFill: stripe, Border: style.Transparent,
				})
			})
		}, 160, 86)
		st.SetDark(true)
		img := st.Image()
		if left := img.RGBAAt(12, 43); left.R < 180 || left.G > 80 {
			t.Errorf("stripe pixel = %v, want %v", left, stripe)
		}
		if right := img.RGBAAt(100, 43); right.B < 100 || right.R > 100 {
			t.Errorf("body pixel = %v, want %v", right, body)
		}
		if corner := img.RGBAAt(1, 1); corner.R > 25 || corner.G > 25 || corner.B > 25 {
			t.Errorf("outer corner = %v, want %v", corner, bg)
		}
		checkHygiene(t, st)
	})

	t.Run("overflow_radius_uses_circular_corners", func(t *testing.T) {
		bg, fill := style.RGB(220, 40, 60), style.RGB(36, 180, 80)
		st := ui.NewTester(func() {
			ui.Box().Style(style.Width(120), style.Height(80), style.Background(bg)).Children(func() {
				ui.Box().Style(style.Width(120), style.Height(80)).Material(Surface{
					CornerRadius: 41, Fill: fill, Border: style.Transparent,
				})
			})
		}, 120, 80)
		img := st.Image()
		if side := img.RGBAAt(5, 40); side.G < 150 {
			t.Errorf("rounded side = %v, want surface fill", side)
		}
		if outside := img.RGBAAt(1, 1); outside.R < 200 || outside.G > 80 {
			t.Errorf("outside rounded corner = %v, want backdrop", outside)
		}
		checkHygiene(t, st)
	})
}

func TestPaintImageAndInteractiveGlass(t *testing.T) {
	bmp := solidBitmap(8, 8, 220, 40, 80)

	for _, circular := range []bool{false, true} {
		tt := ui.NewTester(func() {
			ui.Box().Style(style.Width(100), style.Height(100), style.Background(style.RGB(15, 15, 20))).
				Draw(func(p *ui.Painter, _ ui.Rect) {
					PaintImage(p, ui.Rect{X: 10, Y: 10, W: 80, H: 80}, bmp, style.RGB(40, 40, 48), 22, circular)
				})
		}, 100, 100)
		img := tt.Image()
		if center := img.RGBAAt(50, 50); center.R < 200 || center.G > 60 {
			t.Errorf("circular=%v center = %v, want image color", circular, center)
		}
		if corner := img.RGBAAt(11, 11); corner.R > 40 {
			t.Errorf("circular=%v corner = %v, expected background outside mask", circular, corner)
		}
		checkHygiene(t, tt)
	}

	for _, tc := range []struct {
		name  string
		alpha float32
		wantR uint8
		min   bool
	}{
		{"alpha_zero_shows_placeholder", 0.0, 60, false},
		{"alpha_one_shows_image", 1.0, 200, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tt := ui.NewTester(func() {
				ui.Box().Style(style.Width(80), style.Height(80)).Draw(func(p *ui.Painter, _ ui.Rect) {
					PaintImageAlpha(p, ui.Rect{W: 80, H: 80}, bmp, style.RGB(40, 40, 48), 18, false, tc.alpha)
				})
			}, 80, 80)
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
		tt := ui.NewTester(func() {
			ui.Box().Style(style.Width(120), style.Height(60)).Children(func() {
				el := ui.Box().Style(style.Width(100), style.Height(40))
				attached = (Glass{CornerRadius: 20, Interactive: true}).AttachMaterial(el)
				el.Material(attached)
			})
		}, 120, 60)
		tt.Frame()
		if _, ok := attached.(*interactiveGlass); !ok {
			t.Fatalf("expected *interactiveGlass from AttachMaterial, got %T", attached)
		}
		checkHygiene(t, tt)
	})
}

func TestPaintMeter(t *testing.T) {
	tt := ui.NewTester(func() {
		ui.Box().Style(style.Width(200), style.Height(30), style.Background(style.RGB(20, 20, 26))).
			Draw(func(p *ui.Painter, _ ui.Rect) {
				PaintMeter(p, ui.Rect{X: 10, Y: 5, W: 180, H: 20}, MeterStyle{
					Value: 0.4, TrackHeight: 8, KnobSize: 12, ShowKnob: true,
					TrackBg: style.RGBA(255, 255, 255, 0.14), TrackRim: style.RGBA(255, 255, 255, 0.16),
					FillFrom: style.RGB(217, 38, 73), FillTo: style.RGB(255, 102, 130),
					KnobFill: style.RGB(255, 255, 255), KnobBorder: style.RGBA(0, 0, 0, 0.2),
				})
			})
	}, 200, 30)
	img := tt.Image()
	if left := img.RGBAAt(40, 15); left.R <= left.B || left.R < 180 {
		t.Errorf("filled left pixel = %v, want crimson accent", left)
	}
	if right := img.RGBAAt(160, 15); right.R > 80 {
		t.Errorf("unfilled right pixel = %v, want muted groove", right)
	}
	if c := img.RGBAAt(82, 15); c.R < 200 || c.G < 200 || c.B < 200 {
		t.Errorf("knob center pixel = %v, want bright white pill", c)
	}
	if h := img.RGBAAt(90, 15); h.R < 200 || h.G < 200 || h.B < 200 {
		t.Errorf("knob horizontal wing = %v, expected wide white pill", h)
	}
	if v := img.RGBAAt(82, 23); v.R > 120 && v.G > 120 && v.B > 120 {
		t.Errorf("knob vertical offset = %v, expected outside capsule height", v)
	}
	checkHygiene(t, tt)
}

func TestPaintCoverBackground(t *testing.T) {
	curBmp := solidBitmap(8, 8, 220, 40, 60)
	prevBmp := solidBitmap(8, 8, 30, 80, 230)

	t.Run("crossfade_and_nil_fallback", func(t *testing.T) {
		tt := ui.NewTester(func() {
			ui.Box().Style(style.Width(120), style.Height(80)).Draw(func(p *ui.Painter, r ui.Rect) {
				PaintCoverBackground(p, r, curBmp, prevBmp, 0.5, 1.2)
			})
		}, 120, 80)
		if px := tt.Image().RGBAAt(60, 40); px.A != 255 {
			t.Fatalf("expected opaque pixel, got %v", px)
		}
		checkHygiene(t, tt)

		nt := ui.NewTester(func() {
			ui.Box().Style(style.Width(120), style.Height(80)).Draw(func(p *ui.Painter, r ui.Rect) {
				PaintCoverBackground(p, r, nil, nil, 1.0, 0.4)
			})
		}, 120, 80)
		if px := nt.Image().RGBAAt(60, 40); px.A != 255 {
			t.Fatalf("expected opaque fallback pixel, got %v", px)
		}
	})

	t.Run("blurs_sharp_edge", func(t *testing.T) {
		split := image.NewRGBA(image.Rect(0, 0, 32, 32))
		for y := 0; y < 32; y++ {
			for x := 16; x < 32; x++ {
				i := split.PixOffset(x, y)
				split.Pix[i], split.Pix[i+1], split.Pix[i+2], split.Pix[i+3] = 255, 255, 255, 255
			}
			for x := 0; x < 16; x++ {
				split.Pix[split.PixOffset(x, y)+3] = 255
			}
		}
		bmp := ui.NewBitmap(split)
		tt := ui.NewTester(func() {
			ui.Box().Style(style.Width(160), style.Height(80)).Draw(func(p *ui.Painter, r ui.Rect) {
				PaintCoverBackground(p, r, bmp, nil, 1.0, 0.0)
			})
		}, 160, 80)
		img := tt.Image()
		left, right := img.RGBAAt(78, 40), img.RGBAAt(82, 40)
		diff := int(right.R) - int(left.R)
		if diff < 0 {
			diff = -diff
		}
		if diff > 16 {
			t.Fatalf("expected heavily blurred transition, left=%v right=%v diff=%d", left, right, diff)
		}
	})

	t.Run("slot_reuse_and_clear", func(t *testing.T) {
		ClearCoverBackgroundCache()
		bitmaps := make([]*ui.Bitmap, 10)
		for i := range bitmaps {
			bitmaps[i] = solidBitmap(12, 12, uint8(20+i*20), 60, uint8(240-i*20))
		}
		cur := ui.NewSignal(0)
		tt := ui.NewTester(func() {
			ui.Box().Style(style.Width(80), style.Height(80)).Draw(func(p *ui.Painter, r ui.Rect) {
				idx := cur.Get()
				var prev *ui.Bitmap
				if idx > 0 {
					prev = bitmaps[idx-1]
				}
				PaintCoverBackground(p, r, bitmaps[idx], prev, 0.5, 0)
			})
		}, 80, 80)
		for i := range bitmaps {
			cur.Set(i)
			if px := tt.Image().RGBAAt(40, 40); px.A != 255 {
				t.Fatalf("bitmap %d expected opaque center, got %v", i, px)
			}
			if n := coverBlurCanvasCount(); n > 2 {
				t.Fatalf("expected <= 2 reusable cover blur canvases, got %d", n)
			}
		}
		ClearCoverBackgroundCache()
		if n := coverBlurCanvasCount(); n != 0 {
			t.Fatalf("expected 0 canvases after clear, got %d", n)
		}
	})

	t.Run("no_ghosting", func(t *testing.T) {
		ClearCoverBackgroundCache()
		spot := image.NewRGBA(image.Rect(0, 0, 64, 64))
		for y := 0; y < 64; y++ {
			for x := 0; x < 64; x++ {
				i := spot.PixOffset(x, y)
				if x >= 30 && x < 34 && y >= 30 && y < 34 {
					spot.Pix[i], spot.Pix[i+1], spot.Pix[i+2] = 255, 255, 255
				}
				spot.Pix[i+3] = 255
			}
		}
		bmp := ui.NewBitmap(spot)
		tt := ui.NewTester(func() {
			ui.Box().Style(style.Width(128), style.Height(128)).Draw(func(p *ui.Painter, r ui.Rect) {
				PaintCoverBackground(p, r, bmp, nil, 1.0, 0.0)
			})
		}, 128, 128)
		img := tt.Image()
		prev := int(img.RGBAAt(64, 64).R)
		for dx := 4; dx <= 56; dx += 4 {
			cur := int(img.RGBAAt(64+dx, 64).R)
			if cur > prev+1 {
				t.Fatalf("secondary ghost peak at dx=%d (prev=%d cur=%d)", dx, prev, cur)
			}
			prev = cur
		}
	})
}

func TestGlassAndSurfaceInteraction(t *testing.T) {
	t.Run("glass_blocks_click_and_hover_and_keeps_child_clickable", func(t *testing.T) {
		underClicks, childClicks, underHovered := 0, 0, false
		tt := ui.NewTester(func() {
			ui.Box().Style(style.Width(200), style.Height(120), style.Position(style.Relative)).Children(func() {
				ui.ButtonBase().Style(style.Width(200), style.Height(120)).Label("Behind").
					OnHover(func(in bool) { underHovered = in }).OnClick(func() { underClicks++ })
				ui.Box().Style(style.Position(style.Absolute), style.Left(20), style.Top(20), style.Width(140), style.Height(80)).
					Material(Glass{CornerRadius: 20}).Children(func() {
					ui.ButtonBase().Style(style.Position(style.Absolute), style.Left(20), style.Top(20), style.Width(60), style.Height(40)).
						Label("Inside").OnClick(func() { childClicks++ })
				})
			})
		}, 200, 120)

		tt.MoveTo(ui.Point{X: 130, Y: 60})
		tt.Frame()
		if underHovered {
			t.Fatal("expected underlying button not hovered through glass before paint")
		}
		tt.ClickAt(ui.Point{X: 130, Y: 60})
		tt.Frame()
		if underClicks != 0 {
			t.Fatalf("glass failed to block click before paint: %d", underClicks)
		}
		_ = tt.Image()
		tt.ClickAt(ui.Point{X: 130, Y: 60})
		tt.Frame()
		if underClicks != 0 {
			t.Fatalf("glass failed to block click after paint: %d", underClicks)
		}
		tt.ClickAt(ui.Point{X: 10, Y: 10})
		tt.Frame()
		if underClicks != 1 {
			t.Fatalf("click outside glass missed underlying button: %d", underClicks)
		}
		tt.ClickAt(ui.Point{X: 70, Y: 60})
		tt.Frame()
		if childClicks != 1 || underClicks != 1 {
			t.Fatalf("expected child click only: child=%d under=%d", childClicks, underClicks)
		}
		checkHygiene(t, tt)
	})

	t.Run("glass_passthrough_opt_out", func(t *testing.T) {
		underClicks := 0
		tt := ui.NewTester(func() {
			ui.Box().Style(style.Width(200), style.Height(120), style.Position(style.Relative)).Children(func() {
				ui.ButtonBase().Style(style.Width(200), style.Height(120)).Label("Behind").OnClick(func() { underClicks++ })
				ui.Box().Style(style.Position(style.Absolute), style.Left(20), style.Top(20), style.Width(140), style.Height(80)).
					Material(Glass{CornerRadius: 20}).PassThrough(true)
			})
		}, 200, 120)
		tt.ClickAt(ui.Point{X: 90, Y: 60})
		tt.Frame()
		if underClicks != 1 {
			t.Fatalf("expected PassThrough(true) glass to let click through, got %d", underClicks)
		}
	})

	t.Run("surface_blocks_passthrough_and_bubbles", func(t *testing.T) {
		overlayUnder, passUnder, parentClicks := 0, 0, 0
		tt := ui.NewTester(func() {
			ui.Row().Style(style.Width(300), style.Height(100)).Children(func() {
				ui.Box().Style(style.Width(100), style.Height(100), style.Position(style.Relative)).Children(func() {
					ui.ButtonBase().Style(style.Width(100), style.Height(100)).OnClick(func() { overlayUnder++ })
					ui.Box().Style(style.Position(style.Absolute), style.Left(10), style.Top(10), style.Width(80), style.Height(80)).
						Material(Surface{CornerRadius: 16, Fill: style.RGB(40, 40, 48)})
				})
				ui.Box().Style(style.Width(100), style.Height(100), style.Position(style.Relative)).Children(func() {
					ui.ButtonBase().Style(style.Width(100), style.Height(100)).OnClick(func() { passUnder++ })
					ui.Box().Style(style.Position(style.Absolute), style.Left(10), style.Top(10), style.Width(80), style.Height(80)).
						Material(Surface{CornerRadius: 16, Fill: style.RGB(40, 40, 48)}).PassThrough(true)
				})
				ui.ButtonBase().Style(style.Width(100), style.Height(100)).OnClick(func() { parentClicks++ }).Children(func() {
					ui.Box().Style(style.Width(80), style.Height(80)).Material(Surface{CornerRadius: 16, Fill: style.RGB(40, 40, 48)})
				})
			})
		}, 300, 100)
		tt.ClickAt(ui.Point{X: 50, Y: 50})
		tt.ClickAt(ui.Point{X: 5, Y: 5})
		tt.ClickAt(ui.Point{X: 150, Y: 50})
		tt.ClickAt(ui.Point{X: 250, Y: 50})
		tt.Frame()
		if overlayUnder != 1 || passUnder != 1 || parentClicks != 1 {
			t.Fatalf("unexpected click counts: overlay=%d pass=%d parent=%d", overlayUnder, passUnder, parentClicks)
		}
		checkHygiene(t, tt)
	})

	t.Run("disable_hover_suppresses_visuals_and_keeps_click_blocking", func(t *testing.T) {
		prev := DisableHover
		DisableHover = true
		defer func() { DisableHover = prev }()

		underClicks := 0
		tt := ui.NewTester(func() {
			ui.Box().Style(style.Width(200), style.Height(160), style.Position(style.Relative), style.Background(style.RGB(18, 18, 22))).Children(func() {
				ui.ButtonBase().Style(style.Position(style.Absolute), style.Width(100), style.Height(80)).Label("Underlying").OnClick(func() { underClicks++ })
				ui.Box().Style(style.Position(style.Absolute), style.Width(100), style.Height(80)).
					Material(Surface{CornerRadius: 12, Fill: style.RGB(30, 30, 38), HoverFill: style.RGB(220, 40, 60), Border: style.Transparent})
				ui.Box().Style(style.Position(style.Absolute), style.Left(105), style.Top(10), style.Width(80), style.Height(60)).
					Material(Glass{CornerRadius: 16, BlurRadius: 8, BottomGlow: 1.0, Interactive: true})
			})
		}, 200, 160)
		tt.SetDark(true)
		before := tt.Image()

		tt.MoveTo(ui.Point{X: 50, Y: 40})
		tt.Frame()
		if before.RGBAAt(50, 40) != tt.Image().RGBAAt(50, 40) {
			t.Fatalf("expected Surface hover disabled")
		}
		tt.ClickAt(ui.Point{X: 50, Y: 40})
		if underClicks != 0 {
			t.Fatalf("expected Surface to keep blocking click-through when DisableHover=true, got %d", underClicks)
		}
		tt.MoveTo(ui.Point{X: 145, Y: 40})
		tt.Frame()
		if before.RGBAAt(145, 65) != tt.Image().RGBAAt(145, 65) {
			t.Fatalf("expected interactive Glass hover disabled")
		}
	})
}

func TestPrewarmShaders(t *testing.T) {
	PrewarmShaders()
	if coverDownShader == nil || coverBlur1DShader == nil || coverBgShader == nil || meterShader == nil {
		t.Fatal("expected all squircleglass lazy shaders compiled by PrewarmShaders")
	}
}
