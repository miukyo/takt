package components

import (
	"fmt"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"takt/internal/domain"
	"takt/internal/state"
	"takt/internal/ui/icons"
	"takt/internal/ui/theme"
	"takt/plugins/squircleglass"
)

// PlaylistTrackContext supplies ordering/removal metadata when a TrackRow sits inside a playlist.
type PlaylistTrackContext struct {
	PlaylistID string
	Index      int
	Total      int
	Editable   bool
}

// TrackRowOptions configures how TrackRow displays leading imagery and click playback.
type TrackRowOptions struct {
	Index     int                   // 0 shows artwork thumbnail; >0 shows track number.
	ShowAlbum bool                  // Appends album name to subtitle when present.
	Playlist  *PlaylistTrackContext // Optional playlist management context for editable playlists.
	OnPlay    func()
}

var (
	trackRowBase = s.Of(
		s.Width(s.Fill),
		s.Height(54),
		s.Padding(0, 10),
		s.Gap(12),
		s.Direction(s.Horizontal),
		s.Align(s.Center),
		s.Cursor(s.CursorPointer),
		theme.RowMotion,
	)
	iconBtnStyle = s.Of(
		s.Width(28),
		s.Height(28),
		s.Align(s.Center),
		s.Justify(s.Center),
		s.NoShrink(true),
		s.Cursor(s.CursorDefault),
	)
	explicitBadgeSurface = squircleglass.Surface{
		CornerRadius: 6,
		Fill:         theme.ExplicitBg,
		Border:       s.Transparent,
		BottomGlow:   0,
	}
	trackRowIconBtnSurface = squircleglass.Surface{
		CornerRadius: 10,
		Fill:         s.Transparent,
		HoverFill:    theme.ControlHover,
		PressedFill:  s.Palette.SurfacePressed,
		Border:       s.Transparent,
		BottomGlow:   0,
	}
)

// TrackRow renders a 54-DIP interactive squircle song or episode row with favorite and context menus.
func TrackRow(st *state.Store, track domain.Track, opts TrackRowOptions) ui.Element {
	c := ui.Current()
	play := opts.OnPlay
	if play == nil {
		play = func() {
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
	if opts.ShowAlbum && track.Album != nil && track.Album.Name != "" {
		if subtitle != "" {
			subtitle += " · " + track.Album.Name
		} else {
			subtitle = track.Album.Name
		}
	}

	row := ui.Row().
		Style(trackRowBase).
		Focusable().
		Role(ui.RoleButton).
		Label(track.Title).
		OnClick(play)
	AttachContextMenu(st, row, func() []MenuEntry {
		return trackRowMenuEntries(st, track, c, false, opts.Playlist)
	})

	row.Draw(func(p *ui.Painter, r ui.Rect) {
		active := ui.Untrack(isActive)
		hovered := theme.PainterHovered(p)
		pressed := p.Pressed()
		if active {
			squircleglass.PaintSurface(p, r, squircleglass.Surface{
				CornerRadius: theme.RadiusControl,
				Fill:         theme.RowActive,
				Border:       s.Transparent,
				BottomGlow:   0,
			})
			return
		}
		if pressed {
			squircleglass.PaintSurface(p, r, squircleglass.Surface{
				CornerRadius: theme.RadiusControl,
				Fill:         s.Palette.SurfacePressed.Alpha(0.72),
				Border:       s.Transparent,
				BottomGlow:   0,
			})
			return
		}
		if hovered {
			squircleglass.PaintSurface(p, r, squircleglass.Surface{
				CornerRadius: theme.RadiusControl,
				Fill:         theme.RowHover,
				Border:       s.Transparent,
				BottomGlow:   0,
			})
		}
	})
	ui.Effect(func() {
		isActive()
		row.Repaint()
	})

	return row.Children(func() {
		// Leading artwork or track index.
		if opts.Index > 0 {
			ui.Box().Style(s.Width(28), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Children(func() {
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
						ui.Text(fmt.Sprintf("%d", opts.Index)).Style(theme.Callout, s.TextAlign(s.Center))
					},
				)
			})
		} else {
			Artwork(st.Art, track.Thumbnail, 40, 11, false)
		}

		// Title, explicit marker, and artist/album metadata.
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
			ui.Row().Style(s.Align(s.Center), s.Gap(6), s.MinWidth(0)).Children(func() {
				ui.Text(track.Title).Style(
					s.FontSize(13.5),
					s.FontWeight(s.Semibold),
					s.SingleLine(true),
					s.MinWidth(0),
					ui.Animate(theme.ColorTransition),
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
					).Material(explicitBadgeSurface).PassThrough(true).Children(func() {
						ui.Text("E").Style(s.FontSize(10), s.FontWeight(s.Bold), s.TextColor(s.Palette.TextMuted))
					})
				}
			})
			if subtitle != "" {
				ui.Text(subtitle).Style(theme.Callout, s.SingleLine(true))
			}
		})

		// Duration label.
		if track.DurationSec > 0 {
			ui.Text(domain.FormatDuration(track.DurationSec)).Style(theme.Caption, s.Width(40), s.TextAlign(s.End), s.NoShrink(true))
		} else {
			ui.Box().Style(s.Width(40), s.NoShrink(true))
		}

		// Favorite toggle (squircle surface material).
		favBtn := ui.ButtonBase().
			Style(
				iconBtnStyle,
				theme.IconBtnMotion,
			).
			Material(trackRowIconBtnSurface).
			Label(func() string {
				if st.IsFavorite(track.ID) {
					return "Remove Favorite " + track.Title
				}
				return "Favorite " + track.Title
			}).
			OnClick(func() { st.ToggleFavorite(track) })
		theme.ApplyTooltip(favBtn, func() string {
			if st.IsFavorite(track.ID) {
				return "Remove from Favorites"
			}
			return "Add to Favorites"
		})
		favBtn.Children(func() {
				ui.Icon(func() *ui.SVG {
					if st.IsFavorite(track.ID) {
						return icons.HeartFill
					}
					return icons.Heart
				}).Style(
					s.Width(14),
					s.Height(14),
					ui.Animate(theme.ColorTransition),
					s.Dynamic(func() s.Attr {
						if st.IsFavorite(track.ID) {
							return s.TextColor(theme.AccentLink)
						}
						return s.TextColor(s.Palette.TextMuted)
					}),
				)
			})

		// Overflow menu button (squircle surface material).
		moreBtn := ui.ButtonBase().
			Style(
				iconBtnStyle,
				theme.IconBtnMotion,
			).
			Material(trackRowIconBtnSurface).
			Label("More Actions").
			Children(func() {
				ui.Icon(icons.MoreHoriz).Style(s.Width(14), s.Height(14), s.TextColor(s.Palette.TextMuted))
			})
		theme.ApplyTooltip(moreBtn, "More Actions")
		AttachMenuButton(st, moreBtn, mygo.PlacementBottomEnd, 6, func() []MenuEntry {
			return trackRowMenuEntries(st, track, c, true, opts.Playlist)
		})
	})
}

func trackRowMenuEntries(st *state.Store, track domain.Track, c *ui.Context, includeCopyLink bool, plCtx *PlaylistTrackContext) []MenuEntry {
	entries := TrackMenuEntries(st, track, c, includeCopyLink)
	if plCtx != nil && plCtx.Editable && track.SetVideoID != "" {
		idx := plCtx.Index
		total := plCtx.Total
		entries = append(entries,
			MenuEntry{Separator: true},
			MenuEntry{
				Label:    "Move Up",
				Disabled: idx <= 0,
				OnClick:  func() { st.MoveTrackInActivePlaylist(idx, -1) },
			},
			MenuEntry{
				Label:    "Move Down",
				Disabled: idx >= total-1,
				OnClick:  func() { st.MoveTrackInActivePlaylist(idx, 1) },
			},
			MenuEntry{
				Label:   "Remove from Playlist",
				Danger:  true,
				OnClick: func() { st.RemoveTrackFromActivePlaylist(idx) },
			},
		)
	}
	return entries
}

// TrackMenuEntries returns the ordered menu entries for a track row or song card.
func TrackMenuEntries(st *state.Store, track domain.Track, c *ui.Context, includeCopyLink bool) []MenuEntry {
	entries := []MenuEntry{
		{
			Label: "Play Now",
			OnClick: func() {
				if st.Player != nil {
					st.Player.PlayTrack(track, true)
				}
			},
		},
		{
			Label: "Play Next",
			OnClick: func() {
				if st.Player != nil {
					st.Player.EnqueueNext(track)
					st.Toast("Playing Next")
				}
			},
		},
		{
			Label: "Add to Queue",
			OnClick: func() {
				if st.Player != nil {
					st.Player.EnqueueEnd(track)
					st.Toast("Added to Queue")
				}
			},
		},
		{
			Label: "Start Radio",
			OnClick: func() {
				if st.Player != nil {
					st.Player.PlayTrack(track, true)
				}
			},
		},
	}
	hasAlbum := track.Album != nil && track.Album.ID != ""
	hasArtist := len(track.Artists) > 0 && track.Artists[0].ID != ""
	if hasAlbum || hasArtist {
		entries = append(entries, MenuEntry{Separator: true})
		if hasAlbum {
			albID, albName := track.Album.ID, track.Album.Name
			entries = append(entries, MenuEntry{
				Label: "Go to Album",
				OnClick: func() {
					st.Navigate(domain.Route{Kind: domain.RouteAlbum, ID: albID, Title: albName})
				},
			})
		}
		if hasArtist {
			artID, artName := track.Artists[0].ID, track.Artists[0].Name
			entries = append(entries, MenuEntry{
				Label: "Go to Artist",
				OnClick: func() {
					st.Navigate(domain.Route{Kind: domain.RouteArtist, ID: artID, Title: artName})
				},
			})
		}
	}
	favLabel := "Add to Favorites"
	if st.IsFavoritePeek(track.ID) {
		favLabel = "Remove from Favorites"
	}
	libLabel := "Add to Library"
	if st.IsSongInLibraryPeek(track.ID) {
		libLabel = "Remove from Library"
	}
	entries = append(entries,
		MenuEntry{Separator: true},
		MenuEntry{
			Label: favLabel,
			OnClick: func() {
				st.ToggleFavorite(track)
			},
		},
		MenuEntry{
			Label: libLabel,
			OnClick: func() {
				st.ToggleSongLibrary(track)
			},
		},
		MenuEntry{
			Label: "Add to Playlist…",
			OnClick: func() {
				st.OpenAddTrackToPlaylistPicker(track)
			},
		},
	)
	if includeCopyLink {
		entries = append(entries,
			MenuEntry{Separator: true},
			MenuEntry{
				Label: "Copy YouTube Music Link",
				OnClick: func() {
					st.CopyTrackLink(track, c)
				},
			},
		)
	}
	return entries
}

// NowPlayingMenuEntries returns the ordered menu entries for the currently playing track.
func NowPlayingMenuEntries(st *state.Store, track domain.Track, c *ui.Context) []MenuEntry {
	entries := []MenuEntry{
		{
			Label: "Start Radio",
			OnClick: func() {
				if st.Player != nil {
					st.Player.PlayTrack(track, true)
				}
			},
		},
		{
			Label: "Add to Queue",
			OnClick: func() {
				if st.Player != nil {
					st.Player.EnqueueEnd(track)
					st.Toast("Added to Queue")
				}
			},
		},
	}
	hasAlbum := track.Album != nil && track.Album.ID != ""
	hasArtist := len(track.Artists) > 0 && track.Artists[0].ID != ""
	if hasAlbum || hasArtist {
		entries = append(entries, MenuEntry{Separator: true})
		if hasAlbum {
			albID, albName := track.Album.ID, track.Album.Name
			entries = append(entries, MenuEntry{
				Label: "Go to Album",
				OnClick: func() {
					st.Navigate(domain.Route{Kind: domain.RouteAlbum, ID: albID, Title: albName})
				},
			})
		}
		if hasArtist {
			artID, artName := track.Artists[0].ID, track.Artists[0].Name
			entries = append(entries, MenuEntry{
				Label: "Go to Artist",
				OnClick: func() {
					st.Navigate(domain.Route{Kind: domain.RouteArtist, ID: artID, Title: artName})
				},
			})
		}
	}
	favLabel := "Add to Favorites"
	if st.IsFavoritePeek(track.ID) {
		favLabel = "Remove from Favorites"
	}
	libLabel := "Add to Library"
	if st.IsSongInLibraryPeek(track.ID) {
		libLabel = "Remove from Library"
	}
	entries = append(entries,
		MenuEntry{Separator: true},
		MenuEntry{
			Label: favLabel,
			OnClick: func() {
				st.ToggleFavorite(track)
			},
		},
		MenuEntry{
			Label: libLabel,
			OnClick: func() {
				st.ToggleSongLibrary(track)
			},
		},
		MenuEntry{
			Label: "Add to Playlist…",
			OnClick: func() {
				st.OpenAddTrackToPlaylistPicker(track)
			},
		},
		MenuEntry{
			Label: "Equalizer…",
			OnClick: func() {
				st.OpenEqualizerDialog()
			},
		},
		MenuEntry{
			Label: "Copy YouTube Music Link",
			OnClick: func() {
				st.CopyTrackLink(track, c)
			},
		},
	)
	return entries
}
