package theme

import (
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"takt/plugins/squircleglass"
)

func TestSurfaceAndControlTokensAreTranslucent(t *testing.T) {
	themes := []struct {
		name string
		th   *ui.Theme
	}{
		{"light", Light()},
		{"dark", Dark()},
	}

	translucent := []struct {
		name  string
		color s.Color
	}{
		{"CardBg", CardBg},
		{"CardHover", CardHover},
		{"ControlFill", ControlFill},
		{"ControlFillHover", ControlFillHover},
		{"ControlFillPressed", ControlFillPressed},
		{"InputFill", InputFill},
		{"RailFill", RailFill},
		{"ActivePillFill", ActivePillFill},
		{"ArtPlaceholder", ArtPlaceholder},
		{"ExplicitBg", ExplicitBg},
	}

	for _, tc := range themes {
		t.Run(tc.name, func(t *testing.T) {
			surf := tc.th.Surface
			hover := tc.th.SurfaceHover
			pressed := tc.th.SurfacePressed
			if !(0 < surf.A && surf.A < hover.A && hover.A < pressed.A && pressed.A < 255) {
				t.Fatalf("unexpected surface alpha progression: Surface=%d SurfaceHover=%d SurfacePressed=%d", surf.A, hover.A, pressed.A)
			}

			for _, tok := range translucent {
				got := tc.th.Resolve(tok.color)
				if got.A == 0 || got.A == 255 {
					t.Errorf("%s resolved alpha = %d, want 0 < A < 255 (%v)", tok.name, got.A, got)
				}
			}

			elev := tc.th.Resolve(ElevatedSurface)
			if elev.A < 240 {
				t.Errorf("ElevatedSurface resolved alpha = %d, want >= 240", elev.A)
			}
		})
	}
}

func TestCardsOnGlassPreserveBackdropVibrancy(t *testing.T) {
	makeView := func(th *ui.Theme) func() {
		return func() {
			c := ui.Current()
			c.SetTheme(th)
			ui.Box().Style(s.Width(200), s.Height(120), s.Position(s.Relative)).Children(func() {
				ui.Row().Style(s.Width(200), s.Height(120)).Children(func() {
					ui.Box().Style(s.Width(100), s.Height(120), s.Background(s.RGB(220, 40, 60)))
					ui.Box().Style(s.Width(100), s.Height(120), s.Background(s.RGB(30, 80, 220)))
				})
				ui.Box().
					Style(
						s.Position(s.Absolute),
						s.Left(10),
						s.Top(10),
						s.Width(180),
						s.Height(100),
						s.Padding(12),
					).
					Material(squircleglass.Glass{CornerRadius: 24, BlurRadius: 12, BottomGlow: -1}).
					Children(func() {
						ui.Box().
							Style(s.Width(s.Fill), s.Height(s.Fill)).
							Material(squircleglass.Surface{
								CornerRadius: 14,
								Fill:         s.Palette.Surface,
								Border:       s.Transparent,
								BottomGlow:   0,
							})
					})
			})
		}
	}

	for _, tc := range []struct {
		name string
		th   *ui.Theme
		dark bool
	}{
		{"light", Light(), false},
		{"dark", Dark(), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tt := ui.NewTester(makeView(tc.th), 200, 120)
			tt.SetDark(tc.dark)
			img := tt.Image()

			left := img.RGBAAt(45, 60)
			right := img.RGBAAt(155, 60)
			if int(left.R)-int(left.B) < 25 {
				t.Errorf("left card pixel %v lost red backdrop tint through glass", left)
			}
			if int(right.B)-int(right.R) < 25 {
				t.Errorf("right card pixel %v lost blue backdrop tint through glass", right)
			}
			if u := tt.Untracked(); len(u) > 0 {
				t.Errorf("untracked reads: %v", u)
			}
			if se := tt.StaticEffects(); len(se) > 0 {
				t.Errorf("static effects: %v", se)
			}

			opaque := ui.NewTester(makeView(tc.th), 200, 120)
			opaque.SetDark(tc.dark)
			opaque.SetPreferences(ui.Preferences{ReduceTransparency: true})
			oimg := opaque.Image()

			oLeft := oimg.RGBAAt(45, 60)
			oRight := oimg.RGBAAt(155, 60)
			if oLeft != oRight {
				t.Errorf("ReduceTransparency glass should be opaque and uniform: left=%v right=%v", oLeft, oRight)
			}
			if oLeft.A != 255 {
				t.Errorf("ReduceTransparency glass alpha = %d, want 255", oLeft.A)
			}
		})
	}
}

func TestDarkThemeIsDeepBlackish(t *testing.T) {
	dark := Dark()
	bg := dark.Background
	if bg.R > 10 || bg.G > 10 || bg.B > 10 {
		t.Fatalf("Dark().Background = %v, want deep near-black channels <= 10", bg)
	}
	for _, tc := range []struct {
		name  string
		color s.Color
	}{
		{"ElevatedSurface", ElevatedSurface},
		{"MenuBg", MenuBg},
	} {
		got := dark.Resolve(tc.color)
		if got.R > 18 || got.G > 18 || got.B > 18 {
			t.Errorf("%s dark resolved = %v, want channels <= 18", tc.name, got)
		}
	}
}

func TestIsMobileViewport(t *testing.T) {
	cases := []struct {
		name  string
		goos  string
		envUI string
		w     float32
		want  bool
	}{
		{"desktop_default_zero", "windows", "", 0, false},
		{"desktop_phone", "windows", "", 390, true},
		{"desktop_599", "windows", "", 599, true},
		{"desktop_600", "windows", "", 600, false},
		{"desktop_840", "windows", "", 840, false},
		{"desktop_1220", "windows", "", 1220, false},
		{"android_zero", "android", "", 0, true},
		{"android_phone", "android", "", 390, true},
		{"android_tablet_600", "android", "", 600, true},
		{"android_tablet_840", "android", "", 840, true},
		{"ios_tablet_1280", "ios", "", 1280, true},
		{"override_mobile", "windows", "mobile", 1220, true},
		{"override_tablet", "windows", "tablet", 1220, true},
		{"override_desktop", "android", "desktop", 390, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := isMobileViewportFor(tc.goos, tc.envUI, tc.w); got != tc.want {
				t.Fatalf("isMobileViewportFor(%q, %q, %.0f) = %v, want %v", tc.goos, tc.envUI, tc.w, got, tc.want)
			}
		})
	}
}
