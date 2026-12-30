package mobile

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"takt/internal/domain"
	"takt/internal/state"
	"takt/internal/ui/components"
	"takt/internal/ui/icons"
	"takt/internal/ui/theme"
	"takt/plugins/squircleglass"
)

func audioOutputSettingsCard(st *state.Store) {
	mobileSurfaceCard(func() {
		audioOutputSettingsContent(st)
	})
}

func audioOutputSheet(st *state.Store) {
	components.Sheet(st.AudioOutputSheetOpen, components.SheetOptions{
		Label:         "Audio Output Sheet",
		PaddingX:      18,
		PaddingBottom: 18,
		Gap:           12,
	}, func() {
		audioOutputSettingsContent(st)
	})
}

func audioOutputSettingsContent(st *state.Store) {
	ui.Text("Audio Output").Style(theme.Headline)

	// Active runtime pipeline readout.
	ui.Column().
		Style(
			s.Width(s.Fill),
			s.Padding(10, 12),
			s.Gap(4),
		).
		Material(squircleglass.Surface{
			CornerRadius: 10,
			Fill:         theme.RowActive,
			Border:       s.Transparent,
			BottomGlow:   0,
		}).
		Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8)).Children(func() {
				ui.Text(func() string {
					out := st.AudioOutputStatus.Get()
					if out.DeviceName != "" {
						return out.DeviceName
					}
					return "System Default"
				}).Style(theme.CardTitle, s.SingleLine(true), s.Grow(1), s.MinWidth(0))
				ui.Text(func() string {
					out := st.AudioOutputStatus.Get()
					if !out.Active {
						return "Standby"
					}
					return out.TransportLabel()
				}).Style(s.FontSize(11.5), s.FontWeight(s.Semibold), s.TextColor(theme.AccentLink), s.NoShrink(true))
			})
			ui.Show(func() bool {
				out := st.AudioOutputStatus.Get()
				avail := st.AudioOutputAvailable.Get()
				return !avail || out.Active
			}, func() {
				ui.Text(func() string {
					out := st.AudioOutputStatus.Get()
					avail := st.AudioOutputAvailable.Get()
					if !avail {
						return "Android only"
					}
					return out.PipelineSummary()
				}).Style(theme.Caption)
			})
			ui.Show(func() bool {
				out := st.AudioOutputStatus.Get()
				return out.DSPBypassed || out.FallbackReason != ""
			}, func() {
				ui.Text(func() string {
					out := st.AudioOutputStatus.Get()
					if out.DSPBypassed {
						return "DSP bypassed"
					}
					return out.FallbackReason
				}).Style(s.FontSize(11.5), s.TextColor(s.Palette.TextMuted))
			})
		})

	mobileHairline()

	// Output device selector.
	ui.Text("Output Device").Style(theme.CardTitle)
	ui.Dynamic(func() {
		prefs := st.AudioOutputPrefs.Get()
		devices := st.AudioOutputDevices.Get()
		ui.Column().Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
			outputDeviceRow(
				icons.Volume,
				"System Default",
				"",
				prefs.PreferredDeviceID == 0,
				func() { st.SetAudioOutputDevice(0) },
			)
			for _, d := range devices {
				dev := d
				ic := icons.Volume
				switch dev.Kind {
				case domain.OutputDeviceKindUSB, domain.OutputDeviceKindWired, domain.OutputDeviceKindHDMI:
					ic = icons.Plug
				case domain.OutputDeviceKindBluetooth:
					ic = icons.AudioLines
				}
				sub := dev.CapabilitySummary()
				if dev.Active && sub != "" {
					sub = "Active · " + sub
				} else if dev.Active {
					sub = "Active"
				}
				outputDeviceRow(
					ic,
					dev.Name,
					sub,
					prefs.PreferredDeviceID == dev.ID,
					func() { st.SetAudioOutputDevice(dev.ID) },
				)
			}
		})
	})

	mobileHairline()

	// Bit-perfect mode selector.
	bpIdx := func(mode string) int {
		switch mode {
		case domain.BitPerfectModeAuto:
			return 1
		case domain.BitPerfectModeUSB:
			return 2
		case domain.BitPerfectModeExclusive:
			return 3
		default:
			return 0
		}
	}
	bpSel := ui.NewSignal(bpIdx(st.AudioOutputPrefs.Peek().BitPerfectMode))
	ui.Watch(func() string { return st.AudioOutputPrefs.Get().BitPerfectMode }, func(mode, _ string) {
		want := bpIdx(mode)
		if bpSel.Peek() != want {
			bpSel.Set(want)
		}
	})
	ui.Watch(bpSel.Get, func(idx, _ int) {
		switch idx {
		case 1:
			st.SetAudioBitPerfectMode(domain.BitPerfectModeAuto)
		case 2:
			st.SetAudioBitPerfectMode(domain.BitPerfectModeUSB)
		case 3:
			st.SetAudioBitPerfectMode(domain.BitPerfectModeExclusive)
		default:
			st.SetAudioBitPerfectMode(domain.BitPerfectModeOff)
		}
	})
	ui.Column().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
		ui.Text("Bit-Perfect Output").Style(theme.CardTitle)
		components.Tabs(bpSel, components.TabsOptions{Label: "Bit-Perfect Output Mode", FillEqually: true}, "Off", "Auto", "USB", "AAudio")
	})

	mobileHairline()

	// Output precision selector.
	precIdx := func(mode string) int {
		switch mode {
		case domain.PrecisionModePCM16:
			return 1
		case domain.PrecisionModeFloat32:
			return 2
		default:
			return 0
		}
	}
	precSel := ui.NewSignal(precIdx(st.AudioOutputPrefs.Peek().PrecisionMode))
	ui.Watch(func() string { return st.AudioOutputPrefs.Get().PrecisionMode }, func(mode, _ string) {
		want := precIdx(mode)
		if precSel.Peek() != want {
			precSel.Set(want)
		}
	})
	ui.Watch(precSel.Get, func(idx, _ int) {
		switch idx {
		case 1:
			st.SetAudioPrecisionMode(domain.PrecisionModePCM16)
		case 2:
			st.SetAudioPrecisionMode(domain.PrecisionModeFloat32)
		default:
			st.SetAudioPrecisionMode(domain.PrecisionModeAuto)
		}
	})
	ui.Column().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
		ui.Text("Output Precision").Style(theme.CardTitle)
		components.Tabs(precSel, components.TabsOptions{Label: "Output Precision Mode", FillEqually: true}, "Auto", "16-bit", "Float32")
	})
}

func outputDeviceRow(icon *ui.SVG, name, subtitle string, selected bool, onClick func()) {
	ui.ButtonBase().
		Style(
			s.Width(s.Fill),
			s.Padding(7, 4),
			s.Gap(10),
			s.Align(s.Center),
			s.Cursor(s.CursorPointer),
		).
		Material(squircleglass.Surface{
			CornerRadius: 8,
			Fill:         s.Transparent,
			HoverFill:    theme.ControlHover,
			PressedFill:  s.Palette.SurfacePressed,
			Border:       s.Transparent,
			BottomGlow:   0,
		}).
		Label(name).
		OnClick(onClick).
		Children(func() {
			fg := s.Palette.TextMuted
			if selected {
				fg = theme.AccentLink
			}
			ui.Icon(icon).Style(s.Width(17), s.Height(17), s.TextColor(fg), s.NoShrink(true))
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
				ui.Text(name).Style(s.FontSize(13.5), s.FontWeight(s.Medium), s.TextColor(s.Palette.Text), s.SingleLine(true))
				if subtitle != "" {
					ui.Text(subtitle).Style(theme.Caption, s.SingleLine(true))
				}
			})
			if selected {
				ui.Icon(icons.Check).Style(s.Width(16), s.Height(16), s.TextColor(theme.AccentLink), s.NoShrink(true))
			}
		})
}
