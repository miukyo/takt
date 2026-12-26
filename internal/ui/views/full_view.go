package views

import (
	"math"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"takt/internal/domain"
	"takt/internal/state"
	"takt/internal/ui/components"
	"takt/internal/ui/icons"
	"takt/internal/ui/theme"
	"takt/plugins/amlyrics"
	"takt/plugins/squircleglass"
)

type fullViewMetrics struct {
	padLeft       float32
	padRight      float32
	splitGap      float32
	leftColW      float32
	leftTopPad    float32
	leftBottomPad float32
	leftGap       float32
	coverSize     float32
	coverRadius   float32
	controlsMaxW  float32
	volumeMaxW    float32
	titleFont     float32
	artistFont    float32
	lyricFontSize float32
}

func clampf32(v, lo, hi float32) float32 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func computeFullViewMetrics(win ui.Size) fullViewMetrics {
	w := win.Width
	if w <= 0 {
		w = 1220
	}
	h := win.Height
	if h <= 0 {
		h = 780
	}
	round := func(v float32) float32 { return float32(math.Round(float64(v))) }

	padLeft := round(clampf32((w-600)*0.115+32, 40, 240))
	padRight := round(clampf32((w-600)*0.048+20, 24, 120))
	splitGap := round(clampf32((w-600)*0.055+28, 32, 120))

	leftTopPad := float32(52)
	leftBottomPad := round(clampf32(h*0.04, 18, 40))
	leftGap := round(clampf32((h-500)*0.02+12, 12, 22))

	const controlsBaseH = float32(184)
	maxCoverH := max(h-(leftTopPad+leftBottomPad+controlsBaseH+4*leftGap), 160)
	coverSize := round(clampf32(min(w*0.29, min(h*0.46, maxCoverH)), 172, 540))
	coverRadius := round(clampf32(coverSize*0.075, 16, 36))

	leftColW := max(coverSize, 276)
	controlsMaxW := clampf32(coverSize, 276, 460)
	volumeMaxW := round(clampf32(controlsMaxW*0.86, 236, 400))

	titleFont := float32(math.Round(float64(clampf32(18+(coverSize-240)*0.022, 18, 24)*2))) / 2
	artistFont := float32(math.Round(float64(clampf32(13.5+(coverSize-240)*0.012, 13.5, 17)*2))) / 2

	byW := 22 + (w-720)*0.019
	byH := 22 + (h-500)*0.034
	blended := byW*0.6 + byH*0.4
	maxForW := max(byW*1.18, 22)
	maxForH := max(byH*1.22, 22)
	lyricFontSize := round(clampf32(min(blended, min(maxForW, maxForH)), 20, 52))

	return fullViewMetrics{
		padLeft:       padLeft,
		padRight:      padRight,
		splitGap:      splitGap,
		leftColW:      leftColW,
		leftTopPad:    leftTopPad,
		leftBottomPad: leftBottomPad,
		leftGap:       leftGap,
		coverSize:     coverSize,
		coverRadius:   coverRadius,
		controlsMaxW:  controlsMaxW,
		volumeMaxW:    volumeMaxW,
		titleFont:     titleFont,
		artistFont:    artistFont,
		lyricFontSize: lyricFontSize,
	}
}

// FullView renders an immersive Apple Music-style player overlay with cover art and
// controls on the left, am-lyrics or Up Next queue on the right, and an animated GPU
// shader background generated from the active cover artwork.
func FullView(st *state.Store) {
	c := ui.Current()
	ui.Show(st.FullViewOpen.Get, func() {
		metrics := ui.NewMemo(func() fullViewMetrics {
			return computeFullViewMetrics(c.Size().Get())
		})
		coverDims := ui.NewMemo(func() components.ArtworkDims {
			m := metrics.Get()
			return components.ArtworkDims{Size: m.coverSize, Radius: m.coverRadius}
		})

		ui.Box().
			Style(
				s.Position(s.Absolute),
				s.Top(0),
				s.Right(0),
				s.Bottom(0),
				s.Left(0),
				s.Overflow(s.Clip),
				s.Cursor(s.CursorDefault),
				theme.FullViewMotion,
			).
			Children(func() {
				// Lightweight blurred GPU mesh-gradient backdrop sampled from the active album cover.
				coverShaderBackdrop(st)

				// Full-height split content row with zero vertical padding so lyrics/queue scroll edge-to-edge without cutoff.
				ui.Row().
					Style(
						s.Width(s.Fill),
						s.Height(s.Fill),
						s.Dynamic(func() s.Attr {
							m := metrics.Get()
							return s.Of(s.Padding(0, m.padRight, 0, m.padLeft), s.Gap(m.splitGap))
						}),
						s.Align(s.Stretch),
					).
					Children(func() {
						fullViewLeftColumn(st, c, metrics, coverDims)
						fullViewRightColumn(st, metrics)
					})

				// Keep a draggable title-bar strip above the Full View overlay.
				ui.Box().
					Style(
						s.Position(s.Absolute),
						s.Top(0),
						s.Left(0),
						s.Right(0),
						s.Dynamic(func() s.Attr {
							tb := c.TitleBar().Get()
							return s.Of(
								s.Height(max(tb.Height, theme.TitleBarHeight)),
								s.Padding(0, tb.Right, 0, tb.Left),
							)
						}),
					).
					DragWindow()

				// Floating top-right icon-only bar (Lyrics, Up Next, Close/Minimize) respecting window caption buttons.
				ui.Row().
					Style(s.Dynamic(func() s.Attr {
						tb := c.TitleBar().Get()
						padTop := float32(14)
						if tb.Height > 0 {
							padTop = max(tb.Height*0.32, 12)
						}
						padLeft := float32(16)
						if tb.Left > 0 {
							padLeft = tb.Left + 10
						}
						return s.Of(
							s.Position(s.Absolute),
							s.Top(padTop),
							s.Left(padLeft),
							s.Align(s.Center),
							s.Gap(12),
						)
					})).
					Children(func() {
						ui.ButtonBase().
							Style(
								s.Width(34),
								s.Height(34),
								s.Radius(17),
								s.Background(s.RGBA(255, 255, 255, 0.14)),
								s.Hover(s.Background(s.RGBA(255, 255, 255, 0.24))),
								s.Align(s.Center),
								s.Justify(s.Center),
								s.Cursor(s.CursorPointer),
								theme.IconBtnMotion,
							).
							Label("Close Full View").
							Tooltip("Exit Full View (Esc)").
							OnClick(st.CloseFullView).
							Children(func() {
								ui.Icon(icons.ChevronDown).Style(s.Width(18), s.Height(18), s.TextColor(s.RGBA(255, 255, 255, 0.94)))
							})
						topBarTabIcon := func(idx int, label string, ic *ui.SVG) {
							ui.ButtonBase().
								Style(
									s.Width(20),
									s.Height(20),
									s.Align(s.Center),
									s.Justify(s.Center),
									s.Cursor(s.CursorPointer),
									ui.Animate(theme.IconBtnTransition),
									s.Hover(s.Scale(1.06)),
									s.Pressed(s.Scale(0.91)),
								).
								Label("Full View " + label).
								Tooltip(label).
								OnClick(func() { st.FullViewTab.Set(idx) }).
								Children(func() {
									ui.Icon(ic).Style(s.Width(16), s.Height(16), s.Dynamic(func() s.Attr {
										if st.FullViewTab.Get() == idx {
											return s.TextColor(s.RGBA(255, 255, 255, 0.98))
										}
										return s.TextColor(s.RGBA(255, 255, 255, 0.72))
									}))
								})
						}
						topBarTabIcon(0, "Lyrics", icons.Lyrics)
						topBarTabIcon(1, "Up Next", icons.Queue)

					})
			})
	})
}

func coverShaderBackdrop(st *state.Store) {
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
		// Keep curBmp/prevBmp intact while FullView's exit transition paints;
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

func fullViewLeftColumn(st *state.Store, c *ui.Context, metrics ui.Reader[fullViewMetrics], coverDims ui.Reader[components.ArtworkDims]) {
	ui.Column().Style(
		s.Dynamic(func() s.Attr {
			m := metrics.Get()
			return s.Of(
				s.Width(m.leftColW),
				s.Padding(m.leftTopPad, 0, m.leftBottomPad, 0),
				s.Gap(m.leftGap),
			)
		}),
		s.NoShrink(true),
		s.Height(s.Fill),
		s.Justify(s.Center),
		s.Align(s.Center),
	).Children(func() {
		// Large floating cover art that gently breathes back when paused.
		ui.Box().Style(
			ui.Animate(theme.CardTransition),
			s.Dynamic(func() s.Attr {
				if st.Playing.Get() {
					return s.Scale(1.0)
				}
				return s.Scale(0.92)
			}),
		).Children(func() {
			components.LiveArtworkDynamic(st.Art, func() string {
				if tr := st.CurrentTrack.Get(); tr != nil {
					return tr.Thumbnail
				}
				return ""
			}, coverDims)
		})

		// Centered track title and clickable artist name.
		ui.Column().Style(
			s.Width(s.Fill),
			s.Dynamic(func() s.Attr { return s.MaxWidth(metrics.Get().controlsMaxW) }),
			s.Align(s.Center),
			s.Gap(3),
		).Children(func() {
			ui.Text(func() string {
				if tr := st.CurrentTrack.Get(); tr != nil {
					return tr.Title
				}
				return "Not Playing"
			}).Style(
				s.Dynamic(func() s.Attr { return s.FontSize(metrics.Get().titleFont) }),
				s.FontWeight(s.Bold),
				s.TextColor(s.RGBA(255, 255, 255, 0.98)),
				s.TextAlign(s.Center),
				s.SingleLine(true),
			)

			ui.ButtonBase().
				Style(
					s.Align(s.Center),
					s.Cursor(s.CursorPointer),
					s.Dynamic(func() s.Attr { return s.MaxWidth(metrics.Get().controlsMaxW) }),
				).
				Label("Open Artist").
				OnClick(func() {
					tr := st.CurrentTrack.Peek()
					if tr == nil || len(tr.Artists) == 0 || tr.Artists[0].ID == "" {
						return
					}
					st.CloseFullView()
					st.Navigate(domain.Route{Kind: domain.RouteArtist, ID: tr.Artists[0].ID, Title: tr.Artists[0].Name})
				}).
				Children(func() {
					ui.Text(func() string {
						if errMsg := st.PlayerErr.Get(); errMsg != "" {
							return errMsg
						}
						if tr := st.CurrentTrack.Get(); tr != nil {
							return domain.JoinArtists(tr.Artists)
						}
						return ""
					}).Style(
						s.Dynamic(func() s.Attr { return s.FontSize(metrics.Get().artistFont) }),
						s.FontWeight(s.Medium),
						s.TextColor(s.RGBA(255, 255, 255, 0.72)),
						s.TextAlign(s.Center),
						s.SingleLine(true),
					)
				})
		})

		// Progress scrubber + timestamps.
		ui.Column().Style(
			s.Width(s.Fill),
			s.Dynamic(func() s.Attr { return s.MaxWidth(metrics.Get().controlsMaxW) }),
			s.Gap(4),
		).Children(func() {
			components.Meter(st.Progress, components.MeterOptions{
				Label:       "Full View Playback Position",
				OnDark:      true,
				Height:      18,
				TrackHeight: 4,
				KnobSize:    -1,
				Disabled:    func() bool { return st.CurrentTrack.Get() == nil },
				OnChange: func() {
					if st.Player != nil {
						dur := st.DurationSec.Peek()
						if dur > 0 {
							target := time.Duration(st.Progress.Peek() * dur * float64(time.Second))
							st.Player.Seek(target)
						}
					}
				},
			}).Style(s.Width(s.Fill))

			ui.Row().Style(s.Width(s.Fill), s.MinHeight(22), s.Align(s.Center), s.Justify(s.SpaceBetween)).Children(func() {
				ui.Text(func() string {
					return domain.FormatDuration(int(st.PositionSec.Get()))
				}).Style(s.FontSize(11.5), s.TextColor(s.RGBA(255, 255, 255, 0.62)), s.Width(48), s.TextAlign(s.Start), s.NoShrink(true))
				ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Justify(s.Center), s.Align(s.Center)).Children(func() {
					components.AudioQualityBadge(st, components.AudioQualityBadgeOptions{
						Compact: false,
						OnDark:  true,
						Label:   "Full View Audio Quality",
					})
				})
				ui.Text(func() string {
					dur := int(st.DurationSec.Get())
					pos := int(st.PositionSec.Get())
					if dur <= 0 {
						return "0:00"
					}
					rem := max(dur-pos, 0)
					return "-" + domain.FormatDuration(rem)
				}).Style(s.FontSize(11.5), s.TextColor(s.RGBA(255, 255, 255, 0.62)), s.Width(48), s.TextAlign(s.End), s.NoShrink(true))
			})
		})

		// Transport controls row: [Heart, Shuffle, Prev, Play/Pause, Next, Repeat, More].
		ui.Row().Style(
			s.Width(s.Fill),
			s.Dynamic(func() s.Attr { return s.MaxWidth(metrics.Get().controlsMaxW) }),
			s.Align(s.Center),
			s.Justify(s.SpaceBetween),
		).Children(func() {
			fullViewIconButton(fullViewBtnOpts{
				Size:     30,
				IconSize: 17,
				IconFn: func() *ui.SVG {
					if tr := st.CurrentTrack.Get(); tr != nil && st.IsFavorite(tr.ID) {
						return icons.HeartFill
					}
					return icons.Heart
				},
				LabelFn: func() string {
					if tr := st.CurrentTrack.Get(); tr != nil && st.IsFavorite(tr.ID) {
						return "Remove from Liked Music"
					}
					return "Add to Liked Music"
				},
				ActiveFn: func() bool {
					tr := st.CurrentTrack.Get()
					return tr != nil && st.IsFavorite(tr.ID)
				},
				DisabledFn: func() bool { return st.CurrentTrack.Get() == nil },
				OnClick: func() {
					if tr := st.CurrentTrack.Peek(); tr != nil {
						st.ToggleFavorite(*tr)
					}
				},
			})

			fullViewIconButton(fullViewBtnOpts{
				Size:     28,
				IconSize: 16,
				Icon:     icons.Shuffle,
				Label:    "Full View Shuffle",
				ActiveFn: st.Shuffle.Get,
				OnClick: func() {
					if st.Player != nil {
						st.Player.ToggleShuffle()
					}
				},
			})

			fullViewIconButton(fullViewBtnOpts{
				Size:       36,
				IconSize:   22,
				Icon:       icons.Prev,
				Label:      "Full View Previous Track",
				DisabledFn: func() bool { return st.CurrentTrack.Get() == nil },
				OnClick: func() {
					if st.Player != nil {
						st.Player.Prev()
					}
				},
			})

			ui.ButtonBase().
				Style(
					s.Width(56),
					s.Height(56),
					s.Cursor(s.CursorPointer),
					theme.PlayerIconMotion,
				).
				Label(func() string {
					if st.Playing.Get() {
						return "Full View Pause"
					}
					return "Full View Play"
				}).
				OnClick(func() {
					if st.Player != nil {
						st.Player.TogglePlayPause()
					}
				}).
				Children(func() {
					ui.Show(
						st.Buffering.Get,
						func() { ui.Spinner().Label("Buffering") },
						func() {
							ui.Icon(func() *ui.SVG {
								if st.Playing.Get() {
									return icons.Pause
								}
								return icons.Play
							}).Style(s.Width(38), s.Height(38), s.TextColor(s.RGBA(255, 255, 255, 0.98)))
						},
					)
				})

			fullViewIconButton(fullViewBtnOpts{
				Size:       36,
				IconSize:   22,
				Icon:       icons.Next,
				Label:      "Full View Next Track",
				DisabledFn: func() bool { return st.CurrentTrack.Get() == nil },
				OnClick: func() {
					if st.Player != nil {
						st.Player.Next()
					}
				},
			})

			fullViewIconButton(fullViewBtnOpts{
				Size:     28,
				IconSize: 16,
				IconFn: func() *ui.SVG {
					if st.Repeat.Get() == domain.RepeatOne {
						return icons.RepeatOne
					}
					return icons.Repeat
				},
				Label:    "Full View Repeat",
				ActiveFn: func() bool { return st.Repeat.Get() != domain.RepeatOff },
				OnClick: func() {
					if st.Player != nil {
						st.Player.CycleRepeat()
					}
				},
			})

			moreBtn := ui.ButtonBase().
				Style(
					s.Width(30),
					s.Height(30),
					s.NoShrink(true),
					s.Cursor(s.CursorPointer),
					s.Disabled(s.Opacity(0.35)),
					theme.PlayerIconMotion,
				).
				Label("Full View More Options").
				Tooltip("More Options").
				Disabled(func() bool { return st.CurrentTrack.Get() == nil }).
				Children(func() {
					ui.Icon(icons.MoreHoriz).Style(s.Width(17), s.Height(17), s.TextColor(s.RGBA(255, 255, 255, 0.88)))
				})
			components.AttachMenuButton(st, moreBtn, mygo.PlacementTopEnd, 8, func() []components.MenuEntry {
				if tr := st.CurrentTrack.Peek(); tr != nil {
					return components.NowPlayingMenuEntries(st, *tr, c)
				}
				return nil
			})
		})

		// Volume row.
		ui.Row().Style(
			s.Width(s.Fill),
			s.Dynamic(func() s.Attr { return s.MaxWidth(metrics.Get().volumeMaxW) }),
			s.Align(s.Center),
			s.Gap(10),
		).Children(func() {
			fullViewIconButton(fullViewBtnOpts{
				Size:     28,
				IconSize: 16,
				IconFn: func() *ui.SVG {
					if st.Muted.Get() || st.Volume.Get() == 0 {
						return icons.VolumeMute
					}
					return icons.Volume
				},
				Label: "Full View Mute",
				OnClick: func() {
					if st.Player != nil {
						st.Player.ToggleMute()
					}
				},
			})
			components.Meter(st.Volume, components.MeterOptions{
				Label:       "Full View Volume",
				OnDark:      true,
				Height:      18,
				TrackHeight: 4,
				KnobSize:    -1,
				OnChange: func() {
					if st.Player != nil {
						st.Player.SetVolume(st.Volume.Peek())
					}
				},
			}).Style(s.Grow(1), s.MinWidth(80))
		})
	})
}

func fullViewRightColumn(st *state.Store, metrics ui.Reader[fullViewMetrics]) {
	ui.Column().Style(
		s.Grow(1),
		s.MinWidth(0),
		s.Height(s.Fill),
	).Children(func() {
		ui.DynamicOn(st.FullViewTab.Get, func(tab int) {
			if tab == 1 {
				fullViewQueue(st)
				return
			}
			ui.Column().Style(
				s.Grow(1),
				s.MinHeight(0),
				s.Width(s.Fill),
				theme.InspectorTabMotion,
			).Children(func() {
				amlyrics.View(amlyrics.ViewOptions{
					State:            st.ResolvedLyricsState,
					PositionSec:      st.PositionSec.Get,
					Playing:          st.Playing.Get,
					DurationSec:      st.DurationSec.Get,
					Compact:          false,
					FontSize:         func() float32 { return metrics.Get().lyricFontSize },
					OnDarkBackdrop:   true,
					BlurEnabled:      st.LyricsBlur.Get,
					ShowTranslations: st.LyricsShowTranslations,
					TopMargin:        68,
					BottomMargin:     64,
					OnSeek: func(d time.Duration) {
						if st.Player != nil {
							st.Player.Seek(d)
						}
					},
					OnSwitchSource:   st.SwitchLyricsSource,
					SwitchIcon:       icons.ArrowUpDown,
					TranslationsIcon: icons.Languages,
					EmptyIcon:        icons.Lyrics,
				})
			})
		})
	})
}

func fullViewQueue(st *state.Store) {
	ui.Column().
		Style(
			s.Grow(1),
			s.MinHeight(0),
			s.Width(s.Fill),
			s.Padding(68, 4, 0, 4),
			s.Gap(6),
			theme.InspectorTabMotion,
		).
		Children(func() {
			ui.Show(
				func() bool { return len(st.Queue.Get()) == 0 },
				func() {
					ui.Column().Style(s.Width(s.Fill), s.Padding(60, 20), s.Gap(10), s.Align(s.Center)).Children(func() {
						ui.Icon(icons.Queue).Style(s.Width(28), s.Height(28), s.TextColor(s.RGBA(255, 255, 255, 0.55)))
						ui.Text("Nothing Queued").Style(s.FontSize(16), s.FontWeight(s.Semibold), s.TextColor(s.RGBA(255, 255, 255, 0.92)))
						ui.Text("Pick a song to start listening.").Style(s.FontSize(13), s.TextColor(s.RGBA(255, 255, 255, 0.62)))
					})
				},
				func() {
					ui.Column().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Gap(6)).Children(func() {
						ui.Show(func() bool { return st.CurrentTrack.Get() != nil }, func() {
							ui.Text("Now Playing").Style(s.FontSize(11.5), s.FontWeight(s.Semibold), s.TextColor(s.RGBA(255, 255, 255, 0.58)))
							ui.Dynamic(func() {
								tr := st.CurrentTrack.Get()
								if tr == nil {
									return
								}
								ui.Row().Style(
									s.Width(s.Fill),
									s.Padding(10),
									s.Gap(12),
									s.Align(s.Center),
									s.Radius(16),
									s.Background(s.RGBA(255, 255, 255, 0.14)),
								).Children(func() {
									components.Artwork(st.Art, tr.Thumbnail, 46, 12, false)
									ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
										ui.Text(tr.Title).Style(s.FontSize(14), s.FontWeight(s.Semibold), s.TextColor(s.RGBA(255, 255, 255, 0.98)), s.SingleLine(true))
										if by := domain.JoinArtists(tr.Artists); by != "" {
											ui.Text(by).Style(s.FontSize(12.5), s.TextColor(s.RGBA(255, 255, 255, 0.68)), s.SingleLine(true))
										}
									})
								})
							})
						})

						ui.Row().Style(s.Align(s.Center), s.Padding(12, 2, 4, 2), s.Width(s.Fill)).Children(func() {
							ui.Text("Playing Next").Style(s.FontSize(11.5), s.FontWeight(s.Semibold), s.TextColor(s.RGBA(255, 255, 255, 0.58)), s.Grow(1))
							ui.Show(func() bool { return st.QueueIndex.Get()+1 < len(st.Queue.Get()) }, func() {
								ui.ButtonBase().
									Style(
										s.Height(26),
										s.Padding(0, 10),
										s.Radius(13),
										s.Background(s.RGBA(255, 255, 255, 0.12)),
										s.Hover(s.Background(s.RGBA(255, 255, 255, 0.20))),
										s.Cursor(s.CursorPointer),
									).
									Label("Full View Clear Queue").
									OnClick(func() {
										if st.Player != nil {
											st.Player.ClearUpcoming()
										}
									}).
									Children(func() {
										ui.Text("Clear").Style(s.FontSize(11.5), s.FontWeight(s.Semibold), s.TextColor(s.RGBA(255, 255, 255, 0.92)))
									})
							})
						})

						components.QueueList(st, components.QueueListOptions{
							OnDarkBackdrop: true,
							BottomPadding:  64,
							HideScrollbars: true,
						})

						ui.Show(st.QueueLoading.Get, func() {
							ui.Row().Style(s.Width(s.Fill), s.Padding(10, 6), s.Gap(8), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
								ui.Spinner().Label("Loading Up Next")
								ui.Text("Adding more Up Next…").Style(s.FontSize(12), s.TextColor(s.RGBA(255, 255, 255, 0.65)))
							})
						})
					})
				},
			)
		})
}

type fullViewBtnOpts struct {
	Size       float32
	IconSize   float32
	Icon       *ui.SVG
	IconFn     func() *ui.SVG
	Label      string
	LabelFn    func() string
	ActiveFn   func() bool
	DisabledFn func() bool
	OnClick    func()
}

func fullViewIconButton(opts fullViewBtnOpts) ui.Element {
	btn := ui.ButtonBase().
		Style(
			s.Width(opts.Size),
			s.Height(opts.Size),
			s.Cursor(s.CursorPointer),
			s.Disabled(s.Opacity(0.35)),
			theme.PlayerIconMotion,
		)
	if opts.LabelFn != nil {
		btn.Label(opts.LabelFn).Tooltip(opts.LabelFn)
	} else {
		btn.Label(opts.Label).Tooltip(opts.Label)
	}
	if opts.DisabledFn != nil {
		btn.Disabled(opts.DisabledFn)
	}
	if opts.OnClick != nil {
		btn.OnClick(opts.OnClick)
	}
	return btn.Children(func() {
		var iconEl ui.Element
		if opts.IconFn != nil {
			iconEl = ui.Icon(opts.IconFn)
		} else {
			iconEl = ui.Icon(opts.Icon)
		}
		if opts.ActiveFn != nil {
			iconEl.Style(s.Width(opts.IconSize), s.Height(opts.IconSize), ui.Animate(theme.ColorTransition), s.Dynamic(func() s.Attr {
				if opts.ActiveFn() {
					return s.TextColor(theme.AccentLink)
				}
				return s.TextColor(s.RGBA(255, 255, 255, 0.88))
			}))
		} else {
			iconEl.Style(s.Width(opts.IconSize), s.Height(opts.IconSize), s.TextColor(s.RGBA(255, 255, 255, 0.88)))
		}
	})
}
