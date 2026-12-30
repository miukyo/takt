package components

import (
	"fmt"
	"math"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"takt/internal/domain"
	"takt/internal/state"
	"takt/internal/ui/icons"
	"takt/internal/ui/theme"
	"takt/plugins/squircleglass"
)

// EqualizerPanelOptions configures the reusable BitChord-style Equalizer panel.
type EqualizerPanelOptions struct {
	Compact     bool
	Stacked     bool
	ShowBalance bool
	OnClose     func()
}

var (
	eqOptionActiveSurface = squircleglass.Surface{
		CornerRadius: 14,
		Fill:         theme.RowActive,
		Border:       s.Transparent,
		BottomGlow:   0,
	}
	eqOptionIdleSurface = squircleglass.Surface{
		CornerRadius: 14,
		Fill:         s.LightDark(s.RGBA(0, 0, 0, 0.03), s.RGBA(255, 255, 255, 0.045)),
		HoverFill:    theme.ControlHover,
		Border:       s.Transparent,
		BottomGlow:   0,
	}
	eqPadSurface = squircleglass.Surface{
		CornerRadius: 18,
		Fill:         s.LightDark(s.RGBA(0, 0, 0, 0.035), s.RGBA(255, 255, 255, 0.045)),
		Border:       s.Transparent,
		BottomGlow:   0,
	}
)

// EqualizerPanel renders the Dynamic/Manual equalizer, stereo balance, and per-song EQ scope controls.
func EqualizerPanel(st *state.Store, opts EqualizerPanelOptions) {
	if st == nil {
		return
	}

	enSig := ui.NewSignal(st.EditingEqualizerPeek().Enabled)
	ui.Watch(func() bool { return st.EditingEqualizer().Enabled }, func(want, _ bool) {
		if enSig.Peek() != want {
			enSig.Set(want)
		}
	})
	ui.Watch(enSig.Get, func(on, _ bool) {
		if st.EditingEqualizerPeek().Enabled != on {
			st.UpdateEditingEqualizer(func(eq domain.EqualizerSettings) domain.EqualizerSettings {
				eq.Enabled = on
				return eq
			})
		}
	})

	initMode := 0
	if st.EditingEqualizerPeek().Mode == domain.EqualizerModeManual {
		initMode = 1
	}
	modeSig := ui.NewSignal(initMode)
	ui.Watch(func() int {
		if st.EditingEqualizer().Mode == domain.EqualizerModeManual {
			return 1
		}
		return 0
	}, func(want, _ int) {
		if modeSig.Peek() != want {
			modeSig.Set(want)
		}
	})
	ui.Watch(modeSig.Get, func(idx, _ int) {
		want := domain.EqualizerModeDynamic
		if idx == 1 {
			want = domain.EqualizerModeManual
		}
		if st.EditingEqualizerPeek().Mode != want {
			st.UpdateEditingEqualizer(func(eq domain.EqualizerSettings) domain.EqualizerSettings {
				eq.Mode = want
				return eq
			})
		}
	})

	panelGap := float32(14)
	if opts.Compact {
		panelGap = 10
	}
	ui.Column().Style(s.Width(s.Fill), s.Gap(panelGap)).Children(func() {
		// Master enable row (merged with dialog title & close button in compact mode).
		if opts.Compact {
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(10)).Children(func() {
				ui.Row().Style(s.Align(s.Center), s.Gap(8), s.MinWidth(0)).Children(func() {
					ui.Text("Equalizer").Style(s.FontSize(15), s.FontWeight(s.Bold), s.TextColor(s.Palette.Text))
					ui.Show(func() bool {
						return st.EqScope.Get() == 1 && st.CurrentTrack.Get() != nil && st.CurrentTrackHasCustomEq.Get()
					}, func() {
						ui.Box().Style(
							s.Padding(2, 7),
						).Material(squircleglass.Surface{
							CornerRadius: 8,
							Fill:         theme.RowActive,
							Border:       s.Transparent,
							BottomGlow:   0,
						}).Children(func() {
							ui.Text("Per-Song").Style(s.FontSize(10.5), s.FontWeight(s.Semibold), s.TextColor(theme.AccentLink))
						})
					})
				})
				ui.Row().Style(s.Align(s.Center), s.Gap(8), s.NoShrink(true)).Children(func() {
					ui.Switch(enSig, "").Label("Enable Equalizer")
					if opts.OnClose != nil {
						IconButton(icons.Close, "Close Equalizer", IconButtonOptions{
							Size:     28,
							IconSize: 15,
							Tooltip:  "Close",
							OnClick:  opts.OnClose,
						})
					}
				})
			})
		} else {
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(12)).Children(func() {
				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
					ui.Row().Style(s.Align(s.Center), s.Gap(8)).Children(func() {
						ui.Text("Enable Equalizer").Style(theme.CardTitle)
						ui.Show(func() bool {
							return st.EqScope.Get() == 1 && st.CurrentTrack.Get() != nil && st.CurrentTrackHasCustomEq.Get()
						}, func() {
							ui.Box().Style(
								s.Padding(2, 7),
							).Material(squircleglass.Surface{
								CornerRadius: 8,
								Fill:         theme.RowActive,
								Border:       s.Transparent,
								BottomGlow:   0,
							}).Children(func() {
								ui.Text("Per-Song").Style(s.FontSize(10.5), s.FontWeight(s.Semibold), s.TextColor(theme.AccentLink))
							})
						})
					})
					ui.Text(func() string {
						eq := st.EditingEqualizer()
						if st.EqScope.Get() == 1 && st.CurrentTrack.Get() != nil && !st.CurrentTrackHasCustomEq.Get() {
							return eq.Summary() + " · inheriting global"
						}
						return eq.Summary()
					}).Style(theme.Caption)
				})
				ui.Switch(enSig, "").Label("Enable Equalizer")
			})
		}

		// Per-song vs global scope controls.
		ui.Show(func() bool { return st.CurrentTrack.Get() != nil }, func() {
			if opts.Compact {
				ui.Column().Style(s.Width(s.Fill), s.Gap(5)).Children(func() {
					ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
						ui.Box().Style(s.Grow(1), s.MinWidth(0)).Children(func() {
							Tabs(st.EqScope, TabsOptions{
								Label:       "Equalizer Scope",
								FillEqually: true,
							}, "All Songs", "This Song")
						})
						ui.Show(func() bool {
							return st.EqScope.Get() == 1 && st.CurrentTrackHasCustomEq.Get()
						}, func() {
							SecondaryButton("Reset", icons.Refresh, st.ResetCurrentTrackEqualizer).
								Label("Reset to Global").
								Style(s.Height(30), s.Padding(0, 10), s.NoShrink(true))
						})
					})
					ui.Show(func() bool { return st.EqScope.Get() == 1 }, func() {
						ui.Text(func() string {
							title := ""
							if tr := st.CurrentTrack.Get(); tr != nil {
								title = tr.Title
							}
							if st.CurrentTrackHasCustomEq.Get() {
								return title + " · Custom"
							}
							return title + " · Global"
						}).Style(theme.Caption, s.SingleLine(true), s.MinWidth(0))
					})
				})
			} else {
				ui.Column().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
					Tabs(st.EqScope, TabsOptions{
						Label:       "Equalizer Scope",
						FillEqually: true,
					}, "All Songs", "This Song")

					ui.Show(func() bool { return st.EqScope.Get() == 1 }, func() {
						ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(10)).Children(func() {
							ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
								ui.Text(func() string {
									if tr := st.CurrentTrack.Get(); tr != nil {
										return tr.Title
									}
									return ""
								}).Style(s.FontSize(12.5), s.FontWeight(s.Semibold), s.SingleLine(true), s.MinWidth(0))
								ui.Text(func() string {
									if st.CurrentTrackHasCustomEq.Get() {
										return "Custom"
									}
									return "Inheriting global"
								}).Style(theme.Caption)
							})
							SecondaryButton("Reset to Global", icons.Refresh, st.ResetCurrentTrackEqualizer).
								Style(s.Height(28), s.Padding(0, 10)).
								Disabled(func() bool { return !st.CurrentTrackHasCustomEq.Get() })
						})
					})
				})
			}
		})

		// Tuning body dims and ignores input when disabled (matching BitChord).
		ui.Column().
			Style(
				s.Width(s.Fill),
				s.Gap(panelGap),
				s.Dynamic(func() s.Attr {
					if st.EditingEqualizer().Enabled {
						return s.Opacity(1)
					}
					return s.Opacity(0.38)
				}),
			).
			IgnoreInput(func() bool { return !st.EditingEqualizer().Enabled }).
			Children(func() {
				Tabs(modeSig, TabsOptions{
					Label:       "Equalizer Mode",
					FillEqually: true,
				}, "Dynamic", "Manual")

				ui.DynamicOn(func() int {
					if st.EditingEqualizer().Mode == domain.EqualizerModeManual {
						return 1
					}
					return 0
				}, func(mode int) {
					if mode == 1 {
						renderManualEqualizer(st, opts.Compact)
					} else {
						renderDynamicEqualizer(st, opts.Compact, opts.Stacked)
					}
				})

				if opts.ShowBalance {
					renderBalanceControl(st)
				}
			})
	})
}

func renderDynamicEqualizer(st *state.Store, compact, stacked bool) {
	if stacked {
		ui.Column().Style(s.Width(s.Fill), s.Gap(12), s.Align(s.Center)).Children(func() {
			tonePad(st, 220, 24)
			ui.Column().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
				ui.Row().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
					toneMetricBox("Tilt", func() string {
						return domain.FormatSignedInt(st.EditingEqualizer().ToneX)
					})
					toneMetricBox("Contour", func() string {
						return domain.FormatSignedInt(st.EditingEqualizer().ToneY)
					})
				})
				ui.Show(func() bool {
					eq := st.EditingEqualizer()
					return eq.ToneX != 0 || eq.ToneY != 0
				}, func() {
					SecondaryButton("Reset Tone", icons.Refresh, func() {
						st.UpdateEditingEqualizer(func(eq domain.EqualizerSettings) domain.EqualizerSettings {
							eq.ToneX = 0
							eq.ToneY = 0
							return eq
						})
					}).Style(s.Width(s.Fill), s.Height(28), s.Padding(0, 10))
				})
				ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
					eqShapeOption(st, "Broad", "Smooth, wide tonal shift", false, compact)
					eqShapeOption(st, "Focused", "Tighter mid & shelf focus", true, compact)
				})
			})
		})
		return
	}
	padSize := float32(220)
	padInset := float32(24)
	if compact {
		padSize = 188
		padInset = 22
	}
	ui.Row().Style(s.Width(s.Fill), s.Gap(12), s.Align(s.Stretch)).Children(func() {
		// Left column: 1:1 square Tone Pad.
		tonePad(st, padSize, padInset)

		// Right column: Tilt/Contour readouts + Broad/Focused shape options.
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(8), s.Justify(s.SpaceBetween)).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
				ui.Row().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
					toneMetricBox("Tilt", func() string {
						return domain.FormatSignedInt(st.EditingEqualizer().ToneX)
					})
					toneMetricBox("Contour", func() string {
						return domain.FormatSignedInt(st.EditingEqualizer().ToneY)
					})
				})
				ui.Show(func() bool {
					eq := st.EditingEqualizer()
					return eq.ToneX != 0 || eq.ToneY != 0
				}, func() {
					SecondaryButton("Reset Tone", icons.Refresh, func() {
						st.UpdateEditingEqualizer(func(eq domain.EqualizerSettings) domain.EqualizerSettings {
							eq.ToneX = 0
							eq.ToneY = 0
							return eq
						})
					}).Style(s.Width(s.Fill), s.Height(26), s.Padding(0, 10))
				})
			})

			ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
				eqShapeOption(st, "Broad", "Smooth, wide tonal shift", false, compact)
				eqShapeOption(st, "Focused", "Tighter mid & shelf focus", true, compact)
			})
		})
	})
}

func toneMetricBox(label string, valFn func() string) {
	ui.Column().Style(
		s.Basis(0),
		s.Grow(1),
		s.MinWidth(0),
		s.Padding(7, 10),
		s.Gap(1),
	).Material(eqPadSurface).Children(func() {
		ui.Text(label).Style(theme.Caption)
		ui.Text(valFn).Style(s.FontSize(14), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text))
	})
}

func eqShapeOption(st *state.Store, title, desc string, focused, compact bool) {
	padV, padH := float32(10), float32(12)
	if compact {
		padV, padH = 8, 10
	}
	btn := ui.ButtonBase().
		Label(title).
		Style(
			s.Width(s.Fill),
			s.MinWidth(0),
			s.Padding(padV, padH),
			s.Gap(9),
			s.Align(s.Center),
			s.Justify(s.Start),
			s.Cursor(s.CursorPointer),
			theme.ButtonMotion,
		).
		OnClick(func() {
			st.UpdateEditingEqualizer(func(eq domain.EqualizerSettings) domain.EqualizerSettings {
				eq.Focused = focused
				return eq
			})
		})
	btn.Draw(func(p *ui.Painter, r ui.Rect) {
		surf := eqOptionIdleSurface
		if st.EditingEqualizerPeek().Focused == focused {
			surf = eqOptionActiveSurface
		} else if theme.PainterHovered(p) {
			surf.Fill = theme.ControlHover
		}
		squircleglass.PaintSurface(p, r, surf)
	})
	var dot ui.Element
	ui.Effect(func() {
		st.EditingEqualizer()
		btn.Repaint()
		if dot.Valid() {
			dot.Repaint()
		}
	})
	btn.Children(func() {
		dot = ui.Box().Style(
			s.Width(14),
			s.Height(14),
			s.NoShrink(true),
		).PassThrough(true)
		dot.Draw(func(p *ui.Painter, r ui.Rect) {
			if st.EditingEqualizerPeek().Focused == focused {
				squircleglass.PaintSurface(p, r, squircleglass.Surface{
					CornerRadius: 7,
					Fill:         s.Palette.AccentText,
					Border:       s.Palette.Accent,
					BorderWidth:  4,
					BottomGlow:   0,
				})
				return
			}
			squircleglass.PaintSurface(p, r, squircleglass.Surface{
				CornerRadius: 7,
				Fill:         s.Transparent,
				Border:       s.Palette.BorderStrong,
				BorderWidth:  1.5,
				BottomGlow:   0,
			})
		})
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
			ui.Text(title).Style(s.FontSize(12.5), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text))
			ui.Text(desc).Style(theme.Caption, s.SingleLine(true))
		})
	})
}

func tonePad(st *state.Store, size, padInset float32) {
	var dragging bool
	var dragX, dragY float32
	var puckX, puckY localTween

	var pad ui.Element
	setToneFromPoint := func(evX, evY float32, commit bool) {
		b := pad.Bounds()
		w := b.W
		h := b.H
		if w <= 0 {
			w = size
		}
		if h <= 0 {
			h = size
		}
		gx := max(w-2*padInset, 1)
		gy := max(h-2*padInset, 1)
		nx := min(max((evX-padInset)/gx, 0), 1)
		ny := min(max((evY-padInset)/gy, 0), 1)
		fx := (nx*2 - 1) * float32(domain.EqualizerToneMax)
		fy := (1 - ny*2) * float32(domain.EqualizerToneMax)
		dragX = fx
		dragY = fy
		if commit {
			tx := int(math.Round(float64(fx)))
			ty := int(math.Round(float64(fy)))
			cur := st.EditingEqualizerPeek()
			if cur.ToneX != tx || cur.ToneY != ty {
				st.UpdateEditingEqualizer(func(eq domain.EqualizerSettings) domain.EqualizerSettings {
					eq.ToneX = tx
					eq.ToneY = ty
					return eq
				})
			}
		}
		pad.Repaint()
	}

	pad = ui.Box().
		Label("Equalizer Tone Pad").
		Role(ui.RoleGroup).
		Focusable().
		Style(
			s.Width(size),
			s.Height(size),
			s.NoShrink(true),
			s.Cursor(s.CursorPointer),
		).
		Material(eqPadSurface).
		DragAxis().
		OnPointer(func(ev ui.PointerEvent) {
			if ev.Button != 0 && ev.Kind != ui.PointerCancel {
				return
			}
			switch ev.Kind {
			case ui.PointerPress:
				if ev.Clicks >= 2 {
					dragging = false
					st.UpdateEditingEqualizer(func(eq domain.EqualizerSettings) domain.EqualizerSettings {
						eq.ToneX = 0
						eq.ToneY = 0
						return eq
					})
					pad.Repaint()
					return
				}
				dragging = true
				setToneFromPoint(ev.X, ev.Y, true)
			case ui.PointerMove:
				if dragging {
					setToneFromPoint(ev.X, ev.Y, true)
				}
			case ui.PointerRelease, ui.PointerCancel:
				if dragging {
					dragging = false
					pad.Repaint()
				}
			}
		}).
		OnKey(func(k ui.KeyEvent) bool {
			dx, dy := 0, 0
			switch k.Key {
			case ui.KeyLeft:
				dx = -1
			case ui.KeyRight:
				dx = 1
			case ui.KeyUp:
				dy = 1
			case ui.KeyDown:
				dy = -1
			case ui.KeyHome:
				st.UpdateEditingEqualizer(func(eq domain.EqualizerSettings) domain.EqualizerSettings {
					eq.ToneX = 0
					eq.ToneY = 0
					return eq
				})
				return true
			default:
				return false
			}
			st.UpdateEditingEqualizer(func(eq domain.EqualizerSettings) domain.EqualizerSettings {
				eq.ToneX = min(max(eq.ToneX+dx, domain.EqualizerToneMin), domain.EqualizerToneMax)
				eq.ToneY = min(max(eq.ToneY+dy, domain.EqualizerToneMin), domain.EqualizerToneMax)
				return eq
			})
			return true
		})

	ui.Effect(func() {
		st.EditingEqualizer()
		pad.Repaint()
	})

	pad.Draw(func(p *ui.Painter, r ui.Rect) {
		if r.W <= 0 || r.H <= 0 {
			return
		}
		t := p.Theme()
		now := p.Now()
		reduce := p.Preferences().ReduceMotion
		eq := st.EditingEqualizerPeek()

		gx := max(r.W-2*padInset, 1)
		gy := max(r.H-2*padInset, 1)
		left := r.X + padInset
		top := r.Y + padInset

		// Edge axis captions tucked near outer edges; left/right rotated vertically.
		labelStyle := s.Of(s.FontSize(9.5), s.FontWeight(s.Medium))
		labelColor := t.TextMuted
		labelOff := float32(9.5)
		drawCentered := func(text string, cx, cy, deg float32) {
			lay := p.ShapeText(text, labelStyle, 64)
			draw := func() {
				p.Text(lay, cx-lay.Width/2, cy-lay.Height/2, labelColor)
			}
			if deg != 0 {
				p.Transform(ui.Rotation(deg).Around(cx, cy), draw)
				return
			}
			draw()
		}
		drawCentered("Forward", r.X+r.W/2, r.Y+labelOff, 0)
		drawCentered("Scooped", r.X+r.W/2, r.Y+r.H-labelOff, 0)
		drawCentered("Warm", r.X+labelOff, r.Y+r.H/2, -90)
		drawCentered("Bright", r.X+r.W-labelOff, r.Y+r.H/2, 90)

		// 11x11 dot grid matching BitChord's Tone Pad.
		steps := domain.EqualizerToneMax
		for iy := -steps; iy <= steps; iy++ {
			for ix := -steps; ix <= steps; ix++ {
				px := left + (float32(ix+steps)/float32(2*steps))*gx
				py := top + (float32(steps-iy)/float32(2*steps))*gy
				dotR := float32(1.5)
				alpha := float32(0.24)
				if ix == 0 && iy == 0 {
					dotR = 2.6
					alpha = 0.62
				} else if ix == 0 || iy == 0 {
					dotR = 1.9
					alpha = 0.44
				}
				c := s.RGBA(0, 0, 0, alpha)
				if t.Dark {
					c = s.RGBA(255, 255, 255, alpha)
				}
				p.Fill(ui.Rect{X: px - dotR, Y: py - dotR, W: dotR * 2, H: dotR * 2}, c, dotR)
			}
		}

		// Puck position (smoothly snaps to integer steps on release).
		tx := float32(eq.ToneX)
		ty := float32(eq.ToneY)
		if dragging {
			tx = dragX
			ty = dragY
		}
		curX := puckX.at(tx, 160*time.Millisecond, now, reduce || dragging)
		curY := puckY.at(ty, 160*time.Millisecond, now, reduce || dragging)
		if puckX.moving() || puckY.moving() {
			p.RepaintNext()
		}

		cx := left + ((curX+float32(steps))/float32(2*steps))*gx
		cy := top + ((float32(steps)-curY)/float32(2*steps))*gy

		// Neutral puck body with rim and drop shadow.
		knobBorder := s.RGBA(0, 0, 0, 0.14)
		if t.Dark {
			knobBorder = s.RGBA(255, 255, 255, 0.24)
		}
		puckR := float32(10.5)
		puckRect := ui.Rect{X: cx - puckR, Y: cy - puckR, W: puckR * 2, H: puckR * 2}
		p.Shadow(puckRect, puckR, 0, 2, 6, 0, s.RGBA(0, 0, 0, 0.24))
		p.Fill(puckRect, s.Hex("#ffffff"), puckR)
		p.Border(puckRect, knobBorder, 1, puckR)
	})
}

func renderManualEqualizer(st *state.Store, compact bool) {
	faderHeight := float32(168)
	if compact {
		faderHeight = 128
	}
	ui.Column().Style(s.Width(s.Fill), s.Gap(12)).Children(func() {
		// Preset picker + Reset button.
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(10)).Children(func() {
			ui.Row().Style(s.Align(s.Center), s.Gap(8)).Children(func() {
				ui.Text("Preset").Style(theme.Caption)
				presetBtn := SecondaryButton(func() string {
					return domain.MatchEqualizerPreset(st.EditingEqualizer().Bands)
				}, icons.ChevronDown, nil).
					Label("Equalizer Preset").
					Style(s.Height(30), s.Padding(0, 12))
				AttachMenuButton(st, presetBtn, mygo.PlacementBottomStart, 6, func() []MenuEntry {
					entries := make([]MenuEntry, 0, len(domain.EqualizerPresets))
					for _, preset := range domain.EqualizerPresets {
						pr := preset
						entries = append(entries, MenuEntry{
							Label: pr.Name,
							OnClick: func() {
								st.UpdateEditingEqualizer(func(eq domain.EqualizerSettings) domain.EqualizerSettings {
									eq.Bands = pr.Bands
									return eq
								})
							},
						})
					}
					return entries
				})
			})
			SecondaryButton("Reset", icons.Refresh, func() {
				st.UpdateEditingEqualizer(func(eq domain.EqualizerSettings) domain.EqualizerSettings {
					eq.Bands = [domain.EqualizerBandCount]float64{}
					return eq
				})
			}).
				Label("Reset Equalizer Bands").
				Style(s.Height(30), s.Padding(0, 12)).
				Disabled(func() bool {
					return domain.MatchEqualizerPreset(st.EditingEqualizer().Bands) == "Flat"
				})
		})

		// 7 vertical band faders.
		ui.Row().
			Style(
				s.Width(s.Fill),
				s.Padding(12, 10),
				s.Gap(6),
			).
			Material(eqPadSurface).
			Children(func() {
				for i := range domain.EqualizerBandCount {
					eqBandFader(st, i, faderHeight)
				}
			})
	})
}

func eqBandFader(st *state.Store, idx int, height float32) {
	freqLabel := domain.EqualizerBandLabels[idx]
	ariaLabel := fmt.Sprintf("Band %s Hz", freqLabel)
	padY := float32(12)
	var dragging bool
	var tweenVal localTween
	var track ui.Element

	setFromY := func(y float32) {
		h := track.Bounds().H
		if h <= 0 {
			h = height
		}
		usable := max(h-2*padY, 1)
		norm := 1 - min(max((y-padY)/usable, 0), 1)
		raw := domain.EqualizerMinGainDB + float64(norm)*(domain.EqualizerMaxGainDB-domain.EqualizerMinGainDB)
		if math.Abs(raw) <= domain.EqualizerZeroDetentDB {
			raw = 0
		} else {
			raw = math.Round(raw/domain.EqualizerStepDB) * domain.EqualizerStepDB
		}
		cur := st.EditingEqualizerPeek()
		if cur.Bands[idx] != raw {
			st.UpdateEditingEqualizer(func(eq domain.EqualizerSettings) domain.EqualizerSettings {
				eq.Bands[idx] = raw
				return eq
			})
		}
	}

	ui.Column().Style(s.Basis(0), s.Grow(1), s.MinWidth(0), s.Align(s.Center), s.Gap(6)).Children(func() {
		ui.Text(func() string {
			return domain.FormatGainDB(st.EditingEqualizer().Bands[idx])
		}).Style(s.FontSize(10.5), s.FontWeight(s.Semibold), s.TextColor(s.Palette.TextMuted), s.NoWrap(true))

		track = ui.Box().
			Label(ariaLabel).
			Role(ui.RoleSlider).
			Focusable().
			Style(
				s.Width(s.Fill),
				s.Height(height),
				s.Cursor(s.CursorPointer),
			).
			DragAxis(s.Vertical).
			OnPointer(func(ev ui.PointerEvent) {
				if ev.Button != 0 && ev.Kind != ui.PointerCancel {
					return
				}
				switch ev.Kind {
				case ui.PointerPress:
					if ev.Clicks >= 2 {
						dragging = false
						st.UpdateEditingEqualizer(func(eq domain.EqualizerSettings) domain.EqualizerSettings {
							eq.Bands[idx] = 0
							return eq
						})
						return
					}
					dragging = true
					setFromY(ev.Y)
				case ui.PointerMove:
					if dragging {
						setFromY(ev.Y)
					}
				case ui.PointerRelease, ui.PointerCancel:
					dragging = false
				}
			}).
			OnKey(func(k ui.KeyEvent) bool {
				delta := 0.0
				switch k.Key {
				case ui.KeyUp:
					delta = domain.EqualizerStepDB
				case ui.KeyDown:
					delta = -domain.EqualizerStepDB
				case ui.KeyPageUp:
					delta = 2.0
				case ui.KeyPageDown:
					delta = -2.0
				case ui.KeyHome:
					st.UpdateEditingEqualizer(func(eq domain.EqualizerSettings) domain.EqualizerSettings {
						eq.Bands[idx] = 0
						return eq
					})
					return true
				default:
					return false
				}
				st.UpdateEditingEqualizer(func(eq domain.EqualizerSettings) domain.EqualizerSettings {
					eq.Bands[idx] = min(max(eq.Bands[idx]+delta, domain.EqualizerMinGainDB), domain.EqualizerMaxGainDB)
					return eq
				})
				return true
			})

		ui.Effect(func() {
			st.EditingEqualizer()
			track.Repaint()
		})

		track.Draw(func(p *ui.Painter, r ui.Rect) {
			if r.W <= 0 || r.H <= 0 {
				return
			}
			t := p.Theme()
			now := p.Now()
			reduce := p.Preferences().ReduceMotion
			raw := float32(st.EditingEqualizerPeek().Bands[idx])
			val := tweenVal.at(raw, 120*time.Millisecond, now, reduce || dragging)
			if tweenVal.moving() {
				p.RepaintNext()
			}

			cx := r.X + r.W/2
			top := r.Y + padY
			usable := max(r.H-2*padY, 1)
			midY := top + usable/2

			trackBg := s.RGBA(0, 0, 0, 0.12)
			tickC := s.RGBA(0, 0, 0, 0.25)
			if t.Dark {
				trackBg = s.RGBA(255, 255, 255, 0.14)
				tickC = s.RGBA(255, 255, 255, 0.28)
			}
			// Track rail.
			p.Fill(ui.Rect{X: cx - 2, Y: top, W: 4, H: usable}, trackBg, 2)
			// 0 dB center detent tick.
			p.Fill(ui.Rect{X: cx - 7, Y: midY - 0.75, W: 14, H: 1.5}, tickC, 0.75)

			// Signed accent bar from 0 dB to knob position.
			frac := (val - float32(domain.EqualizerMinGainDB)) / float32(domain.EqualizerMaxGainDB-domain.EqualizerMinGainDB)
			ky := top + (1-frac)*usable
			if math.Abs(float64(ky-midY)) > 1 {
				barTop := min(ky, midY)
				barH := float32(math.Abs(float64(ky - midY)))
				p.Fill(ui.Rect{X: cx - 2.5, Y: barTop, W: 5, H: barH}, t.Accent, 2.5)
			}

			// Circular knob.
			kr := float32(7.5)
			if theme.PainterHovered(p) || dragging {
				kr = 8.5
			}
			krRect := ui.Rect{X: cx - kr, Y: ky - kr, W: kr * 2, H: kr * 2}
			p.Shadow(krRect, kr, 0, 1.5, 4, 0, s.RGBA(0, 0, 0, 0.22))
			p.Fill(krRect, s.Hex("#ffffff"), kr)
			knobBorder := s.RGBA(0, 0, 0, 0.14)
			if t.Dark {
				knobBorder = s.RGBA(255, 255, 255, 0.24)
			}
			p.Border(krRect, knobBorder, 1, kr)
		})

		ui.Text(freqLabel).Style(theme.Caption, s.NoWrap(true))
	})
}

func renderBalanceControl(st *state.Store) {
	padX := float32(12)
	var dragging bool
	var tweenVal localTween
	var slider ui.Element

	setFromX := func(x float32) {
		w := slider.Bounds().W
		if w <= 0 {
			w = 320
		}
		usable := max(w-2*padX, 1)
		norm := min(max((x-padX)/usable, 0), 1)
		raw := float64(norm*2 - 1)
		if math.Abs(raw) <= domain.EqualizerBalanceDetent {
			raw = 0
		}
		raw = math.Round(raw*100) / 100
		if math.Abs(st.EditingEqualizerPeek().Balance-raw) >= 0.005 {
			st.UpdateEditingEqualizer(func(eq domain.EqualizerSettings) domain.EqualizerSettings {
				eq.Balance = raw
				return eq
			})
		}
	}

	ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween)).Children(func() {
			ui.Text("Balance").Style(theme.CardTitle)
			ui.Row().Style(s.Align(s.Center), s.Gap(8)).Children(func() {
				ui.Text(func() string {
					b := st.EditingEqualizer().Balance
					if math.Abs(b) < 0.005 {
						return "Center"
					}
					pct := int(math.Round(math.Abs(b) * 100))
					if b < 0 {
						return fmt.Sprintf("L %d%%", pct)
					}
					return fmt.Sprintf("R %d%%", pct)
				}).Style(theme.Caption)
				ui.Show(func() bool {
					return math.Abs(st.EditingEqualizer().Balance) >= 0.005
				}, func() {
					SecondaryButton("Center", nil, func() {
						st.UpdateEditingEqualizer(func(eq domain.EqualizerSettings) domain.EqualizerSettings {
							eq.Balance = 0
							return eq
						})
					}).Style(s.Height(24), s.Padding(0, 8))
				})
			})
		})

		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(10)).Children(func() {
			ui.Text("L").Style(theme.Caption, s.Width(12), s.TextAlign(s.Center))
			slider = ui.Box().
				Label("Audio Balance").
				Role(ui.RoleSlider).
				Focusable().
				Style(
					s.Grow(1),
					s.MinWidth(80),
					s.Height(28),
					s.Cursor(s.CursorPointer),
				).
				DragAxis(s.Horizontal).
				OnPointer(func(ev ui.PointerEvent) {
					if ev.Button != 0 && ev.Kind != ui.PointerCancel {
						return
					}
					switch ev.Kind {
					case ui.PointerPress:
						if ev.Clicks >= 2 {
							dragging = false
							st.UpdateEditingEqualizer(func(eq domain.EqualizerSettings) domain.EqualizerSettings {
								eq.Balance = 0
								return eq
							})
							return
						}
						dragging = true
						setFromX(ev.X)
					case ui.PointerMove:
						if dragging {
							setFromX(ev.X)
						}
					case ui.PointerRelease, ui.PointerCancel:
						dragging = false
					}
				}).
				OnKey(func(k ui.KeyEvent) bool {
					delta := 0.0
					switch k.Key {
					case ui.KeyLeft:
						delta = -0.05
					case ui.KeyRight:
						delta = 0.05
					case ui.KeyHome:
						st.UpdateEditingEqualizer(func(eq domain.EqualizerSettings) domain.EqualizerSettings {
							eq.Balance = 0
							return eq
						})
						return true
					default:
						return false
					}
					st.UpdateEditingEqualizer(func(eq domain.EqualizerSettings) domain.EqualizerSettings {
						next := min(max(eq.Balance+delta, -1), 1)
						if math.Abs(next) <= domain.EqualizerBalanceDetent {
							next = 0
						}
						eq.Balance = next
						return eq
					})
					return true
				})

			ui.Effect(func() {
				st.EditingEqualizer()
				slider.Repaint()
			})

			slider.Draw(func(p *ui.Painter, r ui.Rect) {
				if r.W <= 0 || r.H <= 0 {
					return
				}
				t := p.Theme()
				now := p.Now()
				reduce := p.Preferences().ReduceMotion
				raw := float32(st.EditingEqualizerPeek().Balance)
				val := tweenVal.at(raw, 120*time.Millisecond, now, reduce || dragging)
				if tweenVal.moving() {
					p.RepaintNext()
				}

				left := r.X + padX
				usable := max(r.W-2*padX, 1)
				midX := left + usable/2
				cy := r.Y + r.H/2

				trackBg := s.RGBA(0, 0, 0, 0.12)
				tickC := s.RGBA(0, 0, 0, 0.25)
				if t.Dark {
					trackBg = s.RGBA(255, 255, 255, 0.14)
					tickC = s.RGBA(255, 255, 255, 0.28)
				}
				p.Fill(ui.Rect{X: left, Y: cy - 2, W: usable, H: 4}, trackBg, 2)
				p.Fill(ui.Rect{X: midX - 0.75, Y: cy - 7, W: 1.5, H: 14}, tickC, 0.75)

				kx := left + ((val+1)/2)*usable
				if math.Abs(float64(kx-midX)) > 1 {
					barLeft := min(kx, midX)
					barW := float32(math.Abs(float64(kx - midX)))
					p.Fill(ui.Rect{X: barLeft, Y: cy - 2.5, W: barW, H: 5}, t.Accent, 2.5)
				}

				kr := float32(7.5)
				if theme.PainterHovered(p) || dragging {
					kr = 8.5
				}
				krRect := ui.Rect{X: kx - kr, Y: cy - kr, W: kr * 2, H: kr * 2}
				p.Shadow(krRect, kr, 0, 1.5, 4, 0, s.RGBA(0, 0, 0, 0.22))
				p.Fill(krRect, s.Hex("#ffffff"), kr)
				knobBorder := s.RGBA(0, 0, 0, 0.14)
				if t.Dark {
					knobBorder = s.RGBA(255, 255, 255, 0.24)
				}
				p.Border(krRect, knobBorder, 1, kr)
			})
			ui.Text("R").Style(theme.Caption, s.Width(12), s.TextAlign(s.Center))
		})
	})
}

func targetLUFSIndex(target float64) int {
	switch {
	case target <= -15.0:
		return 0
	case target >= -12.5:
		return 2
	default:
		return 1
	}
}

// LoudnessControls renders the loudness normalization toggle, target LUFS selector, and live readout.
func LoudnessControls(st *state.Store) {
	if st == nil {
		return
	}
	onSig := ui.NewSignal(st.LoudnessNormalization.Peek())
	ui.Watch(st.LoudnessNormalization.Get, func(want, _ bool) {
		if onSig.Peek() != want {
			onSig.Set(want)
		}
	})
	ui.Watch(onSig.Get, func(on, _ bool) {
		if st.LoudnessNormalization.Peek() != on {
			st.SetLoudnessNormalization(on)
		}
	})

	tgtSig := ui.NewSignal(targetLUFSIndex(st.LoudnessTargetLUFS.Peek()))
	ui.Watch(func() int { return targetLUFSIndex(st.LoudnessTargetLUFS.Get()) }, func(want, _ int) {
		if tgtSig.Peek() != want {
			tgtSig.Set(want)
		}
	})
	ui.Watch(tgtSig.Get, func(idx, _ int) {
		want := -14.0
		switch idx {
		case 0:
			want = -16.0
		case 2:
			want = -11.0
		}
		if math.Abs(st.LoudnessTargetLUFS.Peek()-want) > 0.05 {
			st.SetLoudnessTargetLUFS(want)
		}
	})

	ui.Column().Style(s.Width(s.Fill), s.Gap(12)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(12)).Children(func() {
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
				ui.Text("Loudness Normalization").Style(theme.CardTitle)
				ui.Show(func() bool {
					return st.LoudnessNormalization.Get() && (st.LoudnessStatus.Get().HasMeasurement || st.CurrentTrack.Get() != nil)
				}, func() {
					ui.Text(func() string {
						ls := st.LoudnessStatus.Get()
						if ls.HasMeasurement {
							return fmt.Sprintf("Active: %+.1f dB · %.1f LUFS", ls.AppliedGainDB, ls.MeasuredLUFS)
						}
						return "Measuring…"
					}).Style(theme.Caption)
				})
			})
			ui.Switch(onSig, "").Label("Loudness Normalization")
		})

		ui.Show(st.LoudnessNormalization.Get, func() {
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(12)).Children(func() {
				ui.Text("Target Loudness").Style(theme.Body)
				Tabs(tgtSig, TabsOptions{Label: "Target Loudness"}, "Quiet (-16)", "Normal (-14)", "Loud (-11)")
			})
		})
	})
}
