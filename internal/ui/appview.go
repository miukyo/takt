package appui

import (
	"os"
	"runtime"
	"strings"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"takt/internal/state"
	"takt/internal/ui/desktop"
	"takt/internal/ui/dialogs"
	"takt/internal/ui/fonts"
	"takt/internal/ui/mobile"
	"takt/internal/ui/theme"
)

// IsMobilePlatform reports whether the app should launch in mobile UI mode
// (always true on iOS/Android, or when TAKT_UI=mobile is set for desktop preview).
func IsMobilePlatform() bool {
	if runtime.GOOS == "android" || runtime.GOOS == "ios" {
		return true
	}
	return strings.EqualFold(strings.TrimSpace(os.Getenv("TAKT_UI")), "mobile")
}

// IsForcedDesktop reports whether TAKT_UI=desktop disables narrow-window auto-switching.
func IsForcedDesktop() bool {
	return strings.EqualFold(strings.TrimSpace(os.Getenv("TAKT_UI")), "desktop")
}

// BuildMenu constructs the native desktop application menu bar.
func BuildMenu(st *state.Store) *mygo.Menu {
	return desktop.BuildMenu(st)
}

// BuildMenuWithUpdateItem constructs the native desktop menu with an optional updater item.
func BuildMenuWithUpdateItem(st *state.Store, updateItem *mygo.MenuItem) *mygo.Menu {
	return desktop.BuildMenuWithUpdateItem(st, updateItem)
}

func setupRoot(st *state.Store) *ui.Context {
	_ = fonts.Register()

	c := ui.Current()
	st.SetPoster(c.Post, c.Toast)
	ui.OnCleanup(func() {
		st.SetPoster(nil, nil)
	})

	// Apply user appearance preference (system, light, or dark) while keeping Takt's crimson accent.
	ui.Effect(func() {
		prefs := c.Preferences()
		prefs.Accent = s.Color{}
		mode := st.Appearance.Get()
		light := theme.Light().WithPreferences(prefs)
		dark := theme.Dark().WithPreferences(prefs)
		switch mode {
		case "light":
			c.SetTheme(light)
		case "dark":
			c.SetTheme(dark)
		default:
			c.SetThemes(light, dark)
		}
	})
	return c
}

func renderSharedDialogs(st *state.Store) {
	dialogs.OpenURLDialog(st)
	dialogs.AuthDialog(st)
	dialogs.PlaylistPickerDialog(st)
	dialogs.PlaylistCreateDialog(st)
	dialogs.PlaylistEditDialog(st)
	dialogs.EqualizerDialog(st)
	dialogs.UpdateDialog(st)
}

// DesktopView returns the Desktop UI root view function bound to st.
func DesktopView(st *state.Store) func() {
	return func() {
		setupRoot(st)
		desktop.View(st)
		renderSharedDialogs(st)
	}
}

// MobileView returns the BitChord-inspired Mobile UI root view function bound to st.
func MobileView(st *state.Store) func() {
	return func() {
		setupRoot(st)
		mobile.View(st)
		renderSharedDialogs(st)
	}
}

// AppView returns the root MyGo native UI view function bound to st, selecting
// Mobile UI on iOS/Android, TAKT_UI=mobile, or narrow viewports (< theme.MobileBreakpoint),
// and Desktop UI otherwise.
func AppView(st *state.Store) func() {
	return func() {
		c := setupRoot(st)
		forceMobile := IsMobilePlatform()
		forceDesktop := IsForcedDesktop()

		useMobile := ui.NewMemo(func() bool {
			if forceMobile {
				return true
			}
			if forceDesktop {
				return false
			}
			w := c.Size().Get().Width
			return w > 0 && w < theme.MobileBreakpoint
		})

		ui.Show(
			useMobile.Get,
			func() { mobile.View(st) },
			func() { desktop.View(st) },
		)
		renderSharedDialogs(st)
	}
}
