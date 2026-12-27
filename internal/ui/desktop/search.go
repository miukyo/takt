package desktop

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
	"takt/plugins/squircleglass"
)

var searchSuggestionsGlass = squircleglass.Glass{
	CornerRadius:  18,
	BlurRadius:    20,
	BottomGlow:    0.55,
	BorderOpacity: 1.0,
}

type suggestionItem struct {
	text     string
	isRecent bool
}

// Search renders YouTube Music search with header-aligned squircle search box, live suggestions, tabs, and history chips.
func Search(st *state.Store) {
	c := ui.Current()
	inputFocused := ui.NewSignal(false)
	suggestionsDismissed := ui.NewSignal(false)
	activeSuggestion := ui.NewSignal("")

	var cancelDebounce func()
	stopDebounce := func() {
		if cancelDebounce != nil {
			cancelDebounce()
			cancelDebounce = nil
		}
	}
	ui.OnCleanup(stopDebounce)

	visibleSuggestions := ui.NewMemoFunc(func() []suggestionItem {
		q := strings.TrimSpace(st.SearchQuery.Get())
		if q == "" {
			return nil
		}
		if live := st.SearchSuggestions.Get(); len(live) > 0 {
			n := min(len(live), 8)
			out := make([]suggestionItem, 0, n)
			for _, item := range live[:n] {
				out = append(out, suggestionItem{text: item, isRecent: false})
			}
			return out
		}
		qLow := strings.ToLower(q)
		var out []suggestionItem
		for _, r := range st.RecentSearches.Get() {
			if strings.EqualFold(r, q) {
				continue
			}
			if strings.Contains(strings.ToLower(r), qLow) {
				out = append(out, suggestionItem{text: r, isRecent: true})
				if len(out) >= 5 {
					break
				}
			}
		}
		return out
	}, slices.Equal)

	showSuggestions := ui.NewMemo(func() bool {
		return inputFocused.Get() && !suggestionsDismissed.Get() && len(visibleSuggestions.Get()) > 0
	})

	submitQuery := func(q string) {
		stopDebounce()
		suggestionsDismissed.Set(true)
		activeSuggestion.Set("")
		st.RunSearch(q)
	}

	clearAll := func() {
		stopDebounce()
		suggestionsDismissed.Set(false)
		activeSuggestion.Set("")
		st.ClearSearch()
	}

	ui.Watch(st.SearchScope.Get, func(_, _ int) {
		if q := strings.TrimSpace(st.SearchQuery.Peek()); q != "" && st.SearchSubmitted.Peek() != "" {
			st.RunSearch(q)
		}
	})

	ui.ScrollView().
		Style(
			s.Width(s.Fill),
			s.Height(s.Fill),
			theme.ViewMotion,
		).
		Children(func() {
			ui.Column().Style(s.Margin(theme.ContentTopPad, 0, theme.ContentBottomPad, 0), s.Gap(18)).Children(func() {
				// Header row with Search title on the left, squircle SearchBox on the right, and scope tabs below.
				ui.Column().Style(s.Gap(14), s.Margin(0, theme.ContentInsetX)).Children(func() {
					var searchAnchor ui.Element
					ui.Row().Style(s.Align(s.Center), s.Gap(16), s.Wrap(true), s.Width(s.Fill)).Children(func() {
						ui.Text("Search").Style(theme.LargeTitle, s.Grow(1), s.MinWidth(100))

						searchAnchor = components.SearchBox(st.SearchQuery, components.InputOptions{
							Placeholder: "Songs, albums, artists, playlists…",
							Label:       "Search YouTube Music",
							Width:       340,
							OnChange: func() {
								stopDebounce()
								activeSuggestion.Set("")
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
							OnFocus: func(f bool) {
								inputFocused.Set(f)
								if !f {
									activeSuggestion.Set("")
									return
								}
								q := strings.TrimSpace(st.SearchQuery.Peek())
								if q != "" && !strings.EqualFold(q, strings.TrimSpace(st.SearchSubmitted.Peek())) {
									suggestionsDismissed.Set(false)
									if len(st.SearchSuggestions.Peek()) == 0 {
										st.FetchSearchSuggestions(q)
									}
								}
							},
							OnKey: func(k ui.TextKey) bool {
								if k.Mods != 0 {
									return false
								}
								switch k.Key {
								case ui.KeyDown:
									list := visibleSuggestions.Peek()
									if len(list) == 0 {
										return false
									}
									if suggestionsDismissed.Peek() {
										suggestionsDismissed.Set(false)
										activeSuggestion.Set(list[0].text)
										return true
									}
									cur := activeSuggestion.Peek()
									nextIdx := 0
									for i, it := range list {
										if it.text == cur {
											nextIdx = (i + 1) % len(list)
											break
										}
									}
									activeSuggestion.Set(list[nextIdx].text)
									return true
								case ui.KeyUp:
									if !showSuggestions.Peek() {
										return false
									}
									list := visibleSuggestions.Peek()
									if len(list) == 0 {
										return false
									}
									cur := activeSuggestion.Peek()
									if cur == "" {
										activeSuggestion.Set(list[len(list)-1].text)
										return true
									}
									idx := -1
									for i, it := range list {
										if it.text == cur {
											idx = i
											break
										}
									}
									if idx <= 0 {
										activeSuggestion.Set("")
									} else {
										activeSuggestion.Set(list[idx-1].text)
									}
									return true
								case ui.KeyEnter:
									if !showSuggestions.Peek() {
										return false
									}
									sel := activeSuggestion.Peek()
									if sel == "" {
										return false
									}
									for _, it := range visibleSuggestions.Peek() {
										if it.text == sel {
											submitQuery(sel)
											return true
										}
									}
									return false
								case ui.KeyEscape:
									if showSuggestions.Peek() {
										suggestionsDismissed.Set(true)
										activeSuggestion.Set("")
										return true
									}
									return false
								}
								return false
							},
						})
					})

					// Floating squircle glass suggestions dropdown anchored under the search input.
					ui.Show(showSuggestions.Get, func() {
						ui.AttachTo(searchAnchor, ui.Placement{
							Side:       ui.SideBottom,
							Align:      s.Start,
							Offset:     6,
							MatchWidth: true,
							EdgeMargin: 12,
						}, func(panel ui.Element) {
							panel.Style(s.Padding(6), s.Cursor(s.CursorDefault), theme.DropdownMotion).
								Material(searchSuggestionsGlass).
								KeepFocus().
								Role(ui.RoleListBox).
								Label("Search Suggestions").
								Children(func() {
									ui.Column().Style(s.Width(s.Fill), s.MaxHeight(276), s.Overflow(s.Scroll), s.Gap(2)).Children(func() {
										ui.For(visibleSuggestions, func(it suggestionItem) string { return it.text }, func(it suggestionItem) {
											icon := icons.Search
											if it.isRecent {
												icon = icons.Clock
											}
											row := ui.Row().
												Style(
													s.Width(s.Fill),
													s.Height(34),
													s.Padding(0, 10),
													s.Gap(10),
													s.Align(s.Center),
													s.Cursor(s.CursorPointer),
													theme.RowMotion,
												).
												KeepFocus().
												Role(ui.RoleOption).
												Label(it.text).
												OnHover(func(in bool) {
													if in {
														activeSuggestion.Set(it.text)
													}
												}).
												OnClick(func() { submitQuery(it.text) })
											row.Draw(func(p *ui.Painter, r ui.Rect) {
												if activeSuggestion.Peek() == it.text {
													squircleglass.PaintSurface(p, r, squircleglass.Surface{
														CornerRadius: 10,
														Fill:         theme.RowActive,
														Border:       s.Transparent,
														BottomGlow:   0,
													})
													return
												}
												if p.Hovered() {
													squircleglass.PaintSurface(p, r, squircleglass.Surface{
														CornerRadius: 10,
														Fill:         theme.RowHover,
														Border:       s.Transparent,
														BottomGlow:   0,
													})
												}
											})
											ui.Effect(func() {
												_ = activeSuggestion.Get()
												row.Repaint()
											})
											row.Children(func() {
													ui.Icon(icon).Style(
														s.Width(13),
														s.Height(13),
														s.NoShrink(true),
														s.Dynamic(func() s.Attr {
															if activeSuggestion.Get() == it.text {
																return s.TextColor(theme.AccentLink)
															}
															return s.TextColor(s.Palette.TextMuted)
														}),
													)
													ui.Text(it.text).Style(
														s.FontSize(13),
														s.FontWeight(s.Medium),
														s.TextColor(s.Palette.Text),
														s.SingleLine(true),
														s.Grow(1),
														s.MinWidth(0),
													)
												})
										})
									})
								})
						})
					})

					ui.Row().Style(s.Align(s.Center), s.Gap(10), s.Wrap(true)).Children(func() {
						components.Tabs(st.SearchScope, components.TabsOptions{
							Label: "Search Scope",
						}, "All", "Songs", "Albums", "Artists", "Playlists", "Videos")
					})
				})

				// Error banner.
				ui.Show(
					func() bool { return st.SearchErr.Get() != "" && !st.SearchLoading.Get() },
					func() {
						ui.Box().Style(s.Margin(0, theme.ContentInsetX)).Children(func() {
							components.ErrorBanner(st.SearchErr, func() { st.RunSearch(st.SearchQuery.Peek()) })
						})
					},
				)

				// Show recent searches while no results are shown and not loading.
				ui.Show(
					func() bool {
						return !st.SearchLoading.Get() && len(st.SearchResults.Get()) == 0 && st.SearchErr.Get() == ""
					},
					func() {
						ui.Show(
							func() bool { return len(st.RecentSearches.Get()) > 0 },
							func() {
								ui.Column().Style(s.Gap(10), s.Margin(0, theme.ContentInsetX), theme.ContentFadeMotion).Children(func() {
									ui.Row().Style(s.Align(s.Center), s.Width(s.Fill)).Children(func() {
										ui.Text("Recent Searches").Style(theme.SectionTitle, s.Grow(1))
										ui.ButtonBase().
											Style(s.Height(28), s.Padding(0, 12), s.Cursor(s.CursorPointer)).
											Material(squircleglass.Surface{
												CornerRadius: theme.RadiusSmall,
												Fill:         s.Transparent,
												HoverFill:    theme.ControlHover,
												PressedFill:  s.Palette.SurfacePressed,
												Border:       s.Transparent,
												BottomGlow:   0,
											}).
											Label("Clear Search History").
											OnClick(func() { st.ClearRecentSearches() }).
											Children(func() {
												ui.Text("Clear History").Style(s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(theme.AccentLink))
											})
									})
									ui.Row().Style(s.Wrap(true), s.Gap(8), s.Width(s.Fill)).Children(func() {
										ui.For(st.RecentSearches, func(q string) string { return q }, func(q string) {
											components.FilterChip(q, nil, func() { submitQuery(q) })
										})
									})
								})
							},
							func() {
								ui.Box().Style(s.Margin(0, theme.ContentInsetX)).Children(func() {
									components.EmptyState(
										icons.Search,
										"Search YouTube Music",
										"Find songs, albums, artists, and playlists to play immediately.",
										"",
										nil,
									)
								})
							},
						)
					},
				)

				// Results sections.
				ui.Show(
					func() bool { return !st.SearchLoading.Get() && len(st.SearchResults.Get()) > 0 },
					func() {
						ui.Column().Style(s.Gap(26), s.Width(s.Fill), theme.ContentFadeMotion).Children(func() {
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
									components.HorizontalShelf(st, sec)
								},
							)
						})
					},
				)

				ui.Show(st.SearchLoading.Get, func() {
					ui.Box().Style(s.Margin(0, theme.ContentInsetX)).Children(func() {
						components.LoadingView("Searching…")
					})
				})

				ui.Show(st.SearchLoadingMore.Get, func() {
					ui.Box().Style(s.Margin(0, theme.ContentInsetX)).Children(func() {
						components.LoadingView("Loading more results…")
					})
				})

				ui.Show(func() bool { return st.SearchHasMore.Get() && !st.SearchLoading.Get() && !st.SearchLoadingMore.Get() }, func() {
					ui.Row().Style(s.Justify(s.Center), s.Padding(8, 0), s.Margin(0, theme.ContentInsetX)).Children(func() {
						components.SecondaryButton("Load More Results", nil, func() { st.LoadMoreSearch() })
					})
				})
			})
		})
}
