package dialogs

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"takt/internal/state"
	"takt/internal/ui/components"
	"takt/internal/ui/icons"
	"takt/internal/ui/theme"
)

// OpenURLDialog renders the floating squircle glass modal for opening a YouTube Music URL or raw ID
// (or a bottom sheet on mobile).
func OpenURLDialog(st *state.Store) {
	presentModal(st.OpenURLDialog, modalOptions{
		desktopWidth: 452,
		sheet:        components.SheetOptions{Label: "Open Link Sheet"},
	}, func(bool) {

		ui.Text("Open Link").Style(theme.SectionTitle)

		components.InputBox(st.OpenURLInput, components.InputOptions{
			Placeholder: "https://music.youtube.com/watch?v=…",
			Label:       "YouTube Music URL",
			Icon:        icons.Link,
			Clearable:   true,
			AutoFocus:   true,
			OnSubmit: func() {
				st.OpenPastedURL(st.OpenURLInput.Peek())
			},
		})

		ui.Row().Style(s.Justify(s.End), s.Gap(10), s.Padding(6, 0, 0, 0)).Children(func() {
			components.SecondaryButton("Cancel", nil, func() {
				st.OpenURLDialog.Set(false)
			})
			components.PrimaryButton("Open", nil, func() {
				st.OpenPastedURL(st.OpenURLInput.Peek())
			})
		})
	})
}
