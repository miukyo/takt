package dialogs

import (
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"takt/internal/domain"
	"takt/internal/state"
	"takt/internal/ui/components"
	"takt/internal/ui/icons"
	"takt/internal/ui/theme"
	"takt/plugins/squircleglass"
)

// AuthDialog renders the floating squircle-glass dialog for signing in to YouTube Music via WebView.
func AuthDialog(st *state.Store) {
	ui.Watch(st.AuthDialog.Get, func(open, wasOpen bool) {
		if wasOpen && !open {
			st.CancelPendingAuth()
		}
	})

	presentModal(st.AuthDialog, modalOptions{
		desktopWidth: 476,
		sheet:        components.SheetOptions{Label: "Account Sheet"},
	}, func(isSheet bool) {

		// Dialog Header
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(10)).Children(func() {
			ui.Text(func() string {
				if st.IsSignedIn() {
					return "Accounts"
				}
				return "Sign in to YouTube Music"
			}).Style(theme.SectionTitle, s.Grow(1), s.MinWidth(0))
			if !isSheet {
				components.IconButton(icons.Close, "Close Account Dialog", components.IconButtonOptions{
					Size:     28,
					IconSize: 14,
					Radius:   14,
					OnClick:  st.CloseAuthDialog,
				})
			}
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
	ui.Text("Sync playlists, likes, and history.").
		Style(theme.Callout)

	renderAuthFeedback(st)

	ui.Row().Style(s.Width(s.Fill), s.Justify(s.End), s.Padding(4, 0, 0, 0)).Children(func() {
		components.PrimaryButton("Sign In", icons.LogIn, st.SignInWithWebView).
			Disabled(st.AuthBusy.Get)
	})
}

func renderSignedInAuth(st *state.Store, acct domain.AccountInfo) {
	// Active account card.
	ui.Row().Style(
		s.Width(s.Fill),
		s.Padding(12, 14),
		s.Gap(12),
		s.Align(s.Center),
	).Material(squircleglass.Surface{
		CornerRadius: 18,
		Fill:         s.Palette.Surface,
		Border:       s.Transparent,
		BottomGlow:   0,
	}).Children(func() {
		components.Avatar(st.Art, acct.AvatarURL, 44)
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
			ui.Text(acct.Name).Style(theme.Headline, s.SingleLine(true))
			sub := strings.TrimSpace(acct.ChannelHandle)
			if sub == "" {
				sub = strings.TrimSpace(acct.Email)
			}
			if sub != "" {
				ui.Text(sub).Style(theme.Callout, s.SingleLine(true))
			}
		})
		ui.Icon(icons.Check).Style(s.Width(16), s.Height(16), s.TextColor(theme.AccentLink), s.NoShrink(true))
	})

	// Other saved accounts for quick switching.
	otherAccounts := ui.NewMemoFunc(func() []domain.AccountInfo {
		all := st.Accounts.Get()
		if len(all) <= 1 {
			return nil
		}
		activeID := acct.ID
		var out []domain.AccountInfo
		for _, a := range all {
			if a.ID != activeID {
				out = append(out, a)
			}
		}
		return out
	}, slices.Equal)
	ui.Show(func() bool { return len(otherAccounts.Get()) > 0 }, func() {
		ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
			ui.Text("Switch Account").Style(theme.Caption, s.Padding(2, 2, 0, 2))
			ui.For(otherAccounts, func(a domain.AccountInfo) string { return a.ID }, func(other domain.AccountInfo) {
				sub := strings.TrimSpace(other.ChannelHandle)
				if sub == "" {
					sub = strings.TrimSpace(other.Email)
				}
				ui.Row().Style(
					s.Width(s.Fill),
					s.Padding(8, 10),
					s.Gap(10),
					s.Align(s.Center),
				).Material(squircleglass.Surface{
					CornerRadius: 14,
					Fill:         s.Palette.Surface,
					HoverFill:    s.Palette.SurfaceHover,
					PressedFill:  s.Palette.SurfacePressed,
					Border:       s.Transparent,
					BottomGlow:   0,
				}).Children(func() {
					ui.ButtonBase().
						Style(
							s.Grow(1),
							s.MinWidth(0),
							s.Gap(10),
							s.Align(s.Center),
							s.Justify(s.Start),
							s.Cursor(s.CursorPointer),
						).
						Label("Switch to " + other.Name).
						OnClick(func() { st.SwitchAccount(other.ID) }).
						Children(func() {
							components.Avatar(st.Art, other.AvatarURL, 34)
							ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
								ui.Text(other.Name).Style(theme.CardTitle, s.SingleLine(true))
								if sub != "" {
									ui.Text(sub).Style(theme.Caption, s.SingleLine(true))
								}
							})
						})
					components.IconButton(icons.Close, "Remove "+other.Name, components.IconButtonOptions{
						Size:     26,
						IconSize: 12,
						Radius:   10,
						OnClick:  func() { st.RemoveAccount(other.ID) },
					})
				})
			})
		})
	})

	renderAuthFeedback(st)

	ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Justify(s.End), s.Gap(8), s.Padding(4, 0, 0, 0)).Children(func() {
		components.SecondaryButton("Add Account", icons.UserPlus, st.SignInWithWebView).
			Disabled(st.AuthBusy.Get)
		components.SecondaryButton("Refresh", icons.Refresh, st.VerifyCurrentSession).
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
			ui.Text(st.AuthErr.Get).Style(theme.Callout, s.TextColor(s.Palette.Text), s.Width(s.Fill))
		})
	})
}
