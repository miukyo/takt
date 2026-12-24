package components

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"takt/internal/ui/theme"
	"takt/plugins/squircleglass"
)

var (
	primaryBtnSurface = squircleglass.Surface{
		CornerRadius: theme.RadiusControl,
		Fill:         s.Palette.Accent,
		HoverFill:    s.Palette.AccentHover,
		PressedFill:  s.Palette.AccentPressed,
		Border:       s.Transparent,
		BottomGlow:   0.20,
		Shadow:       true,
	}
	secondaryBtnSurface = squircleglass.Surface{
		CornerRadius: theme.RadiusControl,
		Fill:         s.LightDark(s.RGBA(246, 246, 249, 0.96), s.RGBA(38, 38, 46, 0.95)),
		HoverFill:    s.LightDark(s.RGBA(236, 236, 242, 0.98), s.RGBA(48, 48, 58, 0.98)),
		PressedFill:  s.LightDark(s.RGBA(225, 225, 233, 1.0), s.RGBA(56, 56, 68, 1.0)),
		Border:       s.Transparent,
		BottomGlow:   0,
	}
	chipInactiveSurface = squircleglass.Surface{
		CornerRadius: theme.RadiusPill,
		Fill:         s.LightDark(s.RGBA(244, 244, 248, 0.94), s.RGBA(33, 33, 40, 0.94)),
		HoverFill:    s.LightDark(s.RGBA(233, 233, 240, 0.98), s.RGBA(44, 44, 53, 0.98)),
		PressedFill:  s.LightDark(s.RGBA(222, 222, 231, 1.0), s.RGBA(54, 54, 65, 1.0)),
		Border:       s.Transparent,
		BottomGlow:   0,
	}
	chipActiveSurface = squircleglass.Surface{
		CornerRadius: theme.RadiusPill,
		Fill:         s.Palette.Accent,
		HoverFill:    s.Palette.AccentHover,
		PressedFill:  s.Palette.AccentPressed,
		Border:       s.Transparent,
		BottomGlow:   0,
		Shadow:       true,
	}
)

// PrimaryButton renders Takt's crimson squircle action button with subtle bottom inner glow.
func PrimaryButton[V ui.StringValue](label V, icon *ui.SVG, onClick func()) ui.Element {
	btn := ui.ButtonBase().
		Style(
			s.Height(36),
			s.Padding(0, 16),
			s.Gap(7),
			s.Cursor(s.CursorPointer),
			s.Disabled(s.Opacity(0.45), s.Cursor(s.CursorDefault)),
			theme.ButtonMotion,
		).
		Material(primaryBtnSurface)
	if onClick != nil {
		btn.OnClick(onClick)
	}
	return btn.Children(func() {
		if icon != nil {
			ui.Icon(icon).Style(s.Width(14), s.Height(14), s.TextColor(s.Palette.AccentText))
		}
		ui.Text(label).Style(s.FontSize(13), s.FontWeight(s.Semibold), s.TextColor(s.Palette.AccentText), s.NoWrap(true))
	})
}

// SecondaryButton renders Takt's tonal squircle button with translucent white border.
func SecondaryButton[V ui.StringValue](label V, icon *ui.SVG, onClick func()) ui.Element {
	btn := ui.ButtonBase().
		Style(
			s.Height(36),
			s.Padding(0, 16),
			s.Gap(7),
			s.Cursor(s.CursorPointer),
			s.Disabled(s.Opacity(0.45), s.Cursor(s.CursorDefault)),
			theme.ButtonMotion,
		).
		Material(secondaryBtnSurface)
	if onClick != nil {
		btn.OnClick(onClick)
	}
	return btn.Children(func() {
		if icon != nil {
			ui.Icon(icon).Style(s.Width(14), s.Height(14), s.TextColor(s.Palette.Text))
		}
		ui.Text(label).Style(s.FontSize(13), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text), s.NoWrap(true))
	})
}

// IconButtonOptions configures a squircle icon-only button.
type IconButtonOptions struct {
	Size     float32
	IconSize float32
	Radius   float32
	Tooltip  string
	Active   func() bool
	Disabled func() bool
	OnClick  func()
}

// IconButton renders a squircle icon button built on ui.ButtonBase.
func IconButton(icon *ui.SVG, label string, opts IconButtonOptions) ui.Element {
	size := opts.Size
	if size <= 0 {
		size = 30
	}
	iconSize := opts.IconSize
	if iconSize <= 0 {
		iconSize = 16
	}
	radius := opts.Radius
	if radius <= 0 {
		radius = theme.RadiusSmall
	}
	tip := opts.Tooltip
	if tip == "" {
		tip = label
	}

	btn := ui.ButtonBase().
		Style(
			s.Width(size),
			s.Height(size),
			s.Cursor(s.CursorDefault),
			s.Disabled(s.Opacity(0.38)),
			theme.IconBtnMotion,
		).
		Label(label).
		Tooltip(tip)
	if opts.Disabled != nil {
		btn.Disabled(opts.Disabled)
	}
	if opts.OnClick != nil {
		btn.OnClick(opts.OnClick)
	}

	btn.Draw(func(p *ui.Painter, r ui.Rect) {
		isActive := opts.Active != nil && ui.Untrack(opts.Active)
		hovered := p.Hovered()
		pressed := p.Pressed()
		if !isActive && !hovered && !pressed {
			return
		}
		fill := theme.ControlHover
		border := s.Color{}
		if pressed {
			fill = s.Palette.SurfacePressed
		} else if isActive {
			// fill = theme.ControlActive
			// border = s.LightDark(s.RGBA(200, 30, 62, 0.22), s.RGBA(255, 92, 119, 0.30))
		}
		squircleglass.PaintSurface(p, r, squircleglass.Surface{
			CornerRadius: radius,
			Fill:         fill,
			Border:       border,
			BottomGlow:   0,
		})
	})
	if opts.Active != nil {
		ui.Effect(func() {
			opts.Active()
			btn.Repaint()
		})
	}

	return btn.Children(func() {
		ui.Icon(icon).Style(s.Width(iconSize), s.Height(iconSize), s.Dynamic(func() s.Attr {
			if opts.Active != nil && opts.Active() {
				return s.TextColor(theme.AccentLink)
			}
			return s.TextColor(s.Palette.Text)
		}))
	})
}

// FilterChip renders a squircle filter pill button with optional active state.
func FilterChip(label string, active func() bool, onClick func()) ui.Element {
	btn := ui.ButtonBase().
		Style(
			s.Height(32),
			s.Padding(0, 14),
			s.Cursor(s.CursorPointer),
			theme.ButtonMotion,
		).
		Label(label)
	if onClick != nil {
		btn.OnClick(onClick)
	}
	btn.Draw(func(p *ui.Painter, r ui.Rect) {
		isActive := active != nil && ui.Untrack(active)
		mat := chipInactiveSurface
		if isActive {
			mat = chipActiveSurface
		}
		mat.PaintMaterial(p, r, [4]float32{theme.RadiusPill, theme.RadiusPill, theme.RadiusPill, theme.RadiusPill})
	})
	if active != nil {
		ui.Effect(func() {
			active()
			btn.Repaint()
		})
	}
	return btn.Children(func() {
		ui.Text(label).Style(s.FontSize(12.5), s.FontWeight(s.Semibold), s.NoWrap(true), s.Dynamic(func() s.Attr {
			if active != nil && active() {
				return s.TextColor(s.Palette.AccentText)
			}
			return s.TextColor(s.Palette.Text)
		}))
	})
}
