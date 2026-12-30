package desktop

import (
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"takt/internal/domain"
	"takt/internal/state"
	"takt/internal/ui/components"
	"takt/internal/ui/icons"
	"takt/internal/ui/theme"
	"takt/plugins/amlyrics"
	"takt/plugins/squircleglass"
)

// Inspector renders the right-hand Up Next queue and synced Lyrics panel.
func Inspector(st *state.Store) ui.Element {
	return ui.Column().Style(
		s.Width(theme.InspectorWidth),
		s.Height(s.Fill),
		s.Background(s.Palette.Surface),
		s.NoShrink(true),
		s.Cursor(s.CursorDefault),
	).Children(func() {
		ui.DynamicOn(st.InspectorTab.Get, func(tab int) {
			if tab == 1 {
				lyricsPanel(st)
			} else {
				queuePanel(st)
			}
		})
	})
}

func queuePanel(st *state.Store) {
	c := ui.Current()
	ui.Column().Style(
		s.Grow(1),
		s.MinHeight(0),
		s.Width(s.Fill),
		s.Gap(8),
		s.Dynamic(func() s.Attr {
			tb := c.TitleBar().Get()
			padTop := float32(12)
			if tb.Height > 0 {
				padTop = max(tb.Height, 12)
			}
			return s.Of(
				s.Padding(padTop, 12, 0, 12),
				s.NoShrink(true),
			)
		}),
		theme.InspectorTabMotion,
	).Children(func() {
		ui.Show(
			func() bool { return len(st.Queue.Get()) == 0 },
			func() {
				components.EmptyState(icons.Queue, "Nothing Queued", "Pick a song to start listening.", "", nil)
			},
			func() {
				ui.Column().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Gap(8)).Children(func() {
					// Pinned current track.
					ui.Show(func() bool { return st.CurrentTrack.Get() != nil }, func() {
						ui.Text("Now Playing").Style(theme.Caption)
						ui.Dynamic(func() {
							tr := st.CurrentTrack.Get()
							if tr == nil {
								return
							}
							ui.Row().Style(
								s.Padding(8),
								s.Gap(10),
								s.Align(s.Center),
								s.Width(s.Fill),
							).Material(squircleglass.Surface{
								CornerRadius: 16,
								Fill:         theme.RowActive,
								Border:       s.Transparent,
								BottomGlow:   0,
							}).Children(func() {
								components.Artwork(st.Art, tr.Thumbnail, 42, 12, false)
								ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
									ui.Text(tr.Title).Style(s.FontSize(13), s.FontWeight(s.Semibold), s.TextColor(theme.AccentLink), s.SingleLine(true))
									if by := domain.JoinArtists(tr.Artists); by != "" {
										ui.Text(by).Style(theme.Callout, s.SingleLine(true))
									}
								})
							})
						})
					})

					// Upcoming tracks header.
					ui.Row().Style(s.Align(s.Center), s.Padding(10, 2, 2, 2), s.Width(s.Fill)).Children(func() {
						ui.Text("Playing Next").Style(theme.Caption, s.Grow(1))
						ui.Show(func() bool { return st.QueueIndex.Get()+1 < len(st.Queue.Get()) }, func() {
							ui.ButtonBase().
								Style(s.Height(24), s.Padding(0, 8), s.Cursor(s.CursorPointer)).
								Material(squircleglass.Surface{
									CornerRadius: 10,
									Fill:         s.Transparent,
									HoverFill:    theme.ControlHover,
									PressedFill:  s.Palette.SurfacePressed,
									Border:       s.Transparent,
									BottomGlow:   0,
								}).
								Label("Clear Queue").
								OnClick(func() {
									if st.Player != nil {
										st.Player.ClearUpcoming()
									}
								}).
								Children(func() {
									ui.Text("Clear").Style(s.FontSize(11), s.FontWeight(s.Semibold), s.TextColor(theme.AccentLink))
								})
						})
					})

					ui.DynamicOn(func() float32 { return c.SafeArea().Get().Bottom }, func(safeBottom float32) {
						components.QueueList(st, components.QueueListOptions{
							BottomPadding: theme.ContentBottomPad + safeBottom,
						})
					})

					ui.Show(st.QueueLoading.Get, func() {
						ui.Row().Style(s.Width(s.Fill), s.Padding(10, 6), s.Gap(8), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
							ui.Spinner().Label("Loading Up Next")
							ui.Text("Adding more Up Next…").Style(theme.Caption)
						})
					})
				})
			},
		)
	})
}

func lyricsPanel(st *state.Store) {
	c := ui.Current()
	ui.Column().Style(
		s.Grow(1),
		s.MinHeight(0),
		s.Width(s.Fill),
		theme.InspectorTabMotion,
	).Children(func() {
		ui.DynamicOn(func() float32 { return c.SafeArea().Get().Bottom }, func(safeBottom float32) {
			tb := c.TitleBar().Peek()
			padTop := float32(12)
			if tb.Height > 0 {
				padTop = max(tb.Height, 12)
			}
			amlyrics.View(amlyrics.ViewOptions{
				State:              st.ResolvedLyricsState,
				PositionSec:        st.PositionSec.Get,
				Playing:            st.Playing.Get,
				DurationSec:        st.DurationSec.Get,
				Compact:            true,
				OnDarkBackdrop:     false,
				BlurEnabled:        st.LyricsBlur.Get,
				ShowTranslations:   st.LyricsShowTranslations,
				DisplayMode:        st.LyricsDisplayMode,
				OnCycleDisplayMode: st.CycleLyricsDisplayMode,
				Translating:        st.LyricsTranslating.Get,
				TopMargin:          padTop,
				BottomMargin:       theme.ContentBottomPad + safeBottom,
				OnSeek: func(d time.Duration) {
					if st.Player != nil {
						st.Player.Seek(d)
					}
				},
				OnSwitchSource:   st.SwitchLyricsSource,
				SwitchIcon:       icons.ArrowUpDown,
				TranslationsIcon: icons.Languages,
				EmptyIcon:        icons.Lyrics,
			})
		})
	})
}
