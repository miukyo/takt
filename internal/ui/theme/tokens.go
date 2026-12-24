package theme

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"takt/internal/ui/fonts"
)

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
	return &ui.Theme{
		Font:            fonts.Family,
		Background:      s.Hex("#ffffff"),
		Surface:         s.Hex("#f5f5f7"),
		SurfaceHover:    s.Hex("#eaeaef"),
		SurfacePressed:  s.Hex("#dfdfe6"),
		Border:          s.Hex("#e2e2e7"),
		BorderStrong:    s.Hex("#c7c7d1"),
		Text:            s.Hex("#1d1d1f"),
		TextMuted:       s.Hex("#5e5e66"), // 6.36:1 on white, 5.85:1 on surface
		Accent:          s.Hex("#c81e3e"), // 5.68:1 with white text
		AccentHover:     s.Hex("#ad1935"),
		AccentPressed:   s.Hex("#92142c"),
		AccentText:      s.Hex("#ffffff"),
		InactiveAccent:  s.Hex("#76767e"),
		Danger:          s.Hex("#c62828"),
		Warning:         s.Hex("#a15c00"),
		Success:         s.Hex("#1b7f37"),
		Selection:       s.RGBA(200, 30, 62, 0.18),
		Focus:           s.RGBA(200, 30, 62, 0.55),
		FocusRingWidth:  2,
		FocusRingOffset: 1,
		Scrollbar:       s.RGBA(0, 0, 0, 0.28),
		Radius:          RadiusControl,
		FontSize:        13.5,
		Spacing:         4,
	}
}

// Dark returns Takt's Apple HIG Dark theme using Inter Tight with >= 4.5:1 contrast.
func Dark() *ui.Theme {
	return &ui.Theme{
		Dark:            true,
		Font:            fonts.Family,
		Background:      s.Hex("#141416"),
		Surface:         s.Hex("#1f1f23"),
		SurfaceHover:    s.Hex("#2a2a30"),
		SurfacePressed:  s.Hex("#34343c"),
		Border:          s.Hex("#2e2e35"),
		BorderStrong:    s.Hex("#474752"),
		Text:            s.Hex("#f5f5f7"),
		TextMuted:       s.Hex("#a1a1aa"), // 7.19:1 on #141416, 6.41:1 on #1f1f23
		Accent:          s.Hex("#d92649"), // 4.86:1 with white text
		AccentHover:     s.Hex("#e83558"),
		AccentPressed:   s.Hex("#bd1e3d"),
		AccentText:      s.Hex("#ffffff"),
		InactiveAccent:  s.Hex("#6e6e77"),
		Danger:          s.Hex("#ef4444"),
		Warning:         s.Hex("#f59e0b"),
		Success:         s.Hex("#22c55e"),
		Selection:       s.RGBA(217, 38, 73, 0.32),
		Focus:           s.RGBA(255, 92, 119, 0.65),
		FocusRingWidth:  2,
		FocusRingOffset: 1,
		Scrollbar:       s.RGBA(255, 255, 255, 0.28),
		Radius:          RadiusControl,
		FontSize:        13.5,
		Spacing:         4,
	}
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
	LargeTitle   = s.Of(s.FontSize(28), s.FontWeight(s.Bold))
	SectionTitle = s.Of(s.FontSize(18), s.FontWeight(s.Bold))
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
