package mobile

import (
	"fmt"
	"slices"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"takt/internal/domain"
	"takt/internal/state"
	"takt/internal/ui/components"
	"takt/internal/ui/icons"
	"takt/internal/ui/theme"
)

var mobileSearchScopes = []string{"All", "Songs", "Albums", "Artists", "Playlists", "Videos"}

// Search renders BitChord's mobile Search tab with a prominent pill search box,
// horizontal scope chips, live suggestion list, recent search rows, and sectioned results.
func Search(st *state.Store, bottomInset ui.Reader[float32]) {
	c := ui.Current()
	safe := c.SafeArea()
	suggestionsDismissed := ui.NewSignal(false)

	var cancelDebounce func()
	stopDebounce := func() {
		if cancelDebounce != nil {
			cancelDebounce()
			cancelDebounce = nil
		}
	}
	ui.OnCleanup(stopDebounce)

	visibleSuggestions := ui.NewMemoFunc(func() []string {
		q := strings.TrimSpace(st.SearchQuery.Get())
		if q == "" {
			return nil
		}
		if live := st.SearchSuggestions.Get(); len(live) > 0 {
			return live[:min(len(live), 8)]
		}
		return nil
	}, slices.Equal)

	submitQuery := func(q string) {
		stopDebounce()
		suggestionsDismissed.Set(true)
		st.RunSearch(q)
	}

	clearAll := func() {
		stopDebounce()
		suggestionsDismissed.Set(false)
		st.ClearSearch()
	}

	ui.Watch(st.SearchScope.Get, func(_, _ int) {
		if q := strings.TrimSpace(st.SearchQuery.Peek()); q != "" && st.SearchSubmitted.Peek() != "" {
			st.RunSearch(q)
		}
	})

	theme.ApplyScrollbars(ui.ScrollView().
		Style(s.Width(s.Fill), s.Height(s.Fill), theme.ViewMotion)).
		Children(func() {
			ui.Column().
				Style(
					s.Width(s.Fill),
					s.Gap(16),
					s.Dynamic(func() s.Attr {
						return s.Padding(mobileTopInset(safe), 0, mobileBottomPadding(bottomInset), 0)
					}),
				).
				Children(func() {
					ui.Column().Style(s.Width(s.Fill), s.Gap(12), s.Padding(0, theme.MobilePageGutter)).Children(func() {
						ui.Text("Search").Style(theme.MobileDisplayTitle)
						components.SearchBox(st.SearchQuery, components.InputOptions{
							Placeholder: "Songs, albums, artists, playlists…",
							Label:       "Search YouTube Music",
							OnChange: func() {
								stopDebounce()
								q := st.SearchQuery.Peek()
								if q == "" {
									clearAll()
									return
								}
								if strings.TrimSpace(q) == "" {
									st.ClearSuggestions()
									return
								}
								suggestionsDismissed.Set(false)
								cancelDebounce = c.After(180*time.Millisecond, func() {
									st.FetchSearchSuggestions(q)
								})
							},
							OnClear:  clearAll,
							OnSubmit: func() { submitQuery(st.SearchQuery.Peek()) },
						})
					})

					// Scope filter chips.
					theme.ApplyScrollbars(ui.Row().
						Style(s.Overflow(s.ScrollX), s.Gap(8), s.Padding(0, theme.MobilePageGutter), s.Width(s.Fill))).
						Children(func() {
							for i, label := range mobileSearchScopes {
								idx := i
								mobilePillChip(label, func() bool { return st.SearchScope.Get() == idx }, func() {
									st.SearchScope.Set(idx)
								})
							}
						})

					// Live suggestions while typing.
					ui.Show(
						func() bool { return !suggestionsDismissed.Get() && len(visibleSuggestions.Get()) > 0 },
						func() {
							ui.Column().Style(s.Width(s.Fill)).Children(func() {
								ui.For(visibleSuggestions, func(q string) string { return q }, func(q string) {
									ui.ButtonBase().
										Style(
											s.Width(s.Fill),
											s.Height(48),
											s.Padding(0, theme.MobilePageGutter),
											s.Gap(12),
											s.Align(s.Center),
											s.Pressed(s.Background(s.Palette.SurfacePressed.Alpha(0.5))),
											s.Cursor(s.CursorPointer),
										).
										Label(q).
										OnClick(func() { submitQuery(q) }).
										Children(func() {
											ui.Icon(icons.Search).Style(s.Width(17), s.Height(17), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
											ui.Text(q).Style(s.FontSize(15), s.FontWeight(s.Medium), s.TextColor(s.Palette.Text), s.Grow(1), s.SingleLine(true))
										})
								})
							})
						},
					)

					// Error banner.
					ui.Show(
						func() bool { return st.SearchErr.Get() != "" && !st.SearchLoading.Get() },
						func() {
							ui.Box().Style(s.Padding(0, theme.MobilePageGutter)).Children(func() {
								components.ErrorBanner(st.SearchErr, func() { st.RunSearch(st.SearchQuery.Peek()) })
							})
						},
					)

					// Recent searches while idle.
					ui.Show(
						func() bool {
							return !st.SearchLoading.Get() && len(st.SearchResults.Get()) == 0 && st.SearchErr.Get() == ""
						},
						func() {
							ui.Show(
								func() bool { return len(st.RecentSearches.Get()) > 0 },
								func() {
									ui.Column().Style(s.Width(s.Fill), s.Gap(6), theme.ContentFadeMotion).Children(func() {
										ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Padding(0, theme.MobilePageGutter)).Children(func() {
											ui.Text("Recent Searches").Style(theme.MobileSectionTitle, s.Grow(1))
											ui.ButtonBase().
												Style(s.Height(28), s.Padding(0, 8), s.Cursor(s.CursorPointer)).
												Label("Clear History").
												OnClick(st.ClearRecentSearches).
												Children(func() {
													ui.Text("Clear").Style(s.FontSize(13), s.FontWeight(s.Semibold), s.TextColor(theme.AccentLink))
												})
										})
										ui.For(st.RecentSearches, func(q string) string { return q }, func(q string) {
											ui.ButtonBase().
												Style(
													s.Width(s.Fill),
													s.Height(48),
													s.Padding(0, theme.MobilePageGutter),
													s.Gap(12),
													s.Align(s.Center),
													s.Pressed(s.Background(s.Palette.SurfacePressed.Alpha(0.5))),
													s.Cursor(s.CursorPointer),
												).
												Label(q).
												OnClick(func() { submitQuery(q) }).
												Children(func() {
													ui.Icon(icons.Clock).Style(s.Width(17), s.Height(17), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
													ui.Text(q).Style(s.FontSize(15), s.TextColor(s.Palette.Text), s.Grow(1), s.SingleLine(true))
												})
										})
									})
								},
								func() {
									ui.Box().Style(s.Padding(0, theme.MobilePageGutter)).Children(func() {
										components.EmptyState(icons.Search, "Search YouTube Music", "Find songs, albums, artists, and playlists.", "", nil)
									})
								},
							)
						},
					)

					// Loading indicator.
					ui.Show(st.SearchLoading.Get, func() {
						ui.Box().Style(s.Padding(0, theme.MobilePageGutter)).Children(func() {
							components.LoadingView("Searching…")
						})
					})

					// Results sections.
					ui.Show(
						func() bool { return !st.SearchLoading.Get() && len(st.SearchResults.Get()) > 0 },
						func() {
							ui.Column().Style(s.Gap(24), s.Width(s.Fill), theme.ContentFadeMotion).Children(func() {
								ui.For(
									st.SearchResults,
									func(sec domain.Section) string {
										first := ""
										if len(sec.Items) > 0 {
											first = sec.Items[0].ID
										}
										return fmt.Sprintf("%s|%s|%d", sec.Title, first, len(sec.Items))
									},
									func(sec domain.Section) {
										mobileSection(st, sec)
									},
								)
							})
						},
					)

					ui.Show(st.SearchLoadingMore.Get, func() {
						ui.Box().Style(s.Padding(0, theme.MobilePageGutter)).Children(func() {
							components.LoadingView("Loading more results…")
						})
					})

					ui.Show(func() bool { return st.SearchHasMore.Get() && !st.SearchLoading.Get() && !st.SearchLoadingMore.Get() }, func() {
						ui.Row().Style(s.Justify(s.Center), s.Padding(6, 0)).Children(func() {
							components.SecondaryButton("Load More Results", nil, st.LoadMoreSearch)
						})
					})
				})
		})
}
