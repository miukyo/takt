package theme

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Shared styling bundles for in-window ui.Menu popovers matching Takt's theme.
var (
	MenuPanelStyle = s.Of(
		s.Padding(6),
		s.Gap(2),
		s.Radius(RadiusControl),
		s.MinWidth(196),
		s.Background(MenuBg),
		s.BorderWidth(1),
		s.BorderColor(MenuBorder),
		s.Shadow(
			s.BoxShadow{Y: 12, Blur: 28, Color: MenuShadow},
			s.BoxShadow{Y: -1, Blur: 8, Color: MenuInnerGlow, Inset: true},
		),
		MenuMotion,
	)
	MenuItemStyle = s.Of(
		s.Padding(6, 10),
		s.MinHeight(30),
		s.Radius(10),
		s.FontSize(13),
		s.FontWeight(s.Medium),
		s.Cursor(s.CursorPointer),
	)
	MenuSeparatorStyle = s.Of(
		s.Height(1),
		s.Margin(4, 8),
		s.Background(MenuSeparator),
	)
)

// StyleMenu applies Takt's panel, item, and separator styling to an in-window ui.Menu.
func StyleMenu(m *ui.Menu) {
	if m == nil {
		return
	}
	m.Style(MenuPanelStyle).ItemStyle(MenuItemStyle).SeparatorStyle(MenuSeparatorStyle)
}
