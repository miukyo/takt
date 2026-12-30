package ytmusic

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/miukyo/innertubex"
	"github.com/miukyo/innertubex/models"
	"github.com/miukyo/innertubex/pages"

	"takt/internal/domain"
)

const (
	likedAlbumsBrowseID        = "FEmusic_liked_albums"
	libraryCorpusArtistsID     = "FEmusic_library_corpus_artists"
	libraryCorpusTrackArtistID = "FEmusic_library_corpus_track_artists"
	librarySongsBrowseID       = "FEmusic_liked_videos"
	libraryExtraPages          = 2
	maxLibraryQueueRespBytes   = 2 * 1024 * 1024
)

// NormalizeArtistID strips YouTube Music's MPLA library prefix from channel artist IDs
// so artist routes and Subscribe/Unsubscribe always use the canonical UC... ID.
func NormalizeArtistID(id string) string {
	trimmed := strings.TrimSpace(id)
	if strings.HasPrefix(trimmed, "MPLAUC") {
		return strings.TrimPrefix(trimmed, "MPLA")
	}
	return trimmed
}

func (c *Client) fetchLibrarySections(ctx context.Context, browseID string) ([]pages.Section, error) {
	page, err := doWithSessionRetry(ctx, c, func() (pages.BrowsePage, error) {
		return pages.GetBrowsePage(ctx, c.it, browseID, "", true)
	})
	if err != nil {
		return nil, err
	}
	all := make([]pages.Section, 0, len(page.Sections))
	all = append(all, page.Sections...)
	cont := page.Continuation
	for range libraryExtraPages {
		if cont == nil || ctx.Err() != nil {
			break
		}
		next, nextErr := pages.MoreSections(ctx, c.it, *cont, true)
		if nextErr != nil || len(next.Sections) == 0 {
			break
		}
		all = append(all, next.Sections...)
		cont = next.Continuation
	}
	return all, nil
}

// LibraryAlbums fetches albums saved in the signed-in user's YouTube Music library.
func (c *Client) LibraryAlbums(ctx context.Context) ([]domain.LibraryAlbum, error) {
	if !c.IsAuthenticated() {
		return nil, ErrNotAuthenticated
	}
	sections, err := c.fetchLibrarySections(ctx, likedAlbumsBrowseID)
	if err != nil {
		return nil, err
	}
	seen := make(map[string]struct{})
	var out []domain.LibraryAlbum
	for _, sec := range sections {
		for _, raw := range sec.Items {
			it, ok := raw.(pages.AlbumItem)
			if !ok {
				continue
			}
			id := strings.TrimSpace(it.ID)
			title := strings.TrimSpace(it.Title)
			if id == "" || title == "" {
				continue
			}
			if _, dup := seen[id]; dup {
				continue
			}
			seen[id] = struct{}{}
			artists := mapArtistRefs(it.Artists)
			sub := domain.JoinArtists(artists)
			if it.Year != nil && *it.Year > 0 {
				yr := formatInt(*it.Year)
				if sub != "" {
					sub += " · " + yr
				} else {
					sub = yr
				}
			}
			out = append(out, domain.LibraryAlbum{
				ID:         id,
				PlaylistID: domain.NormalizePlaylistID(it.PlaylistID),
				Title:      title,
				Subtitle:   sub,
				Thumbnail:  domain.HighResThumb(it.Thumbnail, 400),
				Artists:    artists,
				Explicit:   it.Explicit,
			})
		}
	}
	return out, nil
}

// LibraryArtists fetches subscribed and track-library artists from YouTube Music,
// normalizing MPLAUC... IDs to UC... and merging subscribed flags.
func (c *Client) LibraryArtists(ctx context.Context) ([]domain.LibraryArtist, error) {
	if !c.IsAuthenticated() {
		return nil, ErrNotAuthenticated
	}
	subSections, subErr := c.fetchLibrarySections(ctx, libraryCorpusArtistsID)
	trackSections, trackErr := c.fetchLibrarySections(ctx, libraryCorpusTrackArtistID)
	if subErr != nil && trackErr != nil {
		return nil, subErr
	}

	byID := make(map[string]int)
	var out []domain.LibraryArtist
	appendArtists := func(sections []pages.Section, subscribed bool) {
		for _, sec := range sections {
			for _, raw := range sec.Items {
				it, ok := raw.(pages.ArtistItem)
				if !ok {
					continue
				}
				id := NormalizeArtistID(it.ID)
				name := strings.TrimSpace(it.Title)
				if id == "" || name == "" {
					continue
				}
				if idx, exists := byID[id]; exists {
					if subscribed {
						out[idx].Subscribed = true
					}
					if out[idx].Thumbnail == "" && it.Thumbnail != "" {
						out[idx].Thumbnail = domain.HighResThumb(it.Thumbnail, 400)
					}
					if out[idx].Subtitle == "" && strings.TrimSpace(it.Subtitle) != "" {
						out[idx].Subtitle = strings.TrimSpace(it.Subtitle)
					}
					continue
				}
				byID[id] = len(out)
				out = append(out, domain.LibraryArtist{
					ID:         id,
					Name:       name,
					Subtitle:   strings.TrimSpace(it.Subtitle),
					Thumbnail:  domain.HighResThumb(it.Thumbnail, 400),
					Subscribed: subscribed,
				})
			}
		}
	}
	appendArtists(subSections, true)
	appendArtists(trackSections, false)
	return out, nil
}

// LibrarySongs fetches songs saved in the signed-in user's YouTube Music library (FEmusic_liked_videos).
func (c *Client) LibrarySongs(ctx context.Context) ([]domain.Track, error) {
	if !c.IsAuthenticated() {
		return nil, ErrNotAuthenticated
	}
	sections, err := c.fetchLibrarySections(ctx, librarySongsBrowseID)
	if err != nil {
		return nil, err
	}
	seen := make(map[string]struct{})
	var out []domain.Track
	for _, sec := range sections {
		for _, raw := range sec.Items {
			song, ok := raw.(pages.SongItem)
			if !ok {
				continue
			}
			tr := mapSong(song)
			if tr.ID == "" {
				continue
			}
			if _, dup := seen[tr.ID]; dup {
				continue
			}
			seen[tr.ID] = struct{}{}
			out = append(out, tr)
		}
	}
	return out, nil
}

// SubscribeArtist subscribes the signed-in user to channelID.
func (c *Client) SubscribeArtist(ctx context.Context, channelID string) error {
	if !c.IsAuthenticated() {
		return ErrNotAuthenticated
	}
	id := NormalizeArtistID(channelID)
	if id == "" {
		return errors.New("artist channel ID is required")
	}
	_, err := c.checkMutationResp(ctx, "subscribeArtist", func() (*http.Response, error) {
		return c.it.SubscribeChannel(ctx, models.ClientWebRemix, id, "")
	})
	return err
}

// UnsubscribeArtist unsubscribes the signed-in user from channelID.
func (c *Client) UnsubscribeArtist(ctx context.Context, channelID string) error {
	if !c.IsAuthenticated() {
		return ErrNotAuthenticated
	}
	id := NormalizeArtistID(channelID)
	if id == "" {
		return errors.New("artist channel ID is required")
	}
	_, err := c.checkMutationResp(ctx, "unsubscribeArtist", func() (*http.Response, error) {
		return c.it.UnsubscribeChannel(ctx, models.ClientWebRemix, id, "")
	})
	return err
}

// AddAlbumToLibrary saves an album to the signed-in user's library via its playlist ID (OLAK5uy_...).
func (c *Client) AddAlbumToLibrary(ctx context.Context, playlistID string) error {
	return c.LikePlaylist(ctx, playlistID)
}

// RemoveAlbumFromLibrary removes an album from the signed-in user's library via its playlist ID.
func (c *Client) RemoveAlbumFromLibrary(ctx context.Context, playlistID string) error {
	return c.UnlikePlaylist(ctx, playlistID)
}

// EditSongLibraryStatus invokes YouTube Music's feedback endpoint with a song's add/remove library token.
func (c *Client) EditSongLibraryStatus(ctx context.Context, token string) error {
	if !c.IsAuthenticated() {
		return ErrNotAuthenticated
	}
	tok := strings.TrimSpace(token)
	if tok == "" {
		return errors.New("library feedback token is required")
	}
	_, err := c.checkMutationResp(ctx, "editSongLibraryStatus", func() (*http.Response, error) {
		return c.it.Feedback(ctx, models.ClientWebRemix, []string{tok})
	})
	return err
}

// ResolveSongLibraryTokens fetches the add-to-library and remove-from-library feedback tokens for videoID
// via authenticated Next, falling back to GetQueue when Next omits toggle menu tokens.
func (c *Client) ResolveSongLibraryTokens(ctx context.Context, videoID string) (addToken, removeToken string, err error) {
	if !c.IsAuthenticated() {
		return "", "", ErrNotAuthenticated
	}
	vID := strings.TrimSpace(videoID)
	if vID == "" {
		return "", "", errors.New("video ID is required")
	}
	if resp, nErr := doWithSessionRetry(ctx, c, func() (*http.Response, error) {
		return c.it.Next(ctx, models.ClientWebRemix, vID, "", "", nil, "", "", "")
	}); nErr == nil && resp != nil {
		if body, rErr := innertubex.ReadTextLimited(resp, maxLibraryQueueRespBytes); rErr == nil && resp.StatusCode >= 200 && resp.StatusCode < 300 {
			addToken, removeToken = parseLibraryTokensJSON([]byte(body), vID)
			if addToken != "" || removeToken != "" {
				return addToken, removeToken, nil
			}
		}
	}
	if resp, qErr := doWithSessionRetry(ctx, c, func() (*http.Response, error) {
		return c.it.GetQueue(ctx, models.ClientWebRemix, []string{vID}, "")
	}); qErr == nil && resp != nil {
		if body, rErr := innertubex.ReadTextLimited(resp, maxLibraryQueueRespBytes); rErr == nil && resp.StatusCode >= 200 && resp.StatusCode < 300 {
			addToken, removeToken = parseLibraryTokensJSON([]byte(body), vID)
			if addToken != "" || removeToken != "" {
				return addToken, removeToken, nil
			}
		}
	}
	return "", "", errors.New("library tokens not found for track")
}

func parseLibraryTokensJSON(raw []byte, targetVideoID string) (addToken, removeToken string) {
	var root any
	if json.Unmarshal(raw, &root) != nil {
		return "", ""
	}
	// First pass: look inside playlistPanelVideoRenderer matching targetVideoID.
	if targetVideoID != "" {
		addToken, removeToken = findLibraryTokens(root, targetVideoID, true)
		if addToken != "" || removeToken != "" {
			return addToken, removeToken
		}
	}
	return findLibraryTokens(root, "", false)
}

func findLibraryTokens(node any, targetVideoID string, matchVideo bool) (string, string) {
	switch v := node.(type) {
	case map[string]any:
		if matchVideo {
			if pvr, ok := v["playlistPanelVideoRenderer"].(map[string]any); ok {
				if id, _ := pvr["videoId"].(string); id == targetVideoID {
					if a, r := findLibraryTokens(pvr, "", false); a != "" || r != "" {
						return a, r
					}
				}
				return "", ""
			}
		} else if tr, ok := v["toggleMenuServiceItemRenderer"].(map[string]any); ok {
			if a, r := extractToggleLibraryTokens(tr); a != "" || r != "" {
				return a, r
			}
		}
		for _, child := range v {
			if a, r := findLibraryTokens(child, targetVideoID, matchVideo); a != "" || r != "" {
				return a, r
			}
		}
	case []any:
		for _, elem := range v {
			if a, r := findLibraryTokens(elem, targetVideoID, matchVideo); a != "" || r != "" {
				return a, r
			}
		}
	}
	return "", ""
}

func extractToggleLibraryTokens(tr map[string]any) (addToken, removeToken string) {
	defIcon := iconTypeOf(tr, "defaultIcon")
	togIcon := iconTypeOf(tr, "toggledIcon")
	defTok := feedbackTokenOf(tr, "defaultServiceEndpoint")
	togTok := feedbackTokenOf(tr, "toggledServiceEndpoint")

	switch defIcon {
	case "LIBRARY_ADD":
		addToken = defTok
		removeToken = togTok
	case "LIBRARY_SAVED", "LIBRARY_REMOVE":
		removeToken = defTok
		addToken = togTok
	default:
		if togIcon == "LIBRARY_SAVED" || togIcon == "LIBRARY_REMOVE" {
			addToken = defTok
			removeToken = togTok
		} else if togIcon == "LIBRARY_ADD" {
			removeToken = defTok
			addToken = togTok
		}
	}
	return addToken, removeToken
}

func iconTypeOf(m map[string]any, key string) string {
	sub, ok := m[key].(map[string]any)
	if !ok {
		return ""
	}
	s, _ := sub["iconType"].(string)
	return s
}

func feedbackTokenOf(m map[string]any, key string) string {
	sub, ok := m[key].(map[string]any)
	if !ok {
		return ""
	}
	fe, ok := sub["feedbackEndpoint"].(map[string]any)
	if !ok {
		return ""
	}
	tok, _ := fe["feedbackToken"].(string)
	return strings.TrimSpace(tok)
}
