package desktop

import (
	"fmt"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"takt/internal/domain"
	"takt/internal/integrations/spotify"
	"takt/internal/state"
	"takt/internal/ui/assets"
	"takt/internal/ui/components"
	"takt/internal/ui/icons"
	"takt/internal/ui/theme"
	"takt/plugins/squircleglass"
)

// Spotify renders either the Spotify Library / Public Importer landing page
// or a single Spotify playlist detail view with Play All and Import to YouTube Music.
func Spotify(st *state.Store, route domain.Route) {
	ui.ScrollView().
		Style(s.Width(s.Fill), s.Height(s.Fill), theme.ViewMotion).
		Children(func() {
			ui.Column().Style(
				s.Margin(theme.ContentTopPad, theme.ContentInsetX, theme.ContentBottomPad, theme.ContentInsetX),
				s.Gap(20),
			).Children(func() {
				if route.Kind == domain.RouteSpotifyPlaylist {
					renderSpotifyPlaylistDetail(st)
				} else {
					renderSpotifyHub(st)
				}
			})
		})
}

func renderSpotifyHub(st *state.Store) {
	ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(12), s.Wrap(true)).Children(func() {
		ui.Text("Spotify").Style(theme.LargeTitle, s.Grow(1), s.MinWidth(0))
		ui.Show(st.SpotifyConnected.Get, func() {
			components.SecondaryButton("Sync", icons.Refresh, st.SyncSpotifyLibrary).
				Style(s.Height(32), s.Padding(0, 12)).
				Disabled(st.SpotifyLoading.Get)
		})
		components.SecondaryButton("Settings", icons.Settings, func() {
			st.OpenSettings(2)
		}).Style(s.Height(32), s.Padding(0, 12))
	})

	// Public Spotify Playlist URL Importer card.
	ui.Column().Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
		ui.Text("Import Public Playlist").Style(theme.Headline)
		ui.Text("Paste any public Spotify playlist URL to browse, play, or import it into YouTube Music.").Style(theme.Callout)
		ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
			components.InputBox(st.SpotifyURLInput, components.InputOptions{
				Placeholder: "https://open.spotify.com/playlist/…",
				Label:       "Spotify Playlist URL",
				Icon:        icons.Link,
				OnSubmit:    func() { st.ImportSpotifyPublicURL(st.SpotifyURLInput.Peek()) },
			}).Style(s.Width(0), s.Grow(1), s.MinWidth(0))
			components.PrimaryButton("Open", icons.Download, func() {
				st.ImportSpotifyPublicURL(st.SpotifyURLInput.Peek())
			})
		})
	})

	ui.Show(func() bool { return st.SpotifyErr.Get() != "" }, func() {
		components.ErrorBanner(st.SpotifyErr.Get, st.SyncSpotifyLibrary)
	})

	ui.Show(
		st.SpotifyConnected.Get,
		func() {
			ui.Show(st.SpotifyLoading.Get, func() {
				ui.Row().Style(s.Align(s.Center), s.Gap(8)).Children(func() {
					ui.Spinner().Label("Loading Spotify library")
					ui.Text("Syncing Spotify library…").Style(theme.Callout)
				})
			})
			ui.Show(func() bool { return !st.SpotifyLoading.Get() && len(st.SpotifyPlaylists.Get()) == 0 }, func() {
				components.EmptyState(assets.SpotifyIcon, "No Spotify Playlists", "Sync your Spotify library or paste a public playlist link above.", "Sync Library", st.SyncSpotifyLibrary)
			})
			ui.Show(func() bool { return len(st.SpotifyPlaylists.Get()) > 0 }, func() {
				ui.Text("Your Spotify Library").Style(theme.SectionTitle)
				ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Gap(16)).Children(func() {
					ui.For(
						st.SpotifyPlaylists.Get,
						func(pl spotify.PlaylistSummary) string { return pl.ID },
						func(pl spotify.PlaylistSummary) {
							sub := pl.Owner
							if sub == "" && pl.TrackCount > 0 {
								sub = fmt.Sprintf("%d songs", pl.TrackCount)
							}
							ui.Column().
								Style(
									s.Width(164),
									s.Gap(8),
									s.Padding(8),
									s.Cursor(s.CursorPointer),
									theme.RowMotion,
								).
								Material(squircleglass.Surface{
									CornerRadius: 16,
									Fill:         s.Transparent,
									HoverFill:    s.Palette.SurfaceHover,
									PressedFill:  s.Palette.SurfacePressed,
									Border:       s.Transparent,
									BottomGlow:   0,
								}).
								Focusable().
								Role(ui.RoleButton).
								Label(pl.Name).
								OnClick(func() { st.OpenSpotifyPlaylist(pl.ID, pl.Name) }).
								Children(func() {
									components.Artwork(st.Art, pl.Thumbnail, 148, 12, false)
									ui.Text(pl.Name).Style(theme.CardTitle, s.SingleLine(true), s.Width(s.Fill))
									if sub != "" {
										ui.Text(sub).Style(theme.Caption, s.SingleLine(true), s.Width(s.Fill))
									}
								})
						},
					)
				})
			})
		},
		func() {
			ui.Column().Style(s.Width(s.Fill), s.Padding(20), s.Gap(10), s.Align(s.Center)).Material(squircleglass.Surface{
				CornerRadius: 18,
				Fill:         s.Palette.Surface,
				Border:       s.Transparent,
				BottomGlow:   0,
			}).Children(func() {
				ui.Icon(assets.SpotifyIcon).Style(s.Width(28), s.Height(28), s.TextColor(s.Palette.TextMuted))
				ui.Text("Connect Spotify for Personal Playlists").Style(theme.SectionTitle)
				ui.Text("Sign in via WebView or import cookies to browse your Liked Songs and private playlists.").Style(theme.Callout, s.TextAlign(s.Center))
				components.PrimaryButton("Connect Spotify", icons.Plug, func() {
					st.OpenSettings(2)
				})
			})
		},
	)
}

func renderSpotifyPlaylistDetail(st *state.Store) {
	ui.Show(st.SpotifyLoading.Get, func() {
		components.LoadingView("Loading Spotify playlist…")
	})

	ui.Show(func() bool { return st.SpotifyErr.Get() != "" }, func() {
		components.ErrorBanner(st.SpotifyErr.Get, func() {
			if pl := st.SpotifyActivePlaylist.Peek(); pl != nil {
				st.OpenSpotifyPlaylist(pl.ID, pl.Name)
			}
		})
	})

	ui.DynamicOn(
		func() *spotify.PlaylistDetail { return st.SpotifyActivePlaylist.Get() },
		func(pl *spotify.PlaylistDetail) {
			if pl == nil {
				return
			}
			ui.Row().Style(s.Width(s.Fill), s.Gap(20), s.Align(s.End), s.Wrap(true)).Children(func() {
				components.Artwork(st.Art, pl.Thumbnail, 152, 16, false)
				ui.Column().Style(s.Grow(1), s.MinWidth(220), s.Gap(8)).Children(func() {
					ui.Text("SPOTIFY PLAYLIST").Style(theme.Caption, s.TextColor(theme.AccentLink))
					ui.Text(pl.Name).Style(theme.LargeTitle)
					meta := pl.Owner
					if len(pl.Tracks) > 0 {
						if meta != "" {
							meta += " · "
						}
						meta += fmt.Sprintf("%d tracks", len(pl.Tracks))
					}
					if meta != "" {
						ui.Text(meta).Style(theme.Callout)
					}
					ui.Row().Style(s.Gap(10), s.Align(s.Center), s.Wrap(true)).Children(func() {
						components.PrimaryButton("Play All", icons.Play, st.PlaySpotifyPlaylist).
							Disabled(func() bool { return len(pl.Tracks) == 0 || st.SpotifyImportBusy.Get() })
						components.SecondaryButton("Import to YT Music", icons.Download, st.ImportSpotifyToYouTubePlaylist).
							Disabled(func() bool { return len(pl.Tracks) == 0 || st.SpotifyImportBusy.Get() })
					})
					ui.Show(func() bool { return st.SpotifyImportProgress.Get() != "" }, func() {
						ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
							ui.Spinner().Label("Matching tracks")
							ui.Text(st.SpotifyImportProgress.Get).Style(theme.Callout)
						})
					})
				})
			})

			ui.Column().Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
				for i, tr := range pl.Tracks {
					idx := i
					dur := ""
					if tr.DurationMs > 0 {
						sec := tr.DurationMs / 1000
						dur = fmt.Sprintf("%d:%02d", sec/60, sec%60)
					}
					ui.Row().Style(
						s.Width(s.Fill),
						s.Padding(8, 10),
						s.Gap(12),
						s.Align(s.Center),
						s.Cursor(s.CursorPointer),
						theme.RowMotion,
					).
						Material(squircleglass.Surface{
							CornerRadius: 10,
							Fill:         s.Transparent,
							HoverFill:    s.Palette.SurfaceHover,
							PressedFill:  s.Palette.SurfacePressed,
							Border:       s.Transparent,
							BottomGlow:   0,
						}).
						Focusable().
						Role(ui.RoleButton).
						Label("Play " + tr.Title).
						OnClick(func() { st.PlaySpotifyTrack(idx) }).
						Children(func() {
							// ui.Text(fmt.Sprintf("%d", i+1)).Style(theme.Caption, s.Width(28), s.TextAlign(s.End), s.NoShrink(true))
							ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
								ui.Text(tr.Title).Style(theme.CardTitle, s.SingleLine(true))
								ui.Text(tr.ArtistsLine()).Style(theme.Caption, s.SingleLine(true))
							})
							if tr.Album != "" {
								ui.Text(tr.Album).Style(theme.Caption, s.Width(160), s.SingleLine(true))
							}
							if dur != "" {
								ui.Text(dur).Style(theme.Caption, s.Width(42), s.TextAlign(s.End), s.NoShrink(true))
							}
						})
				}
			})
		},
	)
}
