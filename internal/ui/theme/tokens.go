package theme

import (
	"runtime"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"takt/internal/ui/fonts"
)

// HideScrollbars suppresses scrollbars across scroll containers and theme defaults.
// Enabled by default on Android so touch scrolling runs cleanly without scrollbar chrome.
var HideScrollbars = runtime.GOOS == "android"

// ApplyScrollbars configures el's scrollbars according to the platform policy,
// disabling them on Android while leaving desktop scrollbars unchanged.
func ApplyScrollbars(el ui.Element) ui.Element {
	if HideScrollbars {
		el.Scrollbars(false)
	}
	return el
}

// Layout constants in DIPs aligned with floating squircle-glass HIG geometry.
const (
	TitleBarHeight        = 44
	TopBarHeight          = 44
	PlayerBarHeight       = 76
	PlayerBarBottomMargin = 14
	SidebarWidth          = 228
	InspectorWidth        = 320
	ContentTopPad         = 58
	ContentBottomPad      = 112
	ContentInsetX         = 28
	MinSidebarSize        = 820

	// Mobile shell & BitChord-inspired floating chrome geometry in DIPs.
	MobileBreakpoint       = 600
	MobilePageGutter       = 18
	MobileNavBarGutter     = 18
	MobileNavBarLift       = 6
	MobileNavBarHeight     = 62
	MobileMiniPlayerHeight = 56
	MobileMiniPlayerGap    = 8
	MobileTopBarHeight     = 52
	MobileTopControlSize   = 44
)

// Squircle corner radii in DIPs used consistently across chrome and controls.
const (
	RadiusBar     = 24
	RadiusIsland  = 17
	RadiusDialog  = 30
	RadiusCard    = 22
	RadiusControl = 16
	RadiusPill    = 15
	RadiusSmall   = 12
)

// Light returns Takt's Apple HIG Light theme using Inter Tight with >= 4.5:1 contrast.
func Light() *ui.Theme {
	t := &ui.Theme{
		Font:            fonts.Family,
		Background:      s.RGBA(255, 255, 255, 1),
		Surface:         s.RGBA(245, 245, 247, 0.96),
		SurfaceHover:    s.RGBA(0, 0, 0, 0.05),
		SurfacePressed:  s.RGBA(0, 0, 0, 0.10),
		Border:          s.RGBA(0, 0, 0, 0.06),
		BorderStrong:    s.RGBA(0, 0, 0, 0.22),
		Text:            s.RGBA(0, 0, 0, 0.88),
		TextMuted:       s.RGBA(0, 0, 0, 0.63),
		Accent:          s.RGBA(200, 30, 62, 1),
		AccentHover:     s.RGBA(173, 25, 53, 1),
		AccentPressed:   s.RGBA(146, 20, 44, 1),
		AccentText:      s.RGBA(255, 255, 255, 1),
		InactiveAccent:  s.RGBA(0, 0, 0, 0.53),
		Danger:          s.RGBA(198, 40, 40, 1),
		Warning:         s.RGBA(161, 92, 0, 1),
		Success:         s.RGBA(27, 127, 55, 1),
		Selection:       s.RGBA(200, 30, 62, 0.18),
		Focus:           s.RGBA(200, 30, 62, 0.55),
		FocusRingWidth:  2,
		FocusRingOffset: 1,
		Scrollbar:       s.RGBA(0, 0, 0, 0.28),
		Radius:          RadiusControl,
		FontSize:        13.5,
		Spacing:         4,
	}
	if HideScrollbars {
		t.Scrollbar = s.Transparent
		t.ScrollbarStyle = ui.ScrollbarStyle{
			Track:  s.Transparent,
			Thumb:  s.Transparent,
			Hover:  s.Transparent,
			Active: s.Transparent,
		}
	}
	return t
}

// Dark returns Takt's Apple HIG Dark theme using Inter Tight with >= 4.5:1 contrast.
func Dark() *ui.Theme {
	t := &ui.Theme{
		Dark:            true,
		Font:            fonts.Family,
		Background:      s.RGBA(20, 20, 22, 1),
		Surface:         s.RGBA(31, 31, 35, 0.96),
		SurfaceHover:    s.RGBA(255, 255, 255, 0.09),
		SurfacePressed:  s.RGBA(255, 255, 255, 0.15),
		Border:          s.RGBA(255, 255, 255, 0.10),
		BorderStrong:    s.RGBA(255, 255, 255, 0.18),
		Text:            s.RGBA(255, 255, 255, 0.96),
		TextMuted:       s.RGBA(255, 255, 255, 0.62),
		Accent:          s.RGBA(217, 38, 73, 1),
		AccentHover:     s.RGBA(232, 53, 88, 1),
		AccentPressed:   s.RGBA(189, 30, 61, 1),
		AccentText:      s.RGBA(255, 255, 255, 1),
		InactiveAccent:  s.RGBA(255, 255, 255, 0.39),
		Danger:          s.RGBA(239, 68, 68, 1),
		Warning:         s.RGBA(245, 158, 11, 1),
		Success:         s.RGBA(34, 197, 94, 1),
		Selection:       s.RGBA(217, 38, 73, 0.32),
		Focus:           s.RGBA(255, 92, 119, 0.65),
		FocusRingWidth:  2,
		FocusRingOffset: 1,
		Scrollbar:       s.RGBA(255, 255, 255, 0.28),
		Radius:          RadiusControl,
		FontSize:        13.5,
		Spacing:         4,
	}
	if HideScrollbars {
		t.Scrollbar = s.Transparent
		t.ScrollbarStyle = ui.ScrollbarStyle{
			Track:  s.Transparent,
			Thumb:  s.Transparent,
			Hover:  s.Transparent,
			Active: s.Transparent,
		}
	}
	return t
}

// Adaptive semantic colors that switch cleanly between Light and Dark appearances.
var (
	AccentLink     = s.LightDark(s.Hex("#c81e3e"), s.Hex("#ff5c77"))
	CardBg         = s.LightDark(s.Hex("#ffffff"), s.Hex("#1c1c20"))
	CardHover      = s.LightDark(s.Hex("#f4f4f7"), s.Hex("#26262d"))
	RowHover       = s.LightDark(s.RGBA(0, 0, 0, 0.04), s.RGBA(255, 255, 255, 0.06))
	RowActive      = s.LightDark(s.RGBA(200, 30, 62, 0.10), s.RGBA(255, 92, 119, 0.16))
	ArtPlaceholder = s.LightDark(s.Hex("#e8e8ed"), s.Hex("#28282e"))
	ExplicitBg     = s.LightDark(s.Hex("#e5e5ea"), s.Hex("#32323a"))
	HeroTint       = s.LightDark(s.RGBA(200, 30, 62, 0.06), s.RGBA(217, 38, 73, 0.14))
	ControlHover   = s.LightDark(s.RGBA(0, 0, 0, 0.06), s.RGBA(255, 255, 255, 0.11))
	ControlActive  = s.LightDark(s.RGBA(200, 30, 62, 0.14), s.RGBA(255, 92, 119, 0.22))
	SurfaceBorder  = s.LightDark(s.RGBA(0, 0, 0, 0.06), s.RGBA(255, 255, 255, 0.10))
	InputFill      = s.LightDark(s.RGBA(244, 244, 247, 0.96), s.RGBA(31, 31, 38, 0.95))
	RailFill       = s.LightDark(s.RGBA(238, 238, 243, 0.92), s.RGBA(28, 28, 34, 0.94))
	ActivePillFill = s.LightDark(s.Hex("#ffffff"), s.Hex("#32323b"))
	MenuBg         = s.LightDark(s.RGBA(252, 252, 254, 0.96), s.RGBA(28, 28, 34, 0.96))
	MenuBorder     = s.LightDark(s.RGBA(0, 0, 0, 0.06), s.RGBA(255, 255, 255, 0.10))
	MenuShadow     = s.LightDark(s.RGBA(0, 0, 0, 0.15), s.RGBA(0, 0, 0, 0.45))
	MenuInnerGlow  = s.LightDark(s.RGBA(255, 255, 255, 0.55), s.RGBA(255, 255, 255, 0.08))
	MenuSeparator  = s.LightDark(s.RGBA(0, 0, 0, 0.08), s.RGBA(255, 255, 255, 0.10))
)

// Typography style bundles tuned for Inter Tight.
var (
	LargeTitle         = s.Of(s.FontSize(28), s.FontWeight(s.Bold))
	MobileDisplayTitle = s.Of(s.FontSize(32), s.FontWeight(s.Bold))
	MobileSectionTitle = s.Of(s.FontSize(20), s.FontWeight(s.Bold))
	SectionTitle       = s.Of(s.FontSize(18), s.FontWeight(s.Bold))
	Headline     = s.Of(s.FontSize(14), s.FontWeight(s.Semibold))
	CardTitle    = s.Of(s.FontSize(13.5), s.FontWeight(s.Semibold))
	Body         = s.Of(s.FontSize(13.5), s.FontWeight(s.Regular))
	Callout      = s.Of(s.FontSize(12), s.FontWeight(s.Regular), s.TextColor(s.Palette.TextMuted))
	Caption      = s.Of(s.FontSize(11), s.FontWeight(s.Medium), s.TextColor(s.Palette.TextMuted))
	Eyebrow      = s.Of(s.FontSize(11), s.FontWeight(s.Semibold), s.TextColor(AccentLink))
)

// ColorFromInt64 extracts an RGB color from YouTube Music's ARGB integer tile color.
func ColorFromInt64(v int64) s.Color {
	r := uint8((v >> 16) & 0xff)
	g := uint8((v >> 8) & 0xff)
	b := uint8(v & 0xff)
	return s.RGB(r, g, b)
}
