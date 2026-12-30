package desktop

import (
	"fmt"
	// "os"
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

// Settings renders the dedicated, categorized whole-app Settings page.
func Settings(st *state.Store) {
	c := ui.Current()
	ui.Watch(st.SettingsCategory.Get, func(cat, _ int) {
		if cat == 3 {
			st.RefreshCacheSizes()
		}
	})

	narrowTabs := ui.NewMemo(func() bool {
		w := c.Size().Get().Width
		return w > 0 && w < 760
	})

	ui.ScrollView().
		Style(s.Width(s.Fill), s.Height(s.Fill), theme.ViewMotion).
		Children(func() {
			ui.Column().Style(
				s.Dynamic(func() s.Attr {
					return s.Padding(contentTopPad(c), theme.ContentInsetX, contentBottomPad(c), theme.ContentInsetX)
				}),
				s.Width(s.Fill),
				s.MaxWidth(760),
				s.Gap(20),
			).Children(func() {
				ui.Column().Style(s.Gap(4)).Children(func() {
					ui.Text("Settings").Style(theme.LargeTitle)
					ui.Text("Appearance, playback, lyrics, connected services, and local cache.").Style(theme.Callout)
				})

				ui.DynamicOn(narrowTabs.Get, func(narrow bool) {
					if narrow {
						theme.ApplyScrollbars(ui.Row().Style(s.Overflow(s.ScrollX), s.Width(s.Fill))).Children(func() {
							components.Tabs(st.SettingsCategory, components.TabsOptions{
								Label:       "Settings Categories",
								FillEqually: false,
							}, "General", "Playback & Lyrics", "Integrations", "Storage & Cache", "Equalizer")
						})
						return
					}
					components.Tabs(st.SettingsCategory, components.TabsOptions{
						Label:       "Settings Categories",
						FillEqually: true,
					}, "General", "Playback & Lyrics", "Integrations", "Storage & Cache", "Equalizer")
				})

				ui.DynamicOn(st.SettingsCategory.Get, func(cat int) {
					switch cat {
					case 1:
						renderPlaybackLyricsSettings(st)
					case 2:
						renderIntegrationsSettings(st)
					case 3:
						renderStorageCacheSettings(st)
					case 4:
						renderEqualizerSettings(st)
					default:
						renderGeneralSettings(st)
					}
				})
			})
		})
}

func settingsCard(title string, body func()) {
	ui.Column().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
		if title != "" {
			ui.Text(title).Style(theme.Headline, s.Padding(0, 4))
		}
		ui.Column().Style(
			s.Width(s.Fill),
			s.Padding(16, 18),
			s.Gap(14),
		).Material(squircleglass.Surface{
			CornerRadius: 18,
			Fill:         s.Palette.Surface,
			Border:       s.Transparent,
			BottomGlow:   0,
		}).Children(body)
	})
}

func settingsDivider() {
	ui.Box().Style(
		s.Width(s.Fill),
		s.Height(1),
		s.Background(s.LightDark(s.RGBA(0, 0, 0, 0.06), s.RGBA(255, 255, 255, 0.07))),
	)
}

func settingsRow(title, subtitle string, control func()) {
	ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(16)).Children(func() {
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
			ui.Text(title).Style(theme.CardTitle)
			if subtitle != "" {
				ui.Text(subtitle).Style(theme.Caption)
			}
		})
		if control != nil {
			control()
		}
	})
}

func renderGeneralSettings(st *state.Store) {
	ui.Column().Style(s.Width(s.Fill), s.Gap(20)).Children(func() {
		settingsCard("Appearance", func() {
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
			settingsRow("Theme", "", func() {
				components.Tabs(appSel, components.TabsOptions{Label: "Theme"}, "System", "Light", "Dark")
			})
		})

		settingsCard("Navigation & Window", func() {
			showSidebar := ui.NewSignal(!st.SidebarCollapsed.Peek())
			ui.Watch(showSidebar.Get, func(show, _ bool) {
				wantCollapsed := !show
				if st.SidebarCollapsed.Peek() != wantCollapsed {
					st.SidebarCollapsed.Set(wantCollapsed)
				}
			})
			settingsRow("Show Sidebar", "", func() {
				ui.Switch(showSidebar, "").Label("Show Sidebar")
			})
		})

		settingsCard("Keyboard Shortcuts", func() {
			shortcuts := []struct {
				action string
				keys   string
			}{
				{"Play / Pause", "Space"},
				{"Search", "Ctrl+F"},
				{"Open URL", "Ctrl+O"},
				{"Toggle Lyrics", "Ctrl+L"},
				{"Equalizer", "Ctrl+E"},
				{"Full View", "Ctrl+Shift+F"},
				{"New Playlist", "Ctrl+Shift+N"},
				{"Settings", "Ctrl+,"},
				{"Next / Previous Track", "Ctrl+Right / Ctrl+Left"},
				{"Volume Up / Down", "Ctrl+Up / Ctrl+Down"},
			}
			for i, sc := range shortcuts {
				if i > 0 {
					settingsDivider()
				}
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween)).Children(func() {
					ui.Text(sc.action).Style(theme.Body)
					ui.Box().Style(
						s.Padding(3, 8),
					).Material(squircleglass.Surface{
						CornerRadius: 8,
						Fill:         s.LightDark(s.RGBA(0, 0, 0, 0.05), s.RGBA(255, 255, 255, 0.08)),
						Border:       s.Transparent,
						BottomGlow:   0,
					}).Children(func() {
						ui.Text(sc.keys).Style(theme.Caption, s.NoWrap(true))
					})
				})
			}
		})

		settingsCard("About Takt", func() {
			version := mygo.App.Version()
			if version == "" {
				version = "Development"
			}
			settingsRow("Version", version, func() {
				components.SecondaryButton("Check for Updates", icons.Refresh, updater.CheckForUpdates).
					Style(s.Height(30), s.Padding(0, 12))
			})
		})
	})
}

func renderEqualizerSettings(st *state.Store) {
	ui.Column().Style(s.Width(s.Fill), s.Gap(20)).Children(func() {
		settingsCard("Equalizer", func() {
			components.EqualizerPanel(st, components.EqualizerPanelOptions{ShowBalance: true})
		})
		settingsCard("Loudness Normalization", func() {
			components.LoudnessControls(st)
		})
	})
}

func renderPlaybackLyricsSettings(st *state.Store) {
	ui.Column().Style(s.Width(s.Fill), s.Gap(20)).Children(func() {
		settingsCard("Playback", func() {
			settingsRow("Volume", "", func() {
				ui.Row().Style(s.Width(220), s.Align(s.Center), s.Gap(10), s.NoShrink(true)).Children(func() {
					ui.ButtonBase().
						Style(
							s.Width(26),
							s.Height(26),
							s.Align(s.Center),
							s.Justify(s.Center),
							s.Cursor(s.CursorPointer),
							theme.IconBtnMotion,
						).
						Material(squircleglass.Surface{
							CornerRadius: 13,
							Fill:         s.Transparent,
							HoverFill:    theme.ControlHover,
							PressedFill:  s.Palette.SurfacePressed,
							Border:       s.Transparent,
							BottomGlow:   0,
						}).
						Label("Settings Mute").
						Tooltip("Mute").
						OnClick(func() {
							if st.Player != nil {
								st.Player.ToggleMute()
							}
						}).
						Children(func() {
							ui.Icon(func() *ui.SVG {
								if st.Muted.Get() || st.Volume.Get() == 0 {
									return icons.VolumeMute
								}
								return icons.Volume
							}).Style(s.Width(14), s.Height(14), s.TextColor(s.Palette.Text))
						})
					components.Meter(st.Volume, components.MeterOptions{
						Label:       "Settings Volume",
						Height:      18,
						TrackHeight: 4,
						KnobSize:    -1,
						OnChange: func() {
							if st.Player != nil {
								st.Player.SetVolume(st.Volume.Peek())
							}
						},
					}).Style(s.Grow(1), s.MinWidth(80))
				})
			})

			settingsDivider()

			shufSig := ui.NewSignal(st.Shuffle.Peek())
			ui.Watch(shufSig.Get, func(want, _ bool) {
				if st.Player != nil && st.Shuffle.Peek() != want {
					st.Player.ToggleShuffle()
				}
			})
			settingsRow("Shuffle", "", func() {
				ui.Switch(shufSig, "").Label("Settings Shuffle")
			})

			settingsDivider()

			repInit := 0
			switch st.Repeat.Peek() {
			case domain.RepeatAll:
				repInit = 1
			case domain.RepeatOne:
				repInit = 2
			}
			repSel := ui.NewSignal(repInit)
			ui.Watch(repSel.Get, func(idx, _ int) {
				if st.Player == nil {
					return
				}
				want := domain.RepeatOff
				switch idx {
				case 1:
					want = domain.RepeatAll
				case 2:
					want = domain.RepeatOne
				}
				for range 3 {
					if st.Player.Snapshot().Repeat == want {
						break
					}
					st.Player.CycleRepeat()
				}
			})
			settingsRow("Repeat Mode", "", func() {
				components.Tabs(repSel, components.TabsOptions{Label: "Repeat Mode"}, "Off", "All", "One")
			})
		})

		settingsCard("Lyrics & Full View", func() {
			blurSig := ui.NewSignal(st.LyricsBlur.Peek())
			ui.Watch(blurSig.Get, func(on, _ bool) {
				st.SetLyricsBlur(on)
			})
			settingsRow("Blur unfocused lyrics", "", func() {
				ui.Switch(blurSig, "").Label("Blur unfocused lyrics")
			})

			settingsDivider()

			settingsRow("Romanization & translation", "", func() {
				btn := components.SecondaryButton(func() string {
					return st.LyricsDisplayMode.Get().Label()
				}, icons.Languages, nil).
					Style(s.Height(30), s.Padding(0, 12)).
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

			settingsDivider()

			settingsRow("Translation language", "", func() {
				btn := components.SecondaryButton(func() string {
					return domain.LyricsTranslationLanguageLabel(st.LyricsTranslationLanguage.Get())
				}, nil, nil).
					Style(s.Height(30), s.Padding(0, 12)).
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
		})

		settingsCard("Lyrics Provider Order", func() {
			settingsRow(
				"Priority",
				"",
				func() {
					components.SecondaryButton("Reset Order", icons.Refresh, st.ResetLyricsProviderOrder).
						Style(s.Height(30), s.Padding(0, 12)).
						Disabled(func() bool {
							return slices.Equal(st.LyricsProviderOrder.Get(), amlyrics.DefaultProviderOrder())
						})
				},
			)

			settingsDivider()

			ui.Dynamic(func() {
				order := st.LyricsProviderOrder.Get()
				ui.Column().Style(s.Width(s.Fill), s.Gap(0)).Children(func() {
					for i, id := range order {
						info, ok := amlyrics.ProviderInfoByID(id)
						if !ok {
							continue
						}
						if i > 0 {
							settingsDivider()
						}
						idx := i
						pid := id
						isFirst := idx == 0
						isLast := idx == len(order)-1
						ui.Row().Style(
							s.Width(s.Fill),
							s.Padding(8, 0),
							s.Align(s.Center),
							s.Gap(12),
						).Children(func() {
							ui.Box().Style(
								s.Width(24),
								s.Height(24),
								s.NoShrink(true),
								s.Align(s.Center),
								s.Justify(s.Center),
							).Material(squircleglass.Surface{
								CornerRadius: 8,
								Fill:         s.LightDark(s.RGBA(0, 0, 0, 0.05), s.RGBA(255, 255, 255, 0.08)),
								Border:       s.Transparent,
								BottomGlow:   0,
							}).Children(func() {
								ui.Text(fmt.Sprintf("%d", idx+1)).Style(theme.Caption, s.FontWeight(s.Semibold))
							})

							ui.Text(info.Name).Style(theme.CardTitle, s.SingleLine(true), s.Grow(1), s.MinWidth(0))

							ui.Row().Style(s.Align(s.Center), s.Gap(4), s.NoShrink(true)).Children(func() {
								moveBtn := func(ic *ui.SVG, label, tip string, disabled bool, delta int) {
									ui.ButtonBase().
										Style(
											s.Width(28),
											s.Height(28),
											s.Align(s.Center),
											s.Justify(s.Center),
											s.Disabled(s.Opacity(0.32)),
											s.Cursor(s.CursorPointer),
											theme.IconBtnMotion,
										).
										Material(squircleglass.Surface{
											CornerRadius: 8,
											Fill:         s.Transparent,
											HoverFill:    theme.ControlHover,
											PressedFill:  s.Palette.SurfacePressed,
											Border:       s.Transparent,
											BottomGlow:   0,
										}).
										Label(label).
										Tooltip(tip).
										Disabled(disabled).
										OnClick(func() { st.MoveLyricsProvider(pid, delta) }).
										Children(func() {
											ui.Icon(ic).Style(s.Width(14), s.Height(14), s.TextColor(s.Palette.Text))
										})
								}
								moveBtn(icons.ArrowUp, "Move "+info.Name+" up", "Move up", isFirst, -1)
								moveBtn(icons.ArrowDown, "Move "+info.Name+" down", "Move down", isLast, 1)
							})
						})
					}
				})
			})
		})
	})
}

func renderIntegrationsSettings(st *state.Store) {
	ui.Column().Style(s.Width(s.Fill), s.Gap(20)).Children(func() {
		// YouTube Music Account card.
		settingsCard("YouTube Music Account", func() {
			ui.DynamicOn(
				func() domain.AccountInfo {
					if acct := st.Account.Get(); acct != nil {
						return *acct
					}
					return domain.AccountInfo{}
				},
				func(acct domain.AccountInfo) {
					if acct.Name != "" {
						sub := strings.TrimSpace(acct.ChannelHandle)
						if sub == "" {
							sub = strings.TrimSpace(acct.Email)
						}
						if sub == "" {
							sub = "Signed in"
						}
						ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(12)).Children(func() {
							components.Avatar(st.Art, acct.AvatarURL, 42)
							ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
								ui.Text(acct.Name).Style(theme.Headline, s.SingleLine(true))
								ui.Text(func() string {
									if n := len(st.Accounts.Get()); n > 1 {
										return fmt.Sprintf("%s · %d accounts", sub, n)
									}
									return sub
								}).Style(theme.Caption, s.SingleLine(true))
							})
							components.SecondaryButton("Manage Account", icons.User, st.OpenAuthDialog).
								Style(s.Height(32), s.Padding(0, 12))
						})
					} else {
						settingsRow("Not signed in", "Sync library and playlists.", func() {
							components.PrimaryButton("Sign In", icons.LogIn, st.OpenAuthDialog).
								Style(s.Height(32), s.Padding(0, 14))
						})
					}
				},
			)
		})

		// Discord Rich Presence card (hardcoded App ID, instant-apply).
		settingsCard("Discord Rich Presence", func() {
			discordOn := ui.NewSignal(st.DiscordEnabled.Peek())
			ui.Watch(discordOn.Get, func(on, _ bool) {
				if st.DiscordEnabled.Peek() != on {
					st.DiscordEnabled.Set(on)
					st.SaveDiscordSettings()
				}
			})
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(16)).Children(func() {
				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
					ui.Text("Discord Rich Presence").Style(theme.CardTitle)
					ui.Text(func() string {
						if !st.DiscordEnabled.Get() {
							return "Disabled"
						}
						if errMsg := st.DiscordLastErr.Get(); errMsg != "" {
							if st.DiscordConnected.Get() {
								return "Connected · " + errMsg
							}
							return "Waiting · " + errMsg
						}
						if st.DiscordConnected.Get() {
							return "Connected"
						}
						return "Connecting…"
					}).Style(theme.Caption)
				})
				ui.Switch(discordOn, "").Label("Enable Discord Rich Presence")
			})

			settingsDivider()

			actInit := 0
			switch st.DiscordActivityType.Peek() {
			case 0:
				actInit = 1
			case 3:
				actInit = 2
			}
			actSel := ui.NewSignal(actInit)
			ui.Watch(actSel.Get, func(idx, _ int) {
				want := 2
				switch idx {
				case 1:
					want = 0
				case 2:
					want = 3
				}
				if st.DiscordActivityType.Peek() != want {
					st.DiscordActivityType.Set(want)
					st.SaveDiscordSettings()
				}
			})
			settingsRow("Activity Type", "", func() {
				components.Tabs(actSel, components.TabsOptions{Label: "Discord Activity Type"}, "Listening", "Playing", "Watching")
			})

			settingsDivider()

			dispInit := 0
			if st.DiscordStatusDisplayType.Peek() == 1 {
				dispInit = 1
			}
			dispSel := ui.NewSignal(dispInit)
			ui.Watch(dispSel.Get, func(idx, _ int) {
				want := 2
				if idx == 1 {
					want = 1
				}
				if st.DiscordStatusDisplayType.Peek() != want {
					st.DiscordStatusDisplayType.Set(want)
					st.SaveDiscordSettings()
				}
			})
			settingsRow("Status Shows", "", func() {
				components.Tabs(dispSel, components.TabsOptions{Label: "Discord Status Display"}, "Track Title", "Artist")
			})

			settingsDivider()

			pausedSig := ui.NewSignal(st.DiscordShowWhenPaused.Peek())
			ui.Watch(pausedSig.Get, func(on, _ bool) {
				if st.DiscordShowWhenPaused.Peek() != on {
					st.DiscordShowWhenPaused.Set(on)
					st.SaveDiscordSettings()
				}
			})
			settingsRow("Show presence while paused", "", func() {
				ui.Switch(pausedSig, "").Label("Show presence while paused")
			})

			settingsDivider()

			btnSig := ui.NewSignal(st.DiscordShowListenButton.Peek())
			ui.Watch(btnSig.Get, func(on, _ bool) {
				if st.DiscordShowListenButton.Peek() != on {
					st.DiscordShowListenButton.Set(on)
					st.SaveDiscordSettings()
				}
			})
			settingsRow("Show \"Listen on YT Music\" button", "", func() {
				ui.Switch(btnSig, "").Label("Show Listen button")
			})
		})

		settingsCard("Lossless Audio", func() {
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
							ui.Text("FLAC via Monochrome").Style(theme.Headline, s.SingleLine(true))
							ui.Text("monochrome.st").Style(theme.Caption)
						})
						components.PrimaryButton("Disconnect", icons.LogOut, st.DisconnectLossless).
							Style(s.Height(30), s.Padding(0, 12))
					})
				},
				func() {
					settingsRow("Not connected", "FLAC via Monochrome", func() {
						components.PrimaryButton("Connect", icons.LogIn, st.ConnectLossless).
							Disabled(st.IntegrationsBusy.Get).
							Style(s.Height(32), s.Padding(0, 14))
					})
				},
			)
			settingsDivider()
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
			settingsRow("Lossless playback", "", func() {
				components.Tabs(modeSel, components.TabsOptions{Label: "Lossless Playback Mode"}, "Disable", "Manual", "Enable")
			})
			ui.Show(func() bool { return st.LosslessStatus.Get() != "" }, func() {
				settingsDivider()
				ui.Text(st.LosslessStatus.Get).Style(theme.Caption)
			})
		})

		// Spotify card.
		settingsCard("Spotify", func() {
			ui.Show(
				st.SpotifyConnected.Get,
				func() {
					ui.Row().Style(s.Width(s.Fill), s.Gap(12), s.Align(s.Center)).Children(func() {
						ui.Box().Style(s.Width(38), s.Height(38), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).
							Material(squircleglass.Surface{
								CornerRadius: 12,
								Fill:         theme.ControlActive,
								Border:       s.Transparent,
								BottomGlow:   0,
							}).Children(func() {
							ui.Icon(assets.SpotifyIcon).Style(s.Width(18), s.Height(18), s.TextColor(theme.AccentLink))
						})
						ui.Text(func() string {
							if name := st.SpotifyDisplayName.Get(); name != "" {
								return "Spotify · " + name
							}
							return "Spotify Connected"
						}).Style(theme.Headline, s.SingleLine(true), s.Grow(1), s.MinWidth(0))
						components.SecondaryButton("Open", icons.ExternalLink, func() {
							st.Navigate(domain.Route{Kind: domain.RouteSpotify, Title: "Spotify"})
						}).Style(s.Height(30), s.Padding(0, 12))
					})
					ui.Row().Style(s.Width(s.Fill), s.Justify(s.End), s.Gap(8)).Children(func() {
						components.SecondaryButton("Sync Library", icons.Refresh, st.SyncSpotifyLibrary).
							Disabled(st.SpotifyLoading.Get)
						components.PrimaryButton("Disconnect", icons.LogOut, st.DisconnectSpotify)
					})
				},
				func() {
					settingsRow("Sign in with Spotify", "", func() {
						components.PrimaryButton("Connect", icons.LogIn, st.ConnectSpotifyWebView).
							Disabled(st.IntegrationsBusy.Get)
					})

					settingsDivider()

					ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
						ui.Text("Manual sp_dc cookie").Style(theme.Caption)
						ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
							components.InputBox(st.SpotifySpDcInput, components.InputOptions{
								Placeholder: "Paste sp_dc cookie value…",
								Label:       "Spotify sp_dc cookie",
								Icon:        icons.Key,
								Password:    true,
								OnSubmit:    st.SaveManualSpotifyCookie,
							}).Style(s.Width(0), s.Grow(1), s.MinWidth(0))
							components.SecondaryButton("Save", icons.Check, st.SaveManualSpotifyCookie).
								Disabled(st.IntegrationsBusy.Get)
						})
					})
				},
			)
		})

		ui.Show(func() bool { return st.IntegrationsStatus.Get() != "" }, func() {
			ui.Row().Style(
				s.Width(s.Fill),
				s.Padding(10, 14),
				s.Gap(8),
				s.Align(s.Center),
			).Material(squircleglass.Surface{
				CornerRadius: 14,
				Fill:         s.Palette.Surface,
				Border:       s.Transparent,
				BottomGlow:   0,
			}).Children(func() {
				ui.Show(st.IntegrationsBusy.Get, func() {
					ui.Spinner().Label("Working")
				})
				ui.Text(st.IntegrationsStatus.Get).Style(theme.Callout, s.Grow(1), s.MinWidth(0))
			})
		})

		ui.Show(func() bool { return st.IntegrationsErr.Get() != "" }, func() {
			ui.Box().Style(
				s.Width(s.Fill),
				s.Padding(10, 14),
			).Material(squircleglass.Surface{
				CornerRadius: 14,
				Fill:         s.LightDark(s.RGBA(198, 40, 40, 0.10), s.RGBA(239, 68, 68, 0.16)),
				Border:       s.Transparent,
				BottomGlow:   0,
			}).Children(func() {
				ui.Text(st.IntegrationsErr.Get).Style(theme.Callout, s.TextColor(s.Palette.Text))
			})
		})
	})
}

func renderStorageCacheSettings(st *state.Store) {
	ui.Column().Style(s.Width(s.Fill), s.Gap(20)).Children(func() {
		settingsCard("Disk Caches", func() {
			settingsRow("Artwork Cache", "", func() {
				ui.Row().Style(s.Align(s.Center), s.Gap(10), s.NoShrink(true)).Children(func() {
					ui.Text(func() string { return domain.FormatBytes(st.ArtworkCacheBytes.Get()) }).Style(theme.Callout, s.NoWrap(true))
					components.SecondaryButton("Clear", icons.Trash, st.ClearArtworkCache).
						Style(s.Height(30), s.Padding(0, 12))
				})
			})

			settingsDivider()

			settingsRow("Lyrics Cache", "", func() {
				ui.Row().Style(s.Align(s.Center), s.Gap(10), s.NoShrink(true)).Children(func() {
					ui.Text(func() string { return domain.FormatBytes(st.LyricsCacheBytes.Get()) }).Style(theme.Callout, s.NoWrap(true))
					components.SecondaryButton("Clear", icons.Trash, st.ClearLyricsCache).
						Style(s.Height(30), s.Padding(0, 12))
				})
			})

			settingsDivider()

			settingsRow("Page Cache", "", func() {
				ui.Row().Style(s.Align(s.Center), s.Gap(10), s.NoShrink(true)).Children(func() {
					ui.Text(func() string { return domain.FormatBytes(st.PageCacheBytes.Get()) }).Style(theme.Callout, s.NoWrap(true))
					components.SecondaryButton("Clear", icons.Trash, st.ClearPageCache).
						Style(s.Height(30), s.Padding(0, 12))
				})
			})

			settingsDivider()

			ui.Row().Style(s.Width(s.Fill), s.Justify(s.End)).Children(func() {
				components.SecondaryButton("Refresh Sizes", icons.Refresh, st.RefreshCacheSizes).
					Style(s.Height(30), s.Padding(0, 12))
			})
		})

		settingsCard("Search History", func() {
			settingsRow("Recent Searches", "", func() {
				ui.Row().Style(s.Align(s.Center), s.Gap(10), s.NoShrink(true)).Children(func() {
					ui.Text(func() string { return fmt.Sprintf("%d saved", len(st.RecentSearches.Get())) }).Style(theme.Callout, s.NoWrap(true))
					components.SecondaryButton("Clear", icons.Trash, st.ClearRecentSearches).
						Style(s.Height(30), s.Padding(0, 12)).
						Disabled(func() bool { return len(st.RecentSearches.Get()) == 0 })
				})
			})
		})

	})
}
