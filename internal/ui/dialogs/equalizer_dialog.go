package dialogs

import (
	"takt/internal/state"
	"takt/internal/ui/components"
)

// EqualizerDialog renders the compact equalizer-only quick overlay
// (or a bottom sheet on mobile).
func EqualizerDialog(st *state.Store) {
	presentModal(st.EqualizerDialogOpen, modalOptions{
		desktopWidth: 440,
		desktopPadV:  16,
		desktopPadH:  18,
		desktopGap:   10,
		sheet: components.SheetOptions{
			Label:         "Equalizer Sheet",
			PaddingX:      18,
			PaddingBottom: 18,
			Gap:           10,
		},
	}, func(isSheet bool) {
		var onClose func()
		if !isSheet {
			onClose = st.CloseEqualizerDialog
		}
		components.EqualizerPanel(st, components.EqualizerPanelOptions{
			Compact:     true,
			Stacked:     isSheet,
			ShowBalance: false,
			OnClose:     onClose,
		})
	})
}
