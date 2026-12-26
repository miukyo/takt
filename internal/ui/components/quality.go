package components

import (
	"fmt"

	"github.com/egoist/mygo/audio"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"takt/internal/domain"
	"takt/internal/state"
	"takt/internal/ui/icons"
	"takt/internal/ui/theme"
)

// AudioQualityBadgeOptions configures the compact or expanded playback quality badge and popover.
type AudioQualityBadgeOptions struct {
	Compact bool
	OnDark  bool
	Label   string
	Visible func() bool
}

var (
	qualityBadgeLosslessLightDark = s.LightDark(s.Hex("#b01835"), s.Hex("#ff8095"))
	qualityBadgeLossyBgLightDark  = s.LightDark(s.RGBA(0, 0, 0, 0.055), s.RGBA(255, 255, 255, 0.085))
	qualityPopoverDarkBg          = s.RGBA(24, 24, 30, 0.95)
	qualityPopoverDarkBorder      = s.RGBA(255, 255, 255, 0.14)
	qualityPopoverDarkDivider     = s.RGBA(255, 255, 255, 0.10)
	qualityPopoverLightDivider    = s.LightDark(s.RGBA(0, 0, 0, 0.08), s.RGBA(255, 255, 255, 0.10))
)

// AudioQualityBadge renders a clickable audio fidelity badge that opens a technical details popover.
func AudioQualityBadge(st *state.Store, opts AudioQualityBadgeOptions) {
	if st == nil {
		return
	}
	label := opts.Label
	if label == "" {
		label = "Audio Quality"
	}
	show := ui.NewMemo(func() bool {
		if !st.AudioQuality.Get().Valid() {
			return false
		}
		return opts.Visible == nil || opts.Visible()
	})
	ui.Show(show, func() {
		open := ui.NewSignal(false)
		ui.Watch(st.FullViewOpen.Get, func(_, _ bool) {
			if open.Peek() {
				open.Set(false)
			}
		})

		padX := float32(9)
		if opts.Compact {
			padX = 7
		}
		btn := ui.ButtonBase().
			Style(
				s.Height(22),
				s.Padding(0, padX),
				s.Radius(7),
				s.NoShrink(true),
				s.Gap(4),
				s.Align(s.Center),
				s.Justify(s.Center),
				s.Cursor(s.CursorPointer),
				theme.IconBtnMotion,
				s.Dynamic(func() s.Attr {
					lossless := st.AudioQuality.Get().Lossless
					if opts.OnDark {
						if lossless {
							return s.Of(
								s.Background(s.RGBA(255, 255, 255, 0.17)),
								s.Hover(s.Background(s.RGBA(255, 255, 255, 0.25))),
							)
						}
						return s.Of(
							s.Background(s.RGBA(255, 255, 255, 0.11)),
							s.Hover(s.Background(s.RGBA(255, 255, 255, 0.19))),
						)
					}
					if lossless {
						return s.Of(
							s.Background(theme.RowActive),
							s.Hover(s.Background(theme.ControlActive)),
						)
					}
					return s.Of(
						s.Background(qualityBadgeLossyBgLightDark),
						s.Hover(s.Background(theme.ControlHover)),
					)
				}),
			).
			Label(label).
			Tooltip(func() string {
				return st.AudioQuality.Get().Tooltip()
			}).
			OnClick(func() {
				open.Set(!open.Peek())
			})

		fgAttr := func() s.Attr {
			lossless := st.AudioQuality.Get().Lossless
			if opts.OnDark {
				if lossless {
					return s.TextColor(s.RGBA(255, 255, 255, 0.96))
				}
				return s.TextColor(s.RGBA(255, 255, 255, 0.84))
			}
			if lossless {
				return s.TextColor(qualityBadgeLosslessLightDark)
			}
			return s.TextColor(s.Palette.TextMuted)
		}

		btn.Children(func() {
			ui.Show(func() bool { return st.AudioQuality.Get().Lossless }, func() {
				ui.Icon(icons.AudioLines).Style(
					s.Width(11),
					s.Height(11),
					s.NoShrink(true),
					s.Dynamic(fgAttr),
				)
			})
			ui.Text(func() string {
				q := st.AudioQuality.Get()
				if opts.Compact {
					return q.CompactBadge()
				}
				return q.FullBadge()
			}).Style(
				s.FontSize(10.5),
				s.FontWeight(s.Semibold),
				s.NoWrap(true),
				s.SingleLine(true),
				s.Dynamic(fgAttr),
			)
		})

		ui.PopoverBase(btn, open, func(panel ui.Element) {
			panel.Label("Audio Quality Details")
			if opts.OnDark {
				panel.Style(
					s.Direction(s.Vertical),
					s.Width(256),
					s.Padding(14, 16),
					s.Gap(10),
					s.Radius(theme.RadiusControl),
					s.Background(qualityPopoverDarkBg),
					s.BorderWidth(1),
					s.BorderColor(qualityPopoverDarkBorder),
					s.Shadow(
						s.BoxShadow{Y: 12, Blur: 28, Color: s.RGBA(0, 0, 0, 0.45)},
						s.BoxShadow{Y: -1, Blur: 8, Color: s.RGBA(255, 255, 255, 0.08), Inset: true},
					),
					theme.MenuMotion,
				)
			} else {
				panel.Style(
					s.Direction(s.Vertical),
					s.Width(256),
					s.Padding(14, 16),
					s.Gap(10),
					s.Radius(theme.RadiusControl),
					s.Background(theme.MenuBg),
					s.BorderWidth(1),
					s.BorderColor(theme.MenuBorder),
					s.Shadow(
						s.BoxShadow{Y: 12, Blur: 28, Color: theme.MenuShadow},
						s.BoxShadow{Y: -1, Blur: 8, Color: theme.MenuInnerGlow, Inset: true},
					),
					theme.MenuMotion,
				)
			}

			ui.Dynamic(func() {
				q := st.AudioQuality.Get()
				if !q.Valid() {
					return
				}
				renderAudioQualityDetails(q, opts.OnDark)
			})
		}, ui.Placement{Side: ui.SideTop, Align: s.Center, Offset: 10})
	})
}

func renderAudioQualityDetails(q domain.AudioQuality, onDark bool) {
	titleColor := s.Palette.Text
	mutedColor := s.Palette.TextMuted
	dividerColor := qualityPopoverLightDivider
	iconTileBg := qualityBadgeLossyBgLightDark
	iconColor := s.Palette.TextMuted
	if q.Lossless {
		iconTileBg = theme.RowActive
		iconColor = qualityBadgeLosslessLightDark
	}
	if onDark {
		titleColor = s.RGBA(255, 255, 255, 0.96)
		mutedColor = s.RGBA(255, 255, 255, 0.66)
		dividerColor = qualityPopoverDarkDivider
		iconTileBg = s.RGBA(255, 255, 255, 0.12)
		iconColor = s.RGBA(255, 255, 255, 0.88)
		if q.Lossless {
			iconTileBg = s.RGBA(255, 255, 255, 0.20)
			iconColor = s.RGBA(255, 255, 255, 0.98)
		}
	}

	ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(10)).Children(func() {
		ui.Box().Style(
			s.Width(30),
			s.Height(30),
			s.Radius(9),
			s.NoShrink(true),
			s.Align(s.Center),
			s.Justify(s.Center),
			s.Background(iconTileBg),
		).Children(func() {
			ui.Icon(icons.AudioLines).Style(s.Width(15), s.Height(15), s.TextColor(iconColor))
		})
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
			ui.Text(q.TierLabel()).Style(s.FontSize(13.5), s.FontWeight(s.Semibold), s.TextColor(titleColor), s.SingleLine(true))
			if spec := q.SpecSummary(); spec != "" {
				ui.Text(spec).Style(s.FontSize(11.5), s.TextColor(mutedColor), s.SingleLine(true))
			}
		})
	})

	ui.Box().Style(s.Width(s.Fill), s.Height(1), s.Background(dividerColor))

	rows := make([]struct {
		key string
		val string
	}, 0, 8)
	addRow := func(k, v string) {
		if v != "" {
			rows = append(rows, struct {
				key string
				val string
			}{key: k, val: v})
		}
	}
	addRow("Format", q.FormatDisplay())
	if q.BitDepth > 0 {
		addRow("Bit Depth", fmt.Sprintf("%d-bit", q.BitDepth))
	}
	addRow("Sample Rate", domain.FormatSampleRate(q.SampleRateHz))
	addRow("Bitrate", domain.FormatBitrate(q.BitrateKbps))
	addRow("Channels", q.ChannelsDisplay())
	addRow("Source", q.SourceDisplay())
	if q.Itag > 0 {
		addRow("Stream", fmt.Sprintf("itag %d", q.Itag))
	}
	if outRate := audio.OutputRate(); outRate > 0 {
		addRow("Output", domain.FormatSampleRate(outRate))
	}

	ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
		for _, r := range rows {
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(12)).Children(func() {
				ui.Text(r.key).Style(s.FontSize(11.5), s.TextColor(mutedColor), s.NoShrink(true))
				ui.Text(r.val).Style(s.FontSize(11.5), s.FontWeight(s.Medium), s.TextColor(titleColor), s.TextAlign(s.End), s.SingleLine(true), s.MinWidth(0))
			})
		}
	})
}
