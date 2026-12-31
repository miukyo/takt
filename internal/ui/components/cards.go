package components

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"takt/internal/domain"
	"takt/internal/state"
	"takt/internal/ui/theme"
	"takt/plugins/squircleglass"
)

var (
	shelfCardStyle = s.Of(
		s.Width(176),
		s.Padding(6),
		s.Gap(8),
		s.NoShrink(true),
		s.Cursor(s.CursorPointer),
		theme.CardMotion,
	)
	moodTileStyle = s.Of(
		s.MinWidth(168),
		s.Height(48),
		s.Padding(0, 14),
		s.Gap(10),
		s.Direction(s.Horizontal),
		s.Align(s.Center),
		s.Cursor(s.CursorPointer),
		theme.TileMotion,
	)
)

// ShelfCard renders a borderless, backgroundless album, artist, playlist, song, or podcast tile.
func ShelfCard(st *state.Store, item domain.ShelfItem) ui.Element {
	c := ui.Current()
	circular := item.Kind == domain.KindArtist
	card := ui.Column().
		Style(shelfCardStyle).
		Focusable().
		Role(ui.RoleButton).
		Label(item.Title).
		OnClick(func() { st.OpenShelfItem(item) })

	if item.Kind == domain.KindSong || item.Kind == domain.KindEpisode || item.Kind == domain.KindAlbum || item.Kind == domain.KindPlaylist {
		AttachContextMenu(st, card, func() []MenuEntry {
			return ShelfMenuEntries(st, item, c)
		})
	}

	return card.Children(func() {
		Artwork(st.Art, item.Thumbnail, 164, 20, circular)
		ui.Column().Style(s.Gap(2), s.MinWidth(0), s.Width(164)).Children(func() {
			titleStyle := theme.CardTitle
			if circular {
				titleStyle = s.Of(theme.CardTitle, s.TextAlign(s.Center))
			}
			ui.Text(item.Title).Style(titleStyle, s.SingleLine(true))
			if item.Subtitle != "" {
				subStyle := theme.Callout
				if circular {
					subStyle = s.Of(theme.Callout, s.TextAlign(s.Center))
				}
				ui.Text(item.Subtitle).Style(subStyle, s.SingleLine(true))
			}
		})
	})
}

// MoodTile renders a compact squircle mood or genre link with a leading color bar.
func MoodTile(st *state.Store, item domain.ShelfItem) ui.Element {
	accent := s.Palette.Accent
	if item.HasColor {
		accent = theme.ColorFromInt64(item.Color)
	}
	return ui.Row().
		Style(moodTileStyle).
		Material(squircleglass.Surface{
			CornerRadius: 16,
			Fill:         s.Palette.Surface,
			HoverFill:    s.Palette.SurfaceHover,
			PressedFill:  s.Palette.SurfacePressed,
			Border:       s.Transparent,
			BottomGlow:   0,
		}).
		Focusable().
		Role(ui.RoleButton).
		Label(item.Title).
		OnClick(func() { st.OpenShelfItem(item) }).
		Children(func() {
			ui.Box().
				Style(s.Width(4), s.Height(24), s.NoShrink(true)).
				Material(squircleglass.Surface{
					CornerRadius: 2,
					Fill:         accent,
					Border:       s.Transparent,
					BottomGlow:   0,
				}).
				PassThrough(true)
			ui.Text(item.Title).Style(theme.CardTitle, s.SingleLine(true), s.Grow(1), s.MinWidth(0))
		})
}

// HorizontalShelf renders a titled section as a mood tile wrap grid, track list, or horizontal card shelf.
// Songs and episodes always render as vertical track lists, including mixed sections and large sets.
// Clicking a song plays only that track and fills the queue via Up Next.
func HorizontalShelf(st *state.Store, sec domain.Section) ui.Element {
	return renderShelf(st, sec, false, false)
}

// HorizontalShelfWithQueue renders a titled section like HorizontalShelf, except clicking a song
// queues the section's track list starting at the selected row (e.g. for Artist song shelves).
func HorizontalShelfWithQueue(st *state.Store, sec domain.Section) ui.Element {
	return renderShelf(st, sec, false, true)
}

// WrapShelf renders a titled section as a mood tile wrap grid, track list, or flex-wrap card grid.
// Songs and episodes always render as vertical track lists, including mixed sections and large sets.
func WrapShelf(st *state.Store, sec domain.Section) ui.Element {
	return renderShelf(st, sec, true, false)
}

func renderShelf(st *state.Store, sec domain.Section, wrap, queueTracks bool) ui.Element {
	allLinks, trackItems, otherItems := ClassifySectionItems(sec.Items)
	renderCards := func(items []domain.ShelfItem) {
		var row ui.Element
		if wrap {
			row = ui.Row().Style(
				s.Wrap(true),
				s.Align(s.Start),
				s.Gap(10),
				s.Padding(6, theme.ContentInsetX, 12, theme.ContentInsetX),
				s.Width(s.Fill),
			)
		} else {
			row = theme.ApplyScrollbars(ui.Row().
				Style(s.Overflow(s.ScrollX), s.Align(s.Start), s.Gap(10), s.Padding(6, theme.ContentInsetX, 12, theme.ContentInsetX), s.Width(s.Fill)).
				ScrollbarInsets(s.Pad(0, theme.ContentInsetX)))
		}
		row.Children(func() {
			ui.For(items, func(it domain.ShelfItem) string { return string(it.Kind) + "|" + it.ID + "|" + it.Title }, func(it domain.ShelfItem) {
				ShelfCard(st, it)
			})
		})
	}

	return ui.Column().Style(s.Gap(10), s.Width(s.Fill)).Children(func() {
		if sec.Title != "" || sec.More != nil {
			ui.Row().Style(s.Align(s.Center), s.Gap(12), s.Margin(0, theme.ContentInsetX)).Children(func() {
				if sec.Title != "" {
					ui.Text(sec.Title).Style(theme.SectionTitle, s.SingleLine(true), s.Grow(1), s.MinWidth(0))
				} else {
					ui.Spacer()
				}
				if sec.More != nil {
					more := *sec.More
					ui.ButtonBase().
						Style(
							s.Height(28),
							s.Padding(0, 12),
							s.Cursor(s.CursorPointer),
							theme.ButtonMotion,
						).
						Material(squircleglass.Surface{
							CornerRadius: theme.RadiusSmall,
							Fill:         s.Transparent,
							HoverFill:    theme.ControlHover,
							PressedFill:  s.Palette.SurfacePressed,
							Border:       s.Transparent,
							BottomGlow:   0,
						}).
						Label("See All " + sec.Title).
						OnClick(func() {
							st.Navigate(domain.Route{
								Kind:        domain.RouteBrowse,
								ID:          more.ID,
								Params:      more.Params,
								Title:       sec.Title,
								QueueTracks: queueTracks,
							})
						}).
						Children(func() {
							ui.Text("See All").Style(s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(theme.AccentLink))
						})
				}
			})
		}

		switch {
		case allLinks:
			ui.Row().Style(s.Wrap(true), s.Gap(10), s.Margin(0, theme.ContentInsetX)).Children(func() {
				ui.For(sec.Items, func(it domain.ShelfItem) string { return it.ID + "|" + it.BrowseParams }, func(it domain.ShelfItem) {
					MoodTile(st, it)
				})
			})
		case len(trackItems) > 0 && len(otherItems) == 0:
			renderTrackList(st, trackItems, queueTracks)
		case len(trackItems) > 0 && len(otherItems) > 0:
			ui.Column().Style(s.Gap(12), s.Width(s.Fill)).Children(func() {
				renderCards(otherItems)
				renderTrackList(st, trackItems, queueTracks)
			})
		default:
			renderCards(sec.Items)
		}
	})
}

func renderTrackList(st *state.Store, items []domain.ShelfItem, queueTracks bool) {
	ui.Column().Style(s.Gap(2), s.Margin(0, theme.ContentInsetX)).Children(func() {
		tracks := ShelfItemsToTracks(items)
		for i, tr := range tracks {
			idx := i
			track := tr
			var onPlay func()
			if queueTracks {
				onPlay = func() {
					if st.Player != nil {
						st.Player.PlayTracks(tracks, idx, false)
					}
				}
			} else {
				onPlay = func() {
					if st.Player != nil {
						st.Player.PlayUpNext(track)
					}
				}
			}
			TrackRow(st, track, TrackRowOptions{
				ShowAlbum: true,
				OnPlay:    onPlay,
			})
		}
	})
}

// ShelfMenuEntries returns the ordered context menu entries for a song, episode, album, or playlist card.
func ShelfMenuEntries(st *state.Store, item domain.ShelfItem, c *ui.Context) []MenuEntry {
	switch item.Kind {
	case domain.KindSong, domain.KindEpisode:
		return TrackMenuEntries(st, item.ToTrack(), c, false)
	case domain.KindAlbum:
		inLib := st.IsAlbumInLibraryPeek(item.ID, item.PlaylistID)
		label := "Add to Library"
		if inLib {
			label = "Remove from Library"
		}
		return []MenuEntry{
			{
				Label:   "Open",
				OnClick: func() { st.OpenShelfItem(item) },
			},
			{
				Label: label,
				OnClick: func() {
					st.ToggleAlbumLibrary(domain.LibraryAlbum{
						ID:         item.ID,
						PlaylistID: item.PlaylistID,
						Title:      item.Title,
						Subtitle:   item.Subtitle,
						Thumbnail:  item.Thumbnail,
						Artists:    item.Artists,
						Explicit:   item.Explicit,
					})
				},
			},
		}
	case domain.KindArtist:
		subbed := st.IsArtistSubscribedPeek(item.ID)
		label := "Subscribe"
		if subbed {
			label = "Unsubscribe"
		}
		return []MenuEntry{
			{
				Label:   "Open",
				OnClick: func() { st.OpenShelfItem(item) },
			},
			{
				Label: label,
				OnClick: func() {
					st.ToggleArtistSubscription(domain.LibraryArtist{
						ID:        item.ID,
						Name:      item.Title,
						Subtitle:  item.Subtitle,
						Thumbnail: item.Thumbnail,
					})
				},
			},
		}
	case domain.KindPlaylist:
		plID := domain.NormalizePlaylistID(item.PlaylistID)
		if plID == "" {
			plID = domain.NormalizePlaylistID(item.ID)
		}
		summary := domain.PlaylistSummary{
			ID:         item.ID,
			PlaylistID: plID,
			Title:      item.Title,
			Subtitle:   item.Subtitle,
			Thumbnail:  item.Thumbnail,
			IsSystem:   domain.IsSystemPlaylistID(plID),
		}
		entries := []MenuEntry{
			{
				Label:   "Open",
				OnClick: func() { st.OpenShelfItem(item) },
			},
		}
		if !summary.IsSystem {
			libLabel := "Add to Library"
			if st.IsPlaylistInLibraryPeek(plID) {
				libLabel = "Remove from Library"
			}
			entries = append(entries,
				MenuEntry{
					Label:   libLabel,
					OnClick: func() { st.TogglePlaylistLibrary(summary) },
				},
				MenuEntry{
					Label:   "Add to Playlist…",
					OnClick: func() { st.OpenAddPlaylistToPlaylistPicker(plID, item.Title) },
				},
			)
		}
		return entries
	}
	return nil
}
