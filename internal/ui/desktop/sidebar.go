package desktop

import (
	"fmt"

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

// Sidebar renders the two-level macOS navigation sidebar (Discover & Library).
func Sidebar(st *state.Store) ui.Element {
	c := ui.Current()

	return ui.Column().Style(
		s.Width(theme.SidebarWidth),
		s.Height(s.Fill),
		s.Background(s.Palette.Surface),
		s.NoShrink(true),
		s.Cursor(s.CursorDefault),
	).Children(func() {
		// Inset title-bar drag area clearing macOS traffic lights and safe-area top inset.
		ui.Row().
			Style(s.Dynamic(func() s.Attr {
				tb := c.TitleBar().Get()
				padTop := c.SafeArea().Get().Top
				padLeft := float32(16)
				if tb.Left > 0 {
					padLeft = tb.Left + 10
				}
				return s.Of(
					s.Height(max(tb.Height, theme.TitleBarHeight)+padTop),
					s.Padding(padTop, 14, 0, padLeft),
					s.Align(s.Center),
					s.Gap(8),
					s.NoShrink(true),
				)
			})).
			DragWindow().
			Children(func() {
				ui.Dynamic(func() {
					logoBytes := assets.SidebarLogoPNG
					if !c.Theme().Dark {
						logoBytes = assets.SidebarLogoBlackPNG
					}
					logo, _ := ui.DecodeBitmap(logoBytes)
					ui.Image(logo).Fit(ui.Contain).Style(s.Width(64), s.Height(64))
				})
			})

		ui.Sidebar(st.SidebarID, func() {
			ui.SidebarSection("Discover", nil, func() {
				ui.SidebarItem("home", icons.Home, "Home")
				ui.SidebarItem("charts", icons.Charts, "Charts")
				ui.SidebarItem("moods", icons.Moods, "Moods & Genres")
				ui.SidebarItem("search", icons.Search, "Search")
			})
			ui.SidebarSection("Library", nil, func() {
				ui.SidebarItem("favorites", icons.HeartFill, "Favorites").Children(func() {
					ui.Show(func() bool { return len(st.Favorites.Get()) > 0 }, func() {
						ui.Badge(func() string { return fmt.Sprintf("%d", len(st.Favorites.Get())) })
					})
				})
				ui.SidebarItem("lib-albums", icons.Album, "Albums").Children(func() {
					ui.Show(func() bool { return st.IsSignedIn() && len(st.LibraryAlbums.Get()) > 0 }, func() {
						ui.Badge(func() string { return fmt.Sprintf("%d", len(st.LibraryAlbums.Get())) })
					})
				})
				ui.SidebarItem("lib-artists", icons.Users, "Artists").Children(func() {
					ui.Show(func() bool { return st.IsSignedIn() && len(st.LibraryArtists.Get()) > 0 }, func() {
						ui.Badge(func() string { return fmt.Sprintf("%d", len(st.LibraryArtists.Get())) })
					})
				})
				ui.SidebarItem("lib-songs", icons.MusicNote, "Songs").Children(func() {
					ui.Show(func() bool { return st.IsSignedIn() && len(st.LibrarySongs.Get()) > 0 }, func() {
						ui.Badge(func() string { return fmt.Sprintf("%d", len(st.LibrarySongs.Get())) })
					})
				})
				ui.SidebarItem("lib-playlists", icons.Library, "Playlists").Children(func() {
					ui.Show(func() bool { return st.IsSignedIn() && len(st.SidebarPlaylists()) > 0 }, func() {
						ui.Badge(func() string { return fmt.Sprintf("%d", len(st.SidebarPlaylists())) })
					})
				})
				ui.SidebarItem("recent", icons.Clock, "Recently Played")
				ui.SidebarItem("spotify", assets.SpotifyIcon, "Spotify")
			})
			ui.SidebarSectionWith("Playlists", st.PlaylistsSectionOpen, ui.SidebarSectionOptions{
				Action: &ui.SidebarAction{
					Icon:    icons.Plus,
					Label:   "New Playlist",
					OnClick: st.OpenCreatePlaylistDialog,
				},
			}, func() {
				ui.Show(func() bool {
					return st.PlaylistsSyncing.Get() && len(st.SidebarPlaylists()) == 0
				}, func() {
					ui.Row().Style(s.Padding(6, 8), s.Gap(8), s.Align(s.Center)).Children(func() {
						ui.Spinner().Label("Syncing playlists")
						ui.Text("Syncing…").Style(theme.Caption)
					})
				})

				ui.For(
					st.SidebarPlaylists,
					func(pl domain.PlaylistSummary) string {
						return fmt.Sprintf("%s|%s|%t", pl.PlaylistID, pl.Title, pl.Editable)
					},
					func(pl domain.PlaylistSummary) {
						icon := icons.Queue
						if pl.PlaylistID == "LM" {
							icon = icons.HeartFill
						}
						item := ui.SidebarItem(state.SidebarPlaylistPrefix+pl.PlaylistID, icon, pl.Title)
						components.AttachContextMenu(st, item, func() []components.MenuEntry {
							entries := []components.MenuEntry{
								{
									Label: "Open",
									OnClick: func() {
										st.Navigate(domain.Route{
											Kind:  domain.RoutePlaylist,
											ID:    pl.PlaylistID,
											Title: pl.Title,
										})
									},
								},
							}
							if pl.Editable {
								entries = append(entries,
									components.MenuEntry{Separator: true},
									components.MenuEntry{
										Label:   "Edit Playlist…",
										OnClick: func() { st.OpenEditPlaylistDialogBySummary(pl, false) },
									},
									components.MenuEntry{
										Label:   "Delete Playlist…",
										Danger:  true,
										OnClick: func() { st.OpenEditPlaylistDialogBySummary(pl, true) },
									},
								)
							} else if !pl.IsSystem {
								entries = append(entries,
									components.MenuEntry{Separator: true},
									components.MenuEntry{
										Label:   "Remove from Library",
										Danger:  true,
										OnClick: func() { st.TogglePlaylistLibrary(pl) },
									},
								)
							}
							return entries
						})
					},
				)

				ui.Show(func() bool {
					return !st.PlaylistsSyncing.Get() && len(st.SidebarPlaylists()) == 0
				}, func() {
					ui.Show(
						st.IsSignedIn,
						func() {
							ui.Text("No playlists yet").Style(theme.Caption, s.Padding(6, 8))
						},
						func() {
							ui.ButtonBase().
								Style(
									s.Width(s.Fill),
									s.Padding(6, 8),
									s.Justify(s.Start),
									s.Cursor(s.CursorPointer),
								).
								Material(squircleglass.Surface{
									CornerRadius: 8,
									Fill:         s.Transparent,
									HoverFill:    s.Palette.SurfaceHover,
									PressedFill:  s.Palette.SurfacePressed,
									Border:       s.Transparent,
									BottomGlow:   0,
								}).
								Label("Sign in to sync playlists").
								OnClick(st.OpenAuthDialog).
								Children(func() {
									ui.Text("Sign in to sync playlists").Style(theme.Caption, s.TextColor(theme.AccentLink))
								})
						},
					)
				})
			})
		}).Style(s.Grow(1), s.MinHeight(0), s.Dynamic(func() s.Attr {
			return s.Padding(0, 8, contentBottomPad(c), 8)
		}), s.Background(s.Transparent)).
			Label("Library Navigation").
			OnChange(func() {
				st.SelectSidebar(st.SidebarID.Peek())
			})
	})
}
