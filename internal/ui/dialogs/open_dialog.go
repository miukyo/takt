package dialogs

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"takt/internal/state"
	"takt/internal/ui/components"
	"takt/internal/ui/icons"
	"takt/internal/ui/theme"
	"takt/plugins/squircleglass"
)

// OpenURLDialog renders the floating squircle glass modal for opening a YouTube Music URL or raw ID.
func OpenURLDialog(st *state.Store) {
	c := ui.Current()
	ui.DialogBase(st.OpenURLDialog, func(backdrop, panel ui.Element) {
		backdrop.Style(s.Background(s.RGBA(0, 0, 0, 0.34)))
		panel.Style(
			s.Dynamic(func() s.Attr {
				w := c.Size().Get().Width
				if w <= 0 {
					return s.Width(452)
				}
				return s.Width(min(max(w-28, 280), 452))
			}),
			s.Padding(24),
			s.Gap(14),
			s.Cursor(s.CursorDefault),
			theme.DialogPanelMotion,
		).Material(squircleglass.Glass{
			CornerRadius:  theme.RadiusDialog,
			BlurRadius:    20,
			BottomGlow:    0.80,
			BorderOpacity: 1.0,
		})

		ui.Text("Open YouTube Music Link").Style(theme.SectionTitle)
		ui.Text("Paste a song, album, playlist, or artist URL or ID.").Style(theme.Callout)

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
