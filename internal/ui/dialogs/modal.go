package dialogs

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"takt/internal/ui/components"
	"takt/internal/ui/theme"
	"takt/plugins/squircleglass"
)

type modalOptions struct {
	desktopWidth        float32
	desktopDefaultWidth float32
	desktopMinWidth     float32
	desktopInset        float32
	desktopPadV         float32
	desktopPadH         float32
	desktopGap          float32
	desktopFlush        bool
	desktopClip         bool
	desktopBackdrop     float32
	desktopRadius       float32
	desktopBottomGlow   float32
	sheet               components.SheetOptions
}

func presentModal(open *ui.Signal[bool], opts modalOptions, content func(isSheet bool)) {
	c := ui.Current()
	isMobile := ui.NewMemo(func() bool {
		w := c.Size().Get().Width
		return theme.IsMobileViewport(w)
	})
	ui.Show(
		isMobile.Get,
		func() { components.Sheet(open, opts.sheet, func() { content(true) }) },
		func() { renderDesktopDialog(c, open, opts, func() { content(false) }) },
	)
}

func renderDesktopDialog(c *ui.Context, open *ui.Signal[bool], opts modalOptions, content func()) {
	defaultW := opts.desktopDefaultWidth
	if defaultW <= 0 {
		defaultW = opts.desktopWidth
	}
	minW := opts.desktopMinWidth
	if minW <= 0 {
		minW = 280
	}
	inset := opts.desktopInset
	if inset <= 0 {
		inset = 28
	}
	padV, padH, gap := opts.desktopPadV, opts.desktopPadH, opts.desktopGap
	if !opts.desktopFlush {
		if padV == 0 {
			padV = 24
		}
		if padH == 0 {
			padH = 24
		}
		if gap == 0 {
			gap = 14
		}
	}
	backdropAlpha := opts.desktopBackdrop
	if backdropAlpha == 0 {
		backdropAlpha = 0.34
	}
	radius := opts.desktopRadius
	if radius <= 0 {
		radius = theme.RadiusDialog
	}
	bottomGlow := opts.desktopBottomGlow
	if bottomGlow == 0 {
		bottomGlow = 0.80
	}

	ui.DialogBase(open, func(backdrop, panel ui.Element) {
		backdrop.Style(s.Background(s.RGBA(0, 0, 0, backdropAlpha)))
		attrs := []s.Attr{
			s.Dynamic(func() s.Attr {
				w := c.Size().Get().Width
				if w <= 0 {
					return s.Width(defaultW)
				}
				return s.Width(min(max(w-inset, minW), opts.desktopWidth))
			}),
			s.Padding(padV, padH),
			s.Gap(gap),
			s.Cursor(s.CursorDefault),
			theme.DialogPanelMotion,
		}
		if opts.desktopClip {
			attrs = append(attrs, s.Overflow(s.Clip))
		}
		panel.Style(attrs...).Material(squircleglass.Glass{
			CornerRadius:  radius,
			BlurRadius:    20,
			BottomGlow:    bottomGlow,
			BorderOpacity: 1.0,
		})
		content()
	})
}
