package dialogs

import (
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

// PlaylistPickerDialog renders the floating squircle-glass dialog for adding a song
// or another user's playlist into one of the user's own playlists (or creating a new one inline).
func PlaylistPickerDialog(st *state.Store) {
	c := ui.Current()
	ui.DialogBase(st.PlaylistPickerOpen, func(backdrop, panel ui.Element) {
		backdrop.Style(s.Background(s.RGBA(0, 0, 0, 0.34)))
		panel.Style(
			s.Dynamic(func() s.Attr {
				w := c.Size().Get().Width
				if w <= 0 {
					return s.Width(456)
				}
				return s.Width(min(max(w-28, 280), 456))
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

		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(10)).Children(func() {
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
				ui.Text("Add to Playlist").Style(theme.SectionTitle)
				ui.Text(func() string {
					if tr := st.PlaylistPickerTrack.Get(); tr != nil {
						if by := domain.JoinArtists(tr.Artists); by != "" {
							return tr.Title + " · " + by
						}
						return tr.Title
					}
					if title := st.PlaylistPickerSourceTitle.Get(); title != "" {
						return "Copy all songs from " + title
					}
					return "Choose a playlist"
				}).Style(theme.Callout, s.SingleLine(true))
			})
			components.IconButton(icons.Close, "Close Add to Playlist", components.IconButtonOptions{
				Size:     28,
				IconSize: 14,
				Radius:   14,
				OnClick:  func() { st.PlaylistPickerOpen.Set(false) },
			})
		})

		ui.Show(
			st.IsSignedIn,
			func() {
				// Quick inline create & add row.
				ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
					components.InputBox(st.PlaylistPickerNewName, components.InputOptions{
						Placeholder: "New playlist name…",
						Label:       "New playlist name",
						Icon:        icons.Plus,
						Clearable:   true,
						OnSubmit: func() {
							st.CreateAndAddFromPicker(st.PlaylistPickerNewName.Peek())
						},
					}).Style(s.Grow(1), s.MinWidth(0))
					components.PrimaryButton("Create", icons.Plus, func() {
						st.CreateAndAddFromPicker(st.PlaylistPickerNewName.Peek())
					}).Disabled(func() bool {
						return strings.TrimSpace(st.PlaylistPickerNewName.Get()) == "" || st.PlaylistManageBusy.Get()
					})
				})

				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
					ui.Text("Your Playlists").Style(theme.Caption, s.Grow(1), s.MinWidth(0))
					components.IconButton(icons.Refresh, "Refresh Playlists", components.IconButtonOptions{
						Size:     24,
						IconSize: 12,
						Radius:   10,
						Disabled: st.PlaylistsSyncing.Get,
						OnClick:  st.SyncPlaylists,
					})
				})

				theme.ApplyScrollbars(ui.Column().Style(
					s.Width(s.Fill),
					s.MaxHeight(240),
					s.Overflow(s.Scroll),
					s.Gap(6),
				)).Children(func() {
					ui.Show(func() bool {
						return st.PlaylistsSyncing.Get() && len(st.EditablePlaylists()) == 0
					}, func() {
						ui.Row().Style(s.Width(s.Fill), s.Padding(16), s.Gap(10), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
							ui.Spinner().Label("Loading playlists")
							ui.Text("Loading your playlists…").Style(theme.Callout)
						})
					})

					ui.Show(func() bool {
						return !st.PlaylistsSyncing.Get() && len(st.EditablePlaylists()) == 0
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
							ui.Text("No playlists yet. Enter a name above to create one.").Style(theme.Callout)
						})
					})

					ui.For(
						st.EditablePlaylists,
						func(pl domain.PlaylistSummary) string { return pl.PlaylistID + "|" + pl.Title },
						func(pl domain.PlaylistSummary) {
							ui.ButtonBase().
								Style(
									s.Width(s.Fill),
									s.Padding(8, 12),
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
								Label(pl.Title).
								Disabled(st.PlaylistManageBusy.Get).
								OnClick(func() { st.AddPickerTargetToPlaylist(pl) }).
								Children(func() {
									components.Artwork(st.Art, pl.Thumbnail, 36, 10, false)
									ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
										ui.Text(pl.Title).Style(theme.CardTitle, s.SingleLine(true))
										if pl.Subtitle != "" {
											ui.Text(pl.Subtitle).Style(theme.Caption, s.SingleLine(true))
										}
									})
									ui.Text("Add").Style(s.FontSize(12.5), s.FontWeight(s.Semibold), s.TextColor(theme.AccentLink), s.NoWrap(true))
								})
						},
					)
				})

				renderPlaylistManageFeedback(st)
			},
			func() {
				ui.Text("Sign in to your YouTube Music account to create playlists and save songs.").Style(theme.Callout)
				ui.Row().Style(s.Width(s.Fill), s.Justify(s.End), s.Gap(10)).Children(func() {
					components.SecondaryButton("Cancel", nil, func() { st.PlaylistPickerOpen.Set(false) })
					components.PrimaryButton("Sign In", icons.LogIn, func() {
						st.PlaylistPickerOpen.Set(false)
						st.OpenAuthDialog()
					})
				})
			},
		)
	})
}

// PlaylistCreateDialog renders the floating squircle-glass dialog for creating a new YouTube Music playlist.
func PlaylistCreateDialog(st *state.Store) {
	c := ui.Current()
	ui.DialogBase(st.PlaylistCreateOpen, func(backdrop, panel ui.Element) {
		backdrop.Style(s.Background(s.RGBA(0, 0, 0, 0.34)))
		panel.Style(
			s.Dynamic(func() s.Attr {
				w := c.Size().Get().Width
				if w <= 0 {
					return s.Width(440)
				}
				return s.Width(min(max(w-28, 280), 440))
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

		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(10)).Children(func() {
			ui.Text("New Playlist").Style(theme.SectionTitle, s.Grow(1), s.MinWidth(0))
			components.IconButton(icons.Close, "Close New Playlist", components.IconButtonOptions{
				Size:     28,
				IconSize: 14,
				Radius:   14,
				OnClick:  func() { st.PlaylistCreateOpen.Set(false) },
			})
		})

		ui.Column().Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
			components.InputBox(st.PlaylistCreateTitle, components.InputOptions{
				Placeholder: "Playlist title",
				Label:       "Playlist title",
				Icon:        icons.Queue,
				Clearable:   true,
				AutoFocus:   true,
				OnSubmit: func() {
					st.CreatePlaylist(st.PlaylistCreateTitle.Peek(), st.PlaylistCreateDesc.Peek())
				},
			})
			components.InputBox(st.PlaylistCreateDesc, components.InputOptions{
				Placeholder: "Description (optional)",
				Label:       "Playlist description",
				Icon:        icons.Pencil,
				Clearable:   true,
				OnSubmit: func() {
					st.CreatePlaylist(st.PlaylistCreateTitle.Peek(), st.PlaylistCreateDesc.Peek())
				},
			})
		})

		renderPlaylistManageFeedback(st)

		ui.Row().Style(s.Width(s.Fill), s.Justify(s.End), s.Gap(10), s.Padding(4, 0, 0, 0)).Children(func() {
			components.SecondaryButton("Cancel", nil, func() {
				st.PlaylistCreateOpen.Set(false)
			})
			components.PrimaryButton("Create", icons.Plus, func() {
				st.CreatePlaylist(st.PlaylistCreateTitle.Peek(), st.PlaylistCreateDesc.Peek())
			}).Disabled(func() bool {
				return strings.TrimSpace(st.PlaylistCreateTitle.Get()) == "" || st.PlaylistManageBusy.Get()
			})
		})
	})
}

// PlaylistEditDialog renders the floating squircle-glass dialog for renaming, editing the description,
// or permanently deleting a user-owned YouTube Music playlist.
func PlaylistEditDialog(st *state.Store) {
	c := ui.Current()
	ui.DialogBase(st.PlaylistEditOpen, func(backdrop, panel ui.Element) {
		backdrop.Style(s.Background(s.RGBA(0, 0, 0, 0.34)))
		panel.Style(
			s.Dynamic(func() s.Attr {
				w := c.Size().Get().Width
				if w <= 0 {
					return s.Width(452)
				}
				return s.Width(min(max(w-28, 280), 452))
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

		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(10)).Children(func() {
			ui.Text("Edit Playlist").Style(theme.SectionTitle, s.Grow(1), s.MinWidth(0))
			components.IconButton(icons.Close, "Close Edit Playlist", components.IconButtonOptions{
				Size:     28,
				IconSize: 14,
				Radius:   14,
				OnClick:  func() { st.PlaylistEditOpen.Set(false) },
			})
		})

		ui.Column().Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
			components.InputBox(st.PlaylistEditTitle, components.InputOptions{
				Placeholder: "Playlist title",
				Label:       "Edit playlist title",
				Icon:        icons.Queue,
				Clearable:   true,
				AutoFocus:   true,
				OnSubmit: func() {
					st.SavePlaylistEdit(st.PlaylistEditID.Peek(), st.PlaylistEditTitle.Peek(), st.PlaylistEditDesc.Peek())
				},
			})
			components.InputBox(st.PlaylistEditDesc, components.InputOptions{
				Placeholder: "Description (optional)",
				Label:       "Edit playlist description",
				Icon:        icons.Pencil,
				Clearable:   true,
				OnSubmit: func() {
					st.SavePlaylistEdit(st.PlaylistEditID.Peek(), st.PlaylistEditTitle.Peek(), st.PlaylistEditDesc.Peek())
				},
			})
		})

		renderPlaylistManageFeedback(st)

		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8), s.Padding(4, 0, 0, 0)).Children(func() {
			ui.Show(
				st.PlaylistEditConfirmDelete.Get,
				func() {
					ui.ButtonBase().
						Style(
							s.Height(36),
							s.Padding(0, 14),
							s.Gap(6),
							s.Disabled(s.Opacity(0.45), s.Cursor(s.CursorDefault)),
							s.Cursor(s.CursorPointer),
							theme.ButtonMotion,
						).
						Material(squircleglass.Surface{
							CornerRadius: theme.RadiusControl,
							Fill:         s.Palette.Danger,
							HoverFill:    s.Palette.Danger.Alpha(0.92),
							PressedFill:  s.Palette.Danger.Alpha(0.84),
							Border:       s.Transparent,
							BottomGlow:   0.16,
							Shadow:       true,
						}).
						Label("Confirm Delete").
						Disabled(st.PlaylistManageBusy.Get).
						OnClick(func() {
							st.DeletePlaylistByID(st.PlaylistEditID.Peek())
						}).
						Children(func() {
							ui.Icon(icons.Trash).Style(s.Width(14), s.Height(14), s.TextColor(s.Hex("#ffffff")))
							ui.Text("Confirm Delete").Style(s.FontSize(13), s.FontWeight(s.Semibold), s.TextColor(s.Hex("#ffffff")), s.NoWrap(true))
						})
					components.SecondaryButton("Keep", nil, func() {
						st.PlaylistEditConfirmDelete.Set(false)
					})
				},
				func() {
					components.SecondaryButton("Delete Playlist", icons.Trash, func() {
						st.PlaylistEditConfirmDelete.Set(true)
					}).Disabled(st.PlaylistManageBusy.Get)
				},
			)
			ui.Spacer()
			components.SecondaryButton("Cancel", nil, func() {
				st.PlaylistEditOpen.Set(false)
			})
			components.PrimaryButton("Save", icons.Check, func() {
				st.SavePlaylistEdit(st.PlaylistEditID.Peek(), st.PlaylistEditTitle.Peek(), st.PlaylistEditDesc.Peek())
			}).Disabled(func() bool {
				return strings.TrimSpace(st.PlaylistEditTitle.Get()) == "" || st.PlaylistManageBusy.Get()
			})
		})
	})
}

func renderPlaylistManageFeedback(st *state.Store) {
	ui.Show(st.PlaylistManageBusy.Get, func() {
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
			ui.Spinner().Label("Saving playlist")
			ui.Text("Updating YouTube Music…").Style(theme.Callout)
		})
	})

	ui.Show(func() bool { return st.PlaylistManageErr.Get() != "" }, func() {
		ui.Box().Style(
			s.Width(s.Fill),
			s.Padding(10, 14),
			theme.ContentFadeMotion,
		).Material(squircleglass.Surface{
			CornerRadius: 14,
			Fill:         s.LightDark(s.RGBA(198, 40, 40, 0.10), s.RGBA(239, 68, 68, 0.16)),
			Border:       s.Transparent,
			BottomGlow:   0,
		}).Children(func() {
			ui.Text(st.PlaylistManageErr.Get).Style(theme.Callout, s.TextColor(s.Palette.Text), s.Width(s.Fill))
		})
	})
}
