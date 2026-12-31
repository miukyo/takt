package mobile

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

// Explore renders BitChord's mobile Explore tab combining Moods & Genres (2-column
// duotone-style tinted card grid) and Charts with a segmented pill toggle.
func Explore(st *state.Store, route domain.Route, bottomInset ui.Reader[float32]) {
	c := ui.Current()
	safe := c.SafeArea()

	initIdx := 0
	if route.Kind == domain.RouteCharts {
		initIdx = 1
	}
	subTab := ui.NewSignal(initIdx)
	ui.Watch(subTab.Get, func(idx, prev int) {
		if idx == prev {
			return
		}
		if idx == 1 {
			st.Navigate(domain.Route{Kind: domain.RouteCharts, Title: "Charts"})
		} else {
			st.Navigate(domain.Route{Kind: domain.RouteMoods, Title: "Moods & Genres"})
		}
	})

	scroll := ui.NewScrollState()
	components.AttachInfiniteScroll(scroll, st.BrowseHasMore.Get, st.BrowseLoading.Get, st.BrowseLoadingMore.Get, st.LoadMoreBrowse)

	theme.ApplyScrollbars(ui.ScrollView().
		TrackScroll(scroll).
		Style(s.Width(s.Fill), s.Height(s.Fill), theme.ViewMotion)).
		Children(func() {
			ui.Column().
				Style(
					s.Width(s.Fill),
					s.Gap(18),
					s.Dynamic(func() s.Attr {
						return s.Padding(mobileTopInset(safe), 0, mobileBottomPadding(bottomInset), 0)
					}),
				).
				Children(func() {
					ui.Column().Style(s.Width(s.Fill), s.Gap(14), s.Padding(0, theme.MobilePageGutter)).Children(func() {
						ui.Text("Explore").Style(theme.MobileDisplayTitle)
						components.Tabs(subTab, components.TabsOptions{
							Label:       "Explore Mode",
							FillEqually: true,
						}, "Moods & Genres", "Charts")
					})

					ui.Show(
						func() bool { return st.BrowseErr.Get() != "" && !st.BrowseLoading.Get() },
						func() {
							ui.Box().Style(s.Padding(0, theme.MobilePageGutter)).Children(func() {
								components.ErrorBanner(st.BrowseErr, st.RefreshCurrent)
							})
						},
					)

					ui.Show(
						st.BrowseLoading.Get,
						func() {
							ui.Box().Style(s.Padding(0, theme.MobilePageGutter)).Children(func() {
								components.LoadingView("Loading from YouTube Music…")
							})
						},
						func() {
							ui.Column().Style(s.Gap(22), s.Width(s.Fill), theme.ContentFadeMotion).Children(func() {
								ui.Show(func() bool { return len(st.BrowseData.Get().Chips) > 0 }, func() {
									theme.ApplyScrollbars(ui.Row().
										Style(s.Overflow(s.ScrollX), s.Gap(8), s.Padding(0, theme.MobilePageGutter), s.Width(s.Fill))).
										Children(func() {
											ui.For(
												func() []domain.BrowseLink { return st.BrowseData.Get().Chips },
												func(ch domain.BrowseLink) string { return ch.Title + "|" + ch.Params },
												func(ch domain.BrowseLink) {
													mobilePillChip(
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
										ui.Box().Style(s.Padding(0, theme.MobilePageGutter)).Children(func() {
											components.EmptyState(icons.Moods, "Nothing to Explore", "Try refreshing to load charts or moods.", "Refresh", st.RefreshCurrent)
										})
									},
									func() {
										ui.Column().Style(s.Gap(24), s.Width(s.Fill)).Children(func() {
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
													mobileSection(st, sec, false)
												},
											)
										})
									},
								)

								ui.Show(st.BrowseLoadingMore.Get, func() {
									ui.Box().Style(s.Padding(0, theme.MobilePageGutter)).Children(func() {
										components.LoadingView("Loading more…")
									})
								})
							})
						},
					)
				})
		})
}
