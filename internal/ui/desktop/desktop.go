package desktop

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"takt/internal/domain"
	"takt/internal/state"
	"takt/internal/ui/theme"
)

func contentTopPad(c *ui.Context) float32 {
	return theme.ContentTopPad + c.SafeArea().Get().Top
}

func contentBottomPad(c *ui.Context) float32 {
	return theme.ContentBottomPad + c.SafeArea().Get().Bottom
}

func renderMainStage(st *state.Store) {
	ui.DynamicOn(
		func() domain.Route { return st.Route.Get() },
		func(r domain.Route) {
			switch r.Kind {
			case domain.RouteHome, domain.RouteCharts, domain.RouteMoods, domain.RouteBrowse:
				Browse(st, r)
			case domain.RouteSearch:
				Search(st)
			case domain.RouteLibrary:
				Library(st, domain.RouteFavorites)
			case domain.RouteFavorites, domain.RouteRecent,
				domain.RouteLibraryAlbums, domain.RouteLibraryArtists,
				domain.RouteLibrarySongs, domain.RouteLibraryPlaylists:
				Library(st, r.Kind)
			case domain.RouteAlbum, domain.RouteArtist, domain.RoutePlaylist, domain.RoutePodcast:
				Detail(st, r)
			case domain.RouteSpotify, domain.RouteSpotifyPlaylist:
				Spotify(st, r)
			case domain.RouteSettings:
				Settings(st)
			}
		},
	)
}

// View renders the desktop workspace shell: collapsible sidebar, main stage with
// floating glass TopBar, collapsible right Inspector, floating bottom PlayerBar,
// FullView overlay, desktop keyboard shortcuts, and desktop ToastViewport.
func View(st *state.Store) {
	c := ui.Current()

	// Collapse sidebar automatically when window becomes narrow.
	sidebarVisible := ui.NewMemo(func() bool {
		if c.Size().Get().Width < theme.MinSidebarSize {
			return false
		}
		return !st.SidebarCollapsed.Get()
	})

	lyricsVisible := ui.NewMemo(func() bool {
		return (st.FullViewOpen.Get() && st.FullViewTab.Get() == 0) ||
			(st.InspectorOpen.Get() && st.InspectorTab.Get() == 1)
	})
	ui.Watch(lyricsVisible.Get, func(on, _ bool) {
		st.SetLyricsVisible(on)
	})
	ui.AfterFrame(func() {
		st.SetLyricsVisible(lyricsVisible.Peek())
	})
	ui.OnCleanup(func() {
		st.SetLyricsVisible(false)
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
					Sidebar(st)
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
				renderMainStage(st)
				TopBar(st)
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
					Inspector(st)
				})
		})

		// Floating bottom squircle glass player dock over scrolling content.
		ui.Show(func() bool { return !st.FullViewOpen.Get() }, func() {
			PlayerBar(st)
		})

		// Immersive Full View overlay with cover shader background (above workspace & dock, below dialogs).
		FullView(st)
	})

	ui.ToastViewport(func(v ui.Element) {
		v.Style(s.Position(s.Absolute), s.Bottom(theme.PlayerBarHeight+theme.PlayerBarBottomMargin+16), s.Right(20))
	})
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
