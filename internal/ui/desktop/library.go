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

// Library renders Favorites, Recently Played, and synced YouTube Music Library sections.
func Library(st *state.Store, kind domain.RouteKind) {
	c := ui.Current()
	title := components.LibraryRouteTitle(kind)

	ui.ScrollView().
		Style(
			s.Width(s.Fill),
			s.Height(s.Fill),
			theme.ViewMotion,
		).
		Children(func() {
			ui.Column().Style(s.Dynamic(func() s.Attr {
				return s.Margin(contentTopPad(c), theme.ContentInsetX, contentBottomPad(c), theme.ContentInsetX)
			}), s.Gap(18)).Children(func() {
				ui.Row().Style(s.Align(s.Center), s.Gap(16), s.Wrap(true), s.Width(s.Fill)).Children(func() {
					ui.Text(title).Style(theme.LargeTitle, s.Grow(1), s.MinWidth(0))
					components.SearchBox(st.LibraryFilter, components.InputOptions{
						Placeholder: "Filter " + strings.ToLower(title) + "…",
						Label:       "Filter " + title,
						Width:       248,
					})
				})

				switch kind {
				case domain.RouteFavorites:
					ui.Show(st.IsSignedIn, func() {
						syncControls(nil, "Sync Liked Music", "Syncing Liked Music", "Syncing Liked Music…", st.FavoritesSyncing.Get, st.FavoritesSyncedAt.Get, st.FavoritesSyncErr.Get, st.SyncFavorites)
					})
					libraryTracks(st, st.Favorites.Get, st.Favorites.Peek, icons.Heart, "No Favorites Yet", "Tap the heart on any song to save it here.", true)
				case domain.RouteRecent:
					ui.Show(st.IsSignedIn, func() {
						syncControls(nil, "Sync History", "Syncing history", "Syncing YouTube Music history…", st.HistorySyncing.Get, st.HistorySyncedAt.Get, st.HistorySyncErr.Get, st.SyncHistory)
					})
					libraryTracks(st, st.Recent.Get, st.Recent.Peek, icons.Clock, "Nothing Played Yet", "Songs you listen to will appear here.", false)
				case domain.RouteLibraryAlbums:
					libraryAlbums(st)
				case domain.RouteLibraryArtists:
					libraryArtists(st)
				case domain.RouteLibrarySongs:
					librarySongs(st)
				case domain.RouteLibraryPlaylists:
					libraryPlaylists(st)
				}
			})
		})
}

func syncControls(
	leading func(),
	buttonLabel, spinnerLabel, syncingText string,
	syncing func() bool,
	syncedAt func() int64,
	syncErr func() string,
	onSync func(),
) {
	ui.Column().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(10), s.Wrap(true)).Children(func() {
			if leading != nil {
				leading()
			}
			components.SecondaryButton(buttonLabel, icons.Refresh, onSync).
				Style(s.Height(30), s.Padding(0, 12)).
				Disabled(syncing)
			ui.Show(syncing, func() {
				ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
					ui.Spinner().Label(spinnerLabel)
					ui.Text(syncingText).Style(theme.Callout)
				})
			})
			ui.Show(func() bool {
				return !syncing() && syncedAt() > 0 && syncErr() == ""
			}, func() {
				ui.Text("Synced with YouTube Music").Style(theme.Callout)
			})
		})
		ui.Show(func() bool { return syncErr() != "" }, func() {
			components.ErrorBanner(syncErr, onSync)
		})
	})
}

func librarySyncControls(st *state.Store) {
	syncControls(nil, "Sync Library", "Syncing library", "Syncing YouTube Music library…", st.LibrarySyncing.Get, st.LibrarySyncedAt.Get, st.LibrarySyncErr.Get, st.SyncLibrary)
}

func playlistsSyncControls(st *state.Store) {
	syncControls(func() {
		components.PrimaryButton("New Playlist", icons.Plus, st.OpenCreatePlaylistDialog).
			Style(s.Height(30), s.Padding(0, 12))
	}, "Sync Playlists", "Syncing playlists", "Syncing playlists…", st.PlaylistsSyncing.Get, st.PlaylistsSyncedAt.Get, st.PlaylistsSyncErr.Get, st.SyncPlaylists)
}

func librarySignInState(st *state.Store, icon *ui.SVG, title, subtitle string) {
	components.EmptyState(icon, title, subtitle, "Sign In", st.OpenAuthDialog)
}

func libraryTracks(
	st *state.Store,
	source func() []domain.Track,
	peekSource func() []domain.Track,
	emptyIcon *ui.SVG,
	emptyTitle, emptySub string,
	queueOnRowClick bool,
) {
	filtered := func() []domain.Track {
		return components.FilterTracks(source(), st.LibraryFilter.Get())
	}

	ui.Show(
		func() bool { return len(source()) == 0 },
		func() {
			components.EmptyState(emptyIcon, emptyTitle, emptySub, "Explore Home", func() {
				st.Navigate(domain.Route{Kind: domain.RouteHome, Title: "Home"})
			})
		},
		func() {
			ui.Row().Style(s.Gap(10), s.Align(s.Center)).Children(func() {
				components.PrimaryButton("Play All", icons.Play, func() {
					list := components.FilterTracks(peekSource(), st.LibraryFilter.Peek())
					if st.Player != nil && len(list) > 0 {
						st.Player.PlayTracks(list, 0, false)
					}
				})
				components.SecondaryButton("Shuffle", icons.Shuffle, func() {
					list := components.FilterTracks(peekSource(), st.LibraryFilter.Peek())
					if st.Player != nil && len(list) > 0 {
						st.Player.PlayTracks(list, 0, true)
					}
				})
				ui.Text(func() string {
					return fmt.Sprintf("%d songs", len(filtered()))
				}).Style(theme.Callout)
			})

			ui.Column().Style(s.Gap(2), s.Width(s.Fill)).Children(func() {
				ui.For(filtered, func(tr domain.Track) string { return tr.ID }, func(tr domain.Track) {
					track := tr
					var onPlay func()
					if queueOnRowClick {
						onPlay = func() {
							list := components.FilterTracks(peekSource(), st.LibraryFilter.Peek())
							idx := 0
							for i, item := range list {
								if item.ID == track.ID {
									idx = i
									break
								}
							}
							if st.Player != nil {
								st.Player.PlayTracks(list, idx, false)
							}
						}
					} else {
						onPlay = func() {
							if st.Player != nil {
								st.Player.PlayUpNext(track)
							}
						}
					}
					components.TrackRow(st, track, components.TrackRowOptions{
						ShowAlbum: true,
						OnPlay:    onPlay,
					})
				})
			})
		},
	)
}

func libraryAlbums(st *state.Store) {
	ui.Show(
		st.IsSignedIn,
		func() {
			librarySyncControls(st)
			filtered := func() []domain.LibraryAlbum {
				list := st.LibraryAlbums.Get()
				q := strings.ToLower(strings.TrimSpace(st.LibraryFilter.Get()))
				if q == "" {
					return list
				}
				var out []domain.LibraryAlbum
				for _, alb := range list {
					if strings.Contains(strings.ToLower(alb.Title+" "+alb.Subtitle), q) {
						out = append(out, alb)
					}
				}
				return out
			}
			ui.Show(
				func() bool { return len(st.LibraryAlbums.Get()) == 0 },
				func() {
					ui.Show(
						st.LibrarySyncing.Get,
						func() { components.LoadingView("Syncing albums…") },
						func() {
							components.EmptyState(icons.Album, "No Library Albums", "Add albums from YouTube Music to see them here.", "Search Music", func() {
								st.Navigate(domain.Route{Kind: domain.RouteSearch, Title: "Search"})
							})
						},
					)
				},
				func() {
					ui.Row().Style(s.Wrap(true), s.Gap(10), s.Width(s.Fill)).Children(func() {
						ui.For(
							filtered,
							func(a domain.LibraryAlbum) string { return a.ID + "|" + a.PlaylistID },
							func(a domain.LibraryAlbum) {
								components.ShelfCard(st, a.ShelfItem())
							},
						)
					})
				},
			)
		},
		func() {
			librarySignInState(st, icons.Album, "Sign In for Albums", "Sign in with your YouTube Music account to view and manage library albums.")
		},
	)
}

func libraryArtists(st *state.Store) {
	ui.Show(
		st.IsSignedIn,
		func() {
			librarySyncControls(st)
			filtered := func() []domain.LibraryArtist {
				list := st.LibraryArtists.Get()
				q := strings.ToLower(strings.TrimSpace(st.LibraryFilter.Get()))
				if q == "" {
					return list
				}
				var out []domain.LibraryArtist
				for _, art := range list {
					if strings.Contains(strings.ToLower(art.Name+" "+art.Subtitle), q) {
						out = append(out, art)
					}
				}
				return out
			}
			ui.Show(
				func() bool { return len(st.LibraryArtists.Get()) == 0 },
				func() {
					ui.Show(
						st.LibrarySyncing.Get,
						func() { components.LoadingView("Syncing artists…") },
						func() {
							components.EmptyState(icons.Users, "No Library Artists", "Subscribe to artists on YouTube Music to see them here.", "Search Music", func() {
								st.Navigate(domain.Route{Kind: domain.RouteSearch, Title: "Search"})
							})
						},
					)
				},
				func() {
					ui.Row().Style(s.Wrap(true), s.Gap(10), s.Width(s.Fill)).Children(func() {
						ui.For(
							filtered,
							func(a domain.LibraryArtist) string { return a.ID },
							func(a domain.LibraryArtist) {
								components.ShelfCard(st, a.ShelfItem())
							},
						)
					})
				},
			)
		},
		func() {
			librarySignInState(st, icons.Users, "Sign In for Artists", "Sign in with your YouTube Music account to see subscribed and library artists.")
		},
	)
}

func librarySongs(st *state.Store) {
	ui.Show(
		st.IsSignedIn,
		func() {
			librarySyncControls(st)
			libraryTracks(st, st.LibrarySongs.Get, st.LibrarySongs.Peek, icons.MusicNote, "No Library Songs", "Songs saved to your YouTube Music library will appear here.", false)
		},
		func() {
			librarySignInState(st, icons.MusicNote, "Sign In for Songs", "Sign in with your YouTube Music account to view and play library songs.")
		},
	)
}

func libraryPlaylists(st *state.Store) {
	ui.Show(
		st.IsSignedIn,
		func() {
			playlistsSyncControls(st)
			filtered := func() []domain.PlaylistSummary {
				list := st.SidebarPlaylists()
				q := strings.ToLower(strings.TrimSpace(st.LibraryFilter.Get()))
				if q == "" {
					return list
				}
				var out []domain.PlaylistSummary
				for _, pl := range list {
					if strings.Contains(strings.ToLower(pl.Title+" "+pl.Subtitle+" "+pl.Author), q) {
						out = append(out, pl)
					}
				}
				return out
			}
			ui.Show(
				func() bool { return len(st.SidebarPlaylists()) == 0 },
				func() {
					ui.Show(
						st.PlaylistsSyncing.Get,
						func() { components.LoadingView("Syncing playlists…") },
						func() {
							components.EmptyState(icons.Library, "No Playlists Yet", "Create a playlist or add one from YouTube Music to see it here.", "New Playlist", st.OpenCreatePlaylistDialog)
						},
					)
				},
				func() {
					ui.Row().Style(s.Wrap(true), s.Gap(10), s.Width(s.Fill)).Children(func() {
						ui.For(
							filtered,
							func(pl domain.PlaylistSummary) string { return pl.PlaylistID },
							func(pl domain.PlaylistSummary) {
								components.ShelfCard(st, domain.ShelfItem{
									Kind:       domain.KindPlaylist,
									ID:         pl.ID,
									PlaylistID: pl.PlaylistID,
									Title:      pl.Title,
									Subtitle:   pl.Subtitle,
									Thumbnail:  pl.Thumbnail,
								})
							},
						)
					})
				},
			)
		},
		func() {
			librarySignInState(st, icons.Library, "Sign In for Playlists", "Sign in with your YouTube Music account to sync, create, and manage playlists.")
		},
	)
}
