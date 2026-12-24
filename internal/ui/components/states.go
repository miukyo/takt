package components

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"takt/internal/ui/theme"
	"takt/plugins/squircleglass"
)

// LoadingView displays a centered spinner with a concise status caption.
func LoadingView(message string) ui.Element {
	return ui.Column().Style(
		s.Width(s.Fill),
		s.Padding(64, 24),
		s.Align(s.Center),
		s.Justify(s.Center),
		s.Gap(12),
		theme.ContentFadeMotion,
	).Children(func() {
		ui.Spinner().Label(message)
		ui.Text(message).Style(theme.Callout)
	})
}

// ErrorBanner renders an inline squircle error card with an optional retry button.
func ErrorBanner[V ui.StringValue](message V, onRetry func()) ui.Element {
	return ui.Row().Style(
		s.Width(s.Fill),
		s.Padding(14, 16),
		s.Gap(12),
		s.Align(s.Center),
		theme.ContentFadeMotion,
	).Material(squircleglass.Surface{
		CornerRadius: 18,
		Fill:         s.Palette.Surface,
		Border:       s.Transparent,
		BottomGlow:   0,
	}).Children(func() {
		ui.Text(message).Style(theme.Body, s.Grow(1), s.MinWidth(0))
		if onRetry != nil {
			SecondaryButton("Try Again", nil, onRetry)
		}
	})
}

// EmptyState renders a calm empty view with a squircle icon badge inviting the next action.
func EmptyState(icon *ui.SVG, title, subtitle, actionLabel string, onAction func()) ui.Element {
	return ui.Column().Style(
		s.Width(s.Fill),
		s.Padding(64, 24),
		s.Align(s.Center),
		s.Justify(s.Center),
		s.Gap(10),
		theme.ContentFadeMotion,
	).Children(func() {
		if icon != nil {
			ui.Box().Style(
				s.Width(52),
				s.Height(52),
				s.Align(s.Center),
				s.Justify(s.Center),
			).Material(squircleglass.Surface{
				CornerRadius: 20,
				Fill:         s.Palette.Surface,
				Border:       s.Transparent,
				BottomGlow:   0,
			}).Children(func() {
				ui.Icon(icon).Style(s.Width(22), s.Height(22), s.TextColor(s.Palette.TextMuted))
			})
		}
		ui.Text(title).Style(theme.Headline, s.TextAlign(s.Center))
		if subtitle != "" {
			ui.Text(subtitle).Style(theme.Callout, s.MaxWidth(360), s.TextAlign(s.Center))
		}
		if actionLabel != "" && onAction != nil {
			ui.Box().Style(s.Padding(6, 0, 0, 0)).Children(func() {
				PrimaryButton(actionLabel, nil, onAction)
			})
		}
	})
}
