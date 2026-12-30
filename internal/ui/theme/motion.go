package theme

import (
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Shared GPU-composited transition presets (Opacity, Pose, Colors only — never Size).
var (
	ViewTransition = &ui.Transition{
		Animation:    ui.Animation{Spring: ui.SpringOptions{Duration: 280 * time.Millisecond, Bounce: 0.0}},
		Opacity:      true,
		Pose:         true,
		ExitDuration: -1,
	}
	SidebarCollapseTransition = &ui.Transition{
		Animation: ui.Animation{Spring: ui.SpringOptions{Duration: 260 * time.Millisecond, Bounce: 0.0}},
		Pose:      true,
	}
	PanelSlideTransition = &ui.Transition{
		Animation:    ui.Animation{Spring: ui.SpringOptions{Duration: 280 * time.Millisecond, Bounce: 0.0}},
		Opacity:      true,
		Pose:         true,
		ExitDuration: 150 * time.Millisecond,
		ExitEase:     ui.EaseIn,
	}
	TabContentTransition = &ui.Transition{
		Animation:    ui.Animation{Spring: ui.SpringOptions{Duration: 240 * time.Millisecond, Bounce: 0.0}},
		Opacity:      true,
		Pose:         true,
		ExitDuration: -1,
	}
	DialogTransition = &ui.Transition{
		Animation:    ui.Animation{Spring: ui.SpringOptions{Duration: 260 * time.Millisecond, Bounce: 0.08}},
		Opacity:      true,
		Pose:         true,
		ExitDuration: 130 * time.Millisecond,
		ExitEase:     ui.EaseIn,
	}
	BottomSheetTransition = &ui.Transition{
		Animation:    ui.Animation{Spring: ui.SpringOptions{Duration: 300 * time.Millisecond, Bounce: 0.0}},
		Opacity:      true,
		Pose:         true,
		ExitDuration: 180 * time.Millisecond,
		ExitEase:     ui.EaseIn,
	}
	ContentFadeTransition = &ui.Transition{
		Animation:    ui.Animation{Spring: ui.SpringOptions{Duration: 260 * time.Millisecond, Bounce: 0.0}},
		Opacity:      true,
		Pose:         true,
		ExitDuration: -1,
	}
	ButtonTransition = &ui.Transition{
		Animation: ui.Animation{Spring: ui.SpringOptions{Duration: 220 * time.Millisecond, Bounce: 0.14}},
		Pose:      true,
		Opacity:   true,
		Colors:    true,
	}
	IconBtnTransition = &ui.Transition{
		Animation: ui.Animation{Spring: ui.SpringOptions{Duration: 180 * time.Millisecond, Bounce: 0.12}},
		Pose:      true,
		Opacity:   true,
		Colors:    true,
	}
	CardTransition = &ui.Transition{
		Animation: ui.Animation{Spring: ui.SpringOptions{Duration: 240 * time.Millisecond, Bounce: 0.0}},
		Pose:      true,
		Opacity:   true,
	}
	RowTransition = &ui.Transition{
		Animation: ui.Animation{Duration: 140 * time.Millisecond, Ease: ui.EaseOut},
		Colors:    true,
		Pose:      true,
	}
	ColorTransition = &ui.Transition{
		Animation: ui.Animation{Duration: 150 * time.Millisecond, Ease: ui.EaseOut},
		Colors:    true,
	}
	PopTransition = &ui.Transition{
		Animation:    ui.Animation{Spring: ui.SpringOptions{Duration: 180 * time.Millisecond, Bounce: 0.14}},
		Opacity:      true,
		Pose:         true,
		ExitDuration: 100 * time.Millisecond,
		ExitEase:     ui.EaseIn,
	}
	MenuTransition = &ui.Transition{
		Animation:    ui.Animation{Spring: ui.SpringOptions{Duration: 180 * time.Millisecond, Bounce: 0.0}},
		Opacity:      true,
		Pose:         true,
		ExitDuration: -1,
	}
	FullViewTransition = &ui.Transition{
		Animation:    ui.Animation{Spring: ui.SpringOptions{Duration: 300 * time.Millisecond, Bounce: 0.0}},
		Opacity:      true,
		Pose:         true,
		ExitDuration: 160 * time.Millisecond,
		ExitEase:     ui.EaseIn,
	}
	MobileSheetCloseDuration      = 450 * time.Millisecond
	MobileSheetOpenSettleDuration = 420 * time.Millisecond
	MobileSheetTransition         = &ui.Transition{
		Animation:    ui.Animation{Spring: ui.SpringOptions{Duration: 320 * time.Millisecond, Bounce: 0.0}},
		Opacity:      true,
		Pose:         true,
		ExitDuration: MobileSheetCloseDuration,
		ExitEase:     ui.Linear,
	}
	MobileSheetCloseTransition = &ui.Transition{
		Animation: ui.Animation{Duration: MobileSheetCloseDuration, Ease: ui.EaseOut},
		Opacity:   true,
		Pose:      true,
	}
)

// Reusable style motion bundles paired with Takt's transitions.
var (
	ViewMotion         = s.Of(ui.Animate(ViewTransition), s.Enter(s.Opacity(0), s.Y(10)))
	SidebarMotion      = s.Of(ui.Animate(PanelSlideTransition), s.Enter(s.Opacity(0), s.X(-20)), s.Exit(s.Opacity(0), s.X(-20)))
	InspectorMotion    = s.Of(ui.Animate(PanelSlideTransition), s.Enter(s.Opacity(0), s.X(24)), s.Exit(s.Opacity(0), s.X(24)))
	InspectorTabMotion = s.Of(ui.Animate(TabContentTransition), s.Enter(s.Opacity(0), s.Y(8)))
	DialogPanelMotion  = s.Of(ui.Animate(DialogTransition), s.Enter(s.Opacity(0), s.Scale(0.94), s.Y(8)), s.Exit(s.Opacity(0), s.Scale(0.96), s.Y(6)))
	BottomSheetMotion  = s.Of(ui.Animate(BottomSheetTransition), s.Enter(s.Opacity(0), s.Y(260)), s.Exit(s.Opacity(0), s.Y(260)))
	ContentFadeMotion  = s.Of(ui.Animate(ContentFadeTransition), s.Enter(s.Opacity(0), s.Y(10)))
	DropdownMotion     = s.Of(ui.Animate(ContentFadeTransition), s.Enter(s.Opacity(0), s.Y(-4)))
	ButtonMotion       = s.Of(ui.Animate(ButtonTransition), HoverAttr(s.Scale(1.015)), s.Pressed(s.Scale(0.96)))
	IconBtnMotion      = s.Of(ui.Animate(IconBtnTransition), HoverAttr(s.Scale(1.06)), s.Pressed(s.Scale(0.91)))
	PlayerIconMotion   = s.Of(ui.Animate(IconBtnTransition), HoverAttr(s.Scale(1.12)), s.Pressed(s.Scale(0.90)))
	CardMotion         = s.Of(ui.Animate(CardTransition), HoverAttr(s.Y(-3), s.Scale(1.02)), s.Pressed(s.Scale(0.97), s.Opacity(0.88)))
	TileMotion         = s.Of(ui.Animate(CardTransition), HoverAttr(s.Y(-2)), s.Pressed(s.Scale(0.98)))
	RowMotion          = s.Of(ui.Animate(RowTransition), s.Pressed(s.Scale(0.992)))
	PopMotion          = s.Of(ui.Animate(PopTransition), s.Enter(s.Opacity(0), s.Scale(0.75)), s.Exit(s.Opacity(0), s.Scale(0.75)))
	MenuMotion         = s.Of(ui.Animate(MenuTransition), s.Enter(s.Opacity(0), s.Scale(0.96), s.Y(-4)))
	FullViewMotion     = s.Of(ui.Animate(FullViewTransition), s.Enter(s.Opacity(0), s.Scale(0.97)), s.Exit(s.Opacity(0), s.Scale(0.98)))
	MobileSheetMotion  = s.Of(ui.Animate(MobileSheetTransition), s.Enter(s.Opacity(0), s.Y(64)))
	MobileBarMotion    = s.Of(ui.Animate(PopTransition), s.Enter(s.Opacity(0), s.Y(16)), s.Exit(s.Opacity(0), s.Y(16)))
)

type SharedElementKind string

const (
	SharedArtwork SharedElementKind = "artwork"
	SharedTitle   SharedElementKind = "title"
	SharedArtist  SharedElementKind = "artist"
)

type SharedElementMatch struct {
	Kind    SharedElementKind
	TrackID string
}

func SharedElement(kind SharedElementKind, trackID string) s.Attr {
	return sharedElement(kind, trackID, false)
}

func SharedGraphicElement(kind SharedElementKind, trackID string) s.Attr {
	return sharedElement(kind, trackID, true)
}

var SharedTextMorph = ui.ContentTransition{
	Morph:     true,
	Animation: ui.Animation{Duration: 220 * time.Millisecond, Ease: ui.EaseOut, Oklab: true},
}

func sharedElement(kind SharedElementKind, trackID string, scaleContent bool) s.Attr {
	if trackID == "" {
		return s.Of()
	}
	return ui.Animate(&ui.Transition{
		Animation:    ui.Animation{Spring: ui.SpringOptions{Duration: 360 * time.Millisecond, Bounce: 0.0}, Oklab: true},
		Colors:       !scaleContent,
		Pose:         true,
		Opacity:      true,
		Match:        SharedElementMatch{Kind: kind, TrackID: trackID},
		Fly:          true,
		ScaleContent: scaleContent,
	})
}
