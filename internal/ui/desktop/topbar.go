package desktop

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

var islandGlass = squircleglass.Glass{
	CornerRadius: theme.RadiusIsland,
	BlurRadius:   18,
	BottomGlow:   0.75,
	Interactive:  true,
}

// TopBar renders split left and right floating squircle glass islands with an open drag center.
func TopBar(st *state.Store) ui.Element {
	c := ui.Current()
	return ui.Box().
		Style(
			s.Position(s.Absolute),
			s.Top(0),
			s.Left(0),
			s.Right(0),
			s.Dynamic(func() s.Attr {
				return s.Height(theme.ContentTopPad - 4 + c.SafeArea().Get().Top)
			}),
		).
		PassThrough(true).
		Children(func() {
			// Soft scroll edge fade underneath the floating islands.
			ui.Box().
				Style(
					s.Position(s.Absolute),
					s.Top(0),
					s.Left(0),
					s.Right(0),
					s.Dynamic(func() s.Attr {
						return s.Height(theme.ContentTopPad - 4 + c.SafeArea().Get().Top)
					}),
				).
				Material(glass.ScrollEdge{}).
				PassThrough(true)

			// Split top row; native caption-button clearance collapses smoothly while the right sidebar is open.
			ui.Row().
				Style(
					s.Width(s.Fill),
					s.Dynamic(func() s.Attr {
						safeTop := c.SafeArea().Get().Top
						return s.Of(
							s.Height(theme.TopBarHeight+safeTop),
							s.Padding(8+safeTop, 14, 0, 14),
						)
					}),
					s.Align(s.Center),
					s.Gap(8),
				).
				PassThrough(true).
				Children(func() {
					// Left floating squircle glass surface: sidebar & history controls.
					ui.Row().
						Style(
							s.Height(34),
							s.Padding(0, 4),
							s.Gap(2),
							s.Align(s.Center),
							s.NoShrink(true),
							s.Cursor(s.CursorDefault),
						).
						Material(islandGlass).
						Children(func() {
							components.IconButton(icons.Sidebar, "Toggle Sidebar", components.IconButtonOptions{
								Size:     26,
								IconSize: 14,
								Radius:   13,
								OnClick: func() {
									st.SidebarCollapsed.Set(!st.SidebarCollapsed.Peek())
								},
							})
							components.IconButton(icons.ChevronLeft, "Back", components.IconButtonOptions{
								Size:     26,
								IconSize: 14,
								Radius:   13,
								Disabled: func() bool { return !st.CanBack() },
								OnClick:  func() { st.GoBack() },
							})
							components.IconButton(icons.ChevronRight, "Forward", components.IconButtonOptions{
								Size:     26,
								IconSize: 14,
								Radius:   13,
								Disabled: func() bool { return !st.CanForward() },
								OnClick:  func() { st.GoForward() },
							})
						})

					// Open transparent drag strip separating the left and right glass islands.
					ui.Box().
						Style(s.Grow(1), s.Height(s.Fill)).
						DragWindow()

					// Right floating squircle glass surface: quick search & open link actions.
					ui.Row().
						Style(
							s.Height(34),
							s.Padding(0, 4),
							s.Gap(2),
							s.Align(s.Center),
							s.NoShrink(true),
							s.Cursor(s.CursorDefault),
						).
						Material(islandGlass).
						Children(func() {
							components.IconButton(icons.Search, "Quick Search", components.IconButtonOptions{
								Size:     26,
								IconSize: 14,
								Radius:   13,
								OnClick: func() {
									st.Navigate(domain.Route{Kind: domain.RouteSearch, Title: "Search"})
								},
							})
							components.IconButton(icons.Settings, "Settings", components.IconButtonOptions{
								Size:     26,
								IconSize: 14,
								Radius:   13,
								OnClick: func() {
									st.OpenSettings(0)
								},
							})
							accountButton(st)
						})

					// Collapsing right inset clearing native window caption buttons while the right sidebar is closed.
					ui.Box().
						Style(
							s.Height(1),
							s.NoShrink(true),
							ui.Animate(theme.SidebarCollapseTransition),
							s.Dynamic(func() s.Attr {
								tb := c.TitleBar().Get()
								w := float32(0)
								if tb.Right > 0 {
									w = max(tb.Right-14, 0)
								}
								return s.Of(s.Width(w), s.Collapse(st.InspectorOpen.Get() || w == 0))
							}),
						).
						PassThrough(true)
				})
		})
}

func accountButton(st *state.Store) {
	ui.DynamicOn(
		func() domain.AccountInfo {
			if acct := st.Account.Get(); acct != nil {
				return *acct
			}
			return domain.AccountInfo{}
		},
		func(acct domain.AccountInfo) {
			signedIn := acct.Name != ""
			tip := "Sign in to YouTube Music"
			if signedIn {
				tip = "Account · " + acct.Name
			}
			btn := ui.ButtonBase().
				Style(
					s.Width(26),
					s.Height(26),
					s.Cursor(s.CursorDefault),
					theme.IconBtnMotion,
				).
				Label("Account").
				Tooltip(tip).
				OnClick(st.OpenAuthDialog)

			btn.Draw(func(p *ui.Painter, r ui.Rect) {
				if !p.Hovered() && !p.Pressed() {
					return
				}
				fill := theme.ControlHover
				if p.Pressed() {
					fill = s.Palette.SurfacePressed
				}
				squircleglass.PaintSurface(p, r, squircleglass.Surface{
					CornerRadius: 13,
					Fill:         fill,
					BottomGlow:   0,
				})
			})

			btn.Children(func() {
				if signedIn && acct.AvatarURL != "" {
					components.LiveAvatar(st.Art, func() string {
						if a := st.Account.Get(); a != nil {
							return a.AvatarURL
						}
						return ""
					}, 22)
				} else {
					color := s.Palette.Text
					if signedIn {
						color = theme.AccentLink
					}
					ui.Icon(icons.User).Style(s.Width(14), s.Height(14), s.TextColor(color))
				}
			})
		},
	)
}
