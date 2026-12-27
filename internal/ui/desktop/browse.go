package desktop

import (
	"fmt"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"takt/internal/domain"
	"takt/internal/state"
	"takt/internal/ui/components"
	"takt/internal/ui/icons"
	"takt/internal/ui/theme"
)

// Browse renders Home, Charts, Moods & Genres, and generic browse pages.
func Browse(st *state.Store, route domain.Route) {
	ui.ScrollView().
		Style(
			s.Width(s.Fill),
			s.Height(s.Fill),
			theme.ViewMotion,
		).
		Children(func() {
			ui.Column().Style(s.Margin(theme.ContentTopPad, 0, theme.ContentBottomPad, 0), s.Gap(24)).Children(func() {
				// Page header row.
				ui.Row().Style(s.Align(s.Center), s.Gap(12), s.Margin(0, theme.ContentInsetX)).Children(func() {
					ui.Text(func() string {
						if t := st.BrowseData.Get().Title; t != "" {
							return t
						}
						if route.Title != "" {
							return route.Title
						}
						return "Home"
					}).Style(theme.LargeTitle, s.SingleLine(true), s.Grow(1), s.MinWidth(0))

					components.IconButton(icons.Refresh, "Refresh", components.IconButtonOptions{
						Size:     32,
						IconSize: 15,
						Radius:   12,
						OnClick:  func() { st.RefreshCurrent() },
					})
				})

				// Error, loading, or content (chips + sections animate in together once loaded).
				ui.Show(
					func() bool { return st.BrowseErr.Get() != "" && !st.BrowseLoading.Get() },
					func() {
						ui.Box().Style(s.Margin(0, theme.ContentInsetX)).Children(func() {
							components.ErrorBanner(st.BrowseErr, func() { st.RefreshCurrent() })
						})
					},
				)

				ui.Show(
					st.BrowseLoading.Get,
					func() {
						ui.Box().Style(s.Margin(0, theme.ContentInsetX)).Children(func() {
							components.LoadingView("Loading from YouTube Music…")
						})
					},
					func() {
						ui.Column().Style(s.Gap(24), s.Width(s.Fill), theme.ContentFadeMotion).Children(func() {
							// Squircle filter chips when available (Home moods / Charts countries).
							ui.Show(func() bool { return len(st.BrowseData.Get().Chips) > 0 }, func() {
								ui.Row().
									Style(s.Overflow(s.ScrollX), s.Gap(8), s.Padding(2, theme.ContentInsetX, 6, theme.ContentInsetX), s.Width(s.Fill)).
									ScrollbarInsets(s.Pad(0, theme.ContentInsetX)).
									Children(func() {
										ui.For(
											func() []domain.BrowseLink { return st.BrowseData.Get().Chips },
											func(ch domain.BrowseLink) string { return ch.Title + "|" + ch.Params },
											func(ch domain.BrowseLink) {
												components.FilterChip(
													ch.Title,
													func() bool { return st.BrowseData.Get().ActiveChip == ch.Params && ch.Params != "" },
													func() { st.SelectHomeChip(ch) },
												)
											},
										)
									})
							})

							ui.Show(
								func() bool { return len(st.BrowseData.Get().Sections) == 0 && st.BrowseErr.Get() == "" },
								func() {
									ui.Box().Style(s.Margin(0, theme.ContentInsetX)).Children(func() {
										components.EmptyState(icons.Home, "Nothing to Show", "Try refreshing or searching for an artist or song.", "Refresh", func() {
											st.RefreshCurrent()
										})
									})
								},
								func() {
									ui.Column().Style(s.Gap(28), s.Width(s.Fill)).Children(func() {
										ui.For(
											func() []domain.Section { return st.BrowseData.Get().Sections },
											func(sec domain.Section) string {
												first := ""
												if len(sec.Items) > 0 {
													first = sec.Items[0].ID
												}
												return fmt.Sprintf("%s|%s|%d", sec.Title, first, len(sec.Items))
											},
											func(sec domain.Section) {
												components.HorizontalShelf(st, sec)
											},
										)
									})
								},
							)

							ui.Show(st.BrowseLoadingMore.Get, func() {
								ui.Box().Style(s.Margin(0, theme.ContentInsetX)).Children(func() {
									components.LoadingView("Loading more…")
								})
							})

							ui.Show(func() bool { return st.BrowseHasMore.Get() && !st.BrowseLoadingMore.Get() }, func() {
								ui.Row().Style(s.Justify(s.Center), s.Padding(8, 0), s.Margin(0, theme.ContentInsetX)).Children(func() {
									components.SecondaryButton("Load More", nil, func() { st.LoadMoreBrowse() })
								})
							})
						})
					},
				)
			})
		})
}
