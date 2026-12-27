package desktop

import (
	"github.com/egoist/mygo"

	"takt/internal/domain"
	"takt/internal/state"
)

// BuildMenu constructs the native application menu bar mirroring toolbar and navigation actions.
func BuildMenu(st *state.Store) *mygo.Menu {
	return buildMenu(st, nil)
}

// BuildMenuWithUpdateItem constructs the native menu and inserts the updater's
// check-for-updates item after Settings.
func BuildMenuWithUpdateItem(st *state.Store, updateItem *mygo.MenuItem) *mygo.Menu {
	return buildMenu(st, updateItem)
}

func buildMenu(st *state.Store, updateItem *mygo.MenuItem) *mygo.Menu {
	fileItems := []*mygo.MenuItem{
		{
			Label:       "Open URL…",
			Accelerator: "CmdOrCtrl+O",
			Click: func(*mygo.MenuItem, *mygo.Window) {
				st.Post(func() { st.OpenURLDialog.Set(true) })
			},
		},
		{
			Label:       "New Playlist…",
			Accelerator: "CmdOrCtrl+Shift+N",
			Click: func(*mygo.MenuItem, *mygo.Window) {
				st.Post(st.OpenCreatePlaylistDialog)
			},
		},
		{
			Label: "Account / Sign In…",
			Click: func(*mygo.MenuItem, *mygo.Window) {
				st.Post(st.OpenAuthDialog)
			},
		},
		{
			Label:       "Settings…",
			Accelerator: "CmdOrCtrl+,",
			Click: func(*mygo.MenuItem, *mygo.Window) {
				st.Post(func() { st.OpenSettings(0) })
			},
		},
	}
	if updateItem != nil {
		fileItems = append(fileItems, updateItem)
	}
	fileItems = append(fileItems,
		&mygo.MenuItem{
			Label:       "Search",
			Accelerator: "CmdOrCtrl+F",
			Click: func(*mygo.MenuItem, *mygo.Window) {
				st.Post(func() { st.Navigate(domain.Route{Kind: domain.RouteSearch, Title: "Search"}) })
			},
		},
		mygo.Separator(),
		&mygo.MenuItem{Role: mygo.RoleClose},
	)

	return mygo.NewMenu([]*mygo.MenuItem{
		{Role: mygo.RoleAppMenu},
		{
			Label:   "File",
			Submenu: fileItems,
		},
		{Role: mygo.RoleEditMenu},
		{
			Label: "Controls",
			Submenu: []*mygo.MenuItem{
				{
					Label: "Play / Pause",
					Click: func(*mygo.MenuItem, *mygo.Window) {
						if st.Player != nil {
							st.Player.TogglePlayPause()
						}
					},
				},
				{
					Label:       "Next Track",
					Accelerator: "CmdOrCtrl+Right",
					Click: func(*mygo.MenuItem, *mygo.Window) {
						if st.Player != nil {
							st.Player.Next()
						}
					},
				},
				{
					Label:       "Previous Track",
					Accelerator: "CmdOrCtrl+Left",
					Click: func(*mygo.MenuItem, *mygo.Window) {
						if st.Player != nil {
							st.Player.Prev()
						}
					},
				},
				mygo.Separator(),
				{
					Label: "Toggle Shuffle",
					Click: func(*mygo.MenuItem, *mygo.Window) {
						if st.Player != nil {
							st.Player.ToggleShuffle()
						}
					},
				},
				{
					Label: "Cycle Repeat Mode",
					Click: func(*mygo.MenuItem, *mygo.Window) {
						if st.Player != nil {
							st.Player.CycleRepeat()
						}
					},
				},
				mygo.Separator(),
				{
					Label:       "Increase Volume",
					Accelerator: "CmdOrCtrl+Up",
					Click: func(*mygo.MenuItem, *mygo.Window) {
						if st.Player != nil {
							st.Player.SetVolume(min(st.Player.Snapshot().Volume+0.1, 1))
						}
					},
				},
				{
					Label:       "Decrease Volume",
					Accelerator: "CmdOrCtrl+Down",
					Click: func(*mygo.MenuItem, *mygo.Window) {
						if st.Player != nil {
							st.Player.SetVolume(max(st.Player.Snapshot().Volume-0.1, 0))
						}
					},
				},
				{
					Label: "Toggle Mute",
					Click: func(*mygo.MenuItem, *mygo.Window) {
						if st.Player != nil {
							st.Player.ToggleMute()
						}
					},
				},
			},
		},
		{
			Label: "View",
			Submenu: []*mygo.MenuItem{
				{
					Label:       "Home",
					Accelerator: "CmdOrCtrl+1",
					Click: func(*mygo.MenuItem, *mygo.Window) {
						st.Post(func() { st.Navigate(domain.Route{Kind: domain.RouteHome, Title: "Home"}) })
					},
				},
				{
					Label:       "Charts",
					Accelerator: "CmdOrCtrl+2",
					Click: func(*mygo.MenuItem, *mygo.Window) {
						st.Post(func() { st.Navigate(domain.Route{Kind: domain.RouteCharts, Title: "Charts"}) })
					},
				},
				{
					Label:       "Moods & Genres",
					Accelerator: "CmdOrCtrl+3",
					Click: func(*mygo.MenuItem, *mygo.Window) {
						st.Post(func() { st.Navigate(domain.Route{Kind: domain.RouteMoods, Title: "Moods & Genres"}) })
					},
				},
				{
					Label:       "Favorites",
					Accelerator: "CmdOrCtrl+4",
					Click: func(*mygo.MenuItem, *mygo.Window) {
						st.Post(func() { st.Navigate(domain.Route{Kind: domain.RouteFavorites, Title: "Favorites"}) })
					},
				},
				mygo.Separator(),
				{
					Label:       "Back",
					Accelerator: "CmdOrCtrl+[",
					Click: func(*mygo.MenuItem, *mygo.Window) {
						st.Post(st.GoBack)
					},
				},
				{
					Label:       "Forward",
					Accelerator: "CmdOrCtrl+]",
					Click: func(*mygo.MenuItem, *mygo.Window) {
						st.Post(st.GoForward)
					},
				},
				{
					Label:       "Refresh",
					Accelerator: "CmdOrCtrl+R",
					Click: func(*mygo.MenuItem, *mygo.Window) {
						st.Post(st.RefreshCurrent)
					},
				},
				mygo.Separator(),
				{
					Label: "Toggle Sidebar",
					Click: func(*mygo.MenuItem, *mygo.Window) {
						st.Post(func() { st.SidebarCollapsed.Set(!st.SidebarCollapsed.Peek()) })
					},
				},
				{
					Label: "Show Up Next",
					Click: func(*mygo.MenuItem, *mygo.Window) {
						st.Post(func() { st.ToggleInspectorTab(0) })
					},
				},
				{
					Label:       "Show Lyrics",
					Accelerator: "CmdOrCtrl+L",
					Click: func(*mygo.MenuItem, *mygo.Window) {
						st.Post(func() { st.ToggleInspectorTab(1) })
					},
				},
				{
					Label:       "Full View",
					Accelerator: "CmdOrCtrl+Shift+F",
					Click: func(*mygo.MenuItem, *mygo.Window) {
						st.Post(st.ToggleFullView)
					},
				},
			},
		},
		{Role: mygo.RoleWindowMenu},
	})
}
