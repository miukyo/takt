package mobile

import (
	"math"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"takt/internal/domain"
	"takt/internal/state"
	"takt/internal/ui/components"
	"takt/internal/ui/icons"
	"takt/internal/ui/theme"
	"takt/plugins/squircleglass"
)

var miniPlayerGlass = squircleglass.Glass{
	CornerRadius:  28,
	BlurRadius:    22,
	BottomGlow:    0.78,
	BorderOpacity: 1.0,
	Interactive:   true,
}

var miniPlayerBtnSurface = squircleglass.Surface{
	CornerRadius: 20,
	Fill:         s.Transparent,
	HoverFill:    theme.ControlHover,
	PressedFill:  s.Palette.SurfacePressed,
	Border:       s.Transparent,
	BottomGlow:   0,
}

// MiniPlayer renders BitChord's floating frosted pill mini-player above the bottom tab bar.
// Tap or pull up to open the full Now Playing sheet; swipe left/right to skip Next/Previous.
func MiniPlayer(st *state.Store) {
	ui.Show(func() bool { return st.CurrentTrack.Get() != nil }, func() {
		var (
			pressed    bool
			didGesture bool
			startX     float32
			startY     float32
		)

		ui.Box().
			Style(
				s.Width(s.Fill),
				s.Padding(0, 16),
				s.Align(s.Center),
			).
			PassThrough(true).
			Children(func() {
				ui.Row().
					Style(
						s.Width(s.Fill),
						s.MaxWidth(460),
						s.Height(theme.MobileMiniPlayerHeight),
						s.Padding(8, 12),
						s.Gap(10),
						s.Align(s.Center),
						s.Cursor(s.CursorPointer),
						theme.MobileBarMotion,
					).
					Material(miniPlayerGlass).
					Focusable().
					Role(ui.RoleButton).
					Label("Open Now Playing").
					OnPointer(func(ev ui.PointerEvent) {
						switch ev.Kind {
						case ui.PointerPress:
							if ev.Button != 0 {
								return
							}
							pressed = true
							didGesture = false
							startX = ev.Window.X
							startY = ev.Window.Y
						case ui.PointerRelease:
							if !pressed {
								return
							}
							pressed = false
							dx := ev.Window.X - startX
							dy := ev.Window.Y - startY
							adx := math.Abs(float64(dx))
							ady := math.Abs(float64(dy))
							if dy <= -40 && ady > adx {
								didGesture = true
								st.OpenFullView(0)
							} else if dx <= -64 && adx > ady {
								didGesture = true
								if st.Player != nil {
									st.Player.Next()
								}
							} else if dx >= 64 && adx > ady {
								didGesture = true
								if st.Player != nil {
									st.Player.Prev()
								}
							}
						case ui.PointerCancel:
							pressed = false
							didGesture = false
						}
					}).
					OnClick(func() {
						if didGesture {
							didGesture = false
							return
						}
						st.OpenFullView(0)
					}).
					Children(func() {
						components.LiveArtwork(st.Art, func() string {
							if tr := st.CurrentTrack.Get(); tr != nil {
								return tr.Thumbnail
							}
							return ""
						}, 40, 8)

						ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
							ui.Text(func() string {
								if tr := st.CurrentTrack.Get(); tr != nil {
									return tr.Title
								}
								return ""
							}).Style(
								s.FontSize(14),
								s.FontWeight(s.Semibold),
								s.TextColor(s.Palette.Text),
								s.SingleLine(true),
								s.MinWidth(0),
							)
							ui.Text(func() string {
								if errMsg := st.PlayerErr.Get(); errMsg != "" {
									return errMsg
								}
								if tr := st.CurrentTrack.Get(); tr != nil {
									return domain.JoinArtists(tr.Artists)
								}
								return ""
							}).Style(
								s.FontSize(12),
								s.SingleLine(true),
								s.MinWidth(0),
								s.Dynamic(func() s.Attr {
									if st.PlayerErr.Get() != "" {
										return s.TextColor(s.Palette.Danger)
									}
									return s.TextColor(s.Palette.TextMuted)
								}),
							)
						})

						// Play / Pause control (40px touch slot matching BitChord).
						ui.ButtonBase().
							Style(
								s.Width(40),
								s.Height(40),
								s.Align(s.Center),
								s.Justify(s.Center),
								s.NoShrink(true),
								s.Cursor(s.CursorPointer),
								theme.PlayerIconMotion,
							).
							Material(miniPlayerBtnSurface).
							Label(func() string {
								if st.Playing.Get() {
									return "Pause"
								}
								return "Play"
							}).
							OnClick(func() {
								if st.Player != nil {
									st.Player.TogglePlayPause()
								}
							}).
							Children(func() {
								ui.Show(
									st.Buffering.Get,
									func() { ui.Spinner().Label("Buffering") },
									func() {
										ui.Icon(func() *ui.SVG {
											if st.Playing.Get() {
												return icons.Pause
											}
											return icons.Play
										}).Style(s.Width(22), s.Height(22), s.TextColor(s.Palette.Text))
									},
								)
							})

						// Next Track control with 8px gap from Play/Pause (BitChord TRANSPORT_GAP).
						ui.Box().Style(s.Width(8), s.NoShrink(true))
						ui.ButtonBase().
							Style(
								s.Width(40),
								s.Height(40),
								s.Align(s.Center),
								s.Justify(s.Center),
								s.NoShrink(true),
								s.Cursor(s.CursorPointer),
								theme.PlayerIconMotion,
							).
							Material(miniPlayerBtnSurface).
							Label("Next Track").
							OnClick(func() {
								if st.Player != nil {
									st.Player.Next()
								}
							}).
							Children(func() {
								ui.Icon(icons.Next).Style(s.Width(20), s.Height(20), s.TextColor(s.Palette.Text))
							})
					})
			})
	})
}
