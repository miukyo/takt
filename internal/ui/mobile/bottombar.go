package mobile

import (
	"math"
	"time"

	"github.com/egoist/mygo/plugins/glass"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"takt/internal/domain"
	"takt/internal/state"
	"takt/internal/ui/icons"
	"takt/internal/ui/theme"
	"takt/plugins/squircleglass"
)

type mobileTabPillKey struct{ id *int }

var bottomBarGlass = squircleglass.Glass{
	CornerRadius:  31,
	BlurRadius:    22,
	BottomGlow:    0.80,
	BorderOpacity: 1.0,
}

var mobileActiveTabPillSurface = squircleglass.Surface{
	CornerRadius: 27,
	Fill:         s.LightDark(s.RGBA(0, 0, 0, 0.08), s.RGBA(255, 255, 255, 0.14)),
	Border:       s.Transparent,
	BottomGlow:   0,
}

type navTab struct {
	label string
	icon  *ui.SVG
}

var mobileNavTabs = []navTab{
	{label: "Home", icon: icons.Home},
	{label: "Explore", icon: icons.Moods},
	{label: "Library", icon: icons.Library},
	{label: "Search", icon: icons.Search},
}

func bottomChrome(
	st *state.Store,
	lastTab *ui.Signal[int],
	lastExploreKind *ui.Signal[domain.RouteKind],
	barBottomOffset ui.Reader[float32],
	bottomChromeHeight ui.Reader[float32],
	instantReveal bool,
) {
	ui.Box().
		Style(
			s.Position(s.Absolute),
			s.Bottom(0),
			s.Left(0),
			s.Right(0),
			s.Dynamic(func() s.Attr {
				return s.Height(bottomChromeHeight.Get() + 26)
			}),
		).
		PassThrough(true).
		Children(func() {
			// Soft bottom scroll edge fade underneath floating mini-player and pill nav bar.
			ui.Box().
				Style(
					s.Position(s.Absolute),
					s.Bottom(0),
					s.Left(0),
					s.Right(0),
					s.Dynamic(func() s.Attr {
						return s.Height(bottomChromeHeight.Get() + 24)
					}),
				).
				Material(glass.ScrollEdge{Bottom: true}).
				PassThrough(true)

			ui.Column().
				Style(
					s.Position(s.Absolute),
					s.Left(0),
					s.Right(0),
					s.Align(s.Center),
					s.Gap(theme.MobileMiniPlayerGap),
					s.Dynamic(func() s.Attr {
						return s.Bottom(barBottomOffset.Get())
					}),
				).
				PassThrough(true).
				Children(func() {
					MiniPlayer(st, instantReveal)
					BottomBar(st, lastTab, lastExploreKind, instantReveal)
				})
		})
}

// BottomBar renders BitChord's floating frosted pill navigation bar with a gliding
// spring active pill and horizontal drag scrubbing across the 4 primary tabs.
func BottomBar(st *state.Store, activeTab *ui.Signal[int], lastExploreKind *ui.Signal[domain.RouteKind], instantReveal bool) {
	pillKey := mobileTabPillKey{id: new(int)}
	pillTr := &ui.Transition{
		Animation:    ui.Animation{Spring: ui.SpringOptions{Duration: 280 * time.Millisecond, Bounce: 0.12}},
		Match:        pillKey,
		ScaleContent: true,
	}

	navigateTab := func(idx int) {
		switch idx {
		case 0:
			st.Navigate(domain.Route{Kind: domain.RouteHome, Title: "Home"})
		case 1:
			kind := lastExploreKind.Peek()
			title := "Moods & Genres"
			if kind == domain.RouteCharts {
				title = "Charts"
			}
			st.Navigate(domain.Route{Kind: kind, Title: title})
		case 2:
			st.Navigate(domain.Route{Kind: domain.RouteLibrary, Title: "Library"})
		case 3:
			st.Navigate(domain.Route{Kind: domain.RouteSearch, Title: "Search"})
		}
	}

	var barEl ui.Element
	var (
		dragging   bool
		dragStartX float32
		dragMoved  bool
		dragTab    int
	)

	ui.Box().
		Style(
			s.Width(s.Fill),
			s.Padding(0, theme.MobileNavBarGutter),
			s.Align(s.Center),
		).
		PassThrough(true).
		Children(func() {
			barStyle := []s.Attr{
				s.Width(s.Fill),
				s.MaxWidth(460),
				s.Height(theme.MobileNavBarHeight),
				s.Padding(4),
				s.Gap(4),
				s.Align(s.Stretch),
			}
			if !instantReveal {
				barStyle = append(barStyle, theme.MobileBarMotion)
			}
			barEl = ui.Row().
				Style(barStyle...).
				Material(bottomBarGlass).
				Role(ui.RoleTabList).
				Label("Main Navigation").
				DragAxis(s.Horizontal).
				OnPointer(func(ev ui.PointerEvent) {
					switch ev.Kind {
					case ui.PointerPress:
						if ev.Button != 0 {
							return
						}
						dragging = true
						dragMoved = false
						dragStartX = ev.Window.X
						dragTab = activeTab.Peek()
					case ui.PointerMove:
						if !dragging {
							return
						}
						if math.Abs(float64(ev.Window.X-dragStartX)) > 10 {
							dragMoved = true
						}
						if dragMoved {
							bounds := barEl.Bounds()
							if bounds.W > 0 {
								frac := (ev.Window.X - bounds.X) / bounds.W
								idx := int(frac * float32(len(mobileNavTabs)))
								idx = max(0, min(idx, len(mobileNavTabs)-1))
								if idx != dragTab {
									dragTab = idx
									activeTab.Set(idx)
								}
							}
						}
					case ui.PointerRelease, ui.PointerCancel:
						if !dragging {
							return
						}
						moved := dragMoved
						target := dragTab
						dragging = false
						dragMoved = false
						if ev.Kind == ui.PointerRelease && moved {
							navigateTab(target)
						}
					}
				})

			barEl.Children(func() {
				for i, tab := range mobileNavTabs {
					idx := i
					t := tab
					isSelected := func() bool { return activeTab.Get() == idx }
					ui.ButtonBase().
						Style(
							s.Position(s.Relative),
							s.Width(0),
							s.Grow(1),
							s.Height(s.Fill),
							s.Direction(s.Vertical),
							s.Align(s.Center),
							s.Justify(s.Center),
							s.Gap(2),
							s.Cursor(s.CursorPointer),
						).
						Role(ui.RoleTab).
						Label(t.label).
						Checked(isSelected).
						OnClick(func() {
							activeTab.Set(idx)
							navigateTab(idx)
						}).
						Children(func() {
							// Gliding spring-animated selection pill behind active tab.
							ui.Show(isSelected, func() {
								ui.Box().
									Style(
										s.Position(s.Absolute),
										s.Top(0),
										s.Right(0),
										s.Bottom(0),
										s.Left(0),
										ui.Animate(pillTr),
									).
									Material(mobileActiveTabPillSurface).
									PassThrough(true)
							})

							ui.Icon(t.icon).Style(
								s.Width(22),
								s.Height(22),
								ui.Animate(theme.IconBtnTransition),
								s.Dynamic(func() s.Attr {
									if isSelected() {
										return s.Of(s.TextColor(theme.AccentLink), s.Scale(1.06))
									}
									return s.Of(s.TextColor(s.Palette.TextMuted), s.Scale(1.0))
								}),
							)
							ui.Text(t.label).Style(
								s.FontSize(10),
								s.SingleLine(true),
								ui.Animate(theme.ColorTransition),
								s.Dynamic(func() s.Attr {
									if isSelected() {
										return s.Of(s.FontWeight(s.Semibold), s.TextColor(theme.AccentLink))
									}
									return s.Of(s.FontWeight(s.Medium), s.TextColor(s.Palette.TextMuted))
								}),
							)
						})
				}
			})
		})
}
