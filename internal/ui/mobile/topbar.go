package mobile

import (
	"github.com/egoist/mygo/plugins/glass"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"takt/internal/domain"
	"takt/internal/state"
	"takt/internal/ui/components"
	"takt/internal/ui/icons"
	"takt/internal/ui/theme"
	"takt/plugins/squircleglass"
)

var mobileTopGlass = squircleglass.Glass{
	CornerRadius:  22,
	BlurRadius:    18,
	BottomGlow:    0.65,
	BorderOpacity: 1.0,
	Interactive:   true,
}

var mobileTopIconBtnSurface = squircleglass.Surface{
	CornerRadius: 18,
	Fill:         s.Transparent,
	HoverFill:    theme.ControlHover,
	PressedFill:  s.Palette.SurfacePressed,
	Border:       s.Transparent,
	BottomGlow:   0,
}

func showRefreshAction(kind domain.RouteKind) bool {
	switch kind {
	case domain.RouteHome, domain.RouteMoods, domain.RouteCharts, domain.RouteBrowse:
		return true
	default:
		return false
	}
}

// TopBar renders BitChord's transparent floating top chrome: a circular frosted Back
// button on pushed routes and a trailing frosted pill for Refresh, Settings, and Account.
func TopBar(st *state.Store) {
	c := ui.Current()
	safe := c.SafeArea()

	ui.Box().
		Style(
			s.Position(s.Absolute),
			s.Top(0),
			s.Left(0),
			s.Right(0),
			s.Dynamic(func() s.Attr {
				return s.Height(safe.Get().Top + theme.MobileTopBarHeight + 12)
			}),
		).
		PassThrough(true).
		Children(func() {
			// Soft top scroll edge fade underneath floating controls.
			ui.Box().
				Style(
					s.Position(s.Absolute),
					s.Top(0),
					s.Left(0),
					s.Right(0),
					s.Dynamic(func() s.Attr {
						return s.Height(safe.Get().Top + theme.MobileTopBarHeight + 10)
					}),
				).
				Material(glass.ScrollEdge{}).
				PassThrough(true)

			ui.Row().
				Style(
					s.Position(s.Absolute),
					s.Left(theme.MobilePageGutter),
					s.Right(theme.MobilePageGutter),
					s.Height(theme.MobileTopBarHeight),
					s.Align(s.Center),
					s.Gap(8),
					s.Dynamic(func() s.Attr {
						return s.Top(safe.Get().Top + 4)
					}),
				).
				PassThrough(true).
				Children(func() {
					// Leading circular floating Back button on pushed routes.
					ui.Show(func() bool { return !isRootTab(st.Route.Get().Kind) }, func() {
						ui.ButtonBase().
							Style(
								s.Width(theme.MobileTopControlSize),
								s.Height(theme.MobileTopControlSize),
								s.Align(s.Center),
								s.Justify(s.Center),
								s.NoShrink(true),
								s.Cursor(s.CursorPointer),
								theme.IconBtnMotion,
							).
							Material(mobileTopGlass).
							Label("Back").
							OnClick(func() {
								if st.CanBack() {
									st.GoBack()
									return
								}
								st.Navigate(domain.Route{Kind: domain.RouteHome, Title: "Home"})
							}).
							Children(func() {
								ui.Icon(icons.ChevronLeft).Style(
									s.Width(20),
									s.Height(20),
									s.TextColor(s.Palette.Text),
								)
							})
					})

					ui.Box().Style(s.Grow(1), s.Height(s.Fill)).PassThrough(true)

					// Trailing floating frosted pill for quick actions.
					ui.Row().
						Style(
							s.Height(theme.MobileTopControlSize),
							s.Padding(0, 4),
							s.Gap(2),
							s.Align(s.Center),
							s.NoShrink(true),
						).
						Material(mobileTopGlass).
						Children(func() {
							ui.Show(func() bool { return showRefreshAction(st.Route.Get().Kind) }, func() {
								topBarIconButton(icons.Refresh, "Refresh", func() {
									st.RefreshCurrent()
								})
							})
							ui.Show(func() bool { return st.Route.Get().Kind != domain.RouteSettings }, func() {
								topBarIconButton(icons.Settings, "Settings", func() {
									st.OpenSettings(0)
								})
							})
							mobileAccountButton(st)
						})
				})
		})
}

func topBarIconButton(ic *ui.SVG, label string, onClick func()) {
	ui.ButtonBase().
		Style(
			s.Width(36),
			s.Height(36),
			s.Align(s.Center),
			s.Justify(s.Center),
			s.Cursor(s.CursorPointer),
			theme.IconBtnMotion,
		).
		Material(mobileTopIconBtnSurface).
		Label(label).
		OnClick(onClick).
		Children(func() {
			ui.Icon(ic).Style(s.Width(18), s.Height(18), s.TextColor(s.Palette.Text))
		})
}

func mobileAccountButton(st *state.Store) {
	ui.DynamicOn(
		func() domain.AccountInfo {
			if acct := st.Account.Get(); acct != nil {
				return *acct
			}
			return domain.AccountInfo{}
		},
		func(acct domain.AccountInfo) {
			signedIn := acct.Name != ""
			ui.ButtonBase().
				Style(
					s.Width(36),
					s.Height(36),
					s.Align(s.Center),
					s.Justify(s.Center),
					s.Cursor(s.CursorPointer),
					theme.IconBtnMotion,
				).
				Material(mobileTopIconBtnSurface).
				Label("Account").
				OnClick(st.OpenAuthDialog).
				Children(func() {
					if signedIn && acct.AvatarURL != "" {
						components.LiveAvatar(st.Art, func() string {
							if a := st.Account.Get(); a != nil {
								return a.AvatarURL
							}
							return ""
						}, 28)
					} else {
						col := s.Palette.Text
						if signedIn {
							col = theme.AccentLink
						}
						ui.Icon(icons.User).Style(s.Width(18), s.Height(18), s.TextColor(col))
					}
				})
		},
	)
}
