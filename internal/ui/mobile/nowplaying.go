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

const (
	sheetDragStartSlop   = float32(6)
	mobileLyricsFontSize = float32(30)
)

var mobileListFadeMask = ui.Mask{
	Image: ui.LinearGradient{
		Angle: 180,
		Stops: []ui.GradientStop{
			{Color: s.Transparent, At: 0},
			{Color: s.RGB(0, 0, 0), At: 0.07},
			{Color: s.RGB(0, 0, 0), At: 0.93},
			{Color: s.Transparent, At: 1},
		},
	},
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
func NowPlaying(st *state.Store, chrome *sheetChromeState) {
	c := ui.Current()
	safe := c.SafeArea()

	shown := ui.NewSignal(st.FullViewOpen.Peek())
	closing := ui.NewSignal(false)
	dragY := ui.NewSignal[float32](0)
	var closeCancel func()
	ui.OnCleanup(func() {
		if closeCancel != nil {
			closeCancel()
			closeCancel = nil
		}
	})
	ui.Watch(st.FullViewOpen.Get, func(open, _ bool) {
		if open {
			if closeCancel != nil {
				closeCancel()
				closeCancel = nil
			}
			closing.Set(false)
			dragY.Set(0)
			chrome.mode.Set(0)
			shown.Set(true)
			return
		}
		if !shown.Peek() || closing.Peek() {
			return
		}
		closing.Set(true)
		closeCancel = c.After(theme.MobileSheetCloseDuration+20*time.Millisecond, func() {
			closeCancel = nil
			shown.Set(false)
			closing.Set(false)
			dragY.Set(0)
			chrome.mode.Set(0)
		})
	})

	ui.Show(shown.Get, func() {
		mode := chrome.mode // 0=Player, 1=Lyrics, 2=Queue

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
			if st.FullCoverArtwork.Get() {
				return components.ArtworkDims{Size: w}
			}
			art := components.Clamp32(min(w-52, h*0.38), 180, 340)
			return components.ArtworkDims{Size: art, Radius: components.Clamp32(art*0.06, 14, 22)}
		})
		artSpacer := ui.NewMemo(func() float32 {
			bodyTop := max(safe.Get().Top, float32(10)) + theme.MobileTopBarHeight
			if !st.FullCoverArtwork.Get() {
				return artDims.Get().Size
			}
			return max(artDims.Get().Size-bodyTop, 0)
		})

		fade := func() s.Attr {
			return s.Dynamic(func() s.Attr {
				if closing.Get() {
					return s.Of(s.Opacity(0), ui.Animate(theme.MobileSheetCloseTransition))
				}
				height := max(c.Size().Get().Height, float32(480))
				return s.Of(
					s.Opacity(components.Clamp32(1-dragY.Get()/height, 0, 1)),
					ui.Animate(nil),
				)
			})
		}
		rootStyle := s.Dynamic(func() s.Attr {
			if closing.Get() {
				exitY := max(c.Size().Get().Height, float32(480)) + 40
				return s.Of(
					s.Y(exitY),
					ui.Animate(theme.MobileSheetCloseTransition),
				)
			}
			return s.Of(ui.Animate(theme.MobileSheetTransition))
		})
		dragStyle := s.Dynamic(func() s.Attr {
			return s.Of(s.Y(dragY.Get()), ui.Animate(nil))
		})

		var (
			pulling    bool
			pullStartY float32
			artSwiping bool
			artStartX  float32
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
				rootStyle,
			).
			IgnoreInput(closing.Get).
			DragAxis(s.Vertical).
			OnPointer(func(ev ui.PointerEvent) {
				switch ev.Kind {
				case ui.PointerPress:
					if ev.Button != 0 {
						return
					}
					pulling = true
					pullStartY = ev.Window.Y
				case ui.PointerMove:
					if !pulling {
						return
					}
					dy := max(ev.Window.Y-pullStartY, 0)
					if !chrome.dragging.Peek() {
						if dy < sheetDragStartSlop {
							return
						}
						chrome.dragging.Set(true)
					}
					dragY.Set(dy)
				case ui.PointerRelease, ui.PointerCancel:
					if !pulling {
						return
					}
					pulling = false
					dy := dragY.Peek()
					if ev.Kind == ui.PointerRelease && dy > 110 {
						st.CloseFullView()
						return
					}
					chrome.dragging.Set(false)
					dragY.Set(0)
				}
			}).
			Children(func() {
				ui.Box().
					Style(s.Width(s.Fill), s.Height(s.Fill), dragStyle).
					Children(func() {
						// Blurred crossfading album-cover shader backdrop.
						ui.Box().
							Style(
								s.Position(s.Absolute),
								s.Top(0),
								s.Right(0),
								s.Bottom(0),
								s.Left(0),
								fade(),
							).
							Children(func() {
								components.CoverBackdrop(st)
							})

						ui.Show(func() bool { return mode.Get() == 0 }, func() {
							ui.Box().
								Style(
									s.Position(s.Absolute),
									s.Dynamic(func() s.Attr {
										d := artDims.Get()
										top, left := float32(0), float32(0)
										if !st.FullCoverArtwork.Get() {
											sz := c.Size().Get()
											top = max(safe.Get().Top, float32(10)) + theme.MobileTopBarHeight + 32
											left = (sz.Width - d.Size) * 0.5
										}
										return s.Of(s.Top(top), s.Left(left), s.Width(d.Size), s.Height(d.Size))
									}),
									fade(),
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
										if math.Abs(float64(dx)) >= 64 && st.Player != nil {
											if dx < 0 {
												st.Player.Next()
											} else {
												st.Player.Prev()
											}
										}
									case ui.PointerCancel:
										artSwiping = false
									}
								}).
								Children(func() {
									ui.Box().
										Style(
											s.Width(s.Fill),
											s.Height(s.Fill),
											s.Align(s.Center),
											s.Justify(s.Center),
											ui.Animate(theme.CardTransition),
											s.Dynamic(func() s.Attr {
												if st.FullCoverArtwork.Get() || st.Playing.Get() {
													return s.Scale(1)
												}
												return s.Scale(0.92)
											}),
										).
										Children(func() {
											ui.DynamicOn(st.FullCoverArtwork.Get, func(full bool) {
												artwork := components.LiveArtworkDynamic(st.Art, func() string {
													if tr := st.CurrentTrack.Get(); tr != nil {
														return tr.Thumbnail
													}
													return ""
												}, artDims).Label("Now Playing cover artwork")
												if full {
													artwork.Mask(ui.Mask{
														Image: ui.LinearGradient{
															Angle: 180,
															From:  s.RGB(0, 0, 0),
															To:    s.Transparent,
														},
													})
												}
											})
										})
								})
						})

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
									Style(s.Width(s.Fill), s.Padding(4, 0, 8, 0), s.NoShrink(true), fade()).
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
											nowPlayingLyricsView(st, mode, fade, c)
										case 2:
											nowPlayingQueueView(st, mode, fade, c)
										default:
											nowPlayingPlayerView(st, mode, artSpacer, fade, c)
										}
									})
								})

								// Shared bottom mode action row (Lyrics | Audio Output | Queue).
								ui.Row().
									Style(
										s.Width(s.Fill),
										s.Padding(12, 16, 0, 16),
										s.Align(s.Center),
										s.Justify(s.SpaceEvenly),
										s.NoShrink(true),
										fade(),
									).
									Children(func() {
										npModeButton(icons.Lyrics, "Now Playing Lyrics", func() bool { return mode.Get() == 1 }, func() {
											if mode.Peek() == 1 {
												mode.Set(0)
											} else {
												mode.Set(1)
											}
										})
										npModeButton(icons.AudioOutput, "Now Playing Audio Output", st.AudioOutputSheetOpen.Get, st.OpenAudioOutputSheet)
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
	})
}

func nowPlayingPlayerView(st *state.Store, mode *ui.Signal[int], artSpacer *ui.Memo[float32], fade func() s.Attr, c *ui.Context) {
	ui.Column().
		Style(
			s.Width(s.Fill),
			s.Height(s.Fill),
			s.Justify(s.SpaceEvenly),
			s.Gap(14),
			theme.InspectorTabMotion,
		).
		Children(func() {
			ui.Box().Style(s.Width(s.Fill), s.Height(artSpacer))

			// Title / Artist + circular Favorite and More discs.
			ui.Column().Style(s.Width(s.Fill), s.Gap(18), fade()).Children(func() {
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(10)).Children(func() {
					ui.Column().
						Style(
							s.Grow(1),
							s.MinWidth(0),
							s.Gap(2),
						).
						Children(func() {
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
								Style(s.Align(s.Start), s.Justify(s.Start), s.Cursor(s.CursorPointer), s.MaxWidth(s.Fill)).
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

				// Keep the live lyric preview slot mounted to avoid shifting the player layout.
				previewText := ui.NewMemo(func() string {
					return activeLyricPreview(st.ResolvedLyricsState(), st.PositionSec.Get())
				})
				ui.ButtonBase().
					Style(
						s.Width(s.Fill),
						s.Height(s.Auto),
						s.Gap(8),
						s.Align(s.Center),
						s.Justify(s.Start),
						s.Cursor(s.CursorPointer),
						theme.RowMotion,
						fade(),
					).
					Label("Open Synced Lyrics").
					Disabled(func() bool { return previewText.Get() == "" }).
					OnClick(func() { mode.Set(1) }).
					Children(func() {
						ui.Show(func() bool { return previewText.Get() != "" }, func() {
							ui.Icon(icons.MusicNote).Style(
								s.Width(14),
								s.Height(14),
								s.TextColor(s.RGBA(255, 255, 255, 0.48)),
								s.NoShrink(true),
							)
						})
						ui.Text(previewText.Get).Style(
							s.FontSize(13.5),
							s.FontWeight(s.Bold),
							s.TextColor(s.RGBA(255, 255, 255, 0.48)),
							s.SingleLine(true),
							s.MinWidth(0),
						).ContentTransition(ui.ContentTransition{})
						ui.Show(func() bool { return previewText.Get() != "" }, func() {
							ui.Icon(icons.ChevronRight).Style(
								s.Width(14),
								s.Height(14),
								s.TextColor(s.RGBA(255, 255, 255, 0.48)),
								s.NoShrink(true),
							).ContentTransition(ui.ContentTransition{})
						})
					})

				// Scrubber + elapsed / audio quality badge / remaining.
				ui.Column().Style(s.Width(s.Fill), s.Gap(4), fade()).Children(func() {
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
						fade(),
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

func nowPlayingCompactHeader(st *state.Store, mode *ui.Signal[int], fade func() s.Attr, c *ui.Context) {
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
				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1), fade()).Children(func() {
					ui.Text(func() string {
						if tr := st.CurrentTrack.Get(); tr != nil {
							return tr.Title
						}
						return "Not Playing"
					}).Style(
						s.FontSize(15),
						s.FontWeight(s.Bold),
						s.TextColor(s.RGBA(255, 255, 255, 0.98)),
						s.SingleLine(true),
					)
					ui.Text(func() string {
						if tr := st.CurrentTrack.Get(); tr != nil {
							return domain.JoinArtists(tr.Artists)
						}
						return ""
					}).Style(
						s.FontSize(13),
						s.TextColor(s.RGBA(255, 255, 255, 0.68)),
						s.SingleLine(true),
					)
				})
			})
		nowPlayingActionDiscs(st, c, fade())
	})
}

func nowPlayingActionDiscs(st *state.Store, c *ui.Context, extra ...s.Attr) {
	style := []s.Attr{s.Align(s.Center), s.Gap(8), s.NoShrink(true)}
	style = append(style, extra...)
	ui.Row().Style(style...).Children(func() {
		ui.ButtonBase().
			Style(
				s.Width(36),
				s.Height(36),
				s.Align(s.Center),
				s.Justify(s.Center),
				s.Cursor(s.CursorPointer),
				theme.IconBtnMotion,
			).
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

func nowPlayingLyricsView(st *state.Store, mode *ui.Signal[int], fade func() s.Attr, c *ui.Context) {
	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), theme.InspectorTabMotion).Children(func() {
		nowPlayingCompactHeader(st, mode, fade, c)
		ui.Box().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), fade()).Children(func() {
			ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill)).Mask(mobileListFadeMask).Children(func() {
				amlyrics.View(amlyrics.ViewOptions{
					State:              st.ResolvedLyricsState,
					PositionSec:        st.PositionSec.Get,
					Playing:            st.Playing.Get,
					DurationSec:        st.DurationSec.Get,
					Compact:            false,
					FontSize:           func() float32 { return mobileLyricsFontSize },
					OnDarkBackdrop:     true,
					BlurEnabled:        st.LyricsBlur.Get,
					ShowTranslations:   st.LyricsShowTranslations,
					DisplayMode:        st.LyricsDisplayMode,
					OnCycleDisplayMode: st.CycleLyricsDisplayMode,
					Translating:        st.LyricsTranslating.Get,
					TopMargin:          36,
					BottomMargin:       44,
					SidePadding:        0.1,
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
		// Compact mini-transport underneath lyrics.
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(10), s.Padding(8, 0, 0, 0), s.NoShrink(true), fade()).Children(func() {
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

func nowPlayingQueueView(st *state.Store, mode *ui.Signal[int], fade func() s.Attr, c *ui.Context) {
	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Gap(8), theme.InspectorTabMotion).Children(func() {
		nowPlayingCompactHeader(st, mode, fade, c)

		// BitChord QueuePlaybackControls pill row.
		ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.NoShrink(true), fade()).Children(func() {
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
				ui.Column().Style(s.Grow(1), s.Width(s.Fill), s.Align(s.Center), s.Justify(s.Center), s.Gap(10), fade()).Children(func() {
					ui.Icon(icons.Queue).Style(s.Width(28), s.Height(28), s.TextColor(s.RGBA(255, 255, 255, 0.55)))
					ui.Text("Nothing Queued").Style(s.FontSize(16), s.FontWeight(s.Semibold), s.TextColor(s.RGBA(255, 255, 255, 0.92)))
				})
			},
			func() {
				ui.Column().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Gap(2), fade()).Children(func() {
					ui.Text("Playing Next").Style(s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(s.RGBA(255, 255, 255, 0.62)), s.Padding(4, 2, 0, 2))
					components.QueueList(st, components.QueueListOptions{
						OnDarkBackdrop: true,
						TopPadding:     18,
						BottomPadding:  36,
						HideScrollbars: true,
					}).Mask(mobileListFadeMask)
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
	btn.Children(func() {
		ui.Icon(icFn).Style(
			s.Width(18),
			s.Height(18),
			s.Dynamic(func() s.Attr {
				if active() {
					return s.TextColor(s.RGBA(255, 255, 255, 0.98))
				}
				return s.TextColor(s.RGBA(255, 255, 255, 0.64))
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
	btn.Children(func() {
		ui.Icon(ic).Style(
			s.Width(20),
			s.Height(20),
			s.Dynamic(func() s.Attr {
				if active() {
					return s.TextColor(s.RGBA(255, 255, 255, 0.98))
				}
				return s.TextColor(s.RGBA(255, 255, 255, 0.78))
			}),
		)
	})
}
