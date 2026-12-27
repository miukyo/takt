package mobile

import (
	"fmt"
	"hash/fnv"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"takt/internal/domain"
	"takt/internal/state"
	"takt/internal/ui/assets"
	"takt/internal/ui/components"
	"takt/internal/ui/icons"
	"takt/internal/ui/theme"
	"takt/plugins/squircleglass"
)

// Home renders BitChord's mobile Home screen (and generic pushed Browse screens)
// with wordmark header, pill mood chips, 4-row horizontal track pagers, and card shelves.
func Home(st *state.Store, route domain.Route, bottomInset ui.Reader[float32]) {
	c := ui.Current()
	safe := c.SafeArea()

	theme.ApplyScrollbars(ui.ScrollView().
		Style(s.Width(s.Fill), s.Height(s.Fill), theme.ViewMotion)).
		Children(func() {
			ui.Column().
				Style(
					s.Width(s.Fill),
					s.Gap(22),
					s.Dynamic(func() s.Attr {
						return s.Padding(mobileTopInset(safe), 0, mobileBottomPadding(bottomInset), 0)
					}),
				).
				Children(func() {
					// Wordmark on Home; large display title on pushed Browse screens.
					ui.Row().Style(s.Align(s.Center), s.Padding(0, theme.MobilePageGutter)).Children(func() {
						if route.Kind == domain.RouteHome {
							ui.Dynamic(func() {
								logoBytes := assets.SidebarLogoPNG
								if !c.Theme().Dark {
									logoBytes = assets.SidebarLogoBlackPNG
								}
								logo, _ := ui.DecodeBitmap(logoBytes)
								ui.Image(logo).Fit(ui.Contain).Style(s.Width(86), s.Height(30))
							})
						} else {
							ui.Text(func() string {
								if t := st.BrowseData.Get().Title; t != "" {
									return t
								}
								if route.Title != "" {
									return route.Title
								}
								return "Browse"
							}).Style(theme.MobileDisplayTitle, s.SingleLine(true), s.Grow(1), s.MinWidth(0))
						}
					})

					ui.Show(
						func() bool { return st.BrowseErr.Get() != "" && !st.BrowseLoading.Get() },
						func() {
							ui.Box().Style(s.Padding(0, theme.MobilePageGutter)).Children(func() {
								components.ErrorBanner(st.BrowseErr, st.RefreshCurrent)
							})
						},
					)

					ui.Show(
						st.BrowseLoading.Get,
						func() {
							ui.Box().Style(s.Padding(0, theme.MobilePageGutter)).Children(func() {
								components.LoadingView("Loading from YouTube Music…")
							})
						},
						func() {
							ui.Column().Style(s.Gap(24), s.Width(s.Fill), theme.ContentFadeMotion).Children(func() {
								ui.Show(func() bool { return len(st.BrowseData.Get().Chips) > 0 }, func() {
									theme.ApplyScrollbars(ui.Row().
										Style(s.Overflow(s.ScrollX), s.Gap(8), s.Padding(0, theme.MobilePageGutter), s.Width(s.Fill))).
										Children(func() {
											ui.For(
												func() []domain.BrowseLink { return st.BrowseData.Get().Chips },
												func(ch domain.BrowseLink) string { return ch.Title + "|" + ch.Params },
												func(ch domain.BrowseLink) {
													mobilePillChip(
														ch.Title,
														func() bool { return st.BrowseData.Get().ActiveChip == ch.Params && ch.Params != "" },
														func() { st.SelectHomeChip(ch) },
													)
												},
											)
										})
								})

								ui.Show(
									func() bool { return len(st.BrowseData.Get().Sections) == 0 && st.BrowseErr.Get() == "" },
									func() {
										ui.Box().Style(s.Padding(0, theme.MobilePageGutter)).Children(func() {
											components.EmptyState(icons.Home, "Nothing to Show", "Try refreshing or searching for an artist or song.", "Refresh", st.RefreshCurrent)
										})
									},
									func() {
										ui.Column().Style(s.Gap(26), s.Width(s.Fill)).Children(func() {
											ui.For(
												func() []domain.Section { return st.BrowseData.Get().Sections },
												func(sec domain.Section) string {
													first := ""
													if len(sec.Items) > 0 {
														first = sec.Items[0].ID
													}
													return fmt.Sprintf("%s|%s|%d", sec.Title, first, len(sec.Items))
												},
												func(sec domain.Section) {
													mobileSection(st, sec)
												},
											)
										})
									},
								)

								ui.Show(st.BrowseLoadingMore.Get, func() {
									ui.Box().Style(s.Padding(0, theme.MobilePageGutter)).Children(func() {
										components.LoadingView("Loading more…")
									})
								})

								ui.Show(func() bool { return st.BrowseHasMore.Get() && !st.BrowseLoadingMore.Get() }, func() {
									ui.Row().Style(s.Justify(s.Center), s.Padding(6, 0)).Children(func() {
										components.SecondaryButton("Load More", nil, st.LoadMoreBrowse)
									})
								})
							})
						},
					)
				})
		})
}

var (
	mobileTrackRowSurface = squircleglass.Surface{
		CornerRadius: 12,
		Fill:         s.Transparent,
		PressedFill:  s.Palette.SurfacePressed.Alpha(0.65),
		Border:       s.Transparent,
		BottomGlow:   0,
	}
	mobileExplicitBadgeSurface = squircleglass.Surface{
		CornerRadius: 5,
		Fill:         theme.ExplicitBg,
		Border:       s.Transparent,
		BottomGlow:   0,
	}
	mobileMoreBtnSurface = squircleglass.Surface{
		CornerRadius: 17,
		Fill:         s.Transparent,
		HoverFill:    theme.ControlHover,
		PressedFill:  s.Palette.SurfacePressed,
		Border:       s.Transparent,
		BottomGlow:   0,
	}
	mobilePillInactiveFill = s.LightDark(s.RGBA(0, 0, 0, 0.07), s.RGBA(255, 255, 255, 0.11))
)

func mobilePillChip(label string, active func() bool, onClick func()) {
	btn := ui.ButtonBase().
		Style(
			s.Height(34),
			s.Padding(0, 16),
			s.Align(s.Center),
			s.Justify(s.Center),
			s.NoShrink(true),
			s.Cursor(s.CursorPointer),
			ui.Animate(theme.ColorTransition),
		).
		Label(label).
		OnClick(onClick)
	btn.Draw(func(p *ui.Painter, r ui.Rect) {
		fill := mobilePillInactiveFill
		if active != nil && ui.Untrack(active) {
			fill = s.Palette.Text
		}
		squircleglass.PaintSurface(p, r, squircleglass.Surface{
			CornerRadius: 17,
			Fill:         fill,
			Border:       s.Transparent,
			BottomGlow:   0,
		})
	})
	if active != nil {
		ui.Effect(func() {
			active()
			btn.Repaint()
		})
	}
	btn.Children(func() {
		ui.Text(label).Style(
			s.FontSize(13),
			s.FontWeight(s.Semibold),
			s.NoWrap(true),
			s.Dynamic(func() s.Attr {
				if active != nil && active() {
					return s.TextColor(s.Palette.Background)
				}
				return s.TextColor(s.Palette.Text)
			}),
		)
	})
}

func mobileSection(st *state.Store, sec domain.Section) {
	allLinks := len(sec.Items) > 0
	var trackItems []domain.ShelfItem
	var otherItems []domain.ShelfItem
	for _, it := range sec.Items {
		if it.Kind != domain.KindBrowseLink {
			allLinks = false
		}
		if it.Kind == domain.KindSong || it.Kind == domain.KindEpisode {
			trackItems = append(trackItems, it)
		} else {
			otherItems = append(otherItems, it)
		}
	}

	ui.Column().Style(s.Gap(10), s.Width(s.Fill)).Children(func() {
		if sec.Title != "" || sec.More != nil {
			ui.Row().Style(s.Align(s.Center), s.Gap(10), s.Padding(0, theme.MobilePageGutter)).Children(func() {
				if sec.Title != "" {
					ui.Text(sec.Title).Style(theme.MobileSectionTitle, s.SingleLine(true), s.Grow(1), s.MinWidth(0))
				} else {
					ui.Spacer()
				}
				if sec.More != nil {
					more := *sec.More
					ui.ButtonBase().
						Style(s.Height(28), s.Padding(0, 8), s.Cursor(s.CursorPointer)).
						Material(squircleglass.Surface{
							CornerRadius: 14,
							Fill:         s.Transparent,
							HoverFill:    theme.ControlHover,
							PressedFill:  s.Palette.SurfacePressed,
							Border:       s.Transparent,
							BottomGlow:   0,
						}).
						Label("See All " + sec.Title).
						OnClick(func() {
							st.Navigate(domain.Route{
								Kind:   domain.RouteBrowse,
								ID:     more.ID,
								Params: more.Params,
								Title:  sec.Title,
							})
						}).
						Children(func() {
							ui.Text("See All").Style(s.FontSize(13), s.FontWeight(s.Semibold), s.TextColor(theme.AccentLink))
						})
				}
			})
		}

		switch {
		case allLinks:
			mobileMoodGrid(st, sec.Items)
		case len(trackItems) > 0 && len(otherItems) == 0:
			mobileTrackColumnPager(st, shelfItemsToTracks(trackItems))
		case len(trackItems) > 0 && len(otherItems) > 0:
			ui.Column().Style(s.Gap(12), s.Width(s.Fill)).Children(func() {
				mobileCardShelf(st, otherItems)
				mobileTrackColumnPager(st, shelfItemsToTracks(trackItems))
			})
		default:
			mobileCardShelf(st, sec.Items)
		}
	})
}

func shelfItemsToTracks(items []domain.ShelfItem) []domain.Track {
	tracks := make([]domain.Track, 0, len(items))
	for _, it := range items {
		if it.Track != nil {
			tracks = append(tracks, *it.Track)
		} else {
			tracks = append(tracks, domain.Track{
				ID:          it.ID,
				Title:       it.Title,
				Artists:     it.Artists,
				Album:       it.Album,
				Thumbnail:   it.Thumbnail,
				DurationSec: it.DurationSec,
				Explicit:    it.Explicit,
				IsEpisode:   it.Kind == domain.KindEpisode,
			})
		}
	}
	return tracks
}

func mobileCardShelf(st *state.Store, items []domain.ShelfItem) {
	theme.ApplyScrollbars(ui.Row().
		Style(s.Overflow(s.ScrollX), s.Gap(12), s.Padding(2, theme.MobilePageGutter, 6, theme.MobilePageGutter), s.Width(s.Fill))).
		Children(func() {
			ui.For(items, func(it domain.ShelfItem) string { return string(it.Kind) + "|" + it.ID + "|" + it.Title }, func(it domain.ShelfItem) {
				mobileCard(st, it, 152)
			})
		})
}

func mobileCard(st *state.Store, item domain.ShelfItem, size float32) {
	c := ui.Current()
	circular := item.Kind == domain.KindArtist
	card := ui.Column().
		Style(
			s.Width(size),
			s.Gap(7),
			s.NoShrink(true),
			s.Cursor(s.CursorPointer),
			theme.CardMotion,
		).
		Focusable().
		Role(ui.RoleButton).
		Label(item.Title).
		OnClick(func() { st.OpenShelfItem(item) })

	if item.Kind == domain.KindSong || item.Kind == domain.KindEpisode || item.Kind == domain.KindAlbum || item.Kind == domain.KindPlaylist {
		components.AttachContextMenu(st, card, func() []components.MenuEntry {
			return components.ShelfMenuEntries(st, item, c)
		})
	}

	card.Children(func() {
		components.Artwork(st.Art, item.Thumbnail, size, 12, circular)
		ui.Column().Style(s.Gap(1), s.MinWidth(0), s.Width(size)).Children(func() {
			titleStyle := s.Of(s.FontSize(13.5), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text), s.SingleLine(true))
			if circular {
				titleStyle = s.Of(titleStyle, s.TextAlign(s.Center))
			}
			ui.Text(item.Title).Style(titleStyle)
			if item.Subtitle != "" {
				subStyle := s.Of(s.FontSize(12), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
				if circular {
					subStyle = s.Of(subStyle, s.TextAlign(s.Center))
				}
				ui.Text(item.Subtitle).Style(subStyle)
			}
		})
	})
}

// mobileTrackColumnPager renders BitChord's 4-tracks-per-column horizontal scroll pager.
func mobileTrackColumnPager(st *state.Store, tracks []domain.Track) {
	c := ui.Current()
	if len(tracks) <= 4 {
		ui.Column().Style(s.Width(s.Fill), s.Padding(0, theme.MobilePageGutter), s.Gap(2)).Children(func() {
			for i, tr := range tracks {
				idx := i
				mobileTrackRow(st, tr, 0, func() {
					if st.Player != nil {
						st.Player.PlayTracks(tracks, idx, false)
					}
				})
			}
		})
		return
	}

	theme.ApplyScrollbars(ui.Row().
		Style(s.Overflow(s.ScrollX), s.Gap(12), s.Padding(0, theme.MobilePageGutter), s.Width(s.Fill))).
		Children(func() {
			for start := 0; start < len(tracks); start += 4 {
				end := min(start+4, len(tracks))
				colStart := start
				chunk := tracks[start:end]
				ui.Column().
					Style(
						s.NoShrink(true),
						s.Gap(2),
						s.Dynamic(func() s.Attr {
							w := c.Size().Get().Width
							if w <= 0 {
								w = 390
							}
							return s.Width(min(max(w-56, 260), 332))
						}),
					).
					Children(func() {
						for j, tr := range chunk {
							idx := colStart + j
							mobileTrackRow(st, tr, 0, func() {
								if st.Player != nil {
									st.Player.PlayTracks(tracks, idx, false)
								}
							})
						}
					})
			}
		})
}

// mobileTrackRow renders a touch-friendly track row (artwork or track index, title/artist, overflow menu).
func mobileTrackRow(st *state.Store, track domain.Track, index int, onPlay func()) {
	c := ui.Current()
	if onPlay == nil {
		onPlay = func() {
			if st.Player != nil {
				st.Player.PlayTrack(track, true)
			}
		}
	}
	isActive := func() bool {
		cur := st.CurrentTrack.Get()
		return cur != nil && cur.ID == track.ID
	}
	subtitle := domain.JoinArtists(track.Artists)
	if track.Album != nil && track.Album.Name != "" && index == 0 {
		if subtitle != "" {
			subtitle += " · " + track.Album.Name
		} else {
			subtitle = track.Album.Name
		}
	}

	row := ui.Row().
		Style(
			s.Width(s.Fill),
			s.Height(58),
			s.Gap(12),
			s.Align(s.Center),
			s.Padding(0, 4),
			s.Cursor(s.CursorPointer),
			theme.RowMotion,
		).
		Material(mobileTrackRowSurface).
		Focusable().
		Role(ui.RoleButton).
		Label(track.Title).
		OnClick(onPlay)

	components.AttachContextMenu(st, row, func() []components.MenuEntry {
		return components.TrackMenuEntries(st, track, c, false)
	})

	row.Children(func() {
		if index > 0 {
			ui.Box().Style(s.Width(26), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Children(func() {
				ui.Show(
					isActive,
					func() {
						ui.Icon(func() *ui.SVG {
							if st.Playing.Get() {
								return icons.Pause
							}
							return icons.Play
						}).Style(s.Width(13), s.Height(13), s.TextColor(theme.AccentLink))
					},
					func() {
						ui.Text(fmt.Sprintf("%d", index)).Style(s.FontSize(14), s.FontWeight(s.Medium), s.TextColor(s.Palette.TextMuted))
					},
				)
			})
		} else {
			components.Artwork(st.Art, track.Thumbnail, 46, 8, false)
		}

		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
			ui.Row().Style(s.Align(s.Center), s.Gap(5), s.MinWidth(0)).Children(func() {
				ui.Text(track.Title).Style(
					s.FontSize(14.5),
					s.FontWeight(s.Semibold),
					s.SingleLine(true),
					s.MinWidth(0),
					s.Dynamic(func() s.Attr {
						if isActive() {
							return s.TextColor(theme.AccentLink)
						}
						return s.TextColor(s.Palette.Text)
					}),
				)
				if track.Explicit {
					ui.Box().Style(
						s.Padding(0, 4),
						s.Height(15),
						s.Align(s.Center),
						s.Justify(s.Center),
						s.NoShrink(true),
					).Material(mobileExplicitBadgeSurface).PassThrough(true).Children(func() {
						ui.Text("E").Style(s.FontSize(9.5), s.FontWeight(s.Bold), s.TextColor(s.Palette.TextMuted))
					})
				}
			})
			if subtitle != "" {
				ui.Text(subtitle).Style(s.FontSize(12.5), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
			}
		})

		moreBtn := ui.ButtonBase().
			Style(
				s.Width(34),
				s.Height(34),
				s.Align(s.Center),
				s.Justify(s.Center),
				s.NoShrink(true),
				s.Cursor(s.CursorPointer),
			).
			Material(mobileMoreBtnSurface).
			Label("More " + track.Title).
			Children(func() {
				ui.Icon(icons.MoreHoriz).Style(s.Width(17), s.Height(17), s.TextColor(s.Palette.TextMuted))
			})
		components.AttachMenuButton(st, moreBtn, mygo.PlacementBottomEnd, 6, func() []components.MenuEntry {
			return components.TrackMenuEntries(st, track, c, true)
		})
	})
}

var fallbackMoodColors = []s.Color{
	s.Hex("#B85D4A"),
	s.Hex("#AC6B82"),
	s.Hex("#8B7BAE"),
	s.Hex("#7182B8"),
	s.Hex("#B88B52"),
	s.Hex("#5B78A0"),
	s.Hex("#6898B8"),
	s.Hex("#73A47E"),
}

func moodBaseColor(item domain.ShelfItem) s.Color {
	if item.HasColor {
		return theme.ColorFromInt64(item.Color)
	}
	h := fnv.New32a()
	_, _ = h.Write([]byte(item.Title))
	return fallbackMoodColors[h.Sum32()%uint32(len(fallbackMoodColors))]
}

// mobileMoodGrid renders BitChord's 2-column vibrant tinted mood/genre card grid.
func mobileMoodGrid(st *state.Store, items []domain.ShelfItem) {
	ui.Column().Style(s.Width(s.Fill), s.Padding(0, theme.MobilePageGutter), s.Gap(10)).Children(func() {
		for i := 0; i < len(items); i += 2 {
			left := items[i]
			var right *domain.ShelfItem
			if i+1 < len(items) {
				it := items[i+1]
				right = &it
			}
			ui.Row().Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
				mobileMoodCard(st, left)
				if right != nil {
					mobileMoodCard(st, *right)
				} else {
					ui.Box().Style(s.Width(0), s.Grow(1))
				}
			})
		}
	})
}

func mobileMoodCard(st *state.Store, item domain.ShelfItem) {
	base := moodBaseColor(item)
	stripe := base.Mix(s.RGB(0, 0, 0), 0.08)
	body := base.Mix(s.RGB(0, 0, 0), 0.42)

	ui.ButtonBase().
		Style(
			s.Width(0),
			s.Grow(1),
			s.Height(86),
			s.Cursor(s.CursorPointer),
			theme.TileMotion,
		).
		Material(squircleglass.Surface{
			CornerRadius: 16,
			Fill:         body,
			StripeFrac:   0.26,
			StripeFill:   stripe,
			Border:       s.Transparent,
			BottomGlow:   0,
		}).
		Label(item.Title).
		OnClick(func() { st.OpenShelfItem(item) }).
		Children(func() {
			ui.Box().
				Style(
					s.Width(s.Fill),
					s.Height(s.Fill),
					s.Padding(12, 14),
					s.Align(s.Start),
					s.Justify(s.Start),
				).
				Children(func() {
					ui.Text(item.Title).Style(
						s.FontSize(15),
						s.FontWeight(s.Bold),
						s.TextColor(s.RGBA(255, 255, 255, 0.96)),
						s.MaxLines(2),
					)
				})
		})
}

func mobileSurfaceCard(body func()) {
	ui.Column().
		Style(
			s.Width(s.Fill),
			s.Padding(14, 16),
			s.Gap(12),
		).
		Material(squircleglass.Surface{
			CornerRadius: 18,
			Fill:         s.Palette.Surface,
			Border:       s.Transparent,
			BottomGlow:   0,
		}).
		Children(body)
}

func mobileHairline() {
	ui.Box().Style(
		s.Width(s.Fill),
		s.Height(1),
		s.Background(s.LightDark(s.RGBA(0, 0, 0, 0.06), s.RGBA(255, 255, 255, 0.07))),
	)
}
