package desktop

import (
	"fmt"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"takt/internal/domain"
	"takt/internal/state"
	"takt/internal/ui/components"
	"takt/internal/ui/icons"
	"takt/internal/ui/theme"
)

// Detail renders Album, Artist, Playlist, or Podcast detail pages.
func Detail(st *state.Store, route domain.Route) {
	c := ui.Current()
	ui.ScrollView().
		Style(
			s.Width(s.Fill),
			s.Height(s.Fill),
			theme.ViewMotion,
		).
		Children(func() {
			ui.Column().Style(s.Dynamic(func() s.Attr {
				return s.Margin(contentTopPad(c), 0, contentBottomPad(c), 0)
			}), s.Gap(24)).Children(func() {
				ui.Show(
					func() bool { return st.DetailErr.Get() != "" && !st.DetailLoading.Get() },
					func() {
						ui.Box().Style(s.Margin(0, theme.ContentInsetX)).Children(func() {
							components.ErrorBanner(st.DetailErr, func() { st.RefreshCurrent() })
						})
					},
				)

				ui.Show(
					st.DetailLoading.Get,
					func() {
						ui.Box().Style(s.Margin(0, theme.ContentInsetX)).Children(func() {
							components.LoadingView("Loading…")
						})
					},
					func() {
						ui.Column().Style(s.Gap(24), s.Width(s.Fill), theme.ContentFadeMotion).Children(func() {
							ui.Dynamic(func() {
								switch route.Kind {
								case domain.RouteAlbum:
									if alb := st.AlbumData.Get(); alb != nil {
										renderAlbum(st, alb)
									}
								case domain.RouteArtist:
									if art := st.ArtistData.Get(); art != nil {
										renderArtist(st, art)
									}
								case domain.RoutePlaylist:
									if pl := st.PlaylistData.Get(); pl != nil {
										renderPlaylist(st, pl)
									}
								case domain.RoutePodcast:
									if pod := st.PodcastData.Get(); pod != nil {
										renderPodcast(st, pod)
									}
								}
							})
						})
					},
				)
			})
		})
}

func renderAlbum(st *state.Store, alb *domain.AlbumDetail) {
	eyebrow := "ALBUM"
	if alb.Type != "" {
		eyebrow = strings.ToUpper(alb.Type)
	}
	var metaParts []string
	if by := domain.JoinArtists(alb.Artists); by != "" {
		metaParts = append(metaParts, by)
	}
	if alb.Year > 0 {
		metaParts = append(metaParts, fmt.Sprintf("%d", alb.Year))
	}
	if len(alb.Tracks) > 0 {
		metaParts = append(metaParts, fmt.Sprintf("%d songs", len(alb.Tracks)))
	}
	meta := strings.Join(metaParts, " · ")

	libAlb := domain.LibraryAlbum{
		ID:         alb.ID,
		PlaylistID: alb.PlaylistID,
		Title:      alb.Title,
		Subtitle:   meta,
		Thumbnail:  alb.Thumbnail,
		Artists:    alb.Artists,
		Explicit:   alb.Explicit,
	}

	heroHeader(st, eyebrow, alb.Title, meta, alb.Description, alb.Thumbnail, false, func() {
		components.PrimaryButton("Play", icons.Play, func() {
			if st.Player != nil {
				st.Player.PlayTracks(alb.Tracks, 0, false)
			}
		}).Disabled(len(alb.Tracks) == 0)
		components.SecondaryButton("Shuffle", icons.Shuffle, func() {
			if st.Player != nil {
				st.Player.PlayTracks(alb.Tracks, 0, true)
			}
		}).Disabled(len(alb.Tracks) == 0)
		components.SecondaryButton(func() string {
			if st.IsAlbumInLibrary(alb.ID, alb.PlaylistID) {
				return "In Library"
			}
			return "Add to Library"
		}, icons.Bookmark, func() {
			st.ToggleAlbumLibrary(libAlb)
		})
	})

	if len(alb.Tracks) > 0 {
		ui.Column().Style(s.Gap(2), s.Margin(0, theme.ContentInsetX)).Children(func() {
			for i, tr := range alb.Tracks {
				idx := i
				components.TrackRow(st, tr, components.TrackRowOptions{
					Index: i + 1,
					OnPlay: func() {
						if st.Player != nil {
							st.Player.PlayTracks(alb.Tracks, idx, false)
						}
					},
				})
			}
		})
	}
	renderRelated(st, alb.Related)
}

func renderArtist(st *state.Store, art *domain.ArtistDetail) {
	libArt := domain.LibraryArtist{
		ID:        art.ID,
		Name:      art.Name,
		Subtitle:  art.Subscribers,
		Thumbnail: art.Thumbnail,
	}

	heroHeader(st, "ARTIST", art.Name, art.Subscribers, art.Description, art.Thumbnail, true, func() {
		ui.Show(func() bool { return st.IsArtistSubscribed(art.ID) }, func() {
			components.SecondaryButton("Subscribed", icons.UserCheck, func() {
				st.ToggleArtistSubscription(libArt)
			})
		})
		ui.Show(func() bool { return !st.IsArtistSubscribed(art.ID) }, func() {
			components.SecondaryButton("Subscribe", icons.UserPlus, func() {
				st.ToggleArtistSubscription(libArt)
			})
		})
	})
	renderArtistSections(st, art.Sections)
}

func renderPlaylist(st *state.Store, pl *domain.PlaylistDetail) {
	var metaParts []string
	if pl.Author != "" {
		metaParts = append(metaParts, pl.Author)
	}
	if pl.CountText != "" {
		metaParts = append(metaParts, pl.CountText)
	} else if len(pl.Tracks) > 0 {
		metaParts = append(metaParts, fmt.Sprintf("%d songs", len(pl.Tracks)))
	}
	meta := strings.Join(metaParts, " · ")

	id := domain.NormalizePlaylistID(pl.PlaylistID)
	if id == "" {
		id = domain.NormalizePlaylistID(pl.ID)
	}
	isSystem := domain.IsSystemPlaylistID(id)
	summary := domain.PlaylistSummary{
		ID:         pl.ID,
		PlaylistID: id,
		Title:      pl.Title,
		Subtitle:   meta,
		Author:     pl.Author,
		Thumbnail:  pl.Thumbnail,
		Editable:   pl.Editable,
		IsSystem:   isSystem,
	}

	heroHeader(st, "PLAYLIST", pl.Title, meta, pl.Description, pl.Thumbnail, false, func() {
		components.PrimaryButton("Play", icons.Play, func() {
			if st.Player != nil {
				st.Player.PlayTracks(pl.Tracks, 0, false)
			}
		}).Disabled(len(pl.Tracks) == 0)
		components.SecondaryButton("Shuffle", icons.Shuffle, func() {
			if st.Player != nil {
				st.Player.PlayTracks(pl.Tracks, 0, true)
			}
		}).Disabled(len(pl.Tracks) == 0)
		if pl.Editable {
			components.SecondaryButton("Edit", icons.Pencil, func() {
				st.OpenEditPlaylistDialog(pl, false)
			})
			components.SecondaryButton("Delete", icons.Trash, func() {
				st.OpenEditPlaylistDialog(pl, true)
			})
		} else if !isSystem {
			components.SecondaryButton(func() string {
				if st.IsPlaylistInLibrary(id) {
					return "In Library"
				}
				return "Add to Library"
			}, icons.Bookmark, func() {
				st.TogglePlaylistLibrary(summary)
			})
			components.SecondaryButton("Add to Playlist", icons.ListPlus, func() {
				st.OpenAddPlaylistToPlaylistPicker(id, pl.Title)
			})
		}
	})

	if len(pl.Tracks) > 0 {
		ui.Column().Style(s.Gap(2), s.Margin(0, theme.ContentInsetX)).Children(func() {
			for i, tr := range pl.Tracks {
				idx := i
				components.TrackRow(st, tr, components.TrackRowOptions{
					ShowAlbum: true,
					Playlist: &components.PlaylistTrackContext{
						PlaylistID: id,
						Index:      idx,
						Total:      len(pl.Tracks),
						Editable:   pl.Editable,
					},
					OnPlay: func() {
						if st.Player != nil {
							st.Player.PlayTracks(pl.Tracks, idx, false)
						}
					},
				})
			}
		})
	} else {
		ui.Box().Style(s.Margin(0, theme.ContentInsetX)).Children(func() {
			components.EmptyState(icons.MusicNote, "Empty Playlist", "No playable tracks were found.", "", nil)
		})
	}
	renderRelated(st, pl.Related)
}

func renderPodcast(st *state.Store, pod *domain.PodcastDetail) {
	heroHeader(st, "PODCAST", pod.Title, pod.Author, pod.Description, pod.Thumbnail, false, func() {
		components.PrimaryButton("Play Latest", icons.Play, func() {
			if st.Player != nil {
				st.Player.PlayTracks(pod.Episodes, 0, false)
			}
		}).Disabled(len(pod.Episodes) == 0)
	})

	if len(pod.Episodes) > 0 {
		ui.Column().Style(s.Gap(2), s.Margin(0, theme.ContentInsetX)).Children(func() {
			for i, ep := range pod.Episodes {
				idx := i
				components.TrackRow(st, ep, components.TrackRowOptions{
					OnPlay: func() {
						if st.Player != nil {
							st.Player.PlayTracks(pod.Episodes, idx, false)
						}
					},
				})
			}
		})
	}
}

func heroHeader(
	st *state.Store,
	eyebrow, title, meta, desc, thumb string,
	circular bool,
	actions func(),
) {
	ui.Row().
		Style(
			s.Margin(0, theme.ContentInsetX),
			s.Gap(22),
			s.Align(s.Center),
		).
		Children(func() {
			components.Artwork(st.Art, thumb, 176, 24, circular)
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(8)).Children(func() {
				ui.Text(eyebrow).Style(theme.Eyebrow)
				ui.Text(title).Style(theme.LargeTitle, s.MaxLines(2))
				if meta != "" {
					ui.Text(meta).Style(s.FontSize(13), s.FontWeight(s.Medium), s.TextColor(s.Palette.TextMuted), s.MaxLines(2))
				}
				if desc != "" {
					ui.Text(desc).Style(theme.Callout, s.MaxLines(3))
				}
				if actions != nil {
					ui.Row().Style(s.Gap(10), s.Padding(6, 0, 0, 0), s.Wrap(true), s.Align(s.Center)).Children(actions)
				}
			})
		})
}

func renderRelated(st *state.Store, sections []domain.Section) {
	renderSections(st, sections, false)
}

func renderArtistSections(st *state.Store, sections []domain.Section) {
	renderSections(st, sections, true)
}

func renderSections(st *state.Store, sections []domain.Section, queueTracks bool) {
	if len(sections) == 0 {
		return
	}
	ui.Column().Style(s.Gap(26), s.Width(s.Fill)).Children(func() {
		for _, sec := range sections {
			if queueTracks {
				components.HorizontalShelfWithQueue(st, sec)
			} else {
				components.HorizontalShelf(st, sec)
			}
		}
	})
}
