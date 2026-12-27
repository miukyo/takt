package mobile

import (
	"math"
	"strings"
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

var npActionDiscSurface = squircleglass.Surface{
	CornerRadius: 18,
	Fill:         s.RGBA(255, 255, 255, 0.16),
	HoverFill:    s.RGBA(255, 255, 255, 0.24),
	PressedFill:  s.RGBA(255, 255, 255, 0.30),
	Border:       s.Transparent,
	BottomGlow:   0,
}

func clamp32(v, lo, hi float32) float32 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func activeLyricPreview(ls amlyrics.State, posSec float64) string {
	if !ls.HasSynced() {
		return ""
	}
	src := ls.Active()
	if src == nil || len(src.Lines) == 0 {
		return ""
	}
	posMs := int64(posSec * 1000)
	for i := len(src.Lines) - 1; i >= 0; i-- {
		line := src.Lines[i]
		if posMs >= line.StartMs {
			if line.EndMs > 0 && posMs > line.EndMs+6000 {
				return ""
			}
			return strings.TrimSpace(line.Text)
		}
	}
	return ""
}

// NowPlaying renders BitChord's immersive full-screen mobile player sheet with
// blurred cover-art backdrop, swipe-down dismissal, live inline lyric preview pill,
// full-screen synced lyrics view, and Up Next queue with Shuffle/Repeat pills.
func NowPlaying(st *state.Store) {
	c := ui.Current()
	safe := c.SafeArea()

	ui.Show(st.FullViewOpen.Get, func() {
		mode := ui.NewSignal(0) // 0=Player, 1=Lyrics, 2=Queue
		dragY := ui.NewSignal[float32](0)
		dragging := ui.NewSignal(false)

		artDims := ui.NewMemo(func() components.ArtworkDims {
			sz := c.Size().Get()
			w := sz.Width
			h := sz.Height
			if w <= 0 {
				w = 390
			}
			if h <= 0 {
				h = 844
			}
			art := clamp32(min(w-52, h*0.38), 180, 340)
			rad := clamp32(art*0.06, 14, 22)
			return components.ArtworkDims{Size: art, Radius: rad}
		})

		sheetStyle := s.Dynamic(func() s.Attr {
			y := dragY.Get()
			if dragging.Get() {
				return s.Y(y)
			}
			return s.Of(s.Y(y), ui.Animate(theme.MobileSheetTransition))
		})

		var (
			pulling    bool
			pullStartY float32
		)

		ui.Box().
			Style(
				s.Position(s.Absolute),
				s.Top(0),
				s.Right(0),
				s.Bottom(0),
				s.Left(0),
				s.Overflow(s.Clip),
				theme.MobileSheetMotion,
				sheetStyle,
			).
			Children(func() {
				// Blurred crossfading album-cover shader backdrop.
				components.CoverBackdrop(st)

				ui.Column().
					Style(
						s.Width(s.Fill),
						s.Height(s.Fill),
						s.Dynamic(func() s.Attr {
							in := safe.Get()
							return s.Padding(max(in.Top, float32(10)), 22, max(in.Bottom, float32(16))+6, 22)
						}),
					).
					Children(func() {
						// Drag handle + origin caption + close chevron.
						ui.Box().
							Style(s.Width(s.Fill), s.Padding(4, 0, 8, 0), s.NoShrink(true)).
							DragAxis(s.Vertical).
							OnPointer(func(ev ui.PointerEvent) {
								switch ev.Kind {
								case ui.PointerPress:
									if ev.Button != 0 {
										return
									}
									pulling = true
									pullStartY = ev.Window.Y
									dragging.Set(true)
								case ui.PointerMove:
									if !pulling {
										return
									}
									dy := max(ev.Window.Y-pullStartY, 0)
									dragY.Set(dy)
								case ui.PointerRelease, ui.PointerCancel:
									if !pulling {
										return
									}
									pulling = false
									dy := dragY.Peek()
									dragging.Set(false)
									if ev.Kind == ui.PointerRelease && dy > 110 {
										st.CloseFullView()
									}
									dragY.Set(0)
								}
							}).
							Children(func() {
								ui.Column().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
									ui.Box().Style(
										s.Width(36),
										s.Height(4),
									).Material(squircleglass.Surface{
										CornerRadius: 2,
										Fill:         s.RGBA(255, 255, 255, 0.34),
										Border:       s.Transparent,
										BottomGlow:   0,
									}).PassThrough(true)
									ui.Text(func() string {
										if tr := st.CurrentTrack.Get(); tr != nil && tr.Album != nil && tr.Album.Name != "" {
											return "Playing from " + tr.Album.Name
										}
										return "Playing from Queue"
									}).Style(
										s.FontSize(11.5),
										s.FontWeight(s.Semibold),
										s.TextColor(s.RGBA(255, 255, 255, 0.68)),
										s.SingleLine(true),
										s.MaxWidth(240),
									)
								})

								ui.ButtonBase().
									Style(
										s.Position(s.Absolute),
										s.Right(0),
										s.Top(8),
										s.Width(32),
										s.Height(32),
										s.Align(s.Center),
										s.Justify(s.Center),
										s.Cursor(s.CursorPointer),
										theme.IconBtnMotion,
									).
									Material(squircleglass.Surface{
										CornerRadius: 16,
										Fill:         s.RGBA(255, 255, 255, 0.14),
										HoverFill:    s.RGBA(255, 255, 255, 0.24),
										PressedFill:  s.RGBA(255, 255, 255, 0.30),
										Border:       s.Transparent,
										BottomGlow:   0,
									}).
									Label("Close Now Playing").
									OnClick(st.CloseFullView).
									Children(func() {
										ui.Icon(icons.ChevronDown).Style(s.Width(18), s.Height(18), s.TextColor(s.RGBA(255, 255, 255, 0.94)))
									})
							})

						// Main body switches between Player (0), Synced Lyrics (1), and Up Next Queue (2).
						ui.Box().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(func() {
							ui.DynamicOn(mode.Get, func(m int) {
								switch m {
								case 1:
									nowPlayingLyricsView(st, mode, c)
								case 2:
									nowPlayingQueueView(st, mode, c)
								default:
									nowPlayingPlayerView(st, mode, artDims, c)
								}
							})
						})

						// Shared bottom mode action row (Lyrics | Equalizer | Queue).
						ui.Row().
							Style(
								s.Width(s.Fill),
								s.Padding(12, 16, 0, 16),
								s.Align(s.Center),
								s.Justify(s.SpaceBetween),
								s.NoShrink(true),
							).
							Children(func() {
								npModeButton(icons.Lyrics, "Now Playing Lyrics", func() bool { return mode.Get() == 1 }, func() {
									if mode.Peek() == 1 {
										mode.Set(0)
									} else {
										mode.Set(1)
									}
								})
								npModeButton(icons.Sliders, "Now Playing Equalizer", func() bool { return st.ActiveEqualizer.Get().Active() }, func() {
									st.OpenEqualizerDialog()
								})
								npModeButton(icons.Queue, "Now Playing Queue", func() bool { return mode.Get() == 2 }, func() {
									if mode.Peek() == 2 {
										mode.Set(0)
									} else {
										mode.Set(2)
									}
								})
							})
					})
			})
	})
}

func nowPlayingPlayerView(st *state.Store, mode *ui.Signal[int], artDims ui.Reader[components.ArtworkDims], c *ui.Context) {
	var (
		artSwiping bool
		artStartX  float32
	)
	ui.Column().
		Style(
			s.Width(s.Fill),
			s.Height(s.Fill),
			s.Justify(s.SpaceEvenly),
			s.Gap(14),
			theme.InspectorTabMotion,
		).
		Children(func() {
			// Hero artwork with pause shrink & horizontal swipe to skip.
			ui.Box().
				Style(
					s.Width(s.Fill),
					s.Align(s.Center),
					s.Justify(s.Center),
					ui.Animate(theme.CardTransition),
					s.Dynamic(func() s.Attr {
						if st.Playing.Get() {
							return s.Scale(1.0)
						}
						return s.Scale(0.92)
					}),
				).
				DragAxis(s.Horizontal).
				OnPointer(func(ev ui.PointerEvent) {
					switch ev.Kind {
					case ui.PointerPress:
						if ev.Button != 0 {
							return
						}
						artSwiping = true
						artStartX = ev.Window.X
					case ui.PointerRelease:
						if !artSwiping {
							return
						}
						artSwiping = false
						dx := ev.Window.X - artStartX
						if math.Abs(float64(dx)) >= 64 {
							if dx < 0 {
								if st.Player != nil {
									st.Player.Next()
								}
							} else {
								if st.Player != nil {
									st.Player.Prev()
								}
							}
						}
					case ui.PointerCancel:
						artSwiping = false
					}
				}).
				Children(func() {
					components.LiveArtworkDynamic(st.Art, func() string {
						if tr := st.CurrentTrack.Get(); tr != nil {
							return tr.Thumbnail
						}
						return ""
					}, artDims)
				})

			// Title / Artist + circular Favorite and More discs.
			ui.Column().Style(s.Width(s.Fill), s.Gap(12)).Children(func() {
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(10)).Children(func() {
					ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
						ui.Text(func() string {
							if tr := st.CurrentTrack.Get(); tr != nil {
								return tr.Title
							}
							return "Not Playing"
						}).Style(
							s.FontSize(21),
							s.FontWeight(s.Bold),
							s.TextColor(s.RGBA(255, 255, 255, 0.98)),
							s.SingleLine(true),
						)
						ui.ButtonBase().
							Style(s.Align(s.Start), s.Cursor(s.CursorPointer), s.MaxWidth(s.Fill)).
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
									s.FontSize(15),
									s.FontWeight(s.Medium),
									s.TextColor(s.RGBA(255, 255, 255, 0.72)),
									s.SingleLine(true),
								)
							})
					})

					nowPlayingActionDiscs(st, c)
				})

				// Inline live synced lyric preview pill tapping directly into full synced lyrics.
				previewText := ui.NewMemo(func() string {
					return activeLyricPreview(st.ResolvedLyricsState(), st.PositionSec.Get())
				})
				ui.Show(func() bool { return previewText.Get() != "" }, func() {
					ui.ButtonBase().
						Style(
							s.Width(s.Fill),
							s.Height(38),
							s.Padding(0, 14),
							s.Gap(8),
							s.Align(s.Center),
							s.Cursor(s.CursorPointer),
							theme.RowMotion,
						).
						Material(squircleglass.Surface{
							CornerRadius: 19,
							Fill:         s.RGBA(255, 255, 255, 0.12),
							HoverFill:    s.RGBA(255, 255, 255, 0.18),
							PressedFill:  s.RGBA(255, 255, 255, 0.22),
							Border:       s.Transparent,
							BottomGlow:   0,
						}).
						Label("Open Synced Lyrics").
						OnClick(func() { mode.Set(1) }).
						Children(func() {
							ui.Text(previewText.Get).Style(
								s.FontSize(13.5),
								s.FontWeight(s.Bold),
								s.TextColor(s.RGBA(255, 255, 255, 0.94)),
								s.SingleLine(true),
								s.Grow(1),
								s.MinWidth(0),
							)
							ui.Icon(icons.ChevronRight).Style(
								s.Width(14),
								s.Height(14),
								s.TextColor(s.RGBA(255, 255, 255, 0.65)),
								s.NoShrink(true),
							)
						})
				})

				// Scrubber + elapsed / audio quality badge / remaining.
				ui.Column().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
					components.Meter(st.Progress, components.MeterOptions{
						Label:       "Now Playing Position",
						OnDark:      true,
						Height:      22,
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
								Label:   "Now Playing Audio Quality",
							})
						})
						ui.Text(func() string {
							dur := int(st.DurationSec.Get())
							pos := int(st.PositionSec.Get())
							if dur <= 0 {
								return "0:00"
							}
							return "-" + domain.FormatDuration(max(dur-pos, 0))
						}).Style(s.FontSize(11.5), s.TextColor(s.RGBA(255, 255, 255, 0.62)), s.Width(48), s.TextAlign(s.End), s.NoShrink(true))
					})
				})

				// Large centered Rewind / Play-Pause / Forward transport row.
				ui.Row().
					Style(
						s.Width(s.Fill),
						s.Padding(4, 0),
						s.Align(s.Center),
						s.Justify(s.SpaceEvenly),
					).
					Children(func() {
						ui.ButtonBase().
							Style(s.Width(52), s.Height(52), s.Align(s.Center), s.Justify(s.Center), s.Cursor(s.CursorPointer), theme.PlayerIconMotion).
							Label("Now Playing Previous").
							Disabled(func() bool { return st.CurrentTrack.Get() == nil }).
							OnClick(func() {
								if st.Player != nil {
									st.Player.Prev()
								}
							}).
							Children(func() {
								ui.Icon(icons.Prev).Style(s.Width(28), s.Height(28), s.TextColor(s.RGBA(255, 255, 255, 0.94)))
							})

						ui.ButtonBase().
							Style(s.Width(68), s.Height(68), s.Align(s.Center), s.Justify(s.Center), s.Cursor(s.CursorPointer), theme.PlayerIconMotion).
							Label(func() string {
								if st.Playing.Get() {
									return "Now Playing Pause"
								}
								return "Now Playing Play"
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
										}).Style(s.Width(42), s.Height(42), s.TextColor(s.RGBA(255, 255, 255, 0.98)))
									},
								)
							})

						ui.ButtonBase().
							Style(s.Width(52), s.Height(52), s.Align(s.Center), s.Justify(s.Center), s.Cursor(s.CursorPointer), theme.PlayerIconMotion).
							Label("Now Playing Next").
							Disabled(func() bool { return st.CurrentTrack.Get() == nil }).
							OnClick(func() {
								if st.Player != nil {
									st.Player.Next()
								}
							}).
							Children(func() {
								ui.Icon(icons.Next).Style(s.Width(28), s.Height(28), s.TextColor(s.RGBA(255, 255, 255, 0.94)))
							})
					})
			})
		})
}

func nowPlayingCompactHeader(st *state.Store, mode *ui.Signal[int], c *ui.Context) {
	ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(12), s.Padding(6, 0, 10, 0), s.NoShrink(true)).Children(func() {
		ui.ButtonBase().
			Style(s.Grow(1), s.MinWidth(0), s.Gap(12), s.Align(s.Center), s.Justify(s.Start), s.Cursor(s.CursorPointer)).
			Label("Back to Player").
			OnClick(func() { mode.Set(0) }).
			Children(func() {
				components.LiveArtwork(st.Art, func() string {
					if tr := st.CurrentTrack.Get(); tr != nil {
						return tr.Thumbnail
					}
					return ""
				}, 48, 10)
				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
					ui.Text(func() string {
						if tr := st.CurrentTrack.Get(); tr != nil {
							return tr.Title
						}
						return "Not Playing"
					}).Style(s.FontSize(15), s.FontWeight(s.Bold), s.TextColor(s.RGBA(255, 255, 255, 0.98)), s.SingleLine(true))
					ui.Text(func() string {
						if tr := st.CurrentTrack.Get(); tr != nil {
							return domain.JoinArtists(tr.Artists)
						}
						return ""
					}).Style(s.FontSize(13), s.TextColor(s.RGBA(255, 255, 255, 0.68)), s.SingleLine(true))
				})
			})
		nowPlayingActionDiscs(st, c)
	})
}

func nowPlayingActionDiscs(st *state.Store, c *ui.Context) {
	ui.Row().Style(s.Align(s.Center), s.Gap(8), s.NoShrink(true)).Children(func() {
		ui.ButtonBase().
			Style(
				s.Width(36),
				s.Height(36),
				s.Align(s.Center),
				s.Justify(s.Center),
				s.Cursor(s.CursorPointer),
				theme.IconBtnMotion,
			).
			Material(npActionDiscSurface).
			Label("Now Playing Favorite").
			Disabled(func() bool { return st.CurrentTrack.Get() == nil }).
			OnClick(func() {
				if tr := st.CurrentTrack.Peek(); tr != nil {
					st.ToggleFavorite(*tr)
				}
			}).
			Children(func() {
				ui.Icon(func() *ui.SVG {
					if tr := st.CurrentTrack.Get(); tr != nil && st.IsFavorite(tr.ID) {
						return icons.HeartFill
					}
					return icons.Heart
				}).Style(
					s.Width(17),
					s.Height(17),
					s.Dynamic(func() s.Attr {
						if tr := st.CurrentTrack.Get(); tr != nil && st.IsFavorite(tr.ID) {
							return s.TextColor(s.Hex("#ff5c77"))
						}
						return s.TextColor(s.RGBA(255, 255, 255, 0.94))
					}),
				)
			})

		moreBtn := ui.ButtonBase().
			Style(
				s.Width(36),
				s.Height(36),
				s.Align(s.Center),
				s.Justify(s.Center),
				s.Cursor(s.CursorPointer),
				theme.IconBtnMotion,
			).
			Material(npActionDiscSurface).
			Label("Now Playing More Options").
			Disabled(func() bool { return st.CurrentTrack.Get() == nil }).
			Children(func() {
				ui.Icon(icons.MoreHoriz).Style(s.Width(17), s.Height(17), s.TextColor(s.RGBA(255, 255, 255, 0.94)))
			})
		components.AttachMenuButton(st, moreBtn, mygo.PlacementBottomEnd, 8, func() []components.MenuEntry {
			if tr := st.CurrentTrack.Peek(); tr != nil {
				return components.NowPlayingMenuEntries(st, *tr, c)
			}
			return nil
		})
	})
}

func nowPlayingLyricsView(st *state.Store, mode *ui.Signal[int], c *ui.Context) {
	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), theme.InspectorTabMotion).Children(func() {
		nowPlayingCompactHeader(st, mode, c)
		ui.Box().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(func() {
			amlyrics.View(amlyrics.ViewOptions{
				State:            st.ResolvedLyricsState,
				PositionSec:      st.PositionSec.Get,
				Playing:          st.Playing.Get,
				DurationSec:      st.DurationSec.Get,
				Compact:          false,
				FontSize:         func() float32 { return 26 },
				OnDarkBackdrop:   true,
				BlurEnabled:      st.LyricsBlur.Get,
				ShowTranslations: st.LyricsShowTranslations,
				TopMargin:        12,
				BottomMargin:     24,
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
		// Compact mini-transport underneath lyrics.
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(10), s.Padding(8, 0, 0, 0), s.NoShrink(true)).Children(func() {
			components.Meter(st.Progress, components.MeterOptions{
				Label:       "Lyrics Playback Position",
				OnDark:      true,
				Height:      18,
				TrackHeight: 3,
				KnobSize:    -1,
				Disabled:    func() bool { return st.CurrentTrack.Get() == nil },
				OnChange: func() {
					if st.Player != nil {
						dur := st.DurationSec.Peek()
						if dur > 0 {
							st.Player.Seek(time.Duration(st.Progress.Peek() * dur * float64(time.Second)))
						}
					}
				},
			}).Style(s.Grow(1), s.MinWidth(60))
			ui.ButtonBase().
				Style(s.Width(34), s.Height(34), s.Align(s.Center), s.Justify(s.Center), s.Cursor(s.CursorPointer)).
				Label(func() string {
					if st.Playing.Get() {
						return "Pause"
					}
					return "Play"
				}).
				OnClick(func() {
					if st.Player != nil {
						st.Player.TogglePlayPause()
					}
				}).
				Children(func() {
					ui.Icon(func() *ui.SVG {
						if st.Playing.Get() {
							return icons.Pause
						}
						return icons.Play
					}).Style(s.Width(20), s.Height(20), s.TextColor(s.RGBA(255, 255, 255, 0.96)))
				})
		})
	})
}

func nowPlayingQueueView(st *state.Store, mode *ui.Signal[int], c *ui.Context) {
	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Gap(8), theme.InspectorTabMotion).Children(func() {
		nowPlayingCompactHeader(st, mode, c)

		// BitChord QueuePlaybackControls pill row.
		ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.NoShrink(true)).Children(func() {
			queueModePill(icons.Shuffle, "Queue Shuffle", st.Shuffle.Get, func() {
				if st.Player != nil {
					st.Player.ToggleShuffle()
				}
			})
			queueModePillFn(func() *ui.SVG {
				if st.Repeat.Get() == domain.RepeatOne {
					return icons.RepeatOne
				}
				return icons.Repeat
			}, "Queue Repeat", func() bool { return st.Repeat.Get() != domain.RepeatOff }, func() {
				if st.Player != nil {
					st.Player.CycleRepeat()
				}
			})
			ui.Show(func() bool { return st.QueueIndex.Get()+1 < len(st.Queue.Get()) }, func() {
				ui.ButtonBase().
					Style(
						s.Width(0),
						s.Grow(1),
						s.Height(36),
						s.Align(s.Center),
						s.Justify(s.Center),
						s.Cursor(s.CursorPointer),
					).
					Material(squircleglass.Surface{
						CornerRadius: 18,
						Fill:         s.RGBA(255, 255, 255, 0.14),
						HoverFill:    s.RGBA(255, 255, 255, 0.22),
						PressedFill:  s.RGBA(255, 255, 255, 0.28),
						Border:       s.Transparent,
						BottomGlow:   0,
					}).
					Label("Clear Queue").
					OnClick(func() {
						if st.Player != nil {
							st.Player.ClearUpcoming()
						}
					}).
					Children(func() {
						ui.Icon(icons.Trash).Style(s.Width(17), s.Height(17), s.TextColor(s.RGBA(255, 255, 255, 0.94)))
					})
			})
		})

		ui.Show(
			func() bool { return len(st.Queue.Get()) == 0 },
			func() {
				ui.Column().Style(s.Grow(1), s.Width(s.Fill), s.Align(s.Center), s.Justify(s.Center), s.Gap(10)).Children(func() {
					ui.Icon(icons.Queue).Style(s.Width(28), s.Height(28), s.TextColor(s.RGBA(255, 255, 255, 0.55)))
					ui.Text("Nothing Queued").Style(s.FontSize(16), s.FontWeight(s.Semibold), s.TextColor(s.RGBA(255, 255, 255, 0.92)))
				})
			},
			func() {
				ui.Column().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Gap(6)).Children(func() {
					ui.Text("Playing Next").Style(s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(s.RGBA(255, 255, 255, 0.62)), s.Padding(4, 2, 0, 2))
					components.QueueList(st, components.QueueListOptions{
						OnDarkBackdrop: true,
						BottomPadding:  16,
						HideScrollbars: true,
					})
					ui.Show(st.QueueLoading.Get, func() {
						ui.Row().Style(s.Width(s.Fill), s.Padding(8, 0), s.Gap(8), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
							ui.Spinner().Label("Loading Up Next")
							ui.Text("Adding more Up Next…").Style(s.FontSize(12), s.TextColor(s.RGBA(255, 255, 255, 0.65)))
						})
					})
				})
			},
		)
	})
}

func queueModePill(ic *ui.SVG, label string, active func() bool, onClick func()) {
	queueModePillFn(func() *ui.SVG { return ic }, label, active, onClick)
}

func queueModePillFn(icFn func() *ui.SVG, label string, active func() bool, onClick func()) {
	btn := ui.ButtonBase().
		Style(
			s.Width(0),
			s.Grow(1),
			s.Height(36),
			s.Align(s.Center),
			s.Justify(s.Center),
			s.Cursor(s.CursorPointer),
			ui.Animate(theme.ColorTransition),
		).
		Label(label).
		OnClick(onClick)
	btn.Draw(func(p *ui.Painter, r ui.Rect) {
		bg := s.RGBA(255, 255, 255, 0.14)
		if ui.Untrack(active) {
			bg = s.RGBA(255, 255, 255, 0.80)
		}
		squircleglass.PaintSurface(p, r, squircleglass.Surface{
			CornerRadius: 18,
			Fill:         bg,
			Border:       s.Transparent,
			BottomGlow:   0,
		})
	})
	ui.Effect(func() {
		active()
		btn.Repaint()
	})
	btn.Children(func() {
		ui.Icon(icFn).Style(
			s.Width(18),
			s.Height(18),
			s.Dynamic(func() s.Attr {
				if active() {
					return s.TextColor(s.RGBA(0, 0, 0, 0.90))
				}
				return s.TextColor(s.RGBA(255, 255, 255, 0.94))
			}),
		)
	})
}

func npModeButton(ic *ui.SVG, label string, active func() bool, onClick func()) {
	btn := ui.ButtonBase().
		Style(
			s.Width(44),
			s.Height(44),
			s.Align(s.Center),
			s.Justify(s.Center),
			s.Cursor(s.CursorPointer),
			ui.Animate(theme.IconBtnTransition),
		).
		Label(label).
		OnClick(onClick)
	btn.Draw(func(p *ui.Painter, r ui.Rect) {
		if !ui.Untrack(active) {
			return
		}
		squircleglass.PaintSurface(p, r, squircleglass.Surface{
			CornerRadius: 22,
			Fill:         s.RGBA(255, 255, 255, 0.86),
			Border:       s.Transparent,
			BottomGlow:   0,
		})
	})
	ui.Effect(func() {
		active()
		btn.Repaint()
	})
	btn.Children(func() {
			ui.Icon(ic).Style(
				s.Width(20),
				s.Height(20),
				s.Dynamic(func() s.Attr {
					if active() {
						return s.TextColor(s.RGBA(0, 0, 0, 0.92))
					}
					return s.TextColor(s.RGBA(255, 255, 255, 0.78))
				}),
			)
		})
}
