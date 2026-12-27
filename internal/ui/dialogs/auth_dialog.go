package dialogs

import (
	"path/filepath"
	"runtime"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"takt/internal/auth"
	"takt/internal/domain"
	"takt/internal/state"
	"takt/internal/ui/components"
	"takt/internal/ui/icons"
	"takt/internal/ui/theme"
	"takt/plugins/squircleglass"
)

// AuthDialog renders the floating squircle-glass dialog for signing in via WebView
// or importing YouTube Music cookies from installed desktop browsers using kooky.
func AuthDialog(st *state.Store) {
	ui.Watch(st.AuthDialog.Get, func(open, wasOpen bool) {
		if wasOpen && !open {
			st.CancelPendingAuth()
		}
	})

	c := ui.Current()
	ui.DialogBase(st.AuthDialog, func(backdrop, panel ui.Element) {
		backdrop.Style(s.Background(s.RGBA(0, 0, 0, 0.34)))
		panel.Style(
			s.Dynamic(func() s.Attr {
				w := c.Size().Get().Width
				if w <= 0 {
					return s.Width(476)
				}
				return s.Width(min(max(w-28, 280), 476))
			}),
			s.Padding(24),
			s.Gap(14),
			s.Cursor(s.CursorDefault),
			theme.DialogPanelMotion,
		).Material(squircleglass.Glass{
			CornerRadius:  theme.RadiusDialog,
			BlurRadius:    20,
			BottomGlow:    0.80,
			BorderOpacity: 1.0,
		})

		// Dialog Header
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(10)).Children(func() {
			ui.Text(func() string {
				if st.IsSignedIn() {
					return "YouTube Music Account"
				}
				return "Sign in to YouTube Music"
			}).Style(theme.SectionTitle, s.Grow(1), s.MinWidth(0))
			components.IconButton(icons.Close, "Close Account Dialog", components.IconButtonOptions{
				Size:     28,
				IconSize: 14,
				Radius:   14,
				OnClick:  st.CloseAuthDialog,
			})
		})

		ui.DynamicOn(
			func() domain.AccountInfo {
				if acct := st.Account.Get(); acct != nil {
					return *acct
				}
				return domain.AccountInfo{}
			},
			func(acct domain.AccountInfo) {
				if acct.Name == "" {
					renderSignedOutAuth(st)
				} else {
					renderSignedInAuth(st, acct)
				}
			},
		)
	})
}

func renderSignedOutAuth(st *state.Store) {
	ui.Text("Connect your account for personalized mixes, synced suggestions, and reliable playback.").
		Style(theme.Callout)

	// WebView Sign-In card
	ui.Row().Style(
		s.Width(s.Fill),
		s.Padding(14, 16),
		s.Gap(12),
		s.Align(s.Center),
	).Material(squircleglass.Surface{
		CornerRadius: 18,
		Fill:         s.Palette.Surface,
		Border:       s.Transparent,
		BottomGlow:   0,
	}).Children(func() {
		ui.Box().Style(
			s.Width(36),
			s.Height(36),
			s.Align(s.Center),
			s.Justify(s.Center),
			s.NoShrink(true),
		).Material(squircleglass.Surface{
			CornerRadius: 12,
			Fill:         theme.ControlActive,
			Border:       s.Transparent,
			BottomGlow:   0,
		}).Children(func() {
			ui.Icon(icons.Globe).Style(s.Width(18), s.Height(18), s.TextColor(theme.AccentLink))
		})
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
			ui.Text("Browser Window (WebView)").Style(theme.Headline)
			ui.Text("Sign in directly with Google in a private window.").Style(theme.Callout)
		})
		components.PrimaryButton("Sign In", icons.LogIn, st.SignInWithWebView).
			Disabled(st.AuthBusy.Get)
	})

	// Desktop Browser Cookie Import (kooky) section
	if runtime.GOOS != "android" && runtime.GOOS != "ios" {
		ui.Column().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
			ui.Icon(icons.Cookie).Style(s.Width(15), s.Height(15), s.TextColor(s.Palette.TextMuted))
			ui.Text("Import from Desktop Browser").Style(theme.Headline, s.Grow(1), s.MinWidth(0))
			components.SecondaryButton("Rescan", icons.Refresh, st.ScanBrowsers).
				Style(s.Height(28), s.Padding(0, 10)).
				Disabled(func() bool { return st.BrowserScanning.Get() || st.AuthBusy.Get() })
		})

		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(10), s.Padding(2, 2)).Children(func() {
			ui.Text("Close browser processes before importing").Style(theme.Caption, s.Grow(1), s.MinWidth(0))
			ui.Switch(st.CloseBrowserOnImport, "").
				Label("Close browser processes before importing").
				Disabled(st.AuthBusy.Get)
		})

		theme.ApplyScrollbars(ui.Column().Style(
			s.Width(s.Fill),
			s.MaxHeight(196),
			s.Overflow(s.Scroll),
			s.Gap(6),
		)).Children(func() {
			ui.Show(st.BrowserScanning.Get, func() {
				ui.Row().Style(
					s.Width(s.Fill),
					s.Padding(14, 12),
					s.Gap(10),
					s.Align(s.Center),
					s.Justify(s.Center),
				).Children(func() {
					ui.Spinner().Label("Scanning browsers")
					ui.Text("Scanning installed browsers…").Style(theme.Callout)
				})
			})

			ui.Show(func() bool {
				return !st.BrowserScanning.Get() && len(st.BrowserProfiles.Get()) == 0
			}, func() {
				ui.Box().Style(
					s.Width(s.Fill),
					s.Padding(14, 16),
				).Material(squircleglass.Surface{
					CornerRadius: 14,
					Fill:         s.Palette.Surface,
					Border:       s.Transparent,
					BottomGlow:   0,
				}).Children(func() {
					ui.Text("No desktop browser cookie stores detected. Use Browser Window sign-in above.").
						Style(theme.Callout)
				})
			})

			ui.Show(func() bool {
				return !st.BrowserScanning.Get() && len(st.BrowserProfiles.Get()) > 0
			}, func() {
				ui.For(
					st.BrowserProfiles.Get,
					func(p domain.BrowserProfile) string {
						if p.ID != "" {
							return p.ID
						}
						return p.Label
					},
					func(p domain.BrowserProfile) {
						sub := "Browser profile"
						if p.IsDefaultProfile {
							sub = "Default profile"
						} else if p.FilePath != "" {
							if dir := filepath.Base(filepath.Dir(p.FilePath)); dir != "" && dir != "." && dir != string(filepath.Separator) {
								sub = dir
							}
						}
						row := ui.ButtonBase().
							Style(
								s.Width(s.Fill),
								s.Padding(10, 12),
								s.Gap(10),
								s.Align(s.Center),
								s.Disabled(s.Opacity(0.5), s.Cursor(s.CursorDefault)),
								s.Cursor(s.CursorPointer),
								theme.RowMotion,
							).
							Material(squircleglass.Surface{
								CornerRadius: 14,
								Fill:         s.Palette.Surface,
								HoverFill:    s.Palette.SurfaceHover,
								PressedFill:  s.Palette.SurfacePressed,
								Border:       s.Transparent,
								BottomGlow:   0,
							}).
							Label(p.Label).
							Disabled(st.AuthBusy.Get).
							OnClick(func() {
								st.ImportBrowserCookies(p)
							})
						row.Children(func() {
							ui.Icon(icons.Globe).Style(s.Width(16), s.Height(16), s.TextColor(s.Palette.TextMuted))
							ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
								ui.Text(p.Label).Style(theme.CardTitle, s.SingleLine(true))
								ui.Text(sub).Style(theme.Caption, s.SingleLine(true))
							})
							ui.Text("Import").Style(s.FontSize(12.5), s.FontWeight(s.Semibold), s.TextColor(theme.AccentLink), s.NoWrap(true))
						})
					},
				)
			})
		})
	})
	}

	renderAuthFeedback(st)

	// Security notice
	ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(7), s.Padding(2, 0, 0, 0)).Children(func() {
		ui.Icon(icons.ShieldCheck).Style(s.Width(14), s.Height(14), s.TextColor(s.Palette.Success), s.NoShrink(true))
		ui.Text("Cookies are encrypted with AES-256-GCM using your OS credential store.").
			Style(theme.Caption, s.Grow(1), s.MinWidth(0))
	})
}

func renderSignedInAuth(st *state.Store, acct domain.AccountInfo) {
	ui.Row().Style(
		s.Width(s.Fill),
		s.Padding(16),
		s.Gap(14),
		s.Align(s.Center),
	).Material(squircleglass.Surface{
		CornerRadius: 20,
		Fill:         s.Palette.Surface,
		Border:       s.Transparent,
		BottomGlow:   0,
	}).Children(func() {
		components.Avatar(st.Art, acct.AvatarURL, 52)
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(3)).Children(func() {
			ui.Text(acct.Name).Style(theme.Headline, s.SingleLine(true))
			sub := strings.TrimSpace(acct.ChannelHandle)
			if sub == "" {
				sub = strings.TrimSpace(acct.Email)
			}
			if sub != "" {
				ui.Text(sub).Style(theme.Callout, s.SingleLine(true))
			}
			source := strings.TrimSpace(acct.Source)
			if source == "" {
				source = "Saved session"
			}
			ui.Row().Style(s.Align(s.Center), s.Gap(5), s.Padding(2, 0, 0, 0)).Children(func() {
				ui.Icon(icons.ShieldCheck).Style(s.Width(12), s.Height(12), s.TextColor(s.Palette.Success), s.NoShrink(true))
				ui.Text("Connected via "+source+" · Saved securely · History sync active").Style(theme.Caption, s.SingleLine(true))
			})
		})
	})

	renderAuthFeedback(st)

	ui.Row().Style(s.Width(s.Fill), s.Justify(s.End), s.Gap(10), s.Padding(4, 0, 0, 0)).Children(func() {
		components.SecondaryButton("Refresh Session", icons.Refresh, st.VerifyCurrentSession).
			Disabled(st.AuthBusy.Get)
		components.PrimaryButton("Sign Out", icons.LogOut, st.SignOut)
	})
}

func renderAuthFeedback(st *state.Store) {
	ui.Show(st.AuthBusy.Get, func() {
		ui.Row().Style(
			s.Width(s.Fill),
			s.Padding(10, 12),
			s.Gap(10),
			s.Align(s.Center),
			theme.ContentFadeMotion,
		).Material(squircleglass.Surface{
			CornerRadius: 14,
			Fill:         s.Palette.Surface,
			Border:       s.Transparent,
			BottomGlow:   0,
		}).Children(func() {
			ui.Spinner().Label("Authenticating")
			ui.Text(st.AuthStatus.Get).Style(theme.Callout, s.Grow(1), s.MinWidth(0))
			components.SecondaryButton("Cancel", nil, st.CancelPendingAuth).
				Style(s.Height(28), s.Padding(0, 10))
		})
	})

	ui.Show(func() bool { return st.AuthErr.Get() != "" }, func() {
		ui.Row().Style(
			s.Width(s.Fill),
			s.Padding(12, 14),
			s.Gap(10),
			s.Align(s.Center),
			theme.ContentFadeMotion,
		).Material(squircleglass.Surface{
			CornerRadius: 14,
			Fill:         s.LightDark(s.RGBA(198, 40, 40, 0.10), s.RGBA(239, 68, 68, 0.16)),
			Border:       s.Transparent,
			BottomGlow:   0,
		}).Children(func() {
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(8)).Children(func() {
				ui.Text(st.AuthErr.Get).Style(theme.Callout, s.TextColor(s.Palette.Text), s.Width(s.Fill))
				ui.DynamicOn(
					func() domain.BrowserProfile {
						if p := st.LockedBrowserProfile.Get(); p != nil {
							return *p
						}
						return domain.BrowserProfile{}
					},
					func(p domain.BrowserProfile) {
						if p.Browser == "" {
							return
						}
						components.SecondaryButton("Close "+auth.BrowserDisplayName(p.Browser)+" & Retry", nil, func() {
							st.ImportBrowserCookiesClosingProcess(p)
						}).Style(s.Height(28), s.Padding(0, 10)).
							Disabled(st.AuthBusy.Get)
					},
				)
			})
		})
	})
}
