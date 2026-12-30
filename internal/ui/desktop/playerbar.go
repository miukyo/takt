package desktop

import (
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/glass"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"takt/internal/domain"
	"takt/internal/state"
	"takt/internal/ui/components"
	"takt/internal/ui/icons"
	"takt/internal/ui/theme"
	"takt/plugins/squircleglass"
)

var playerDockGlass = squircleglass.Glass{
	CornerRadius:  theme.RadiusBar,
	BlurRadius:    18,
	BottomGlow:    0.85,
	BorderOpacity: 1.0,
}

const (
	playerBarCollapseWidth           = 820
	playerDetailsFadeDuration        = 180 * time.Millisecond
	playerControlsCollapseDuration   = 260 * time.Millisecond
	playerLeftControlsWidth          = 172
	playerRightWideWidth             = 266
	playerRightCompactCollapsedWidth = 92
	playerRightCompactExpandedWidth  = 298
)

type playerBarTransitionPhase uint8

const (
	playerPhaseIdle playerBarTransitionPhase = iota
	playerPhaseFadeDetails
	playerPhaseCollapseDetails
	playerPhaseCollapseControls
)

var playerDetailsTransition = &ui.Transition{
	Animation: ui.Animation{Duration: playerDetailsFadeDuration, Ease: ui.EaseInOut},
	Opacity:   true,
}

func playerTrackID(st *state.Store) string {
	if tr := st.CurrentTrack.Get(); tr != nil {
		return tr.ID
	}
	return ""
}

func playerSharedElement(kind theme.SharedElementKind, st *state.Store) s.Attr {
	return theme.SharedElement(kind, playerTrackID(st))
}

func playerSharedGraphic(kind theme.SharedElementKind, st *state.Store) s.Attr {
	return theme.SharedGraphicElement(kind, playerTrackID(st))
}

// PlayerBar renders the floating bottom squircle glass transport and now-playing dock.
func PlayerBar(st *state.Store) ui.Element {
	c := ui.Current()
	overlayH := theme.PlayerBarHeight + theme.PlayerBarBottomMargin + 22

	windowSize := c.Size()
	rightExpanded := ui.NewSignal(false)
	detailsHidden := ui.NewSignal(false)
	detailsCollapsed := ui.NewSignal(false)
	phase := playerPhaseIdle
	var phaseCancel func()
	cancelPhase := func() {
		if phaseCancel != nil {
			phaseCancel()
			phaseCancel = nil
		}
	}
	compact := ui.NewMemo(func() bool {
		return windowSize.Get().Width < playerBarCollapseWidth
	})
	controlsCollapsed := ui.NewMemo(func() bool {
		return compact.Get() && !rightExpanded.Get()
	})
	dockContentWidth := ui.NewMemo(func() float32 {
		w := min(windowSize.Get().Width-32, float32(1080))
		return max(w-36, 0)
	})
	centerDetailsWidth := ui.NewMemo(func() float32 {
		if compact.Get() {
			return min(max(dockContentWidth.Get()-playerLeftControlsWidth-playerRightCompactCollapsedWidth-28, 0), float32(360))
		}
		return min(max(dockContentWidth.Get()-2*playerRightWideWidth-28, 0), float32(360))
	})
	centerSideBias := ui.NewMemo(func() float32 {
		if compact.Get() {
			return 0
		}
		return playerRightWideWidth - playerLeftControlsWidth
	})
	ui.Watch(
		func() bool { return windowSize.Get().Width >= playerBarCollapseWidth },
		func(wide, _ bool) {
			if wide {
				cancelPhase()
				phase = playerPhaseIdle
				rightExpanded.Set(false)
				detailsHidden.Set(false)
				detailsCollapsed.Set(false)
			}
		},
	)
	toggleRightControls := func() {
		startCollapseControls := func() {
			cancelPhase()
			rightExpanded.Set(false)
			phase = playerPhaseCollapseControls
			phaseCancel = c.After(playerControlsCollapseDuration, func() {
				phaseCancel = nil
				phase = playerPhaseIdle
				detailsHidden.Set(false)
				detailsCollapsed.Set(false)
			})
		}
		startExpandControls := func() {
			cancelPhase()
			detailsHidden.Set(true)
			phase = playerPhaseFadeDetails
			phaseCancel = c.After(playerDetailsFadeDuration, func() {
				phaseCancel = nil
				detailsCollapsed.Set(true)
				phase = playerPhaseCollapseDetails
				phaseCancel = c.After(playerDetailsFadeDuration, func() {
					phaseCancel = nil
					phase = playerPhaseIdle
					rightExpanded.Set(true)
				})
			})
		}
		switch phase {
		case playerPhaseIdle:
			if rightExpanded.Peek() {
				startCollapseControls()
			} else {
				startExpandControls()
			}
		case playerPhaseCollapseControls:
			cancelPhase()
			phase = playerPhaseIdle
			rightExpanded.Set(true)
		}
	}

	return ui.Box().
		Style(
			s.Position(s.Absolute),
			s.Bottom(0),
			s.Left(0),
			s.Right(0),
			s.Dynamic(func() s.Attr {
				return s.Height(float32(overlayH) + c.SafeArea().Get().Bottom)
			}),
		).
		PassThrough(true).
		Children(func() {
			// Soft bottom scroll edge fade under the floating dock.
			ui.Box().
				Style(
					s.Position(s.Absolute),
					s.Bottom(0),
					s.Left(0),
					s.Right(0),
					s.Dynamic(func() s.Attr {
						return s.Height(float32(overlayH-2) + c.SafeArea().Get().Bottom)
					}),
				).
				Material(glass.ScrollEdge{Bottom: true}).
				PassThrough(true)

			// Centered floating dock container.
			ui.Row().
				Style(
					s.Position(s.Absolute),
					s.Dynamic(func() s.Attr {
						return s.Bottom(theme.PlayerBarBottomMargin + c.SafeArea().Get().Bottom)
					}),
					s.Left(16),
					s.Right(16),
					s.Justify(s.Center),
					s.Align(s.Center),
				).
				PassThrough(true).
				Children(func() {
					ui.Row().
						Style(
							s.Width(s.Fill),
							s.MaxWidth(1080),
							s.Height(theme.PlayerBarHeight),
							s.Padding(0, 18),
							s.Gap(14),
							s.Align(s.Center),
							s.Justify(s.Start),
							s.Cursor(s.CursorDefault),
						).
						Material(playerDockGlass).
						Children(func() {
							// Leading transport controls cluster.
							ui.Row().
								Style(
									s.Width(playerLeftControlsWidth),
									s.NoShrink(true),
									s.Gap(2),
									s.Align(s.Center),
									s.Justify(s.Start),
								).
								Children(func() {
									playerIconButton(playerIconBtnOptions{
										Size:     28,
										IconSize: 15,
										Icon:     icons.Shuffle,
										Label:    "Shuffle",
										ActiveFn: func() bool { return st.Shuffle.Get() },
										OnClick: func() {
											if st.Player != nil {
												st.Player.ToggleShuffle()
											}
										},
									})

									playerIconButton(playerIconBtnOptions{
										Size:       30,
										IconSize:   16,
										Icon:       icons.Prev,
										Label:      "Previous Track",
										DisabledFn: func() bool { return st.CurrentTrack.Get() == nil },
										OnClick: func() {
											if st.Player != nil {
												st.Player.Prev()
											}
										},
									})

									// Prominent frameless Play/Pause button.
									ui.ButtonBase().
										Style(
											s.Width(48),
											s.Height(48),
											s.Cursor(s.CursorDefault),
											theme.PlayerIconMotion,
										).
										Label(func() string {
											if st.Playing.Get() {
												return "Pause"
											}
											return "Play"
										}).
										Tooltip(func() string {
											if st.Playing.Get() {
												return "Pause (Space)"
											}
											return "Play (Space)"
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
													}).Style(s.Width(32), s.Height(32), s.TextColor(s.Palette.Text))
												},
											)
										})

									playerIconButton(playerIconBtnOptions{
										Size:       30,
										IconSize:   16,
										Icon:       icons.Next,
										Label:      "Next Track",
										DisabledFn: func() bool { return st.CurrentTrack.Get() == nil },
										OnClick: func() {
											if st.Player != nil {
												st.Player.Next()
											}
										},
									})

									playerIconButton(playerIconBtnOptions{
										Size:     28,
										IconSize: 15,
										IconFn: func() *ui.SVG {
											if st.Repeat.Get() == domain.RepeatOne {
												return icons.RepeatOne
											}
											return icons.Repeat
										},
										LabelFn: func() string {
											switch st.Repeat.Get() {
											case domain.RepeatOne:
												return "Repeat One"
											case domain.RepeatAll:
												return "Repeat All"
											default:
												return "Repeat Off"
											}
										},
										ActiveFn: func() bool { return st.Repeat.Get() != domain.RepeatOff },
										OnClick: func() {
											if st.Player != nil {
												st.Player.CycleRepeat()
											}
										},
									})
								})

							// Center artwork + song detail with playback progress meter directly underneath both.
							ui.Row().
								Style(
									s.Basis(0),
									s.Grow(1),
									s.MinWidth(0),
									s.Align(s.Center),
									s.Justify(s.Center),
								).
								Children(func() {
									ui.Column().
										Style(
											s.Shrink(0),
											s.Gap(3),
											s.Justify(s.Center),
											ui.Animate(playerDetailsTransition),
											s.Dynamic(func() s.Attr {
												opacity := float32(1)
												if detailsHidden.Get() {
													opacity = 0
												}
												return s.Of(
													s.Width(centerDetailsWidth.Get()),
													s.MarginLeft(centerSideBias.Get()),
													s.Collapse(detailsCollapsed.Get()),
													s.Opacity(opacity),
												)
											}),
										).
										IgnoreInput(func() bool { return detailsHidden.Get() }).
										AccessHidden(func() bool { return detailsHidden.Get() }).
										Children(func() {
											ui.Row().Style(s.Width(s.Fill), s.Gap(10), s.Align(s.Center), s.Justify(s.Start)).Children(func() {
												ui.ButtonBase().
													Style(
														s.Width(42),
														s.Height(42),
														s.NoShrink(true),
														s.Cursor(s.CursorPointer),
														theme.PlayerIconMotion,
													).
													Label("Open Full View").
													Tooltip("Open Full View (Ctrl+Shift+F)").
													OnClick(func() { st.OpenFullView(0) }).
													Children(func() {
														artwork := components.LiveArtwork(st.Art, func() string {
															if tr := st.CurrentTrack.Get(); tr != nil {
																return tr.Thumbnail
															}
															return ""
														}, 42, 10)
														artwork.Style(s.Dynamic(func() s.Attr {
															return playerSharedGraphic(theme.SharedArtwork, st)
														}))
													})

												ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
													ui.Text(func() string {
														if tr := st.CurrentTrack.Get(); tr != nil {
															return tr.Title
														}
														return "Not Playing"
													}).Style(
														s.FontSize(13),
														s.FontWeight(s.Semibold),
														s.TextColor(s.Palette.Text),
														s.SingleLine(true),
														s.MinWidth(0),
														s.Dynamic(func() s.Attr { return playerSharedElement(theme.SharedTitle, st) }),
													).ContentTransition(theme.SharedTextMorph)

													ui.Text(func() string {
														if errMsg := st.PlayerErr.Get(); errMsg != "" {
															return errMsg
														}
														if tr := st.CurrentTrack.Get(); tr != nil {
															return domain.JoinArtists(tr.Artists)
														}
														return ""
													}).Style(
														s.FontSize(11.5),
														s.SingleLine(true),
														s.MinWidth(0),
														ui.Animate(theme.ColorTransition),
														s.Dynamic(func() s.Attr {
															if st.PlayerErr.Get() != "" {
																return s.TextColor(s.Palette.Danger)
															}
															return s.TextColor(s.Palette.TextMuted)
														}),
														s.Dynamic(func() s.Attr { return playerSharedElement(theme.SharedArtist, st) }),
													).ContentTransition(theme.SharedTextMorph)
												})

												ui.Row().Style(s.Align(s.Center), s.Gap(4), s.NoShrink(true)).Children(func() {
													components.AudioQualityBadge(st, components.AudioQualityBadgeOptions{
														Compact: true,
														OnDark:  false,
														Label:   "Audio Quality",
													})

													moreBtn := ui.ButtonBase().
														Style(
															s.Width(28),
															s.Height(28),
															s.NoShrink(true),
															s.Cursor(s.CursorDefault),
															s.Disabled(s.Opacity(0.38)),
															theme.PlayerIconMotion,
														).
														Label("More Options").
														Tooltip("More Options").
														Disabled(func() bool { return st.CurrentTrack.Get() == nil }).
														Children(func() {
															ui.Icon(icons.MoreHoriz).Style(s.Width(15), s.Height(15), s.TextColor(s.Palette.Text))
														})
													components.AttachMenuButton(st, moreBtn, mygo.PlacementTopEnd, 8, func() []components.MenuEntry {
														if tr := st.CurrentTrack.Peek(); tr != nil {
															return components.NowPlayingMenuEntries(st, *tr, c)
														}
														return nil
													})
												})
											})

											ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center), s.MarginTop(-6), s.MarginBottom(-8)).Children(func() {
												// ui.Text(func() string {
												// 	return domain.FormatDuration(int(st.PositionSec.Get()))
												// }).Style(s.FontSize(10.5), s.TextColor(s.Palette.TextMuted), s.Width(34), s.TextAlign(s.End), s.NoShrink(true))

												components.Meter(st.Progress, components.MeterOptions{
													Label:       "Playback Position",
													Accent:      false,
													TrackHeight: 2,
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
												}).Style(s.Grow(1), s.MinWidth(80))

												// ui.Text(func() string {
												// 	return domain.FormatDuration(int(st.DurationSec.Get()))
												// }).Style(s.FontSize(10.5), s.TextColor(s.Palette.TextMuted), s.Width(34), s.NoShrink(true))
											})
										})
								})

							// Trailing utility toggles and custom squircle volume meter.
							ui.Row().
								Style(
									s.NoShrink(true),
									s.Gap(4),
									s.Align(s.Center),
									s.Justify(s.End),
									s.Overflow(s.Clip),
									s.Dynamic(func() s.Attr {
										if compact.Get() {
											return s.MinWidth(playerRightCompactCollapsedWidth)
										}
										if rightExpanded.Get() {
											return s.MinWidth(playerRightCompactExpandedWidth)
										}
										return s.MinWidth(playerRightWideWidth)
									}),
								).
								Children(func() {
									// Favorite and Full View stay available while other utilities collapse.
									playerIconButton(playerIconBtnOptions{
										Size:     28,
										IconSize: 15,
										IconFn: func() *ui.SVG {
											if tr := st.CurrentTrack.Get(); tr != nil && st.IsFavorite(tr.ID) {
												return icons.HeartFill
											}
											return icons.Heart
										},
										LabelFn: func() string {
											tr := st.CurrentTrack.Get()
											if tr != nil && st.IsFavorite(tr.ID) {
												return "Remove from Favorites"
											}
											return "Add to Favorites"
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

									ui.Row().
										Style(
											s.Gap(4),
											s.Align(s.Center),
											ui.Animate(theme.SidebarCollapseTransition),
											s.Dynamic(func() s.Attr {
												return s.Collapse(controlsCollapsed.Get())
											}),
										).
										IgnoreInput(func() bool { return controlsCollapsed.Get() }).
										AccessHidden(func() bool { return controlsCollapsed.Get() }).
										Children(func() {
											playerIconButton(playerIconBtnOptions{
												Size:     28,
												IconSize: 15,
												Icon:     icons.Sliders,
												Label:    "Equalizer",
												ActiveFn: func() bool {
													return st.ActiveEqualizer.Get().Active()
												},
												OnClick: st.OpenEqualizerDialog,
											})

											playerIconButton(playerIconBtnOptions{
												Size:     28,
												IconSize: 15,
												Icon:     icons.Lyrics,
												Label:    "Lyrics",
												ActiveFn: func() bool {
													return st.InspectorOpen.Get() && st.InspectorTab.Get() == 1
												},
												OnClick: func() { st.ToggleInspectorTab(1) },
											})

											playerIconButton(playerIconBtnOptions{
												Size:     28,
												IconSize: 15,
												Icon:     icons.Queue,
												Label:    "Up Next",
												ActiveFn: func() bool {
													return st.InspectorOpen.Get() && st.InspectorTab.Get() == 0
												},
												OnClick: func() { st.ToggleInspectorTab(0) },
											})

											playerIconButton(playerIconBtnOptions{
												Size:     28,
												IconSize: 16,
												IconFn: func() *ui.SVG {
													if st.Muted.Get() || st.Volume.Get() == 0 {
														return icons.VolumeMute
													}
													return icons.Volume
												},
												LabelFn: func() string {
													if st.Muted.Get() || st.Volume.Get() == 0 {
														return "Unmute"
													}
													return "Mute"
												},
												OnClick: func() {
													if st.Player != nil {
														st.Player.ToggleMute()
													}
												},
											})

											components.Meter(st.Volume, components.MeterOptions{
												Label:       "Volume",
												Accent:      false,
												Height:      18,
												TrackHeight: 5,
												KnobSize:    -1,
												OnChange: func() {
													if st.Player != nil {
														st.Player.SetVolume(st.Volume.Peek())
													}
												},
											}).Style(s.Width(74), s.MinWidth(56))
										})

									ui.Show(compact, func() {
										playerIconButton(playerIconBtnOptions{
											Size:     28,
											IconSize: 15,
											IconFn: func() *ui.SVG {
												if rightExpanded.Get() {
													return icons.ChevronRight
												}
												return icons.ChevronLeft
											},
											LabelFn: func() string {
												if rightExpanded.Get() {
													return "Collapse Controls"
												}
												return "Expand Controls"
											},
											ActiveFn: rightExpanded.Get,
											OnClick:  toggleRightControls,
										})
									})

									playerIconButton(playerIconBtnOptions{
										Size:     28,
										IconSize: 15,
										Icon:     icons.Expand,
										Label:    "Full View",
										ActiveFn: st.FullViewOpen.Get,
										OnClick:  st.ToggleFullView,
									})
								})
						})
				})
		})
}

type playerIconBtnOptions struct {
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

func playerIconButton(opts playerIconBtnOptions) ui.Element {
	size := opts.Size
	if size <= 0 {
		size = 28
	}
	iconSize := opts.IconSize
	if iconSize <= 0 {
		iconSize = 15
	}
	btn := ui.ButtonBase().
		Style(
			s.Width(size),
			s.Height(size),
			s.Cursor(s.CursorDefault),
			s.Disabled(s.Opacity(0.38)),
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
			iconEl.Style(s.Width(iconSize), s.Height(iconSize), ui.Animate(theme.ColorTransition), s.Dynamic(func() s.Attr {
				if opts.ActiveFn() {
					return s.TextColor(theme.AccentLink)
				}
				return s.TextColor(s.Palette.Text)
			}))
		} else {
			iconEl.Style(s.Width(iconSize), s.Height(iconSize), s.TextColor(s.Palette.Text))
		}
	})
}
