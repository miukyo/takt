package components

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"takt/internal/ui/icons"
	"takt/internal/ui/theme"
	"takt/plugins/squircleglass"
)

// InputOptions configures InputBox and SearchBox.
type InputOptions struct {
	Placeholder string
	Label       string
	Icon        *ui.SVG
	Clearable   bool
	Password    bool
	AutoFocus   bool
	OnSubmit    func()
	OnChange    func()
	OnClear     func()
	OnFocus     func(bool)
	OnKey       func(ui.TextKey) bool
	Width       float32
	MaxWidth    float32
}

// SearchBox renders a squircle search input with leading search icon and clear button.
func SearchBox(query *ui.Signal[string], opts InputOptions) ui.Element {
	if opts.Icon == nil {
		opts.Icon = icons.Search
	}
	opts.Clearable = true
	return InputBox(query, opts)
}

// InputBox renders a custom squircle-cornered single-line input box built on ui.TextInputBase.
func InputBox(value *ui.Signal[string], opts InputOptions) ui.Element {
	focused := ui.NewSignal(false)

	attrs := []s.Attr{
		s.Height(40),
		s.Padding(0, 12),
		s.Gap(8),
		s.Align(s.Center),
		s.Cursor(s.CursorText),
	}
	if opts.Width > 0 {
		attrs = append(attrs, s.Width(opts.Width))
	} else {
		attrs = append(attrs, s.Width(s.Fill))
	}
	if opts.MaxWidth > 0 {
		attrs = append(attrs, s.MaxWidth(opts.MaxWidth))
	}

	wrap := ui.Row().
		Style(attrs...).
		Material(squircleglass.Surface{
			CornerRadius: 17,
			Fill:         theme.InputFill,
			Border:       s.Transparent,
			FocusBorder:  theme.AccentLink,
			BottomGlow:   0,
			Focused:      focused.Peek,
		})

	ui.Effect(func() {
		focused.Get()
		wrap.Repaint()
	})

	var input *ui.TextInputElement
	wrap.OnClick(func() {
		if input != nil {
			input.Focus()
		}
	})

	return wrap.Children(func() {
		if opts.Icon != nil {
			ui.Icon(opts.Icon).Style(
				s.Width(15),
				s.Height(15),
				s.NoShrink(true),
				ui.Animate(theme.ColorTransition),
				s.Dynamic(func() s.Attr {
					if focused.Get() {
						return s.TextColor(theme.AccentLink)
					}
					return s.TextColor(s.Palette.TextMuted)
				}),
			)
		}

		input = ui.TextInputBase(value)
		input.Style(
			s.Grow(1),
			s.MinWidth(0),
			s.Padding(8, 0),
			s.FontSize(13.5),
			s.TextColor(s.Palette.Text),
		)
		if opts.Placeholder != "" {
			input.Placeholder(opts.Placeholder)
		}
		if opts.Label != "" {
			input.Label(opts.Label)
		}
		if opts.Password {
			input.Password(true)
		}
		if opts.OnSubmit != nil {
			input.OnSubmit(opts.OnSubmit)
		}
		if opts.OnChange != nil {
			input.OnChange(opts.OnChange)
		}
		if opts.OnKey != nil || opts.Clearable {
			input.OnTextKey(func(k ui.TextKey) bool {
				if opts.OnKey != nil && opts.OnKey(k) {
					return true
				}
				if opts.Clearable && k.Key == ui.KeyEscape && k.Mods == 0 && value.Peek() != "" {
					value.Set("")
					if opts.OnClear != nil {
						opts.OnClear()
					}
					return true
				}
				return false
			})
		}
		if opts.AutoFocus {
			input.AutoFocus()
		}
		input.OnFocus(func(f bool) {
			focused.Set(f)
			if opts.OnFocus != nil {
				opts.OnFocus(f)
			}
		})

		if opts.Clearable {
			ui.Show(func() bool { return value.Get() != "" }, func() {
				clearBtn := ui.ButtonBase().
					Style(
						s.Width(20),
						s.Height(20),
						s.Cursor(s.CursorPointer),
						theme.PopMotion,
						theme.IconBtnMotion,
					).
					Material(squircleglass.Surface{
						CornerRadius: 8,
						Fill:         s.LightDark(s.RGBA(0, 0, 0, 0.08), s.RGBA(255, 255, 255, 0.14)),
						HoverFill:    s.LightDark(s.RGBA(0, 0, 0, 0.14), s.RGBA(255, 255, 255, 0.22)),
						PressedFill:  s.LightDark(s.RGBA(0, 0, 0, 0.20), s.RGBA(255, 255, 255, 0.28)),
						Border:       s.Transparent,
						BottomGlow:   0,
					}).
					KeepFocus().
					Label("Clear").
					OnClick(func() {
						value.Set("")
						if opts.OnClear != nil {
							opts.OnClear()
						}
						if input != nil {
							input.Focus()
						}
					})
				theme.ApplyTooltip(clearBtn, "Clear")
				clearBtn.Children(func() {
					ui.Icon(icons.Close).Style(s.Width(10), s.Height(10), s.TextColor(s.Palette.TextMuted))
				})
			})
		}
	})
}
