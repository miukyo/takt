package appui

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"takt/internal/domain"
	"takt/internal/state"
	"takt/internal/ui/chrome"
	"takt/internal/ui/fonts"
	"takt/internal/ui/theme"
	"takt/internal/ui/views"
)

// AppView returns the root MyGo native UI view function bound to st.
func AppView(st *state.Store) func() {
	return func() {
		_ = fonts.Register()

		c := ui.Current()
		st.SetPoster(c.Post, c.Toast)
		ui.OnCleanup(func() {
			st.SetPoster(nil, nil)
		})

		// Apply user appearance preference (system, light, or dark) while keeping Takt's crimson accent.
		ui.Effect(func() {
			prefs := c.Preferences()
			prefs.Accent = s.Color{}
			mode := st.Appearance.Get()
			light := theme.Light().WithPreferences(prefs)
			dark := theme.Dark().WithPreferences(prefs)
			switch mode {
			case "light":
				c.SetTheme(light)
			case "dark":
				c.SetTheme(dark)
			default:
				c.SetThemes(light, dark)
			}
		})

		// Collapse sidebar automatically when window becomes narrow.
		sidebarVisible := ui.NewMemo(func() bool {
			if c.Size().Get().Width < theme.MinSidebarSize {
				return false
			}
			return !st.SidebarCollapsed.Get()
		})

		registerShortcuts(st, c)

		ui.Box().Style(
			s.Width(s.Fill),
			s.Height(s.Fill),
			s.Position(s.Relative),
			s.Overflow(s.Clip),
			s.Background(s.Palette.Background),
		).Children(func() {
			// Full-height workspace panes underneath floating top & bottom glass chrome.
			ui.Row().Style(
				s.Width(s.Fill),
				s.Height(s.Fill),
				s.Background(s.Palette.Background),
				s.Align(s.Stretch),
			).Children(func() {
				// Leading sidebar (collapses along row direction without snapping or offscreen group layers).
				ui.Row().
					Style(
						s.Width(theme.SidebarWidth+1),
						s.Height(s.Fill),
						s.NoShrink(true),
						ui.Animate(theme.SidebarCollapseTransition),
						s.Dynamic(func() s.Attr {
							return s.Collapse(!sidebarVisible.Get())
						}),
					).
					IgnoreInput(func() bool { return !sidebarVisible.Get() }).
					AccessHidden(func() bool { return !sidebarVisible.Get() }).
					Children(func() {
						chrome.Sidebar(st)
						ui.Box().Style(s.Width(1), s.Height(s.Fill), s.Background(s.LightDark(s.RGBA(0, 0, 0, 0.06), s.RGBA(255, 255, 255, 0.06))), s.NoShrink(true))
					})

				// Main content stage with split floating squircle glass TopBar.
				ui.Box().Style(
					s.Grow(1),
					s.MinWidth(0),
					s.Height(s.Fill),
					s.Position(s.Relative),
					s.Overflow(s.Clip),
					s.Background(s.Palette.Background),
				).Children(func() {
					ui.DynamicOn(
						func() domain.Route { return st.Route.Get() },
						func(r domain.Route) {
							switch r.Kind {
							case domain.RouteHome, domain.RouteCharts, domain.RouteMoods, domain.RouteBrowse:
								views.Browse(st, r)
							case domain.RouteSearch:
								views.Search(st)
							case domain.RouteFavorites, domain.RouteRecent,
								domain.RouteLibraryAlbums, domain.RouteLibraryArtists,
								domain.RouteLibrarySongs, domain.RouteLibraryPlaylists:
								views.Library(st, r.Kind)
							case domain.RouteAlbum, domain.RouteArtist, domain.RoutePlaylist, domain.RoutePodcast:
								views.Detail(st, r)
							case domain.RouteSpotify, domain.RouteSpotifyPlaylist:
								views.Spotify(st, r)
							case domain.RouteSettings:
								views.Settings(st)
							}
						},
					)
					chrome.TopBar(st)
				})

				// Trailing inspector (collapses along row direction without snapping or dark gaps on resize).
				ui.Row().
					Style(
						s.Width(theme.InspectorWidth+1),
						s.Height(s.Fill),
						s.NoShrink(true),
						ui.Animate(theme.SidebarCollapseTransition),
						s.Dynamic(func() s.Attr {
							return s.Collapse(!st.InspectorOpen.Get())
						}),
					).
					IgnoreInput(func() bool { return !st.InspectorOpen.Get() }).
					AccessHidden(func() bool { return !st.InspectorOpen.Get() }).
					Children(func() {
						ui.Box().Style(s.Width(1), s.Height(s.Fill), s.Background(s.LightDark(s.RGBA(0, 0, 0, 0.06), s.RGBA(255, 255, 255, 0.06))), s.NoShrink(true))
						chrome.Inspector(st)
					})
			})

			// Floating bottom squircle glass player dock over scrolling content.
			chrome.PlayerBar(st)

			// Immersive Full View overlay with cover shader background (above workspace & dock, below dialogs).
			views.FullView(st)
		})

		// Overlays.
		views.OpenURLDialog(st)
		views.AuthDialog(st)
		views.PlaylistPickerDialog(st)
		views.PlaylistCreateDialog(st)
		views.PlaylistEditDialog(st)
		views.EqualizerDialog(st)
		ui.ToastViewport(func(v ui.Element) {
			v.Style(s.Position(s.Absolute), s.Bottom(theme.PlayerBarHeight+theme.PlayerBarBottomMargin+16), s.Right(20))
		})
	}
}

func registerShortcuts(st *state.Store, c *ui.Context) {
	ui.Shortcut(0, ui.KeySpace, func() {
		if st.Player != nil {
			st.Player.TogglePlayPause()
		}
	})
	ui.Shortcut(0, ui.KeyEscape, func() {
		if st.FullViewOpen.Peek() && !st.AnyDialogOpenPeek() && !c.FocusTakesText() {
			st.CloseFullView()
		}
	})
	ui.Shortcut(ui.Cmd|ui.Shift, ui.KeyF, func() {
		st.ToggleFullView()
	})
	ui.Shortcut(ui.Cmd, ui.KeyF, func() {
		st.Navigate(domain.Route{Kind: domain.RouteSearch, Title: "Search"})
	})
	ui.Shortcut(ui.Cmd, ui.Key1, func() {
		st.Navigate(domain.Route{Kind: domain.RouteHome, Title: "Home"})
	})
	ui.Shortcut(ui.Cmd, ui.Key2, func() {
		st.Navigate(domain.Route{Kind: domain.RouteCharts, Title: "Charts"})
	})
	ui.Shortcut(ui.Cmd, ui.Key3, func() {
		st.Navigate(domain.Route{Kind: domain.RouteMoods, Title: "Moods & Genres"})
	})
	ui.Shortcut(ui.Cmd, ui.Key4, func() {
		st.Navigate(domain.Route{Kind: domain.RouteFavorites, Title: "Favorites"})
	})
	ui.Shortcut(ui.Cmd, ui.KeyR, func() {
		st.RefreshCurrent()
	})
	ui.Shortcut(ui.Cmd, ui.KeyL, func() {
		st.ToggleInspectorTab(1)
	})
	ui.Shortcut(ui.Cmd, ui.KeyE, func() {
		st.OpenEqualizerDialog()
	})
	ui.Shortcut(ui.Cmd, ui.KeyO, func() {
		st.OpenURLDialog.Set(true)
	})
	ui.Shortcut(ui.Cmd, ui.KeyComma, func() {
		st.OpenSettings(0)
	})
	ui.Shortcut(ui.Cmd|ui.Shift, ui.KeyN, func() {
		st.OpenCreatePlaylistDialog()
	})
	ui.Shortcut(ui.Cmd, ui.KeyBracketLeft, func() {
		st.GoBack()
	})
	ui.Shortcut(ui.Cmd, ui.KeyBracketRight, func() {
		st.GoForward()
	})
	ui.Shortcut(ui.Cmd, ui.KeyRight, func() {
		if st.Player != nil {
			st.Player.Next()
		}
	})
	ui.Shortcut(ui.Cmd, ui.KeyLeft, func() {
		if st.Player != nil {
			st.Player.Prev()
		}
	})
	ui.Shortcut(ui.Cmd, ui.KeyUp, func() {
		if st.Player != nil {
			st.Player.SetVolume(min(st.Volume.Peek()+0.1, 1))
		}
	})
	ui.Shortcut(ui.Cmd, ui.KeyDown, func() {
		if st.Player != nil {
			st.Player.SetVolume(max(st.Volume.Peek()-0.1, 0))
		}
	})
}
