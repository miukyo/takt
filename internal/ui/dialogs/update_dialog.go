package dialogs

import (
	"fmt"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"takt/internal/domain"
	"takt/internal/state"
	"takt/internal/ui/components"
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
)

// UpdateDialog renders a BitChord-inspired frosted squircle alert for Android in-app updates,
// including resumable download progress, release notes, and the
// "Install unknown apps" permission flow (presented as a bottom sheet on mobile).
func UpdateDialog(st *state.Store) {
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

	presentModal(st.UpdateDialogOpen, modalOptions{
		desktopWidth:        312,
		desktopDefaultWidth: 296,
		desktopMinWidth:     272,
		desktopInset:        44,
		desktopFlush:        true,
		desktopClip:         true,
		desktopBackdrop:     0.28,
		desktopRadius:       theme.RadiusCard,
		desktopBottomGlow:   0.75,
		sheet: components.SheetOptions{
			Label:         "Software Update Sheet",
			Flush:         true,
			BackdropAlpha: 0.32,
		},
	}, func(bool) {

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
							ui.Text("Enable \"Allow from this source\" in Android Settings.").Style(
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
			return fmt.Sprintf("Downloading Takt %s (%s / %s · %d%%)", ver, domain.FormatBytes(up.DownloadedBytes), domain.FormatBytes(up.TotalBytes), pct)
		}
		return fmt.Sprintf("Downloading Takt %s…", ver)
	case domain.UpdateVerifying:
		return fmt.Sprintf("Verifying Takt %s…", ver)
	case domain.UpdatePermissionRequired:
		return fmt.Sprintf("Allow Takt to install Takt %s.", ver)
	case domain.UpdateReady, domain.UpdateInstalling:
		return fmt.Sprintf("Takt %s is ready to install.", ver)
	case domain.UpdateFailed:
		return fmt.Sprintf("Couldn't update to Takt %s.", ver)
	default:
		if up.Release != nil && up.Release.APKSize > 0 {
			return fmt.Sprintf("Takt %s · %s", ver, domain.FormatBytes(up.Release.APKSize))
		}
		return fmt.Sprintf("Takt %s is available.", ver)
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
			theme.HoverAttr(s.Background(updateRowHover)),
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
