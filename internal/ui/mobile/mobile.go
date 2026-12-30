package mobile

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"takt/internal/domain"
	"takt/internal/state"
	"takt/internal/ui/desktop"
	"takt/internal/ui/theme"
)

const softKeyboardThreshold = float32(120)

type sheetChromeState struct {
	dragging *ui.Signal[bool]
	settled  *ui.Signal[bool]
	mode     *ui.Signal[int]
}

func isRootTab(kind domain.RouteKind) bool {
	switch kind {
	case domain.RouteHome, domain.RouteMoods, domain.RouteCharts, domain.RouteLibrary, domain.RouteSearch:
		return true
	default:
		return false
	}
}

func tabIndexForRoute(kind domain.RouteKind) int {
	switch kind {
	case domain.RouteHome:
		return 0
	case domain.RouteMoods, domain.RouteCharts:
		return 1
	case domain.RouteLibrary, domain.RouteFavorites, domain.RouteRecent,
		domain.RouteLibraryAlbums, domain.RouteLibraryArtists,
		domain.RouteLibrarySongs, domain.RouteLibraryPlaylists,
		domain.RouteSpotify, domain.RouteSpotifyPlaylist:
		return 2
	case domain.RouteSearch:
		return 3
	default:
		return -1
	}
}

// View renders the BitChord-inspired mobile shell: full-bleed scrolling pages,
// floating frosted top bar, floating frosted pill mini-player above a floating
// pill bottom tab bar, and a full-screen Now Playing sheet with synced lyrics and queue.
func View(st *state.Store) {
	c := ui.Current()
	safe := c.SafeArea()

	initialTab := tabIndexForRoute(st.Route.Peek().Kind)
	if initialTab < 0 {
		initialTab = 0
	}
	lastTab := ui.NewSignal(initialTab)
	initialExploreKind := domain.RouteMoods
	if cur := st.Route.Peek().Kind; cur == domain.RouteCharts || cur == domain.RouteMoods {
		initialExploreKind = cur
	}
	lastExploreKind := ui.NewSignal(initialExploreKind)

	sheetChrome := &sheetChromeState{
		dragging: ui.NewSignal(false),
		settled:  ui.NewSignal(false),
		mode:     ui.NewSignal(0),
	}
	useDesktopFullView := ui.NewMemo(func() bool {
		return isTabletWidth(c.Size().Get().Width)
	})
	keepAwake := false
	applyKeepAwake := func(on bool) {
		if keepAwake == on {
			return
		}
		keepAwake = on
		setKeepScreenOn(on)
	}
	lyricsVisible := ui.NewMemo(func() bool {
		fullOpen := st.FullViewOpen.Get()
		wide := useDesktopFullView.Get()
		m := sheetChrome.mode.Get()
		tab := st.FullViewTab.Get()
		return fullOpen && ((wide && tab == 0) || (!wide && m == 1))
	})
	ui.Effect(func() {
		applyKeepAwake(lyricsVisible.Get())
	})
	ui.Watch(lyricsVisible.Get, func(on, _ bool) {
		st.SetLyricsVisible(on)
	})
	ui.AfterFrame(func() {
		st.SetLyricsVisible(lyricsVisible.Peek())
	})
	var openSettleCancel func()
	ui.OnCleanup(func() {
		applyKeepAwake(false)
		st.SetLyricsVisible(false)
		if openSettleCancel != nil {
			openSettleCancel()
			openSettleCancel = nil
		}
		if st.AudioOutputSheetOpen.Peek() {
			st.CloseAudioOutputSheet()
		}
	})
	scheduleOpenSettle := func() {
		if openSettleCancel != nil {
			openSettleCancel()
		}
		openSettleCancel = c.After(theme.MobileSheetOpenSettleDuration, func() {
			openSettleCancel = nil
			if st.FullViewOpen.Peek() {
				sheetChrome.settled.Set(true)
			}
		})
	}
	ui.Watch(st.FullViewOpen.Get, func(open, _ bool) {
		if openSettleCancel != nil {
			openSettleCancel()
			openSettleCancel = nil
		}
		if open {
			sheetChrome.dragging.Set(false)
			sheetChrome.settled.Set(false)
			scheduleOpenSettle()
			return
		}
		sheetChrome.dragging.Set(false)
		sheetChrome.settled.Set(false)
	})

	ui.Watch(func() domain.Route { return st.Route.Get() }, func(r, prev domain.Route) {
		if idx := tabIndexForRoute(r.Kind); idx >= 0 {
			lastTab.Set(idx)
		}
		if r.Kind == domain.RouteCharts || r.Kind == domain.RouteMoods {
			lastExploreKind.Set(r.Kind)
		}
		if r != prev && st.FullViewOpen.Peek() {
			st.CloseFullView()
		}
	})

	// Escape / hardware back dismisses Now Playing first, then pops navigation stack.
	canHandleBack := func() bool {
		if st.FullViewOpen.Get() {
			return true
		}
		return st.HistoryIdx.Get() > 0 && !isRootTab(st.Route.Get().Kind)
	}
	handleBack := func() {
		if st.AnyDialogOpenPeek() || c.FocusTakesText() {
			return
		}
		if st.FullViewOpen.Peek() {
			if !useDesktopFullView.Peek() && sheetChrome.mode.Peek() != 0 {
				c.Post(func() { sheetChrome.mode.Set(0) })
				return
			}
			st.CloseFullView()
			return
		}
		if st.CanBack() && !isRootTab(st.Route.Peek().Kind) {
			st.GoBack()
		}
	}
	ui.Show(canHandleBack, func() {
		ui.Shortcut(0, ui.KeyEscape, handleBack)
		ui.Shortcut(0, ui.KeyBack, handleBack)
	})

	barBottomOffset := ui.NewMemo(func() float32 {
		b := max(safe.Get().Bottom, float32(10))
		return b + theme.MobileNavBarLift
	})

	bottomChromeHeight := ui.NewMemo(func() float32 {
		h := barBottomOffset.Get() + theme.MobileNavBarHeight
		if st.CurrentTrack.Get() != nil {
			h += theme.MobileMiniPlayerGap + theme.MobileMiniPlayerHeight
		}
		return h
	})

	keyboardVisible := ui.NewMemo(func() bool {
		return safe.Get().Bottom <= softKeyboardThreshold
	})

	chromeSuppressed := ui.NewMemo(func() bool {
		fullOpen := st.FullViewOpen.Get()
		wide := useDesktopFullView.Get()
		settled := sheetChrome.settled.Get()
		dragging := sheetChrome.dragging.Get()
		if !fullOpen {
			return false
		}
		if wide {
			return true
		}
		return settled && !dragging
	})

	chromeVisible := ui.NewMemo(func() bool {
		return keyboardVisible.Get() && !chromeSuppressed.Get()
	})

	bottomInset := ui.NewMemo(func() float32 {
		if !keyboardVisible.Get() {
			return safe.Get().Bottom + 20
		}
		return bottomChromeHeight.Get() + 20
	})

	// Position(Absolute) bypasses MyGo's default root safe-area padding so content
	// bleeds edge-to-edge behind system bars and mobile views apply SafeArea once.
	ui.Box().Style(
		s.Position(s.Absolute),
		s.Top(0),
		s.Right(0),
		s.Bottom(0),
		s.Left(0),
		s.Overflow(s.Clip),
		s.Background(s.Palette.Background),
	).Children(func() {
		// Full-bleed page stage scrolling underneath floating top and bottom glass chrome.
		ui.Box().Style(
			s.Width(s.Fill),
			s.Height(s.Fill),
			s.Position(s.Relative),
			s.Overflow(s.Clip),
			s.Background(s.Palette.Background),
			s.Dynamic(func() s.Attr {
				ins := safe.Get()
				return s.Padding(0, ins.Right, 0, ins.Left)
			}),
		).Children(func() {
			ui.DynamicOn(
				func() domain.Route { return st.Route.Get() },
				func(r domain.Route) {
					switch r.Kind {
					case domain.RouteHome, domain.RouteBrowse:
						Home(st, r, bottomInset)
					case domain.RouteMoods, domain.RouteCharts:
						Explore(st, r, bottomInset)
					case domain.RouteLibrary, domain.RouteFavorites, domain.RouteRecent,
						domain.RouteLibraryAlbums, domain.RouteLibraryArtists,
						domain.RouteLibrarySongs, domain.RouteLibraryPlaylists:
						Library(st, r.Kind, bottomInset)
					case domain.RouteSpotify, domain.RouteSpotifyPlaylist:
						Spotify(st, r, bottomInset)
					case domain.RouteSearch:
						Search(st, bottomInset)
					case domain.RouteAlbum, domain.RouteArtist, domain.RoutePlaylist, domain.RoutePodcast:
						Detail(st, r, bottomInset)
					case domain.RouteSettings:
						Settings(st, bottomInset)
					}
				},
			)
		})

		// Floating top bar with the root wordmark or Back button and trailing glass pill.
		TopBar(st)

		// Floating frosted bottom stack (MiniPlayer above floating pill BottomBar).
		ui.Show(chromeVisible.Get, func() {
			bottomChrome(st, lastTab, lastExploreKind, barBottomOffset, bottomChromeHeight, sheetChrome.dragging.Peek())
		})

		// Full-screen Now Playing sheet on phones, desktop FullView on tablets.
		ui.Show(
			useDesktopFullView.Get,
			func() { desktop.FullView(st) },
			func() { NowPlaying(st, sheetChrome) },
		)
	})

	audioOutputSheet(st)

	ui.ToastViewport(func(v ui.Element) {
		v.Style(
			s.Position(s.Absolute),
			s.Left(16),
			s.Right(16),
			s.Align(s.Center),
			s.Dynamic(func() s.Attr {
				if !chromeVisible.Get() {
					return s.Bottom(max(safe.Get().Bottom, float32(16)) + 12)
				}
				return s.Bottom(bottomChromeHeight.Get() + 14)
			}),
		)
	})
}

func mobileTopInset(safe ui.Reader[ui.Insets]) float32 {
	return safe.Get().Top + theme.MobileTopBarHeight + 10
}

func mobileBottomPadding(bottomInset ui.Reader[float32]) float32 {
	return bottomInset.Get()
}
