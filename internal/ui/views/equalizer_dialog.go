package views

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"takt/internal/state"
	"takt/internal/ui/components"
	"takt/internal/ui/theme"
	"takt/plugins/squircleglass"
)

// EqualizerDialog renders the compact equalizer-only quick overlay.
func EqualizerDialog(st *state.Store) {
	ui.DialogBase(st.EqualizerDialogOpen, func(backdrop, panel ui.Element) {
		backdrop.Style(s.Background(s.RGBA(0, 0, 0, 0.34)))
		panel.Style(
			s.Width(440),
			s.Padding(16, 18),
			s.Gap(10),
			s.Cursor(s.CursorDefault),
			theme.DialogPanelMotion,
		).Material(squircleglass.Glass{
			CornerRadius:  theme.RadiusDialog,
			BlurRadius:    20,
			BottomGlow:    0.80,
			BorderOpacity: 1.0,
		})

		components.EqualizerPanel(st, components.EqualizerPanelOptions{
			Compact:     true,
			ShowBalance: false,
			OnClose:     st.CloseEqualizerDialog,
		})
	})
}
