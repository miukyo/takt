package components

import (
	"fmt"

	"github.com/egoist/mygo/audio"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"takt/internal/domain"
	"takt/internal/state"
	"takt/internal/ui/assets"
	"takt/internal/ui/icons"
	"takt/internal/ui/theme"
	"takt/plugins/squircleglass"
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
	qualityPopoverDarkBg          = s.RGBA(11, 11, 13, 0.96)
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
	canUpgrade := func() bool {
		q := st.AudioQuality.Get()
		return q.Valid() && !q.Lossless &&
			st.LosslessMode.Get() == domain.LosslessModeManual &&
			st.LosslessConnected.Get() &&
			st.CurrentTrackLosslessAvailable.Get()
	}
	show := ui.NewMemo(func() bool {
		q := st.AudioQuality.Get()
		if !q.Valid() {
			return false
		}
		if opts.Compact && !q.Lossless && !canUpgrade() {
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

		btnAttrs := []s.Attr{
			s.NoShrink(true),
		}
		if opts.Compact {
			btnAttrs = append(btnAttrs,
				s.Width(28),
				s.Height(28),
				s.Disabled(s.Opacity(0.38)),
				theme.PlayerIconMotion,
				s.Dynamic(func() s.Attr {
					q := st.AudioQuality.Get()
					if !q.Lossless && canUpgrade() {
						return s.Cursor(s.CursorPointer)
					}
					return s.Cursor(s.CursorDefault)
				}),
				s.Dynamic(func() s.Attr {
					q := st.AudioQuality.Get()
					if !q.Lossless && canUpgrade() {
						return s.Opacity(0.55)
					}
					return s.Opacity(1)
				}),
			)
			if !theme.DisableHover {
				btnAttrs = append(btnAttrs, s.Dynamic(func() s.Attr {
					q := st.AudioQuality.Get()
					if !q.Lossless && canUpgrade() {
						return s.Hover(s.Opacity(0.95))
					}
					return s.Hover(s.Opacity(1))
				}))
			}
		} else {
			btnAttrs = append(btnAttrs,
				s.Height(22),
				s.Padding(0, 9),
				s.Gap(4),
				s.Align(s.Center),
				s.Justify(s.Center),
				s.Cursor(s.CursorPointer),
				theme.IconBtnMotion,
			)
		}
		btn := ui.ButtonBase().
			Style(btnAttrs...).
			Label(label).
			OnClick(func() {
				open.Set(!open.Peek())
			})
		theme.ApplyTooltip(btn, func() string {
			q := st.AudioQuality.Get()
			if !q.Lossless && canUpgrade() {
				return "Lossless available — click to upgrade"
			}
			return q.Tooltip()
		})
		if !opts.Compact {
			hoverBg := theme.ControlHover
			if opts.OnDark {
				hoverBg = s.RGBA(255, 255, 255, 0.19)
			}
			btn.Material(squircleglass.Surface{
				CornerRadius: 7,
				Fill:         s.Transparent,
				HoverFill:    hoverBg,
				Border:       s.Transparent,
				BottomGlow:   0,
			})
		}

		fgAttr := func() s.Attr {
			q := st.AudioQuality.Get()
			if opts.OnDark {
				return s.TextColor(s.RGBA(255, 255, 255, 0.62))
			}
			if !q.Lossless && canUpgrade() {
				return s.TextColor(s.Palette.TextMuted)
			}
			if opts.Compact {
				return s.TextColor(s.Palette.Text)
			}
			return s.TextColor(s.Palette.TextMuted)
		}
		iconOpacityAttr := func() s.Attr {
			if !opts.Compact && canUpgrade() {
				return s.Opacity(0.55)
			}
			return s.Opacity(1)
		}

		btn.Children(func() {
			ui.Show(func() bool {
				return opts.Compact || st.AudioQuality.Get().Lossless || (opts.Compact && canUpgrade())
			}, func() {
				ui.Icon(assets.AppleLosslessIcon).Style(
					s.Width(17),
					s.Height(10),
					s.NoShrink(true),
					s.Dynamic(fgAttr),
					s.Dynamic(iconOpacityAttr),
				)
			})
			ui.Show(func() bool { return !opts.Compact }, func() {
				ui.Text(func() string {
					return st.AudioQuality.Get().FullBadge()
				}).Style(
					s.FontSize(10.5),
					s.FontWeight(s.Semibold),
					s.NoWrap(true),
					s.SingleLine(true),
					s.Dynamic(fgAttr),
				)
			})
		})

		ui.PopoverBase(btn, open, func(panel ui.Element) {
			panel.Label("Audio Quality Details")
			if opts.OnDark {
				panel.Material(squircleglass.Surface{
					CornerRadius: theme.RadiusControl,
					Fill:         qualityPopoverDarkBg,
					Border:       qualityPopoverDarkBorder,
					BottomGlow:   0,
					Shadow:       true,
				})
			} else {
				panel.Material(squircleglass.Glass{
					CornerRadius:  theme.RadiusControl,
					BorderOpacity: 1.0,
				})
			}
			panel.Style(
				s.Direction(s.Vertical),
				s.Width(256),
				s.Padding(14, 16),
				s.Gap(10),
				s.Cursor(s.CursorDefault),
				theme.MenuMotion,
			)

			ui.Dynamic(func() {
				q := st.AudioQuality.Get()
				if !q.Valid() {
					return
				}
				renderAudioQualityDetails(q, st.AudioOutputStatus.Get(), opts.OnDark)
				dividerColor := qualityPopoverLightDivider
				if opts.OnDark {
					dividerColor = qualityPopoverDarkDivider
				}
				if canUpgrade() {
					ui.Box().Style(s.Width(s.Fill), s.Height(1), s.Background(dividerColor))
					PrimaryButton("Upgrade to Lossless", icons.ArrowUp, func() {
						open.Set(false)
						st.UpgradeCurrentTrackToLossless()
					}).Style(s.Width(s.Fill), s.Height(30))
				} else if q.Lossless && st.LosslessMode.Get() == domain.LosslessModeManual {
					ui.Box().Style(s.Width(s.Fill), s.Height(1), s.Background(dividerColor))
					SecondaryButton("Use YouTube Music", icons.AudioLines, func() {
						open.Set(false)
						st.DowngradeCurrentTrackFromLossless()
					}).Style(s.Width(s.Fill), s.Height(30))
				}
			})
		}, ui.Placement{Side: ui.SideTop, Align: s.Center, Offset: 10, SwallowOutside: true})
	})
}

func renderAudioQualityDetails(q domain.AudioQuality, outStatus domain.AudioOutputStatus, onDark bool) {
	titleColor := s.Palette.Text
	mutedColor := s.Palette.TextMuted
	dividerColor := qualityPopoverLightDivider
	iconTileBg := qualityBadgeLossyBgLightDark
	iconColor := s.Palette.TextMuted
	icon := icons.AudioLines
	iconWidth, iconHeight := float32(15), float32(15)
	if q.Lossless {
		iconTileBg = theme.RowActive
		iconColor = qualityBadgeLosslessLightDark
		icon = assets.AppleLosslessIcon
		iconWidth, iconHeight = 17, 10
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
			s.NoShrink(true),
			s.Align(s.Center),
			s.Justify(s.Center),
		).Material(squircleglass.Surface{
			CornerRadius: 9,
			Fill:         iconTileBg,
			Border:       s.Transparent,
			BottomGlow:   0,
		}).Children(func() {
			ui.Icon(icon).Style(s.Width(iconWidth), s.Height(iconHeight), s.TextColor(iconColor))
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
	if outStatus.Active {
		if outStatus.DeviceName != "" {
			addRow("Output Device", outStatus.DeviceName)
		}
		addRow("Output", outStatus.PipelineSummary())
		if outStatus.DSPBypassed {
			addRow("DSP", "Bypassed (Bit-Perfect)")
		}
	} else if outRate := audio.OutputRate(); outRate > 0 {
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
