package mobile

import (
	"fmt"
	"math"

	"github.com/egoist/mygo/plugins/glass"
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

// TopBar renders the floating wordmark or Back button and the trailing quick-action pill.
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
					ui.Show(func() bool { return isRootTab(st.Route.Get().Kind) }, func() {
						ui.Dynamic(func() {
							logoBytes := assets.SidebarLogoPNG
							if !c.Theme().Dark {
								logoBytes = assets.SidebarLogoBlackPNG
							}
							logo, _ := ui.DecodeBitmap(logoBytes)
							ui.Image(logo).Fit(ui.Contain).Style(s.Width(86), s.Height(30))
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
							ui.Show(st.HasAndroidUpdateAvailable, func() {
								mobileUpdateButton(st)
							})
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

func mobileUpdateButton(st *state.Store) {
	btn := ui.ButtonBase().
		Style(
			s.Width(36),
			s.Height(36),
			s.Align(s.Center),
			s.Justify(s.Center),
			s.Cursor(s.CursorPointer),
			theme.IconBtnMotion,
		).
		Material(mobileTopIconBtnSurface).
		Label("Update available").
		OnClick(st.OpenUpdateDialog)

	btn.Draw(func(p *ui.Painter, r ui.Rect) {
		up := st.AppUpdate.Peek()
		if up.Phase != domain.UpdateDownloading {
			return
		}
		cx := r.X + r.W/2
		cy := r.Y + r.H/2
		rad := min(r.W, r.H)/2 - 5
		if rad <= 2 {
			return
		}
		trackCol := s.LightDark(s.RGBA(200, 30, 62, 0.22), s.RGBA(255, 92, 119, 0.26))
		accentCol := s.LightDark(s.Hex("#c81e3e"), s.Hex("#ff5c77"))

		var track ui.Path
		track.Circle(cx, cy, rad)
		p.StrokePath(&track, 2.2, trackCol)

		frac := up.Progress
		if frac > 1 {
			frac = 1
		}
		if frac > 0 {
			steps := max(int(math.Ceil(float64(frac)*40)), 2)
			var arc ui.Path
			arc.Cap(ui.RoundCap)
			start := -math.Pi / 2
			sweep := float64(frac) * 2 * math.Pi
			for i := 0; i <= steps; i++ {
				t := float64(i) / float64(steps)
				ang := start + sweep*t
				x := cx + rad*float32(math.Cos(ang))
				y := cy + rad*float32(math.Sin(ang))
				if i == 0 {
					arc.MoveTo(x, y)
				} else {
					arc.LineTo(x, y)
				}
			}
			p.StrokePath(&arc, 2.2, accentCol)
		}
	})
	ui.Watch(
		func() domain.UpdateState { return st.AppUpdate.Get() },
		func(_, _ domain.UpdateState) { btn.Repaint() },
	)

	btn.Children(func() {
		ui.Show(
			func() bool { return st.AppUpdate.Get().Phase == domain.UpdateDownloading },
			func() {
				ui.Text(func() string {
					pct := int(st.AppUpdate.Get().Progress * 100)
					if pct > 100 {
						pct = 100
					}
					return fmt.Sprintf("%d", pct)
				}).Style(s.FontSize(9), s.FontWeight(s.Semibold), s.TextColor(theme.AccentLink), s.NoWrap(true))
			},
			func() {
				ui.Icon(icons.Download).Style(s.Width(18), s.Height(18), s.TextColor(theme.AccentLink))
			},
		)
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
