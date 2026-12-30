package desktop

import (
	"math"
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

	padLeft := round(components.Clamp32((w-600)*0.115+32, 40, 240))
	padRight := round(components.Clamp32((w-600)*0.048+20, 24, 120))
	splitGap := round(components.Clamp32((w-600)*0.055+28, 32, 120))

	leftTopPad := float32(52)
	leftBottomPad := round(components.Clamp32(h*0.04, 18, 40))
	leftGap := round(components.Clamp32((h-500)*0.02+12, 12, 22))

	const controlsBaseH = float32(184)
	maxCoverH := max(h-(leftTopPad+leftBottomPad+controlsBaseH+4*leftGap), 160)
	coverSize := round(components.Clamp32(min(w*0.29, min(h*0.46, maxCoverH)), 172, 540))
	coverRadius := round(components.Clamp32(coverSize*0.075, 16, 36))

	leftColW := max(coverSize, 276)
	controlsMaxW := components.Clamp32(coverSize, 276, 460)
	volumeMaxW := round(components.Clamp32(controlsMaxW*0.86, 236, 400))

	titleFont := float32(math.Round(float64(components.Clamp32(18+(coverSize-240)*0.022, 18, 24)*2))) / 2
	artistFont := float32(math.Round(float64(components.Clamp32(13.5+(coverSize-240)*0.012, 13.5, 17)*2))) / 2

	byW := 22 + (w-720)*0.019
	byH := 22 + (h-500)*0.034
	blended := byW*0.6 + byH*0.4
	maxForW := max(byW*1.18, 22)
	maxForH := max(byH*1.22, 22)
	lyricFontSize := round(components.Clamp32(min(blended, min(maxForW, maxForH)), 20, 52))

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
		portrait := ui.NewMemo(func() bool {
			sz := c.Size().Get()
			return sz.Width > 0 && sz.Height > 0 && sz.Width < 780 && sz.Height > sz.Width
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
				components.CoverBackdrop(st)

				// Portrait tablets stack a compact player header above lyrics/queue; landscape keeps the split row.
				ui.Show(
					portrait.Get,
					func() {
						ui.Column().
							Style(
								s.Width(s.Fill),
								s.Height(s.Fill),
								s.Align(s.Center),
								s.Gap(16),
								s.Dynamic(func() s.Attr {
									in := c.SafeArea().Get()
									return s.Padding(in.Top+58, 24+in.Right, in.Bottom+8, 24+in.Left)
								}),
							).
							Children(func() {
								fullViewPortraitHeader(st, c, metrics)
								ui.Box().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.MaxWidth(640)).Children(func() {
									fullViewRightColumnStacked(st, metrics)
								})
							})
					},
					func() {
						// Full-height split content row with zero vertical padding so lyrics/queue scroll edge-to-edge without cutoff.
						ui.Row().
							Style(
								s.Width(s.Fill),
								s.Height(s.Fill),
								s.Dynamic(func() s.Attr {
									m := metrics.Get()
									in := c.SafeArea().Get()
									return s.Of(s.Padding(0, m.padRight+in.Right, 0, m.padLeft+in.Left), s.Gap(m.splitGap))
								}),
								s.Align(s.Stretch),
							).
							Children(func() {
								fullViewLeftColumn(st, c, metrics, coverDims)
								fullViewRightColumn(st, c, metrics)
							})
					},
				)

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
						in := c.SafeArea().Get()
						padTop := float32(14)
						if tb.Height > 0 {
							padTop = max(tb.Height*0.32, 12)
						}
						padTop += in.Top
						padLeft := float32(16) + in.Left
						if tb.Left > 0 {
							padLeft = max(tb.Left+10, padLeft)
						}
						return s.Of(
							s.Position(s.Absolute),
							s.Top(padTop),
							s.Left(padLeft),
							s.Align(s.Center),
							s.Gap(4),
						)
					})).
					Children(func() {
						ui.ButtonBase().
							Style(
								s.Width(34),
								s.Height(34),
								s.Align(s.Center),
								s.Justify(s.Center),
								s.Cursor(s.CursorPointer),
								theme.IconBtnMotion,
							).
							Material(squircleglass.Surface{
								CornerRadius: 17,
								Fill:         s.RGBA(255, 255, 255, 0.14),
								HoverFill:    s.RGBA(255, 255, 255, 0.24),
								PressedFill:  s.RGBA(255, 255, 255, 0.30),
								Border:       s.Transparent,
								BottomGlow:   0,
							}).
							Label("Close Full View").
							Tooltip("Exit Full View (Esc)").
							OnClick(st.CloseFullView).
							Children(func() {
								ui.Icon(icons.ChevronDown).Style(s.Width(18), s.Height(18), s.TextColor(s.RGBA(255, 255, 255, 0.94)))
							})
						topBarTabIcon := func(idx int, label string, ic *ui.SVG) {
							ui.ButtonBase().
								Style(
									s.Width(32),
									s.Height(32),
									s.Align(s.Center),
									s.Justify(s.Center),
									s.Cursor(s.CursorPointer),
									ui.Animate(theme.IconBtnTransition),
									theme.HoverAttr(s.Scale(1.06)),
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
						ui.Show(st.AudioOutputAvailable.Get, func() {
							ui.ButtonBase().
								Style(
									s.Width(32),
									s.Height(32),
									s.Align(s.Center),
									s.Justify(s.Center),
									s.Cursor(s.CursorPointer),
									ui.Animate(theme.IconBtnTransition),
									theme.HoverAttr(s.Scale(1.06)),
									s.Pressed(s.Scale(0.91)),
								).
								Label("Full View Audio Output").
								Tooltip("Audio Output").
								OnClick(st.OpenAudioOutputSheet).
								Children(func() {
									ui.Icon(icons.AudioOutput).Style(s.Width(16), s.Height(16), s.Dynamic(func() s.Attr {
										if st.AudioOutputSheetOpen.Get() {
											return s.TextColor(s.RGBA(255, 255, 255, 0.98))
										}
										return s.TextColor(s.RGBA(255, 255, 255, 0.72))
									}))
								})
						})
						topBarTabIcon(1, "Up Next", icons.Queue)

					})
			})
	})
}

func fullViewLeftColumn(st *state.Store, c *ui.Context, metrics ui.Reader[fullViewMetrics], coverDims ui.Reader[components.ArtworkDims]) {
	ui.Column().Style(
		s.Dynamic(func() s.Attr {
			m := metrics.Get()
			in := c.SafeArea().Get()
			return s.Of(
				s.Width(m.leftColW),
				s.Padding(m.leftTopPad+in.Top, 0, m.leftBottomPad+in.Bottom, 0),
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
			s.Dynamic(func() s.Attr {
				if tr := st.CurrentTrack.Get(); tr != nil {
					return theme.SharedGraphicElement(theme.SharedArtwork, tr.ID)
				}
				return ui.Animate(theme.CardTransition)
			}),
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
				s.Dynamic(func() s.Attr { return playerSharedElement(theme.SharedTitle, st) }),
			).ContentTransition(theme.SharedTextMorph)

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
						s.Dynamic(func() s.Attr { return playerSharedElement(theme.SharedArtist, st) }),
					).ContentTransition(theme.SharedTextMorph)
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

func fullViewPortraitHeader(st *state.Store, c *ui.Context, metrics ui.Reader[fullViewMetrics]) {
	coverDims := ui.NewMemo(func() components.ArtworkDims {
		return components.ArtworkDims{Size: 144, Radius: 18}
	})
	ui.Row().
		Style(
			s.Width(s.Fill),
			s.MaxWidth(640),
			s.Align(s.Center),
			s.Gap(18),
			s.NoShrink(true),
		).
		Children(func() {
			ui.Box().Style(
				s.NoShrink(true),
				s.Dynamic(func() s.Attr {
					if tr := st.CurrentTrack.Get(); tr != nil {
						return theme.SharedGraphicElement(theme.SharedArtwork, tr.ID)
					}
					return ui.Animate(theme.CardTransition)
				}),
				s.Dynamic(func() s.Attr {
					if st.Playing.Get() {
						return s.Scale(1.0)
					}
					return s.Scale(0.94)
				}),
			).Children(func() {
				components.LiveArtworkDynamic(st.Art, func() string {
					if tr := st.CurrentTrack.Get(); tr != nil {
						return tr.Thumbnail
					}
					return ""
				}, coverDims)
			})

			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(8)).Children(func() {
				ui.Column().Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
					ui.Text(func() string {
						if tr := st.CurrentTrack.Get(); tr != nil {
							return tr.Title
						}
						return "Not Playing"
					}).Style(
						s.FontSize(20),
						s.FontWeight(s.Bold),
						s.TextColor(s.RGBA(255, 255, 255, 0.98)),
						s.SingleLine(true),
						s.Dynamic(func() s.Attr { return playerSharedElement(theme.SharedTitle, st) }),
					).ContentTransition(theme.SharedTextMorph)

					ui.ButtonBase().
						Style(s.Align(s.Start), s.Cursor(s.CursorPointer), s.MaxWidth(480)).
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
								s.FontSize(14),
								s.FontWeight(s.Medium),
								s.TextColor(s.RGBA(255, 255, 255, 0.72)),
								s.SingleLine(true),
								s.Dynamic(func() s.Attr { return playerSharedElement(theme.SharedArtist, st) }),
							).ContentTransition(theme.SharedTextMorph)
						})
				})

				ui.Column().Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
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

					ui.Row().Style(s.Width(s.Fill), s.MinHeight(20), s.Align(s.Center), s.Justify(s.SpaceBetween)).Children(func() {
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

				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween)).Children(func() {
					fullViewIconButton(fullViewBtnOpts{
						Size:     28,
						IconSize: 16,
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
						Size:     26,
						IconSize: 15,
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
						Size:       32,
						IconSize:   20,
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
						Style(s.Width(46), s.Height(46), s.Cursor(s.CursorPointer), theme.PlayerIconMotion).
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
									}).Style(s.Width(32), s.Height(32), s.TextColor(s.RGBA(255, 255, 255, 0.98)))
								},
							)
						})

					fullViewIconButton(fullViewBtnOpts{
						Size:       32,
						IconSize:   20,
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
						Size:     26,
						IconSize: 15,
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
							s.Width(28),
							s.Height(28),
							s.NoShrink(true),
							s.Cursor(s.CursorPointer),
							s.Disabled(s.Opacity(0.35)),
							theme.PlayerIconMotion,
						).
						Label("Full View More Options").
						Tooltip("More Options").
						Disabled(func() bool { return st.CurrentTrack.Get() == nil }).
						Children(func() {
							ui.Icon(icons.MoreHoriz).Style(s.Width(16), s.Height(16), s.TextColor(s.RGBA(255, 255, 255, 0.88)))
						})
					components.AttachMenuButton(st, moreBtn, mygo.PlacementTopEnd, 8, func() []components.MenuEntry {
						if tr := st.CurrentTrack.Peek(); tr != nil {
							return components.NowPlayingMenuEntries(st, *tr, c)
						}
						return nil
					})
				})
			})
		})
}

func fullViewRightColumn(st *state.Store, c *ui.Context, metrics ui.Reader[fullViewMetrics]) {
	ui.DynamicOn(func() [2]float32 {
		in := c.SafeArea().Get()
		return [2]float32{in.Top, in.Bottom}
	}, func(tb [2]float32) {
		fullViewRightPane(st, metrics, 68+tb[0], 64+tb[1])
	})
}

func fullViewRightColumnStacked(st *state.Store, metrics ui.Reader[fullViewMetrics]) {
	fullViewRightPane(st, metrics, 8, 28)
}

func fullViewRightPane(st *state.Store, metrics ui.Reader[fullViewMetrics], topMargin, bottomMargin float32) {
	ui.Column().Style(
		s.Grow(1),
		s.MinWidth(0),
		s.Height(s.Fill),
	).Children(func() {
		ui.DynamicOn(st.FullViewTab.Get, func(tab int) {
			if tab == 1 {
				fullViewQueueWithMargin(st, topMargin, bottomMargin)
				return
			}
			ui.Column().Style(
				s.Grow(1),
				s.MinHeight(0),
				s.Width(s.Fill),
				theme.InspectorTabMotion,
			).Children(func() {
				amlyrics.View(amlyrics.ViewOptions{
					State:              st.ResolvedLyricsState,
					PositionSec:        st.PositionSec.Get,
					Playing:            st.Playing.Get,
					DurationSec:        st.DurationSec.Get,
					Compact:            false,
					FontSize:           func() float32 { return metrics.Get().lyricFontSize },
					OnDarkBackdrop:     true,
					BlurEnabled:        st.LyricsBlur.Get,
					ShowTranslations:   st.LyricsShowTranslations,
					DisplayMode:        st.LyricsDisplayMode,
					OnCycleDisplayMode: st.CycleLyricsDisplayMode,
					Translating:        st.LyricsTranslating.Get,
					TopMargin:          topMargin,
					BottomMargin:       bottomMargin,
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

func fullViewQueueWithMargin(st *state.Store, topMargin, bottomMargin float32) {
	ui.Column().
		Style(
			s.Grow(1),
			s.MinHeight(0),
			s.Width(s.Fill),
			s.Padding(topMargin, 4, 0, 4),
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
								).Material(squircleglass.Surface{
									CornerRadius: 16,
									Fill:         s.RGBA(255, 255, 255, 0.14),
									Border:       s.Transparent,
									BottomGlow:   0,
								}).Children(func() {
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
										s.Cursor(s.CursorPointer),
									).
									Material(squircleglass.Surface{
										CornerRadius: 13,
										Fill:         s.RGBA(255, 255, 255, 0.12),
										HoverFill:    s.RGBA(255, 255, 255, 0.20),
										PressedFill:  s.RGBA(255, 255, 255, 0.26),
										Border:       s.Transparent,
										BottomGlow:   0,
									}).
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
							BottomPadding:  bottomMargin,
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
