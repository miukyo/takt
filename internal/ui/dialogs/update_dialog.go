package dialogs

import (
	"fmt"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"takt/internal/domain"
	"takt/internal/state"
	"takt/internal/ui/icons"
	"takt/internal/ui/theme"
	"takt/plugins/squircleglass"
)

var (
	updateHairlineColor = s.LightDark(s.RGBA(0, 0, 0, 0.12), s.RGBA(255, 255, 255, 0.14))
	updateRowHover      = s.LightDark(s.RGBA(0, 0, 0, 0.05), s.RGBA(255, 255, 255, 0.08))
	updateRowPressed    = s.LightDark(s.RGBA(0, 0, 0, 0.09), s.RGBA(255, 255, 255, 0.13))
	updateTrackColor    = s.LightDark(s.RGBA(0, 0, 0, 0.12), s.RGBA(255, 255, 255, 0.16))
	updateWarnBg        = s.LightDark(s.RGBA(161, 92, 0, 0.10), s.RGBA(245, 158, 11, 0.16))
	updateWarnBorder    = s.LightDark(s.RGBA(161, 92, 0, 0.24), s.RGBA(245, 158, 11, 0.30))
	updateSHABg         = s.LightDark(s.RGBA(0, 0, 0, 0.045), s.RGBA(255, 255, 255, 0.07))
	updateSHAVerifiedBg = s.LightDark(s.RGBA(27, 127, 55, 0.10), s.RGBA(34, 197, 94, 0.16))
)

// UpdateDialog renders a BitChord-inspired frosted squircle alert for Android in-app updates,
// including SHA-256 verification status, resumable download progress, release notes, and the
// "Install unknown apps" permission flow.
func UpdateDialog(st *state.Store) {
	c := ui.Current()
	mdOpts := &markdown.Options{
		Theme: &markdown.Theme{
			FontSize:     12.5,
			LineHeight:   1.4,
			BlockSpacing: 0.55,
			ItemSpacing:  0.25,
		},
		OnLink: func(u string) bool {
			lower := strings.ToLower(strings.TrimSpace(u))
			if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") {
				st.OpenExternalURL(u)
				return true
			}
			return false
		},
	}

	ui.DialogBase(st.UpdateDialogOpen, func(backdrop, panel ui.Element) {
		backdrop.Style(s.Background(s.RGBA(0, 0, 0, 0.28)))
		panel.Style(
			s.Dynamic(func() s.Attr {
				w := c.Size().Get().Width
				if w <= 0 {
					return s.Width(296)
				}
				return s.Width(min(max(w-44, 272), 312))
			}),
			s.Padding(0),
			s.Gap(0),
			s.Overflow(s.Clip),
			s.Cursor(s.CursorDefault),
			theme.DialogPanelMotion,
		).Material(squircleglass.Glass{
			CornerRadius:  theme.RadiusCard,
			BlurRadius:    20,
			BottomGlow:    0.75,
			BorderOpacity: 1.0,
		})

		// Header & body content.
		ui.Column().
			Style(
				s.Width(s.Fill),
				s.Padding(20, 18, 16, 18),
				s.Gap(6),
				s.Align(s.Center),
			).
			Children(func() {
				ui.Text(func() string {
					if st.AppUpdate.Get().Phase == domain.UpdatePermissionRequired {
						return "Install Permission"
					}
					return "Software Update"
				}).Style(
					s.FontSize(17),
					s.FontWeight(s.Semibold),
					s.TextColor(s.Palette.Text),
					s.TextAlign(s.Center),
				)

				ui.Text(func() string {
					return updateBodyText(st.AppUpdate.Get())
				}).Style(
					s.FontSize(13),
					s.LineHeight(1.35),
					s.TextColor(s.Palette.TextMuted),
					s.TextAlign(s.Center),
				)

				// Thin 4dp hairline progress bar during download, verification, or failure.
				ui.Show(func() bool {
					phase := st.AppUpdate.Get().Phase
					return phase == domain.UpdateDownloading || phase == domain.UpdateVerifying || phase == domain.UpdateFailed
				}, func() {
					bar := ui.Box().Style(s.Width(s.Fill), s.Height(4), s.Margin(6, 0, 0, 0))
					bar.Draw(func(p *ui.Painter, r ui.Rect) {
						up := st.AppUpdate.Peek()
						squircleglass.PaintSurface(p, r, squircleglass.Surface{
							CornerRadius: 2,
							Fill:         updateTrackColor,
							Border:       s.Transparent,
							BottomGlow:   0,
						})
						if up.Phase == domain.UpdateFailed {
							return
						}
						frac := up.Progress
						if up.Phase == domain.UpdateVerifying {
							frac = 1
						}
						if frac <= 0 {
							return
						}
						if frac > 1 {
							frac = 1
						}
						fillRect := r
						fillRect.W = max(r.W*frac, 4)
						squircleglass.PaintSurface(p, fillRect, squircleglass.Surface{
							CornerRadius: 2,
							Fill:         s.Palette.Accent,
							Border:       s.Transparent,
							BottomGlow:   0,
						})
					})
					ui.Watch(
						func() domain.UpdateState { return st.AppUpdate.Get() },
						func(_, _ domain.UpdateState) { bar.Repaint() },
					)
				})

				// Failure detail message.
				ui.Show(func() bool {
					up := st.AppUpdate.Get()
					return up.Phase == domain.UpdateFailed && strings.TrimSpace(up.Error) != ""
				}, func() {
					ui.Text(func() string {
						return st.AppUpdate.Get().Error
					}).Style(
						s.FontSize(11.5),
						s.TextColor(s.Palette.Danger),
						s.TextAlign(s.Center),
						s.Margin(2, 0, 0, 0),
					)
				})

				// SHA-256 verification status pill.
				ui.Show(func() bool {
					up := st.AppUpdate.Get()
					return up.VerifiedSHA256 != "" || (up.Release != nil && up.Release.ExpectedSHA256 != "")
				}, func() {
					ui.DynamicOn(
						func() bool { return st.AppUpdate.Get().VerifiedSHA256 != "" },
						func(verified bool) {
							bg := updateSHABg
							fg := s.Palette.TextMuted
							if verified {
								bg = updateSHAVerifiedBg
								fg = s.Palette.Success
							}
							ui.Row().
								Style(
									s.Padding(4, 10),
									s.Gap(5),
									s.Align(s.Center),
									s.Margin(4, 0, 0, 0),
								).
								Material(squircleglass.Surface{
									CornerRadius: 10,
									Fill:         bg,
									Border:       s.Transparent,
									BottomGlow:   0,
								}).
								Children(func() {
									ui.Icon(icons.ShieldCheck).Style(s.Width(13), s.Height(13), s.TextColor(fg), s.NoShrink(true))
									ui.Text(func() string {
										up := st.AppUpdate.Get()
										if up.VerifiedSHA256 != "" {
											return "SHA-256 verified · " + up.ShortVerifiedSHA256()
										}
										if up.Release != nil && up.Release.SHASource != "" {
											return "SHA-256 · " + up.Release.SHASource
										}
										if up.Release != nil {
											return "SHA-256 · " + up.Release.ShortSHA256()
										}
										return "SHA-256"
									}).Style(s.FontSize(11), s.FontWeight(s.Medium), s.TextColor(fg), s.SingleLine(true))
								})
						},
					)
				})

				// Permission denied hint banner.
				ui.Show(func() bool {
					return st.AppUpdate.Get().PermissionDeniedHint
				}, func() {
					ui.Column().
						Style(
							s.Width(s.Fill),
							s.Padding(8, 10),
							s.Margin(4, 0, 0, 0),
						).
						Material(squircleglass.Surface{
							CornerRadius: 12,
							Fill:         updateWarnBg,
							Border:       updateWarnBorder,
							BottomGlow:   0,
						}).
						Children(func() {
							ui.Text("Permission is still disabled. Enable \"Allow from this source\" in Android Settings to install the update.").Style(
								s.FontSize(11.5),
								s.LineHeight(1.35),
								s.TextColor(s.Palette.Warning),
								s.TextAlign(s.Center),
							)
						})
				})

				// Scrollable Markdown release notes.
				ui.Show(func() bool {
					rel := st.AppUpdate.Get().Release
					return rel != nil && strings.TrimSpace(rel.Notes) != ""
				}, func() {
					ui.Column().Style(s.Width(s.Fill), s.Gap(6), s.Margin(8, 0, 0, 0)).Children(func() {
						updateHairline()
						ui.Text("What's New").Style(
							s.FontSize(12),
							s.FontWeight(s.Semibold),
							s.TextColor(s.Palette.TextMuted),
							s.Padding(4, 0, 0, 0),
						)
						theme.ApplyScrollbars(ui.ScrollView().Style(
							s.Width(s.Fill),
							s.MaxHeight(200),
						)).Children(func() {
							markdown.View(func() string {
								if rel := st.AppUpdate.Get().Release; rel != nil {
									return rel.Notes
								}
								return ""
							}, mdOpts)
						})
					})
				})
			})

		// Stacked full-bleed 44dp hairline action rows.
		updateHairline()
		type actionKey struct {
			phase  domain.UpdatePhase
			hasAPK bool
		}
		ui.DynamicOn(
			func() actionKey {
				up := st.AppUpdate.Get()
				return actionKey{
					phase:  up.Phase,
					hasAPK: up.Release != nil && up.Release.APKURL != "",
				}
			},
			func(k actionKey) {
				ui.Column().Style(s.Width(s.Fill), s.Gap(0)).Children(func() {
					switch k.phase {
					case domain.UpdateDownloading, domain.UpdateVerifying:
						updateAlertAction("Continue in Background", true, false, st.CloseUpdateDialog)
						updateHairline()
						updateAlertAction("Cancel Download", false, true, st.CancelAndroidUpdateDownload)
					case domain.UpdatePermissionRequired:
						updateAlertAction("Allow in Settings", true, false, st.RequestAndroidInstallPermission)
						updateHairline()
						updateAlertAction("Later", false, false, st.CloseUpdateDialog)
					case domain.UpdateReady, domain.UpdateInstalling:
						updateAlertAction("Install Now", true, false, st.InstallAndroidUpdate)
						updateHairline()
						updateAlertAction("Later", false, false, st.CloseUpdateDialog)
					case domain.UpdateFailed:
						if k.hasAPK {
							updateAlertAction("Try Again", true, false, st.StartAndroidUpdateDownload)
							updateHairline()
						}
						updateAlertAction("Open Releases Page", !k.hasAPK, false, st.OpenAndroidUpdateReleasePage)
						updateHairline()
						updateAlertAction("Cancel", false, false, st.CloseUpdateDialog)
					default:
						if k.hasAPK {
							updateAlertAction("Download Now", true, false, st.StartAndroidUpdateDownload)
						} else {
							updateAlertAction("Open Releases Page", true, false, st.OpenAndroidUpdateReleasePage)
						}
						updateHairline()
						updateAlertAction("Remind Me Later", false, false, st.CloseUpdateDialog)
					}
				})
			},
		)
	})
}

func updateBodyText(up domain.UpdateState) string {
	ver := ""
	if up.Release != nil {
		ver = up.Release.Version
	}
	if ver == "" {
		ver = "new version"
	}
	switch up.Phase {
	case domain.UpdateDownloading:
		pct := int(up.Progress * 100)
		if up.TotalBytes > 0 {
			return fmt.Sprintf("Downloading Takt %s (%s / %s · %d%%)", ver, formatUpdateBytes(up.DownloadedBytes), formatUpdateBytes(up.TotalBytes), pct)
		}
		return fmt.Sprintf("Downloading Takt %s…", ver)
	case domain.UpdateVerifying:
		return fmt.Sprintf("Verifying Takt %s checksum…", ver)
	case domain.UpdatePermissionRequired:
		return fmt.Sprintf("Allow Takt to install Takt %s from this source in Android Settings.", ver)
	case domain.UpdateReady, domain.UpdateInstalling:
		return fmt.Sprintf("Takt %s is verified and ready to install.", ver)
	case domain.UpdateFailed:
		return fmt.Sprintf("Couldn't update to Takt %s.", ver)
	default:
		if up.Release != nil && up.Release.APKSize > 0 {
			return fmt.Sprintf("Takt %s (%s) is available on GitHub.", ver, formatUpdateBytes(up.Release.APKSize))
		}
		return fmt.Sprintf("Takt %s is available on GitHub.", ver)
	}
}

func updateHairline() {
	ui.Box().Style(
		s.Width(s.Fill),
		s.Height(0.5),
		s.Background(updateHairlineColor),
	)
}

func updateAlertAction(label string, emphasized, destructive bool, onClick func()) {
	fg := theme.AccentLink
	if destructive {
		fg = s.Palette.Danger
	}
	wt := s.Regular
	if emphasized {
		wt = s.Semibold
	}
	ui.ButtonBase().
		Style(
			s.Width(s.Fill),
			s.Height(44),
			s.Align(s.Center),
			s.Justify(s.Center),
			s.Cursor(s.CursorPointer),
			s.Hover(s.Background(updateRowHover)),
			s.Pressed(s.Background(updateRowPressed)),
		).
		Label(label).
		OnClick(onClick).
		Children(func() {
			ui.Text(label).Style(
				s.FontSize(16),
				s.FontWeight(wt),
				s.TextColor(fg),
				s.NoWrap(true),
			)
		})
}

func formatUpdateBytes(n int64) string {
	switch {
	case n < 1024:
		return fmt.Sprintf("%d B", n)
	case n < 1024*1024:
		return fmt.Sprintf("%.1f KB", float64(n)/1024)
	case n < 1024*1024*1024:
		return fmt.Sprintf("%.1f MB", float64(n)/(1024*1024))
	default:
		return fmt.Sprintf("%.2f GB", float64(n)/(1024*1024*1024))
	}
}
