package components

import (
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"takt/internal/ui/theme"
	"takt/plugins/squircleglass"
)

type tabPillKey struct{ id *int }

var activeTabPillSurface = squircleglass.Surface{
	CornerRadius: 13,
	Fill:         theme.ActivePillFill,
	Border:       s.Transparent,
	BottomGlow:   0,
	Shadow:       true,
}

// TabsOptions configures Takt's custom squircle Tabs component.
type TabsOptions struct {
	Label       string
	FillEqually bool
}

// Tabs renders a squircle-cornered segmented tab bar built on ui.TabsBase with
// a smoothly gliding active squircle pill (Transition.Match) and full keyboard navigation.
func Tabs(selected *ui.Signal[int], opts TabsOptions, labels ...string) ui.Element {
	tabs := ui.TabsBase(selected)
	pillKey := tabPillKey{id: new(int)}
	pillTr := &ui.Transition{
		Animation:    ui.Animation{Spring: ui.SpringOptions{Duration: 280 * time.Millisecond, Bounce: 0.10}},
		Match:        pillKey,
		ScaleContent: true,
	}

	listAttrs := []s.Attr{
		s.Padding(3),
		s.Gap(3),
		s.Align(s.Stretch),
	}
	if opts.FillEqually {
		listAttrs = append(listAttrs, s.Width(s.Fill))
	}
	tabs.List.Style(listAttrs...).Material(squircleglass.Surface{
		CornerRadius: 17,
		Fill:         theme.RailFill,
		Border:       s.Transparent,
		BottomGlow:   0,
	})
	if opts.Label != "" {
		tabs.List.Label(opts.Label)
	}

	tabs.List.Children(func() {
		for i, label := range labels {
			idx := i
			item := tabs.Tab().Label(label)
			itemAttrs := []s.Attr{
				s.Position(s.Relative),
				s.Height(30),
				s.Padding(0, 13),
				s.Justify(s.Center),
				s.Align(s.Center),
				s.Cursor(s.CursorPointer),
			}
			if opts.FillEqually {
				itemAttrs = append(itemAttrs, s.Width(0), s.Grow(1))
			}
			item.Style(itemAttrs...)

			item.Draw(func(p *ui.Painter, r ui.Rect) {
				if selected.Peek() != idx && theme.PainterHovered(p) {
					squircleglass.PaintSurface(p, r, squircleglass.Surface{
						CornerRadius: 13,
						Fill:         theme.ControlHover,
						Border:       s.Transparent,
						BottomGlow:   0,
					})
				}
			})

			item.Children(func() {
				// Gliding active squircle pill matched across tabs in this bar.
				ui.Show(func() bool { return selected.Get() == idx }, func() {
					ui.Box().
						Style(
							s.Position(s.Absolute),
							s.Top(0),
							s.Right(0),
							s.Bottom(0),
							s.Left(0),
							ui.Animate(pillTr),
						).
						Material(activeTabPillSurface).
						PassThrough(true)
				})

				ui.Text(label).Style(
					s.FontSize(12.5),
					s.SingleLine(true),
					ui.Animate(theme.ColorTransition),
					s.Dynamic(func() s.Attr {
						if selected.Get() == idx {
							return s.Of(s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text))
						}
						return s.Of(s.FontWeight(s.Medium), s.TextColor(s.Palette.TextMuted))
					}),
				)
			})
		}
	})
	return tabs.List
}
