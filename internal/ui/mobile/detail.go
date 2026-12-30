package mobile

import (
	"fmt"
	"strings"
	"sync/atomic"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"takt/internal/domain"
	"takt/internal/state"
	"takt/internal/ui/components"
	"takt/internal/ui/icons"
	"takt/internal/ui/theme"
	"takt/plugins/squircleglass"
)

// Detail renders BitChord-style mobile Album, Artist, Playlist, and Podcast pages.
// Artists feature full-bleed hero artwork fading into background with centered circular
// Shuffle / Play / Subscribe buttons matching Banner.png.
func Detail(st *state.Store, route domain.Route, bottomInset ui.Reader[float32]) {
	c := ui.Current()
	safe := c.SafeArea()

	theme.ApplyScrollbars(ui.ScrollView().
		Style(s.Width(s.Fill), s.Height(s.Fill), theme.ViewMotion)).
		Children(func() {
			ui.Column().
				Style(
					s.Width(s.Fill),
					s.Dynamic(func() s.Attr {
						top := mobileTopInset(safe)
						if route.Kind == domain.RouteArtist {
							top = 0
						}
						return s.Padding(top, 0, mobileBottomPadding(bottomInset), 0)
					}),
				).
				Children(func() {
					ui.Show(
						func() bool { return st.DetailErr.Get() != "" && !st.DetailLoading.Get() },
						func() {
							ui.Box().Style(s.Padding(mobileTopInset(safe), theme.MobilePageGutter, 0, theme.MobilePageGutter)).Children(func() {
								components.ErrorBanner(st.DetailErr, st.RefreshCurrent)
							})
						},
					)

					ui.Show(
						st.DetailLoading.Get,
						func() {
							ui.Box().Style(s.Padding(mobileTopInset(safe), theme.MobilePageGutter, 0, theme.MobilePageGutter)).Children(func() {
								components.LoadingView("Loading…")
							})
						},
						func() {
							ui.Dynamic(func() {
								switch route.Kind {
								case domain.RouteAlbum:
									if alb := st.AlbumData.Get(); alb != nil {
										renderMobileAlbum(st, alb, c)
									}
								case domain.RouteArtist:
									if art := st.ArtistData.Get(); art != nil {
										renderMobileArtist(st, art, c)
									}
								case domain.RoutePlaylist:
									if pl := st.PlaylistData.Get(); pl != nil {
										renderMobilePlaylist(st, pl, c)
									}
								case domain.RoutePodcast:
									if pod := st.PodcastData.Get(); pod != nil {
										renderMobilePodcast(st, pod, c)
									}
								}
							})
						},
					)
				})
		})
}

func renderMobileArtist(st *state.Store, art *domain.ArtistDetail, c *ui.Context) {
	libArt := domain.LibraryArtist{
		ID:        art.ID,
		Name:      art.Name,
		Subtitle:  art.Subscribers,
		Thumbnail: art.Thumbnail,
	}

	var topTracks []domain.Track
	for _, sec := range art.Sections {
		for _, it := range sec.Items {
			if it.Kind == domain.KindSong {
				if it.Track != nil {
					topTracks = append(topTracks, *it.Track)
				} else {
					topTracks = append(topTracks, domain.Track{
						ID:          it.ID,
						Title:       it.Title,
						Artists:     it.Artists,
						Album:       it.Album,
						Thumbnail:   it.Thumbnail,
						DurationSec: it.DurationSec,
						Explicit:    it.Explicit,
					})
				}
			}
		}
		if len(topTracks) > 0 {
			break
		}
	}

	// Full-bleed hero artwork fading into page background.
	heroBox := ui.Box().Style(
		s.Width(s.Fill),
		s.Position(s.Relative),
		s.Overflow(s.Clip),
		s.Dynamic(func() s.Attr {
			w := c.Size().Get().Width
			if w <= 0 {
				w = 390
			}
			return s.Height(components.Clamp32(w*0.92, 260, 360))
		}),
	)

	var alive atomic.Bool
	alive.Store(true)
	ui.OnCleanup(func() { alive.Store(false) })
	var initial *ui.Bitmap
	if st.Art != nil && art.Thumbnail != "" {
		if bmp, ok := st.Art.Get(art.Thumbnail); ok {
			initial = bmp
		}
	}
	heroBmp := ui.NewSignal[*ui.Bitmap](initial)
	if st.Art != nil && art.Thumbnail != "" && initial == nil {
		st.Art.Fetch(art.Thumbnail, func(bmp *ui.Bitmap) {
			if !alive.Load() {
				return
			}
			c.Post(func() {
				if alive.Load() {
					heroBmp.Set(bmp)
					heroBox.Repaint()
				}
			})
		})
	}

	heroBox.Draw(func(p *ui.Painter, r ui.Rect) {
		bmp := ui.Untrack(heroBmp.Get)
		bg := p.Theme().Background
		squircleglass.PaintImage(p, r, bmp, theme.ArtPlaceholder, 0, false)
		// Smooth bottom dissolve into page background.
		fadeRect := ui.Rect{X: r.X, Y: r.Y + r.H*0.35, W: r.W, H: r.H * 0.65}
		p.FillGradient(fadeRect, ui.LinearGradient{
			From:  s.Transparent,
			To:    bg,
			Angle: 180,
		}, 0)
	})
	heroBox.Children(func() {
		ui.Column().
			Style(
				s.Position(s.Absolute),
				s.Left(theme.MobilePageGutter),
				s.Right(theme.MobilePageGutter),
				s.Bottom(18),
				s.Align(s.Center),
				s.Gap(4),
			).
			Children(func() {
				ui.Text(art.Name).Style(
					s.FontSize(30),
					s.FontWeight(s.Bold),
					s.TextColor(s.Palette.Text),
					s.TextAlign(s.Center),
					s.MaxLines(2),
				)
				if art.Subscribers != "" {
					ui.Text(art.Subscribers).Style(
						s.FontSize(13),
						s.FontWeight(s.Medium),
						s.TextColor(s.Palette.TextMuted),
					)
				}
			})
	})

	// BitChord centered circular action row: Shuffle | Play (large) | Subscribe.
	ui.Row().
		Style(
			s.Width(s.Fill),
			s.Justify(s.Center),
			s.Align(s.Center),
			s.Gap(24),
			s.Padding(10, 0, 20, 0),
		).
		Children(func() {
			artistCircleButton(icons.Shuffle, "Shuffle", false, len(topTracks) == 0, func() {
				if st.Player != nil && len(topTracks) > 0 {
					st.Player.PlayTracks(topTracks, 0, true)
				}
			})

			ui.ButtonBase().
				Style(
					s.Width(64),
					s.Height(64),
					s.Align(s.Center),
					s.Justify(s.Center),
					s.Disabled(s.Opacity(0.4)),
					s.Cursor(s.CursorPointer),
					theme.ButtonMotion,
				).
				Material(squircleglass.Surface{
					CornerRadius: 32,
					Fill:         s.Palette.Text,
					Border:       s.Transparent,
					BottomGlow:   0,
				}).
				Label("Play").
				Disabled(len(topTracks) == 0).
				OnClick(func() {
					if st.Player != nil && len(topTracks) > 0 {
						st.Player.PlayTracks(topTracks, 0, false)
					}
				}).
				Children(func() {
					ui.Icon(icons.Play).Style(s.Width(28), s.Height(28), s.TextColor(s.Palette.Background))
				})

			subBtn := ui.ButtonBase().
				Style(
					s.Width(48),
					s.Height(48),
					s.Align(s.Center),
					s.Justify(s.Center),
					s.Cursor(s.CursorPointer),
					theme.IconBtnMotion,
				).
				Label(func() string {
					if st.IsArtistSubscribed(art.ID) {
						return "Subscribed"
					}
					return "Subscribe"
				}).
				OnClick(func() { st.ToggleArtistSubscription(libArt) })
			subBtn.Draw(func(p *ui.Painter, r ui.Rect) {
				bg := s.Palette.Surface
				if ui.Untrack(func() bool { return st.IsArtistSubscribed(art.ID) }) {
					bg = theme.ControlActive
				}
				squircleglass.PaintSurface(p, r, squircleglass.Surface{
					CornerRadius: 24,
					Fill:         bg,
					Border:       s.Transparent,
					BottomGlow:   0,
				})
			})
			ui.Effect(func() {
				st.IsArtistSubscribed(art.ID)
				subBtn.Repaint()
			})
			subBtn.Children(func() {
					ui.Icon(func() *ui.SVG {
						if st.IsArtistSubscribed(art.ID) {
							return icons.UserCheck
						}
						return icons.UserPlus
					}).Style(
						s.Width(20),
						s.Height(20),
						s.Dynamic(func() s.Attr {
							if st.IsArtistSubscribed(art.ID) {
								return s.TextColor(theme.AccentLink)
							}
							return s.TextColor(s.Palette.Text)
						}),
					)
				})
		})

	ui.Column().Style(s.Width(s.Fill), s.Gap(24)).Children(func() {
		for _, sec := range art.Sections {
			mobileSection(st, sec)
		}
		if art.Description != "" {
			ui.Box().Style(s.Padding(0, theme.MobilePageGutter)).Children(func() {
				mobileSurfaceCard(func() {
					ui.Text("About").Style(theme.Headline)
					ui.Text(art.Description).Style(theme.Callout, s.MaxLines(6))
				})
			})
		}
	})
}

func artistCircleButton(ic *ui.SVG, label string, active, disabled bool, onClick func()) {
	bg := s.Palette.Surface
	fg := s.Palette.Text
	if active {
		bg = theme.ControlActive
		fg = theme.AccentLink
	}
	ui.ButtonBase().
		Style(
			s.Width(48),
			s.Height(48),
			s.Align(s.Center),
			s.Justify(s.Center),
			s.Disabled(s.Opacity(0.4)),
			s.Cursor(s.CursorPointer),
			theme.IconBtnMotion,
		).
		Material(squircleglass.Surface{
			CornerRadius: 24,
			Fill:         bg,
			Border:       s.Transparent,
			BottomGlow:   0,
		}).
		Label(label).
		Disabled(disabled).
		OnClick(onClick).
		Children(func() {
			ui.Icon(ic).Style(s.Width(20), s.Height(20), s.TextColor(fg))
		})
}

func renderMobileAlbum(st *state.Store, alb *domain.AlbumDetail, c *ui.Context) {
	eyebrow := "ALBUM"
	if alb.Type != "" {
		eyebrow = strings.ToUpper(alb.Type)
	}
	var metaParts []string
	if by := domain.JoinArtists(alb.Artists); by != "" {
		metaParts = append(metaParts, by)
	}
	if alb.Year > 0 {
		metaParts = append(metaParts, fmt.Sprintf("%d", alb.Year))
	}
	if len(alb.Tracks) > 0 {
		metaParts = append(metaParts, fmt.Sprintf("%d songs", len(alb.Tracks)))
	}
	meta := strings.Join(metaParts, " · ")

	libAlb := domain.LibraryAlbum{
		ID:         alb.ID,
		PlaylistID: alb.PlaylistID,
		Title:      alb.Title,
		Subtitle:   meta,
		Thumbnail:  alb.Thumbnail,
		Artists:    alb.Artists,
		Explicit:   alb.Explicit,
	}

	releaseHeader(st, c, eyebrow, alb.Title, meta, alb.Thumbnail, func() {
		components.PrimaryButton("Play", icons.Play, func() {
			if st.Player != nil {
				st.Player.PlayTracks(alb.Tracks, 0, false)
			}
		}).Disabled(len(alb.Tracks) == 0)
		components.SecondaryButton("Shuffle", icons.Shuffle, func() {
			if st.Player != nil {
				st.Player.PlayTracks(alb.Tracks, 0, true)
			}
		}).Disabled(len(alb.Tracks) == 0)
		components.SecondaryButton(func() string {
			if st.IsAlbumInLibrary(alb.ID, alb.PlaylistID) {
				return "In Library"
			}
			return "Save"
		}, icons.Bookmark, func() {
			st.ToggleAlbumLibrary(libAlb)
		})
	})

	if len(alb.Tracks) > 0 {
		ui.Column().Style(s.Width(s.Fill), s.Padding(0, theme.MobilePageGutter), s.Gap(2)).Children(func() {
			for i, tr := range alb.Tracks {
				idx := i
				mobileTrackRow(st, tr, i+1, func() {
					if st.Player != nil {
						st.Player.PlayTracks(alb.Tracks, idx, false)
					}
				})
			}
		})
	}
	renderMobileRelated(st, alb.Related, alb.Description)
}

func renderMobilePlaylist(st *state.Store, pl *domain.PlaylistDetail, c *ui.Context) {
	var metaParts []string
	if pl.Author != "" {
		metaParts = append(metaParts, pl.Author)
	}
	if pl.CountText != "" {
		metaParts = append(metaParts, pl.CountText)
	} else if len(pl.Tracks) > 0 {
		metaParts = append(metaParts, fmt.Sprintf("%d songs", len(pl.Tracks)))
	}
	meta := strings.Join(metaParts, " · ")

	id := domain.NormalizePlaylistID(pl.PlaylistID)
	if id == "" {
		id = domain.NormalizePlaylistID(pl.ID)
	}
	isSystem := domain.IsSystemPlaylistID(id)
	summary := domain.PlaylistSummary{
		ID:         pl.ID,
		PlaylistID: id,
		Title:      pl.Title,
		Subtitle:   meta,
		Author:     pl.Author,
		Thumbnail:  pl.Thumbnail,
		Editable:   pl.Editable,
		IsSystem:   isSystem,
	}

	releaseHeader(st, c, "PLAYLIST", pl.Title, meta, pl.Thumbnail, func() {
		components.PrimaryButton("Play", icons.Play, func() {
			if st.Player != nil {
				st.Player.PlayTracks(pl.Tracks, 0, false)
			}
		}).Disabled(len(pl.Tracks) == 0)
		components.SecondaryButton("Shuffle", icons.Shuffle, func() {
			if st.Player != nil {
				st.Player.PlayTracks(pl.Tracks, 0, true)
			}
		}).Disabled(len(pl.Tracks) == 0)
		if pl.Editable {
			components.SecondaryButton("Edit", icons.Pencil, func() {
				st.OpenEditPlaylistDialog(pl, false)
			})
		} else if !isSystem {
			components.SecondaryButton(func() string {
				if st.IsPlaylistInLibrary(id) {
					return "In Library"
				}
				return "Save"
			}, icons.Bookmark, func() {
				st.TogglePlaylistLibrary(summary)
			})
		}
	})

	if len(pl.Tracks) > 0 {
		ui.Column().Style(s.Width(s.Fill), s.Padding(0, theme.MobilePageGutter), s.Gap(2)).Children(func() {
			for i, tr := range pl.Tracks {
				idx := i
				mobileTrackRow(st, tr, 0, func() {
					if st.Player != nil {
						st.Player.PlayTracks(pl.Tracks, idx, false)
					}
				})
			}
		})
	} else {
		ui.Box().Style(s.Padding(0, theme.MobilePageGutter)).Children(func() {
			components.EmptyState(icons.MusicNote, "Empty Playlist", "No playable tracks were found.", "", nil)
		})
	}
	renderMobileRelated(st, pl.Related, pl.Description)
}

func renderMobilePodcast(st *state.Store, pod *domain.PodcastDetail, c *ui.Context) {
	releaseHeader(st, c, "PODCAST", pod.Title, pod.Author, pod.Thumbnail, func() {
		components.PrimaryButton("Play Latest", icons.Play, func() {
			if st.Player != nil {
				st.Player.PlayTracks(pod.Episodes, 0, false)
			}
		}).Disabled(len(pod.Episodes) == 0)
	})
	if len(pod.Episodes) > 0 {
		ui.Column().Style(s.Width(s.Fill), s.Padding(0, theme.MobilePageGutter), s.Gap(2)).Children(func() {
			for i, ep := range pod.Episodes {
				idx := i
				mobileTrackRow(st, ep, 0, func() {
					if st.Player != nil {
						st.Player.PlayTracks(pod.Episodes, idx, false)
					}
				})
			}
		})
	}
	renderMobileRelated(st, nil, pod.Description)
}

func releaseHeader(st *state.Store, c *ui.Context, eyebrow, title, meta, thumb string, actions func()) {
	w := c.Size().Get().Width
	if w <= 0 {
		w = 390
	}
	sz := components.Clamp32(w*0.62, 176, 248)
	ui.Column().
		Style(
			s.Width(s.Fill),
			s.Padding(6, theme.MobilePageGutter, 20, theme.MobilePageGutter),
			s.Align(s.Center),
			s.Gap(12),
		).
		Children(func() {
			components.Artwork(st.Art, thumb, sz, 14, false)
			ui.Column().Style(s.Align(s.Center), s.Gap(4), s.Width(s.Fill)).Children(func() {
				ui.Text(eyebrow).Style(theme.Eyebrow)
				ui.Text(title).Style(s.FontSize(22), s.FontWeight(s.Bold), s.TextColor(s.Palette.Text), s.TextAlign(s.Center), s.MaxLines(2))
				if meta != "" {
					ui.Text(meta).Style(s.FontSize(13.5), s.TextColor(s.Palette.TextMuted), s.TextAlign(s.Center), s.MaxLines(2))
				}
			})
			if actions != nil {
				ui.Row().Style(s.Gap(10), s.Wrap(true), s.Justify(s.Center), s.Align(s.Center)).Children(actions)
			}
		})
}

func renderMobileRelated(st *state.Store, sections []domain.Section, desc string) {
	if len(sections) == 0 && desc == "" {
		return
	}
	ui.Column().Style(s.Width(s.Fill), s.Padding(20, 0, 0, 0), s.Gap(24)).Children(func() {
		for _, sec := range sections {
			mobileSection(st, sec)
		}
		if desc != "" {
			ui.Box().Style(s.Padding(0, theme.MobilePageGutter)).Children(func() {
				mobileSurfaceCard(func() {
					ui.Text("About").Style(theme.Headline)
					ui.Text(desc).Style(theme.Callout, s.MaxLines(6))
				})
			})
		}
	})
}
