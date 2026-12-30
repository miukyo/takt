package ytmusic

import (
	"context"
	"strings"

	"github.com/miukyo/innertubex"
	"github.com/miukyo/innertubex/models"
	"github.com/miukyo/innertubex/pages"

	"takt/internal/domain"
)

// SearchScope selects the YouTube Music search tab filter.
type SearchScope int

const (
	ScopeAll SearchScope = iota
	ScopeSongs
	ScopeAlbums
	ScopeArtists
	ScopePlaylists
	ScopeVideos
)

func (s SearchScope) filter() pages.SearchFilter {
	switch s {
	case ScopeSongs:
		return pages.SearchFilterSongs
	case ScopeAlbums:
		return pages.SearchFilterAlbums
	case ScopeArtists:
		return pages.SearchFilterArtists
	case ScopePlaylists:
		return pages.SearchFilterCommunityPlaylists
	case ScopeVideos:
		return pages.SearchFilterVideos
	default:
		return ""
	}
}

// SearchResult holds parsed sections and an optional continuation cursor.
type SearchResult struct {
	Sections     []domain.Section
	Continuation *pages.PageContinuation
}

// Search queries YouTube Music using the specified scope.
func (c *Client) Search(ctx context.Context, query string, scope SearchScope) (SearchResult, error) {
	q := strings.TrimSpace(query)
	if q == "" {
		return SearchResult{}, nil
	}
	page, err := doWithSessionRetry(ctx, c, func() (pages.SearchPage, error) {
		return pages.GetSearchPage(ctx, c.it, q, scope.filter())
	})
	if err != nil {
		return SearchResult{}, err
	}
	return SearchResult{
		Sections:     mapSections(page.Sections),
		Continuation: page.Continuation,
	}, nil
}

// MoreSearch loads the next page of search results for a continuation token.
func (c *Client) MoreSearch(ctx context.Context, cont pages.PageContinuation) ([]domain.ShelfItem, *pages.PageContinuation, error) {
	page, err := doWithSessionRetry(ctx, c, func() (pages.ItemsPage[pages.YTItem], error) {
		return pages.MoreSearchResults(ctx, c.it, cont)
	})
	if err != nil {
		return nil, nil, err
	}
	items := make([]domain.ShelfItem, 0, len(page.Items))
	for _, raw := range page.Items {
		if mapped, ok := mapYTItem(raw); ok {
			items = append(items, mapped)
		}
	}
	return items, page.Continuation, nil
}

// Suggestions fetches live autocomplete search queries from YouTube Music.
func (c *Client) Suggestions(ctx context.Context, input string) ([]string, error) {
	q := strings.TrimSpace(input)
	if q == "" {
		return nil, nil
	}
	obj, err := doWithSessionRetry(ctx, c, func() (map[string]any, error) {
		resp, err := c.it.GetSearchSuggestions(ctx, models.ClientWebRemix, q, c.IsAuthenticated())
		if err != nil {
			return nil, err
		}
		return innertubex.ReadJSONObjectLimited(resp, 512*1024)
	})
	if err != nil {
		return nil, err
	}
	return extractSuggestions(obj), nil
}

func extractSuggestions(root map[string]any) []string {
	var out []string
	seen := map[string]struct{}{}
	contents, _ := root["contents"].([]any)
	for _, secAny := range contents {
		sec, _ := secAny.(map[string]any)
		renderer, _ := sec["searchSuggestionsSectionRenderer"].(map[string]any)
		if renderer == nil {
			continue
		}
		items, _ := renderer["contents"].([]any)
		for _, itAny := range items {
			it, _ := itAny.(map[string]any)
			sr, _ := it["searchSuggestionRenderer"].(map[string]any)
			if sr == nil {
				sr, _ = it["historySuggestionRenderer"].(map[string]any)
			}
			if sr == nil {
				continue
			}
			var text string
			if sug, _ := sr["suggestion"].(map[string]any); sug != nil {
				if runs, _ := sug["runs"].([]any); len(runs) > 0 {
					var b strings.Builder
					for _, rAny := range runs {
						if r, _ := rAny.(map[string]any); r != nil {
							if s, ok := r["text"].(string); ok {
								b.WriteString(s)
							}
						}
					}
					text = strings.TrimSpace(b.String())
				} else if simple, ok := sug["simpleText"].(string); ok {
					text = strings.TrimSpace(simple)
				}
			}
			if text == "" {
				if nav, _ := sr["navigationEndpoint"].(map[string]any); nav != nil {
					if se, _ := nav["searchEndpoint"].(map[string]any); se != nil {
						if q, ok := se["query"].(string); ok {
							text = strings.TrimSpace(q)
						}
					}
				}
			}
			if text == "" {
				continue
			}
			key := strings.ToLower(text)
			if _, dup := seen[key]; dup {
				continue
			}
			seen[key] = struct{}{}
			out = append(out, text)
		}
	}
	return out
}
