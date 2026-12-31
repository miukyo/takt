package mobile

import (
	"fmt"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"takt/internal/domain"
	"takt/internal/integrations/spotify"
	"takt/internal/state"
	"takt/internal/ui/assets"
	"takt/internal/ui/components"
	"takt/internal/ui/icons"
	"takt/internal/ui/theme"
	"takt/plugins/squircleglass"
)

// Library renders BitChord's mobile Library hub (quick-filter pills, hairline link rows,
// playlists preview shelf with + New Playlist card) as well as Library sub-pages.
func Library(st *state.Store, kind domain.RouteKind, bottomInset ui.Reader[float32]) {
	c := ui.Current()
	safe := c.SafeArea()

	if kind == domain.RouteLibrary {
		renderLibraryHub(st, safe, bottomInset)
		return
	}

	title := components.LibraryRouteTitle(kind)

	theme.ApplyScrollbars(ui.ScrollView().
		Style(s.Width(s.Fill), s.Height(s.Fill), theme.ViewMotion)).
		Children(func() {
			ui.Column().
				Style(
					s.Width(s.Fill),
					s.Gap(16),
					s.Dynamic(func() s.Attr {
						return s.Padding(mobileTopInset(safe), theme.MobilePageGutter, mobileBottomPadding(bottomInset), theme.MobilePageGutter)
					}),
				).
				Children(func() {
					ui.Text(title).Style(theme.MobileDisplayTitle)
					components.SearchBox(st.LibraryFilter, components.InputOptions{
						Placeholder: "Filter " + strings.ToLower(title) + "…",
						Label:       "Filter " + title,
					})

					switch kind {
					case domain.RouteFavorites:
						mobileSyncRow(st.IsSignedIn, st.FavoritesSyncing.Get, st.FavoritesSyncErr.Get, "Sync Liked Music", st.SyncFavorites)
						mobileLibraryTracks(st, st.Favorites.Get, st.Favorites.Peek, icons.Heart, "No Favorites Yet", "Tap the heart on any song to save it here.", true)
					case domain.RouteRecent:
						mobileSyncRow(st.IsSignedIn, st.HistorySyncing.Get, st.HistorySyncErr.Get, "Sync History", st.SyncHistory)
						mobileLibraryTracks(st, st.Recent.Get, st.Recent.Peek, icons.Clock, "Nothing Played Yet", "Songs you listen to will appear here.", false)
					case domain.RouteLibraryAlbums:
						mobileLibraryAlbums(st, c)
					case domain.RouteLibraryArtists:
						mobileLibraryArtists(st, c)
					case domain.RouteLibrarySongs:
						ui.Show(
							st.IsSignedIn,
							func() {
								mobileSyncRow(st.IsSignedIn, st.LibrarySyncing.Get, st.LibrarySyncErr.Get, "Sync Library", st.SyncLibrary)
								mobileLibraryTracks(st, st.LibrarySongs.Get, st.LibrarySongs.Peek, icons.MusicNote, "No Library Songs", "Songs saved to your library appear here.", false)
							},
							func() {
								components.EmptyState(icons.MusicNote, "Sign In for Songs", "Sign in with YouTube Music to view library songs.", "Sign In", st.OpenAuthDialog)
							},
						)
					case domain.RouteLibraryPlaylists:
						mobileLibraryPlaylists(st, c)
					}
				})
		})
}

func renderLibraryHub(st *state.Store, safe ui.Reader[ui.Insets], bottomInset ui.Reader[float32]) {
	links := []struct {
		icon  *ui.SVG
		title string
		route domain.Route
		count func() int
	}{
		{icons.HeartFill, "Favorites", domain.Route{Kind: domain.RouteFavorites, Title: "Favorites"}, func() int { return len(st.Favorites.Get()) }},
		{icons.Clock, "Recently Played", domain.Route{Kind: domain.RouteRecent, Title: "Recently Played"}, func() int { return len(st.Recent.Get()) }},
		{icons.Library, "Playlists", domain.Route{Kind: domain.RouteLibraryPlaylists, Title: "Playlists"}, func() int { return len(st.SidebarPlaylists()) }},
		{icons.Album, "Albums", domain.Route{Kind: domain.RouteLibraryAlbums, Title: "Albums"}, func() int { return len(st.LibraryAlbums.Get()) }},
		{icons.Users, "Artists", domain.Route{Kind: domain.RouteLibraryArtists, Title: "Artists"}, func() int { return len(st.LibraryArtists.Get()) }},
		{icons.MusicNote, "Songs", domain.Route{Kind: domain.RouteLibrarySongs, Title: "Songs"}, func() int { return len(st.LibrarySongs.Get()) }},
		{assets.SpotifyIcon, "Spotify", domain.Route{Kind: domain.RouteSpotify, Title: "Spotify"}, nil},
	}

	theme.ApplyScrollbars(ui.ScrollView().
		Style(s.Width(s.Fill), s.Height(s.Fill), theme.ViewMotion)).
		Children(func() {
			ui.Column().
				Style(
					s.Width(s.Fill),
					s.Gap(18),
					s.Dynamic(func() s.Attr {
						return s.Padding(mobileTopInset(safe), 0, mobileBottomPadding(bottomInset), 0)
					}),
				).
				Children(func() {
					ui.Text("Library").Style(theme.MobileDisplayTitle, s.Padding(0, theme.MobilePageGutter))

					// Quick-filter pills matching BitChord's LibraryFilterChips.
					theme.ApplyScrollbars(ui.Row().
						Style(s.Overflow(s.ScrollX), s.Gap(8), s.Padding(0, theme.MobilePageGutter), s.Width(s.Fill))).
						Children(func() {
							for _, lk := range links[:6] {
								r := lk.route
								mobilePillChip(lk.title, nil, func() { st.Navigate(r) })
							}
						})

					// BitChord plain iOS-style link rows on phones; 2-column compact surface tiles on wider screens.
					c := ui.Current()
					linkCols := ui.NewMemo(func() int {
						return mobileListColumns(mobileContentWidth(c))
					})
					renderLinkContent := func(item struct {
						icon  *ui.SVG
						title string
						route domain.Route
						count func() int
					}) {
						iconColor := theme.AccentLink
						if item.title == "Spotify" {
							iconColor = s.Palette.Text
						}
						ui.Icon(item.icon).Style(s.Width(22), s.Height(22), s.TextColor(iconColor), s.NoShrink(true))
						ui.Text(item.title).Style(
							s.FontSize(16),
							s.FontWeight(s.Medium),
							s.TextColor(s.Palette.Text),
							s.Grow(1),
							s.SingleLine(true),
						)
						if item.count != nil {
							countFn := item.count
							ui.Show(func() bool { return countFn() > 0 }, func() {
								ui.Text(func() string {
									return fmt.Sprintf("%d", countFn())
								}).Style(s.FontSize(13.5), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
							})
						}
						ui.Icon(icons.ChevronRight).Style(s.Width(16), s.Height(16), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
					}
					ui.DynamicOn(linkCols.Get, func(cols int) {
						if cols <= 1 {
							ui.Column().Style(s.Width(s.Fill)).Children(func() {
								for i, lk := range links {
									item := lk
									if i > 0 {
										ui.Box().Style(
											s.Height(1),
											s.Margin(0, 0, 0, theme.MobilePageGutter+38),
											s.Background(s.LightDark(s.RGBA(0, 0, 0, 0.06), s.RGBA(255, 255, 255, 0.08))),
										)
									}
									ui.ButtonBase().
										Style(
											s.Width(s.Fill),
											s.Height(54),
											s.Padding(0, theme.MobilePageGutter),
											s.Gap(14),
											s.Align(s.Center),
											s.Pressed(s.Background(s.Palette.SurfacePressed.Alpha(0.55))),
											s.Cursor(s.CursorPointer),
										).
										Label(item.title).
										OnClick(func() { st.Navigate(item.route) }).
										Children(func() { renderLinkContent(item) })
								}
							})
							return
						}
						ui.Column().Style(s.Width(s.Fill), s.Padding(0, theme.MobilePageGutter), s.Gap(10)).Children(func() {
							for i := 0; i < len(links); i += 2 {
								end := min(i+2, len(links))
								ui.Row().Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
									for _, lk := range links[i:end] {
										item := lk
										ui.ButtonBase().
											Style(
												s.Width(0),
												s.Grow(1),
												s.Height(54),
												s.Padding(0, 14),
												s.Gap(14),
												s.Align(s.Center),
												s.Cursor(s.CursorPointer),
											).
											Material(squircleglass.Surface{
												CornerRadius: 14,
												Fill:         s.Palette.Surface,
												PressedFill:  s.Palette.SurfacePressed,
												Border:       s.Transparent,
												BottomGlow:   0,
											}).
											Label(item.title).
											OnClick(func() { st.Navigate(item.route) }).
											Children(func() { renderLinkContent(item) })
									}
									if end-i < 2 {
										ui.Box().Style(s.Width(0), s.Grow(1))
									}
								})
							}
						})
					})

					// Playlists preview shelf with + New Playlist card (BitChord PlaylistShelf).
					ui.Column().Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
						ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Padding(0, theme.MobilePageGutter)).Children(func() {
							ui.Text("Playlists").Style(theme.MobileSectionTitle, s.Grow(1))
							ui.Show(func() bool { return len(st.SidebarPlaylists()) > 4 }, func() {
								ui.ButtonBase().
									Style(s.Height(28), s.Padding(0, 8), s.Cursor(s.CursorPointer)).
									Label("See All Playlists").
									OnClick(func() {
										st.Navigate(domain.Route{Kind: domain.RouteLibraryPlaylists, Title: "Playlists"})
									}).
									Children(func() {
										ui.Text("See All").Style(s.FontSize(13), s.FontWeight(s.Semibold), s.TextColor(theme.AccentLink))
									})
							})
						})

						theme.ApplyScrollbars(ui.Row().
							Style(s.Overflow(s.ScrollX), s.Align(s.Start), s.Gap(12), s.Padding(2, theme.MobilePageGutter, 6, theme.MobilePageGutter), s.Width(s.Fill))).
							Children(func() {
								ui.Show(func() bool { return len(st.SidebarPlaylists()) == 0 }, func() {
									newPlaylistTile(st, 152)
								})
								ui.For(
									func() []domain.PlaylistSummary {
										list := st.SidebarPlaylists()
										if len(list) > 5 {
											return list[:5]
										}
										return list
									},
									func(pl domain.PlaylistSummary) string { return pl.PlaylistID },
									func(pl domain.PlaylistSummary) {
										mobileCard(st, domain.ShelfItem{
											Kind:       domain.KindPlaylist,
											ID:         pl.ID,
											PlaylistID: pl.PlaylistID,
											Title:      pl.Title,
											Subtitle:   pl.Subtitle,
											Thumbnail:  pl.Thumbnail,
										}, 152)
									},
								)
								ui.Show(func() bool { return len(st.SidebarPlaylists()) > 0 }, func() {
									newPlaylistTile(st, 152)
								})
							})
					})

					// Sign-in prompt card when signed out.
					ui.Show(func() bool { return !st.IsSignedIn() }, func() {
						ui.Box().Style(s.Padding(0, theme.MobilePageGutter)).Children(func() {
							mobileSurfaceCard(func() {
								ui.Text("Sync Your Library").Style(theme.Headline)
								ui.Text("Sign in with YouTube Music to sync playlists, albums, artists, and listening history.").Style(theme.Callout)
								ui.Row().Style(s.Padding(4, 0, 0, 0)).Children(func() {
									components.PrimaryButton("Sign In", icons.LogIn, st.OpenAuthDialog)
								})
							})
						})
					})
				})
		})
}

func newPlaylistTile(st *state.Store, size float32) {
	ui.ButtonBase().
		Style(
			s.Width(size),
			s.Direction(s.Vertical),
			s.Gap(7),
			s.NoShrink(true),
			s.Cursor(s.CursorPointer),
			theme.CardMotion,
		).
		Label("New Playlist").
		OnClick(st.OpenCreatePlaylistDialog).
		Children(func() {
			ui.Box().
				Style(
					s.Width(size),
					s.Height(size),
					s.Align(s.Center),
					s.Justify(s.Center),
				).
				Material(squircleglass.Surface{
					CornerRadius: 12,
					Fill:         s.Palette.Surface,
					Border:       s.Transparent,
					BottomGlow:   0,
				}).
				PassThrough(true).
				Children(func() {
					ui.Icon(icons.Plus).Style(s.Width(32), s.Height(32), s.TextColor(theme.AccentLink))
				})
			ui.Column().Style(s.Gap(1), s.Width(size)).Children(func() {
				ui.Text("New Playlist").Style(s.FontSize(13.5), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text), s.SingleLine(true))
				ui.Text("Save to YouTube Music").Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
			})
		})
}

func mobileSyncRow(visible, syncing func() bool, errFn func() string, label string, onSync func()) {
	ui.Show(visible, func() {
		ui.Column().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
			ui.Row().Style(s.Align(s.Center), s.Gap(10)).Children(func() {
				components.SecondaryButton(label, icons.Refresh, onSync).
					Style(s.Height(32), s.Padding(0, 14)).
					Disabled(syncing)
				ui.Show(syncing, func() {
					ui.Spinner().Label(label)
				})
			})
			ui.Show(func() bool { return errFn() != "" }, func() {
				components.ErrorBanner(errFn, onSync)
			})
		})
	})
}

func mobileLibraryTracks(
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
			ui.Row().Style(s.Width(s.Fill), s.Gap(10), s.Align(s.Center)).Children(func() {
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
			})

			c := ui.Current()
			cols := ui.NewMemo(func() int {
				return mobileListColumns(mobileContentWidth(c))
			})
			playTrack := func(tr domain.Track) {
				if st.Player == nil {
					return
				}
				if !queueOnRowClick {
					st.Player.PlayUpNext(tr)
					return
				}
				list := components.FilterTracks(peekSource(), st.LibraryFilter.Peek())
				idx := 0
				for i, item := range list {
					if item.ID == tr.ID {
						idx = i
						break
					}
				}
				st.Player.PlayTracks(list, idx, false)
			}
			ui.DynamicOn(cols.Get, func(n int) {
				if n <= 1 {
					ui.Column().Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
						ui.For(filtered, func(tr domain.Track) string { return tr.ID }, func(tr domain.Track) {
							mobileTrackRow(st, tr, 0, func() { playTrack(tr) })
						})
					})
					return
				}
				ui.Dynamic(func() {
					list := filtered()
					ui.Column().Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
						for i := 0; i < len(list); i += n {
							end := min(i+n, len(list))
							ui.Row().Style(s.Width(s.Fill), s.Gap(12), s.Align(s.Start)).Children(func() {
								for _, tr := range list[i:end] {
									track := tr
									ui.Box().Style(s.Width(0), s.Grow(1), s.MinWidth(0)).Children(func() {
										mobileTrackRow(st, track, 0, func() { playTrack(track) })
									})
								}
								for k := end - i; k < n; k++ {
									ui.Box().Style(s.Width(0), s.Grow(1))
								}
							})
						}
					})
				})
			})
		},
	)
}

func mobileCardGrid(st *state.Store, c *ui.Context, items []domain.ShelfItem) {
	ui.Dynamic(func() {
		winW := mobileContentWidth(c)
		cols := mobileCardGridColumns(winW)
		cardSize := mobileCardGridSize(winW, cols, 12)
		ui.Column().Style(s.Width(s.Fill), s.Gap(16)).Children(func() {
			for i := 0; i < len(items); i += cols {
				end := min(i+cols, len(items))
				ui.Row().Style(s.Width(s.Fill), s.Gap(12), s.Align(s.Start)).Children(func() {
					for _, it := range items[i:end] {
						mobileCard(st, it, cardSize)
					}
				})
			}
		})
	})
}

func mobileLibraryAlbums(st *state.Store, c *ui.Context) {
	ui.Show(
		st.IsSignedIn,
		func() {
			mobileSyncRow(st.IsSignedIn, st.LibrarySyncing.Get, st.LibrarySyncErr.Get, "Sync Library", st.SyncLibrary)
			ui.Dynamic(func() {
				list := st.LibraryAlbums.Get()
				q := strings.ToLower(strings.TrimSpace(st.LibraryFilter.Get()))
				if len(list) == 0 {
					if st.LibrarySyncing.Get() {
						components.LoadingView("Syncing albums…")
					} else {
						components.EmptyState(icons.Album, "No Library Albums", "Add albums from YouTube Music to see them here.", "Search", func() {
							st.Navigate(domain.Route{Kind: domain.RouteSearch, Title: "Search"})
						})
					}
					return
				}
				var items []domain.ShelfItem
				for _, a := range list {
					if q == "" || strings.Contains(strings.ToLower(a.Title+" "+a.Subtitle), q) {
						items = append(items, a.ShelfItem())
					}
				}
				mobileCardGrid(st, c, items)
			})
		},
		func() {
			components.EmptyState(icons.Album, "Sign In for Albums", "Sign in with YouTube Music to view library albums.", "Sign In", st.OpenAuthDialog)
		},
	)
}

func mobileLibraryArtists(st *state.Store, c *ui.Context) {
	ui.Show(
		st.IsSignedIn,
		func() {
			mobileSyncRow(st.IsSignedIn, st.LibrarySyncing.Get, st.LibrarySyncErr.Get, "Sync Library", st.SyncLibrary)
			ui.Dynamic(func() {
				list := st.LibraryArtists.Get()
				q := strings.ToLower(strings.TrimSpace(st.LibraryFilter.Get()))
				if len(list) == 0 {
					if st.LibrarySyncing.Get() {
						components.LoadingView("Syncing artists…")
					} else {
						components.EmptyState(icons.Users, "No Library Artists", "Subscribe to artists to see them here.", "Search", func() {
							st.Navigate(domain.Route{Kind: domain.RouteSearch, Title: "Search"})
						})
					}
					return
				}
				var items []domain.ShelfItem
				for _, a := range list {
					if q == "" || strings.Contains(strings.ToLower(a.Name+" "+a.Subtitle), q) {
						items = append(items, a.ShelfItem())
					}
				}
				mobileCardGrid(st, c, items)
			})
		},
		func() {
			components.EmptyState(icons.Users, "Sign In for Artists", "Sign in with YouTube Music to view subscribed artists.", "Sign In", st.OpenAuthDialog)
		},
	)
}

func mobileLibraryPlaylists(st *state.Store, c *ui.Context) {
	ui.Show(
		st.IsSignedIn,
		func() {
			ui.Row().Style(s.Gap(8), s.Wrap(true)).Children(func() {
				components.PrimaryButton("New Playlist", icons.Plus, st.OpenCreatePlaylistDialog).Style(s.Height(32), s.Padding(0, 14))
				components.SecondaryButton("Sync", icons.Refresh, st.SyncPlaylists).Style(s.Height(32), s.Padding(0, 14)).Disabled(st.PlaylistsSyncing.Get)
			})
			ui.Show(func() bool { return st.PlaylistsSyncErr.Get() != "" }, func() {
				components.ErrorBanner(st.PlaylistsSyncErr.Get, st.SyncPlaylists)
			})
			ui.Dynamic(func() {
				list := st.SidebarPlaylists()
				q := strings.ToLower(strings.TrimSpace(st.LibraryFilter.Get()))
				if len(list) == 0 {
					if st.PlaylistsSyncing.Get() {
						components.LoadingView("Syncing playlists…")
					} else {
						components.EmptyState(icons.Library, "No Playlists Yet", "Create a playlist to get started.", "New Playlist", st.OpenCreatePlaylistDialog)
					}
					return
				}
				var items []domain.ShelfItem
				for _, pl := range list {
					if q == "" || strings.Contains(strings.ToLower(pl.Title+" "+pl.Subtitle+" "+pl.Author), q) {
						items = append(items, domain.ShelfItem{
							Kind:       domain.KindPlaylist,
							ID:         pl.ID,
							PlaylistID: pl.PlaylistID,
							Title:      pl.Title,
							Subtitle:   pl.Subtitle,
							Thumbnail:  pl.Thumbnail,
						})
					}
				}
				mobileCardGrid(st, c, items)
			})
		},
		func() {
			components.EmptyState(icons.Library, "Sign In for Playlists", "Sign in with YouTube Music to manage playlists.", "Sign In", st.OpenAuthDialog)
		},
	)
}

// Spotify renders the mobile Spotify hub or playlist detail view.
func Spotify(st *state.Store, route domain.Route, bottomInset ui.Reader[float32]) {
	c := ui.Current()
	safe := c.SafeArea()

	theme.ApplyScrollbars(ui.ScrollView().
		Style(s.Width(s.Fill), s.Height(s.Fill), theme.ViewMotion)).
		Children(func() {
			ui.Column().
				Style(
					s.Width(s.Fill),
					s.Gap(18),
					s.Dynamic(func() s.Attr {
						return s.Padding(mobileTopInset(safe), theme.MobilePageGutter, mobileBottomPadding(bottomInset), theme.MobilePageGutter)
					}),
				).
				Children(func() {
					if route.Kind == domain.RouteSpotifyPlaylist {
						renderMobileSpotifyDetail(st)
					} else {
						renderMobileSpotifyHub(st, c)
					}
				})
		})
}

func renderMobileSpotifyHub(st *state.Store, c *ui.Context) {
	ui.Text("Spotify").Style(theme.MobileDisplayTitle)
	mobileSurfaceCard(func() {
		ui.Text("Import Public Playlist").Style(theme.Headline)
		components.InputBox(st.SpotifyURLInput, components.InputOptions{
			Placeholder: "https://open.spotify.com/playlist/…",
			Label:       "Spotify Playlist URL",
			Icon:        icons.Link,
			OnSubmit:    func() { st.ImportSpotifyPublicURL(st.SpotifyURLInput.Peek()) },
		})
		components.PrimaryButton("Open Playlist", icons.Download, func() {
			st.ImportSpotifyPublicURL(st.SpotifyURLInput.Peek())
		})
	})

	ui.Show(func() bool { return st.SpotifyErr.Get() != "" }, func() {
		components.ErrorBanner(st.SpotifyErr.Get, st.SyncSpotifyLibrary)
	})

	ui.Show(
		st.SpotifyConnected.Get,
		func() {
			ui.Show(st.SpotifyLoading.Get, func() {
				components.LoadingView("Syncing Spotify library…")
			})
			ui.Dynamic(func() {
				pls := st.SpotifyPlaylists.Get()
				if len(pls) == 0 && !st.SpotifyLoading.Get() {
					components.EmptyState(assets.SpotifyIcon, "No Spotify Playlists", "Sync your library or paste a public URL above.", "Sync", st.SyncSpotifyLibrary)
					return
				}
				if len(pls) == 0 {
					return
				}
				winW := mobileContentWidth(c)
				cols := mobileCardGridColumns(winW)
				cardSize := mobileCardGridSize(winW, cols, 12)
				ui.Column().Style(s.Width(s.Fill), s.Gap(16)).Children(func() {
					for i := 0; i < len(pls); i += cols {
						end := min(i+cols, len(pls))
						ui.Row().Style(s.Width(s.Fill), s.Gap(12), s.Align(s.Start)).Children(func() {
							for _, pl := range pls[i:end] {
								mobileSpotifyCard(st, pl, cardSize)
							}
						})
					}
				})
			})
		},
		func() {
			mobileSurfaceCard(func() {
				ui.Text("Connect Spotify").Style(theme.Headline)
				ui.Text("Open Settings to connect your Spotify account for private playlists.").Style(theme.Callout)
				components.SecondaryButton("Open Settings", icons.Settings, func() {
					st.OpenSettings(2)
				})
			})
		},
	)
}

func mobileSpotifyCard(st *state.Store, pl spotify.PlaylistSummary, size float32) {
	ui.ButtonBase().
		Style(s.Width(size), s.Direction(s.Vertical), s.Gap(6), s.Cursor(s.CursorPointer), theme.CardMotion).
		Label(pl.Name).
		OnClick(func() { st.OpenSpotifyPlaylist(pl.ID, pl.Name) }).
		Children(func() {
			components.Artwork(st.Art, pl.Thumbnail, size, 12, false)
			ui.Text(pl.Name).Style(s.FontSize(13.5), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text), s.SingleLine(true), s.Width(size))
		})
}

func renderMobileSpotifyDetail(st *state.Store) {
	ui.Show(st.SpotifyLoading.Get, func() {
		components.LoadingView("Loading Spotify playlist…")
	})
	ui.Show(func() bool { return st.SpotifyErr.Get() != "" }, func() {
		components.ErrorBanner(st.SpotifyErr.Get, func() {
			if pl := st.SpotifyActivePlaylist.Peek(); pl != nil {
				st.OpenSpotifyPlaylist(pl.ID, pl.Name)
			}
		})
	})
	ui.DynamicOn(
		func() *spotify.PlaylistDetail { return st.SpotifyActivePlaylist.Get() },
		func(pl *spotify.PlaylistDetail) {
			if pl == nil {
				return
			}
			ui.Column().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(12)).Children(func() {
				components.Artwork(st.Art, pl.Thumbnail, 196, 14, false)
				ui.Text(pl.Name).Style(theme.MobileDisplayTitle, s.TextAlign(s.Center))
				ui.Row().Style(s.Gap(10), s.Wrap(true), s.Justify(s.Center)).Children(func() {
					components.PrimaryButton("Play All", icons.Play, st.PlaySpotifyPlaylist).
						Disabled(func() bool { return len(pl.Tracks) == 0 || st.SpotifyImportBusy.Get() })
					components.SecondaryButton("Import", icons.Download, st.ImportSpotifyToYouTubePlaylist).
						Disabled(func() bool { return len(pl.Tracks) == 0 || st.SpotifyImportBusy.Get() })
				})
				ui.Show(func() bool { return st.SpotifyImportProgress.Get() != "" }, func() {
					ui.Text(st.SpotifyImportProgress.Get).Style(theme.Callout)
				})
			})
			ui.Column().Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
				for i, tr := range pl.Tracks {
					idx := i
					ui.ButtonBase().
						Style(s.Width(s.Fill), s.Height(56), s.Padding(0, 6), s.Gap(10), s.Align(s.Center), s.Cursor(s.CursorPointer)).
						Material(mobileTrackRowSurface).
						Label("Play " + tr.Title).
						OnClick(func() { st.PlaySpotifyTrack(idx) }).
						Children(func() {
							ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
								ui.Text(tr.Title).Style(s.FontSize(14), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text), s.SingleLine(true))
								ui.Text(tr.ArtistsLine()).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
							})
						})
				}
			})
		},
	)
}
