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
	title := "Favorites"
	switch kind {
	case domain.RouteRecent:
		title = "Recently Played"
	case domain.RouteLibraryAlbums:
		title = "Albums"
	case domain.RouteLibraryArtists:
		title = "Artists"
	case domain.RouteLibrarySongs:
		title = "Songs"
	case domain.RouteLibraryPlaylists:
		title = "Playlists"
	}

	ui.ScrollView().
		Style(
			s.Width(s.Fill),
			s.Height(s.Fill),
			theme.ViewMotion,
		).
		Children(func() {
			ui.Column().Style(s.Margin(theme.ContentTopPad, theme.ContentInsetX, theme.ContentBottomPad, theme.ContentInsetX), s.Gap(18)).Children(func() {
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
					favoritesSyncControls(st)
					libraryTracks(st, st.Favorites.Get, st.Favorites.Peek, icons.Heart, "No Favorites Yet", "Tap the heart on any song to save it here.")
				case domain.RouteRecent:
					recentSyncControls(st)
					libraryTracks(st, st.Recent.Get, st.Recent.Peek, icons.Clock, "Nothing Played Yet", "Songs you listen to will appear here.")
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

func favoritesSyncControls(st *state.Store) {
	ui.Show(st.IsSignedIn, func() {
		ui.Column().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(10), s.Wrap(true)).Children(func() {
				components.SecondaryButton("Sync Liked Music", icons.Refresh, st.SyncFavorites).
					Style(s.Height(30), s.Padding(0, 12)).
					Disabled(st.FavoritesSyncing.Get)
				ui.Show(st.FavoritesSyncing.Get, func() {
					ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
						ui.Spinner().Label("Syncing Liked Music")
						ui.Text("Syncing Liked Music…").Style(theme.Callout)
					})
				})
				ui.Show(func() bool {
					return !st.FavoritesSyncing.Get() && st.FavoritesSyncedAt.Get() > 0 && st.FavoritesSyncErr.Get() == ""
				}, func() {
					ui.Text("Synced with YouTube Music").Style(theme.Callout)
				})
			})
			ui.Show(func() bool { return st.FavoritesSyncErr.Get() != "" }, func() {
				components.ErrorBanner(st.FavoritesSyncErr.Get, st.SyncFavorites)
			})
		})
	})
}

func recentSyncControls(st *state.Store) {
	ui.Show(st.IsSignedIn, func() {
		ui.Column().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(10), s.Wrap(true)).Children(func() {
				components.SecondaryButton("Sync History", icons.Refresh, st.SyncHistory).
					Style(s.Height(30), s.Padding(0, 12)).
					Disabled(st.HistorySyncing.Get)
				ui.Show(st.HistorySyncing.Get, func() {
					ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
						ui.Spinner().Label("Syncing history")
						ui.Text("Syncing YouTube Music history…").Style(theme.Callout)
					})
				})
				ui.Show(func() bool {
					return !st.HistorySyncing.Get() && st.HistorySyncedAt.Get() > 0 && st.HistorySyncErr.Get() == ""
				}, func() {
					ui.Text("Synced with YouTube Music").Style(theme.Callout)
				})
			})
			ui.Show(func() bool { return st.HistorySyncErr.Get() != "" }, func() {
				components.ErrorBanner(st.HistorySyncErr.Get, st.SyncHistory)
			})
		})
	})
}

func librarySyncControls(st *state.Store) {
	ui.Column().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(10), s.Wrap(true)).Children(func() {
			components.SecondaryButton("Sync Library", icons.Refresh, st.SyncLibrary).
				Style(s.Height(30), s.Padding(0, 12)).
				Disabled(st.LibrarySyncing.Get)
			ui.Show(st.LibrarySyncing.Get, func() {
				ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
					ui.Spinner().Label("Syncing library")
					ui.Text("Syncing YouTube Music library…").Style(theme.Callout)
				})
			})
			ui.Show(func() bool {
				return !st.LibrarySyncing.Get() && st.LibrarySyncedAt.Get() > 0 && st.LibrarySyncErr.Get() == ""
			}, func() {
				ui.Text("Synced with YouTube Music").Style(theme.Callout)
			})
		})
		ui.Show(func() bool { return st.LibrarySyncErr.Get() != "" }, func() {
			components.ErrorBanner(st.LibrarySyncErr.Get, st.SyncLibrary)
		})
	})
}

func playlistsSyncControls(st *state.Store) {
	ui.Column().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(10), s.Wrap(true)).Children(func() {
			components.PrimaryButton("New Playlist", icons.Plus, st.OpenCreatePlaylistDialog).
				Style(s.Height(30), s.Padding(0, 12))
			components.SecondaryButton("Sync Playlists", icons.Refresh, st.SyncPlaylists).
				Style(s.Height(30), s.Padding(0, 12)).
				Disabled(st.PlaylistsSyncing.Get)
			ui.Show(st.PlaylistsSyncing.Get, func() {
				ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
					ui.Spinner().Label("Syncing playlists")
					ui.Text("Syncing playlists…").Style(theme.Callout)
				})
			})
			ui.Show(func() bool {
				return !st.PlaylistsSyncing.Get() && st.PlaylistsSyncedAt.Get() > 0 && st.PlaylistsSyncErr.Get() == ""
			}, func() {
				ui.Text("Synced with YouTube Music").Style(theme.Callout)
			})
		})
		ui.Show(func() bool { return st.PlaylistsSyncErr.Get() != "" }, func() {
			components.ErrorBanner(st.PlaylistsSyncErr.Get, st.SyncPlaylists)
		})
	})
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
) {
	filterTracks := func(list []domain.Track, q string) []domain.Track {
		q = strings.ToLower(strings.TrimSpace(q))
		if q == "" {
			return list
		}
		var out []domain.Track
		for _, tr := range list {
			hay := strings.ToLower(tr.Title + " " + domain.JoinArtists(tr.Artists))
			if tr.Album != nil {
				hay += " " + strings.ToLower(tr.Album.Name)
			}
			if strings.Contains(hay, q) {
				out = append(out, tr)
			}
		}
		return out
	}
	filtered := func() []domain.Track {
		return filterTracks(source(), st.LibraryFilter.Get())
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
					list := filterTracks(peekSource(), st.LibraryFilter.Peek())
					if st.Player != nil && len(list) > 0 {
						st.Player.PlayTracks(list, 0, false)
					}
				})
				components.SecondaryButton("Shuffle", icons.Shuffle, func() {
					list := filterTracks(peekSource(), st.LibraryFilter.Peek())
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
					components.TrackRow(st, tr, components.TrackRowOptions{
						ShowAlbum: true,
						OnPlay: func() {
							list := filterTracks(peekSource(), st.LibraryFilter.Peek())
							idx := 0
							for i, item := range list {
								if item.ID == tr.ID {
									idx = i
									break
								}
							}
							if st.Player != nil {
								st.Player.PlayTracks(list, idx, false)
							}
						},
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
			libraryTracks(st, st.LibrarySongs.Get, st.LibrarySongs.Peek, icons.MusicNote, "No Library Songs", "Songs saved to your YouTube Music library will appear here.")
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
