package mobile

import (
	"fmt"
	"runtime"
	"slices"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/updater"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"takt/internal/domain"
	"takt/internal/state"
	"takt/internal/ui/assets"
	"takt/internal/ui/components"
	"takt/internal/ui/icons"
	"takt/internal/ui/theme"
	"takt/plugins/amlyrics"
	"takt/plugins/squircleglass"
)

// Settings renders BitChord's grouped inset mobile Settings screen.
func Settings(st *state.Store, bottomInset ui.Reader[float32]) {
	c := ui.Current()
	safe := c.SafeArea()

	theme.ApplyScrollbars(ui.ScrollView().
		Style(s.Width(s.Fill), s.Height(s.Fill), theme.ViewMotion)).
		Children(func() {
			ui.Column().
				Style(
					s.Width(s.Fill),
					s.Gap(18),
					s.Dynamic(func() s.Attr {
						return s.Padding(mobileTopInset(safe), theme.MobilePageGutter, mobileBottomPadding(bottomInset), theme.MobilePageGutter)
					}),
				).
				Children(func() {
					ui.Text("Settings").Style(theme.MobileDisplayTitle)

					// Account card.
					accountCard := func() {
						mobileSurfaceCard(func() {
							ui.DynamicOn(
								func() domain.AccountInfo {
									if acct := st.Account.Get(); acct != nil {
										return *acct
									}
									return domain.AccountInfo{}
								},
								func(acct domain.AccountInfo) {
									title := "Sign In"
									sub := "YouTube Music"
									if acct.Name != "" {
										title = acct.Name
										sub = strings.TrimSpace(acct.ChannelHandle)
										if sub == "" {
											sub = strings.TrimSpace(acct.Email)
										}
										if sub == "" {
											sub = "Signed in"
										}
									}
									ui.ButtonBase().
										Style(s.Width(s.Fill), s.Gap(12), s.Align(s.Center), s.Cursor(s.CursorPointer)).
										Label("Manage Account").
										OnClick(st.OpenAuthDialog).
										Children(func() {
											if acct.Name != "" && acct.AvatarURL != "" {
												components.Avatar(st.Art, acct.AvatarURL, 42)
											} else {
												ui.Box().Style(s.Width(42), s.Height(42), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).
													Material(squircleglass.Surface{
														CornerRadius: 21,
														Fill:         theme.ControlActive,
														Border:       s.Transparent,
														BottomGlow:   0,
													}).
													PassThrough(true).
													Children(func() {
														ui.Icon(icons.User).Style(s.Width(20), s.Height(20), s.TextColor(theme.AccentLink))
													})
											}
											ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
												ui.Text(title).Style(theme.Headline, s.SingleLine(true))
												ui.Text(func() string {
													if n := len(st.Accounts.Get()); acct.Name != "" && n > 1 {
														return fmt.Sprintf("%s · %d accounts", sub, n)
													}
													return sub
												}).Style(theme.Caption, s.SingleLine(true))
											})
											ui.Icon(icons.ChevronRight).Style(s.Width(16), s.Height(16), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
										})
								},
							)
						})
					}

					// Appearance card.
					appearanceCard := func() {
						mobileSurfaceCard(func() {
							ui.Text("Appearance").Style(theme.Headline)
							initIdx := 0
							switch st.Appearance.Peek() {
							case "light":
								initIdx = 1
							case "dark":
								initIdx = 2
							}
							appSel := ui.NewSignal(initIdx)
							ui.Watch(appSel.Get, func(idx, _ int) {
								switch idx {
								case 1:
									st.SetAppearance("light")
								case 2:
									st.SetAppearance("dark")
								default:
									st.SetAppearance("system")
								}
							})
							components.Tabs(appSel, components.TabsOptions{Label: "Theme", FillEqually: true}, "System", "Light", "Dark")

							mobileHairline()

							fullCoverSig := ui.NewSignal(st.FullCoverArtwork.Peek())
							ui.Watch(fullCoverSig.Get, func(on, _ bool) { st.SetFullCoverArtwork(on) })
							mobileSwitchRow("Full-screen cover art", "", fullCoverSig, "Full-screen cover art")
						})
					}

					// Audio & Playback card.
					audioPlaybackCard := func() {
						mobileSurfaceCard(func() {
							ui.Text("Audio & Playback").Style(theme.Headline)
							ui.ButtonBase().
								Style(s.Width(s.Fill), s.Padding(4, 0), s.Gap(12), s.Align(s.Center), s.Cursor(s.CursorPointer)).
								Label("Equalizer").
								OnClick(st.OpenEqualizerDialog).
								Children(func() {
									ui.Icon(icons.Sliders).Style(s.Width(18), s.Height(18), s.TextColor(theme.AccentLink), s.NoShrink(true))
									ui.Text("Equalizer").Style(theme.CardTitle, s.Grow(1), s.MinWidth(0))
									ui.Text(func() string {
										if st.ActiveEqualizer.Get().Active() {
											return "Active"
										}
										return "Off"
									}).Style(theme.Caption, s.NoShrink(true))
									ui.Icon(icons.ChevronRight).Style(s.Width(16), s.Height(16), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
								})

							mobileHairline()

							loudSig := ui.NewSignal(st.LoudnessNormalization.Peek())
							ui.Watch(loudSig.Get, func(on, _ bool) {
								if st.LoudnessNormalization.Peek() != on {
									st.SetLoudnessNormalization(on)
								}
							})
							mobileSwitchRow("Loudness Normalization", "", loudSig, "Loudness Normalization")

							mobileHairline()

							shufSig := ui.NewSignal(st.Shuffle.Peek())
							ui.Watch(shufSig.Get, func(want, _ bool) {
								if st.Player != nil && st.Shuffle.Peek() != want {
									st.Player.ToggleShuffle()
								}
							})
							mobileSwitchRow("Shuffle", "", shufSig, "Settings Shuffle")
						})
					}

					// Lossless Audio card (Monochrome connection + playback mode).
					losslessCard := func() {
						mobileSurfaceCard(func() {
							ui.Text("Lossless Audio").Style(theme.Headline)
							ui.Show(
								st.LosslessConnected.Get,
								func() {
									ui.Row().Style(s.Width(s.Fill), s.Gap(12), s.Align(s.Center)).Children(func() {
										ui.Box().Style(s.Width(38), s.Height(38), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).
											Material(squircleglass.Surface{
												CornerRadius: 12,
												Fill:         theme.ControlActive,
												Border:       s.Transparent,
												BottomGlow:   0,
											}).Children(func() {
											ui.Icon(assets.AppleLosslessIcon).Style(s.Width(18), s.Height(18), s.TextColor(theme.AccentLink))
										})
										ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
											ui.Text("FLAC via Monochrome").Style(theme.CardTitle, s.SingleLine(true))
											ui.Text("monochrome.st").Style(theme.Caption)
										})
										components.PrimaryButton("Disconnect", icons.LogOut, st.DisconnectLossless).
											Style(s.Height(30), s.Padding(0, 12), s.NoShrink(true))
									})
								},
								func() {
									ui.Row().Style(s.Width(s.Fill), s.Gap(12), s.Align(s.Center)).Children(func() {
										ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
											ui.Text("Not connected").Style(theme.CardTitle)
											ui.Text("FLAC via Monochrome").Style(theme.Caption)
										})
										components.PrimaryButton("Connect", icons.LogIn, st.ConnectLossless).
											Disabled(st.IntegrationsBusy.Get).
											Style(s.Height(32), s.Padding(0, 14), s.NoShrink(true))
									})
								},
							)

							mobileHairline()

							losslessModeIdx := func(mode string) int {
								switch domain.NormalizeLosslessMode(mode) {
								case domain.LosslessModeDisable:
									return 0
								case domain.LosslessModeEnable:
									return 2
								default:
									return 1
								}
							}
							modeSel := ui.NewSignal(losslessModeIdx(st.LosslessMode.Peek()))
							ui.Watch(st.LosslessMode.Get, func(mode, _ string) {
								want := losslessModeIdx(mode)
								if modeSel.Peek() != want {
									modeSel.Set(want)
								}
							})
							ui.Watch(modeSel.Get, func(idx, _ int) {
								switch idx {
								case 0:
									st.SetLosslessMode(domain.LosslessModeDisable)
								case 2:
									st.SetLosslessMode(domain.LosslessModeEnable)
								default:
									st.SetLosslessMode(domain.LosslessModeManual)
								}
							})
							ui.Column().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
								ui.Text("Lossless playback").Style(theme.CardTitle)
								components.Tabs(modeSel, components.TabsOptions{Label: "Lossless Playback Mode", FillEqually: true}, "Disable", "Manual", "Enable")
							})

							ui.Show(func() bool { return st.LosslessStatus.Get() != "" }, func() {
								mobileHairline()
								ui.Text(st.LosslessStatus.Get).Style(theme.Caption)
							})

							ui.Show(func() bool { return st.IntegrationsBusy.Get() && st.IntegrationsStatus.Get() != "" }, func() {
								mobileHairline()
								ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
									ui.Spinner().Label("Working")
									ui.Text(st.IntegrationsStatus.Get).Style(theme.Caption, s.Grow(1), s.MinWidth(0))
								})
							})

							ui.Show(func() bool { return st.IntegrationsErr.Get() != "" }, func() {
								mobileHairline()
								ui.Box().Style(
									s.Width(s.Fill),
									s.Padding(10, 12),
								).Material(squircleglass.Surface{
									CornerRadius: 12,
									Fill:         s.LightDark(s.RGBA(198, 40, 40, 0.10), s.RGBA(239, 68, 68, 0.16)),
									Border:       s.Transparent,
									BottomGlow:   0,
								}).Children(func() {
									ui.Text(st.IntegrationsErr.Get).Style(theme.Caption, s.TextColor(s.Palette.Text))
								})
							})
						})
					}

					// Audio Output card (Android native audio module).
					audioOutputCard := func() {
						ui.Show(st.AudioOutputAvailable.Get, func() {
							audioOutputSettingsCard(st)
						})
					}

					// Lyrics card.
					lyricsCard := func() {
						mobileSurfaceCard(func() {
							ui.Text("Lyrics").Style(theme.Headline)
							blurSig := ui.NewSignal(st.LyricsBlur.Peek())
							ui.Watch(blurSig.Get, func(on, _ bool) { st.SetLyricsBlur(on) })
							mobileSwitchRow("Blur unfocused lyrics", "", blurSig, "Blur unfocused lyrics")

							mobileHairline()

							ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
								ui.Text("Romanization & translation").Style(theme.Body, s.Grow(1), s.MinWidth(0))
								btn := components.SecondaryButton(func() string {
									return st.LyricsDisplayMode.Get().ShortLabel()
								}, icons.Languages, nil).
									Style(s.Height(30), s.Padding(0, 10)).
									Label("Lyrics display mode")
								components.AttachMenuButton(st, btn, mygo.PlacementBottomEnd, 6, func() []components.MenuEntry {
									cur := st.LyricsDisplayMode.Peek()
									modes := domain.AllLyricsDisplayModes()
									items := make([]components.MenuEntry, 0, len(modes))
									for _, m := range modes {
										mode := m
										label := mode.Label()
										if mode == cur {
											label = "✓ " + label
										}
										items = append(items, components.MenuEntry{
											Label:   label,
											OnClick: func() { st.SetLyricsDisplayMode(mode) },
										})
									}
									return items
								})
							})

							mobileHairline()

							ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
								ui.Text("Translation language").Style(theme.Body, s.Grow(1), s.MinWidth(0))
								btn := components.SecondaryButton(func() string {
									return domain.LyricsTranslationLanguageLabel(st.LyricsTranslationLanguage.Get())
								}, nil, nil).
									Style(s.Height(30), s.Padding(0, 10)).
									Label("Translation language")
								components.AttachMenuButton(st, btn, mygo.PlacementBottomEnd, 6, func() []components.MenuEntry {
									cur := st.LyricsTranslationLanguage.Peek()
									langs := domain.LyricsTranslationLanguages()
									items := make([]components.MenuEntry, 0, len(langs))
									for _, opt := range langs {
										code := opt.Code
										label := opt.Label
										if code == cur {
											label = "✓ " + label
										}
										items = append(items, components.MenuEntry{
											Label:   label,
											OnClick: func() { st.SetLyricsTranslationLanguage(code) },
										})
									}
									return items
								})
							})

							mobileHairline()

							ui.Row().Style(s.Width(s.Fill), s.Align(s.Center)).Children(func() {
								ui.Text("Provider Priority").Style(theme.CardTitle, s.Grow(1))
								components.SecondaryButton("Reset", icons.Refresh, st.ResetLyricsProviderOrder).
									Style(s.Height(28), s.Padding(0, 10)).
									Disabled(func() bool { return slices.Equal(st.LyricsProviderOrder.Get(), amlyrics.DefaultProviderOrder()) })
							})

							ui.Dynamic(func() {
								order := st.LyricsProviderOrder.Get()
								ui.Column().Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
									for i, id := range order {
										info, ok := amlyrics.ProviderInfoByID(id)
										if !ok {
											continue
										}
										idx, pid := i, id
										ui.Row().Style(s.Width(s.Fill), s.Height(38), s.Align(s.Center), s.Gap(8)).Children(func() {
											ui.Text(fmt.Sprintf("%d", idx+1)).Style(theme.Caption, s.Width(18))
											ui.Text(info.Name).Style(s.FontSize(13.5), s.FontWeight(s.Medium), s.TextColor(s.Palette.Text), s.Grow(1), s.SingleLine(true))
											components.IconButton(icons.ArrowUp, "Move "+info.Name+" up", components.IconButtonOptions{
												Size:     28,
												IconSize: 13,
												Radius:   8,
												Disabled: func() bool { return idx == 0 },
												OnClick:  func() { st.MoveLyricsProvider(pid, -1) },
											})
											components.IconButton(icons.ArrowDown, "Move "+info.Name+" down", components.IconButtonOptions{
												Size:     28,
												IconSize: 13,
												Radius:   8,
												Disabled: func() bool { return idx == len(order)-1 },
												OnClick:  func() { st.MoveLyricsProvider(pid, 1) },
											})
										})
									}
								})
							})
						})
					}

					// Connected Services card.
					connectedServicesCard := func() {
						mobileSurfaceCard(func() {
							ui.Text("Connected Services").Style(theme.Headline)
							ui.ButtonBase().
								Style(s.Width(s.Fill), s.Padding(4, 0), s.Gap(12), s.Align(s.Center), s.Cursor(s.CursorPointer)).
								Label("Spotify").
								OnClick(func() { st.Navigate(domain.Route{Kind: domain.RouteSpotify, Title: "Spotify"}) }).
								Children(func() {
									ui.Icon(assets.SpotifyIcon).Style(s.Width(20), s.Height(20), s.TextColor(s.Palette.Text), s.NoShrink(true))
									ui.Text("Spotify").Style(theme.CardTitle, s.Grow(1))
									ui.Text(func() string {
										if st.SpotifyConnected.Get() {
											return "Connected"
										}
										return "Import"
									}).Style(theme.Caption, s.NoShrink(true))
									ui.Icon(icons.ChevronRight).Style(s.Width(16), s.Height(16), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
								})

							if runtime.GOOS != "android" && runtime.GOOS != "ios" {
								mobileHairline()
								discordOn := ui.NewSignal(st.DiscordEnabled.Peek())
								ui.Watch(discordOn.Get, func(on, _ bool) {
									if st.DiscordEnabled.Peek() != on {
										st.DiscordEnabled.Set(on)
										st.SaveDiscordSettings()
									}
								})
								mobileSwitchRow("Discord Rich Presence", "", discordOn, "Enable Discord Rich Presence")
							}
						})
					}

					// Storage & Cache card.
					storageCacheCard := func() {
						mobileSurfaceCard(func() {
							ui.Text("Storage & Cache").Style(theme.Headline)
							cacheRow("Artwork Cache", func() string { return domain.FormatBytes(st.ArtworkCacheBytes.Get()) }, st.ClearArtworkCache)
							mobileHairline()
							cacheRow("Lyrics Cache", func() string { return domain.FormatBytes(st.LyricsCacheBytes.Get()) }, st.ClearLyricsCache)
							mobileHairline()
							cacheRow("Page Cache", func() string { return domain.FormatBytes(st.PageCacheBytes.Get()) }, st.ClearPageCache)
							mobileHairline()
							cacheRow("Recent Searches", func() string { return fmt.Sprintf("%d saved", len(st.RecentSearches.Get())) }, st.ClearRecentSearches)
						})
					}

					// About Takt card.
					aboutCard := func() {
						mobileSurfaceCard(func() {
							ui.Text("About Takt").Style(theme.Headline)
							version := mygo.App.Version()
							if version == "" {
								version = "Development"
							}
							ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(10)).Children(func() {
								ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
									ui.Text("Version").Style(theme.CardTitle)
									ui.Text(version).Style(theme.Caption)
									ui.Show(func() bool {
										up := st.AppUpdate.Get()
										return up.Supported && mobileUpdateStatusCaption(up) != ""
									}, func() {
										ui.Text(func() string {
											return mobileUpdateStatusCaption(st.AppUpdate.Get())
										}).Style(s.FontSize(11.5), s.Dynamic(func() s.Attr {
											up := st.AppUpdate.Get()
											if up.HasActionableUpdate() {
												return s.TextColor(theme.AccentLink)
											}
											return s.TextColor(s.Palette.TextMuted)
										}))
									})
								})
								ui.Show(
									func() bool { return st.AppUpdate.Get().Supported },
									func() {
										components.SecondaryButton(func() string {
											up := st.AppUpdate.Get()
											switch up.Phase {
											case domain.UpdateChecking:
												return "Checking…"
											case domain.UpdateReady, domain.UpdateInstalling:
												return "Install"
											default:
												if up.HasActionableUpdate() {
													return "View Update"
												}
												return "Check Updates"
											}
										}, icons.Refresh, func() {
											up := st.AppUpdate.Peek()
											if up.HasActionableUpdate() {
												st.OpenUpdateDialog()
												return
											}
											st.CheckForAndroidUpdate(true)
										}).
											Style(s.Height(30), s.Padding(0, 12)).
											Disabled(func() bool { return st.AppUpdate.Get().Phase == domain.UpdateChecking })
									},
									func() {
										if runtime.GOOS != "android" && runtime.GOOS != "ios" {
											components.SecondaryButton("Check Updates", icons.Refresh, updater.CheckForUpdates).
												Style(s.Height(30), s.Padding(0, 12))
										}
									},
								)
							})

							ui.Show(func() bool { return st.AppUpdate.Get().Supported }, func() {
								mobileHairline()
								ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(10)).Children(func() {
									ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
										ui.Text("Install Unknown Apps").Style(theme.CardTitle)
										ui.Text(func() string {
											if st.AppUpdate.Get().CanInstallPackages {
												return "Allowed"
											}
											return "Not allowed"
										}).Style(s.FontSize(12), s.Dynamic(func() s.Attr {
											if st.AppUpdate.Get().CanInstallPackages {
												return s.TextColor(s.Palette.Success)
											}
											return s.TextColor(s.Palette.TextMuted)
										}))
									})
									components.SecondaryButton("Settings", icons.ShieldCheck, st.RequestAndroidInstallPermission).
										Style(s.Height(30), s.Padding(0, 12))
								})
							})
						})
					}

					cols := ui.NewMemo(func() int {
						return mobileSettingsColumns(mobileContentWidth(c))
					})
					ui.DynamicOn(cols.Get, func(n int) {
						if n <= 1 {
							ui.Column().Style(s.Width(s.Fill), s.Gap(18)).Children(func() {
								accountCard()
								appearanceCard()
								audioPlaybackCard()
								losslessCard()
								audioOutputCard()
								lyricsCard()
								connectedServicesCard()
								storageCacheCard()
								aboutCard()
							})
							return
						}
						ui.Row().Style(s.Width(s.Fill), s.Gap(18), s.Align(s.Start)).Children(func() {
							ui.Column().Style(s.Width(0), s.Grow(1), s.MinWidth(0), s.Gap(18)).Children(func() {
								accountCard()
								appearanceCard()
								audioPlaybackCard()
								audioOutputCard()
							})
							ui.Column().Style(s.Width(0), s.Grow(1), s.MinWidth(0), s.Gap(18)).Children(func() {
								losslessCard()
								lyricsCard()
								connectedServicesCard()
								storageCacheCard()
								aboutCard()
							})
						})
					})
				})
		})
}

func mobileUpdateStatusCaption(up domain.UpdateState) string {
	switch up.Phase {
	case domain.UpdateChecking:
		return "Checking…"
	case domain.UpdateUpToDate:
		return "Up to date"
	case domain.UpdateAvailable:
		if up.Release != nil {
			return "Update available: Takt " + up.Release.Version
		}
		return "Update available"
	case domain.UpdateDownloading:
		return fmt.Sprintf("Downloading update (%d%%)", int(up.Progress*100))
	case domain.UpdateVerifying:
		return "Verifying…"
	case domain.UpdatePermissionRequired:
		return "Permission required"
	case domain.UpdateReady, domain.UpdateInstalling:
		if up.Release != nil {
			return "Takt " + up.Release.Version + " ready to install"
		}
		return "Update ready to install"
	case domain.UpdateFailed:
		if up.Error != "" {
			return up.Error
		}
		return "Update check failed"
	default:
		return ""
	}
}

func mobileSwitchRow(title, subtitle string, sig *ui.Signal[bool], label string) {
	ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(12)).Children(func() {
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
			ui.Text(title).Style(theme.CardTitle)
			if subtitle != "" {
				ui.Text(subtitle).Style(theme.Caption)
			}
		})
		ui.Switch(sig, "").Label(label)
	})
}

func cacheRow(title string, valueFn func() string, onClear func()) {
	ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(10)).Children(func() {
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
			ui.Text(title).Style(theme.CardTitle)
			ui.Text(valueFn).Style(theme.Caption)
		})
		components.SecondaryButton("Clear", icons.Trash, onClear).Style(s.Height(30), s.Padding(0, 12))
	})
}
