package ytmusic

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/miukyo/innertubex"
	"github.com/miukyo/innertubex/models"
	"github.com/miukyo/innertubex/models/response"
	"github.com/miukyo/innertubex/pages"

	"takt/internal/domain"
)

const (
	likedPlaylistsBrowseID = "FEmusic_liked_playlists"
	maxPlaylistRespBytes   = 256 * 1024
	playlistListExtraPages = 2
)

// UserPlaylists fetches the signed-in user's YouTube Music playlists from FEmusic_liked_playlists.
func (c *Client) UserPlaylists(ctx context.Context, accountName string) ([]domain.PlaylistSummary, error) {
	if !c.IsAuthenticated() {
		return nil, ErrNotAuthenticated
	}
	page, err := doWithSessionRetry(ctx, c, func() (pages.BrowsePage, error) {
		return pages.GetBrowsePage(ctx, c.it, likedPlaylistsBrowseID, "", true)
	})
	if err != nil {
		return nil, err
	}
	allSections := make([]pages.Section, 0, len(page.Sections))
	allSections = append(allSections, page.Sections...)
	cont := page.Continuation
	for range playlistListExtraPages {
		if cont == nil || ctx.Err() != nil {
			break
		}
		next, nextErr := pages.MoreSections(ctx, c.it, *cont, true)
		if nextErr != nil || len(next.Sections) == 0 {
			break
		}
		allSections = append(allSections, next.Sections...)
		cont = next.Continuation
	}

	acctNorm := strings.TrimSpace(accountName)
	seen := make(map[string]struct{})
	var out []domain.PlaylistSummary
	for _, sec := range allSections {
		for _, raw := range sec.Items {
			it, ok := raw.(pages.PlaylistItem)
			if !ok {
				continue
			}
			plID := domain.NormalizePlaylistID(it.PlaylistID())
			if plID == "" {
				plID = domain.NormalizePlaylistID(it.ID)
			}
			title := strings.TrimSpace(it.Title)
			if plID == "" || title == "" {
				continue
			}
			if _, dup := seen[plID]; dup {
				continue
			}
			seen[plID] = struct{}{}

			author := ""
			if it.Author != nil {
				author = strings.TrimSpace(it.Author.Name)
			}
			sub := strings.TrimSpace(it.Subtitle)
			if sub == "" && author != "" {
				sub = author
			}
			isSys := domain.IsSystemPlaylistID(plID)
			editable := !isSys && (author == "" || (acctNorm != "" && strings.EqualFold(author, acctNorm)))
			out = append(out, domain.PlaylistSummary{
				ID:         it.ID,
				PlaylistID: plID,
				Title:      title,
				Subtitle:   sub,
				Author:     author,
				Thumbnail:  domain.HighResThumb(it.Thumbnail, 240),
				Editable:   editable,
				IsSystem:   isSys,
			})
		}
	}
	return out, nil
}

// CreatePlaylist creates a new private YouTube Music playlist and returns its normalized playlist ID.
func (c *Client) CreatePlaylist(ctx context.Context, title string) (string, error) {
	if !c.IsAuthenticated() {
		return "", ErrNotAuthenticated
	}
	trimmed := strings.TrimSpace(title)
	if trimmed == "" {
		return "", errors.New("playlist title is required")
	}
	raw, err := c.checkMutationResp(ctx, "createPlaylist", func() (*http.Response, error) {
		return c.it.CreatePlaylist(ctx, models.ClientWebRemix, trimmed)
	})
	if err != nil {
		return "", err
	}
	var parsed response.CreatePlaylistResponse
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
		return "", fmt.Errorf("createPlaylist: decode response: %w", err)
	}
	plID := domain.NormalizePlaylistID(parsed.PlaylistID)
	if plID == "" {
		return "", errors.New("createPlaylist: missing playlist ID in response")
	}
	return plID, nil
}

// AddSongsToPlaylist appends one or more video IDs to playlistID.
func (c *Client) AddSongsToPlaylist(ctx context.Context, playlistID string, videoIDs ...string) error {
	if !c.IsAuthenticated() {
		return ErrNotAuthenticated
	}
	plID := domain.NormalizePlaylistID(playlistID)
	if plID == "" {
		return errors.New("playlist ID is required")
	}
	clean := make([]string, 0, len(videoIDs))
	for _, id := range videoIDs {
		if v := strings.TrimSpace(id); v != "" {
			clean = append(clean, v)
		}
	}
	if len(clean) == 0 {
		return errors.New("at least one video ID is required")
	}
	_, err := c.checkMutationResp(ctx, "addSongsToPlaylist", func() (*http.Response, error) {
		return c.it.AddToPlaylist(ctx, models.ClientWebRemix, plID, clean...)
	})
	return err
}

// AddPlaylistToPlaylist copies all songs from sourcePlaylistID into destPlaylistID.
func (c *Client) AddPlaylistToPlaylist(ctx context.Context, destPlaylistID, sourcePlaylistID string) error {
	if !c.IsAuthenticated() {
		return ErrNotAuthenticated
	}
	destID := domain.NormalizePlaylistID(destPlaylistID)
	srcID := domain.NormalizePlaylistID(sourcePlaylistID)
	if destID == "" || srcID == "" {
		return errors.New("destination and source playlist IDs are required")
	}
	_, err := c.checkMutationResp(ctx, "addPlaylistToPlaylist", func() (*http.Response, error) {
		return c.it.AddPlaylistToPlaylist(ctx, models.ClientWebRemix, destID, srcID)
	})
	return err
}

// RenamePlaylist changes the title of a user-owned playlist.
func (c *Client) RenamePlaylist(ctx context.Context, playlistID, title string) error {
	if !c.IsAuthenticated() {
		return ErrNotAuthenticated
	}
	plID := domain.NormalizePlaylistID(playlistID)
	trimmed := strings.TrimSpace(title)
	if plID == "" || trimmed == "" {
		return errors.New("playlist ID and title are required")
	}
	_, err := c.checkMutationResp(ctx, "renamePlaylist", func() (*http.Response, error) {
		return c.it.RenamePlaylist(ctx, models.ClientWebRemix, plID, trimmed)
	})
	return err
}

// SetPlaylistDescription updates the description of a user-owned playlist.
func (c *Client) SetPlaylistDescription(ctx context.Context, playlistID, description string) error {
	if !c.IsAuthenticated() {
		return ErrNotAuthenticated
	}
	plID := domain.NormalizePlaylistID(playlistID)
	if plID == "" {
		return errors.New("playlist ID is required")
	}
	_, err := c.checkMutationResp(ctx, "setPlaylistDescription", func() (*http.Response, error) {
		return c.it.SetPlaylistDescription(ctx, models.ClientWebRemix, plID, strings.TrimSpace(description))
	})
	return err
}

// RemoveSongFromPlaylist removes a single entry identified by setVideoID and videoID.
func (c *Client) RemoveSongFromPlaylist(ctx context.Context, playlistID, setVideoID, videoID string) error {
	if !c.IsAuthenticated() {
		return ErrNotAuthenticated
	}
	plID := domain.NormalizePlaylistID(playlistID)
	svID := strings.TrimSpace(setVideoID)
	vID := strings.TrimSpace(videoID)
	if plID == "" || svID == "" || vID == "" {
		return errors.New("playlist ID, setVideoId, and video ID are required")
	}
	_, err := c.checkMutationResp(ctx, "removeSongFromPlaylist", func() (*http.Response, error) {
		return c.it.RemovePlaylistSong(ctx, models.ClientWebRemix, plID, svID, vID)
	})
	return err
}

// MovePlaylistSong repositions setVideoID before successorSetVideoID (or to the end when nil).
func (c *Client) MovePlaylistSong(ctx context.Context, playlistID, setVideoID string, successorSetVideoID *string) error {
	if !c.IsAuthenticated() {
		return ErrNotAuthenticated
	}
	plID := domain.NormalizePlaylistID(playlistID)
	svID := strings.TrimSpace(setVideoID)
	if plID == "" || svID == "" {
		return errors.New("playlist ID and setVideoId are required")
	}
	_, err := c.checkMutationResp(ctx, "movePlaylistSong", func() (*http.Response, error) {
		return c.it.MovePlaylistSong(ctx, models.ClientWebRemix, plID, svID, successorSetVideoID)
	})
	return err
}

// DeletePlaylist permanently deletes a user-owned playlist.
func (c *Client) DeletePlaylist(ctx context.Context, playlistID string) error {
	if !c.IsAuthenticated() {
		return ErrNotAuthenticated
	}
	plID := domain.NormalizePlaylistID(playlistID)
	if plID == "" || domain.IsSystemPlaylistID(plID) {
		return errors.New("cannot delete system or empty playlist")
	}
	_, err := c.checkMutationResp(ctx, "deletePlaylist", func() (*http.Response, error) {
		return c.it.DeletePlaylist(ctx, models.ClientWebRemix, plID)
	})
	return err
}

// LikePlaylist adds another user's playlist to the signed-in user's YouTube Music library.
func (c *Client) LikePlaylist(ctx context.Context, playlistID string) error {
	if !c.IsAuthenticated() {
		return ErrNotAuthenticated
	}
	plID := domain.NormalizePlaylistID(playlistID)
	if plID == "" {
		return errors.New("playlist ID is required")
	}
	_, err := c.checkMutationResp(ctx, "likePlaylist", func() (*http.Response, error) {
		return c.it.LikePlaylist(ctx, models.ClientWebRemix, plID)
	})
	return err
}

// UnlikePlaylist removes another user's playlist from the signed-in user's YouTube Music library.
func (c *Client) UnlikePlaylist(ctx context.Context, playlistID string) error {
	if !c.IsAuthenticated() {
		return ErrNotAuthenticated
	}
	plID := domain.NormalizePlaylistID(playlistID)
	if plID == "" {
		return errors.New("playlist ID is required")
	}
	_, err := c.checkMutationResp(ctx, "unlikePlaylist", func() (*http.Response, error) {
		return c.it.UnlikePlaylist(ctx, models.ClientWebRemix, plID)
	})
	return err
}

// LikedMusic fetches tracks from the signed-in user's Liked Music playlist (VLLM).
func (c *Client) LikedMusic(ctx context.Context) ([]domain.Track, error) {
	if !c.IsAuthenticated() {
		return nil, ErrNotAuthenticated
	}
	pl, err := c.Playlist(ctx, "VLLM")
	if err != nil || pl == nil {
		return nil, err
	}
	return pl.Tracks, nil
}

// LikeVideo adds videoID to the signed-in user's YouTube Music Liked Music playlist.
func (c *Client) LikeVideo(ctx context.Context, videoID string) error {
	if !c.IsAuthenticated() {
		return ErrNotAuthenticated
	}
	vID := strings.TrimSpace(videoID)
	if vID == "" {
		return errors.New("video ID is required")
	}
	_, err := c.checkMutationResp(ctx, "likeVideo", func() (*http.Response, error) {
		return c.it.LikeVideo(ctx, models.ClientWebRemix, vID)
	})
	return err
}

// UnlikeVideo removes videoID from the signed-in user's YouTube Music Liked Music playlist.
func (c *Client) UnlikeVideo(ctx context.Context, videoID string) error {
	if !c.IsAuthenticated() {
		return ErrNotAuthenticated
	}
	vID := strings.TrimSpace(videoID)
	if vID == "" {
		return errors.New("video ID is required")
	}
	_, err := c.checkMutationResp(ctx, "unlikeVideo", func() (*http.Response, error) {
		return c.it.UnlikeVideo(ctx, models.ClientWebRemix, vID)
	})
	return err
}

func (c *Client) checkMutationResp(ctx context.Context, op string, call func() (*http.Response, error)) (string, error) {
	return doWithSessionRetry(ctx, c, func() (string, error) {
		resp, err := call()
		if err != nil {
			return "", fmt.Errorf("%s: %w", op, err)
		}
		if resp == nil {
			return "", fmt.Errorf("%s: empty response", op)
		}
		body, readErr := innertubex.ReadTextLimited(resp, maxPlaylistRespBytes)
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return "", &innertubex.HTTPStatusError{Operation: op, StatusCode: resp.StatusCode}
		}
		if readErr != nil {
			return "", fmt.Errorf("%s: read response: %w", op, readErr)
		}
		if strings.TrimSpace(body) != "" {
			var envelope struct {
				Error *struct {
					Code    int    `json:"code"`
					Message string `json:"message"`
				} `json:"error"`
			}
			if json.Unmarshal([]byte(body), &envelope) == nil && envelope.Error != nil {
				msg := strings.TrimSpace(envelope.Error.Message)
				if msg == "" {
					msg = fmt.Sprintf("error code %d", envelope.Error.Code)
				}
				return "", fmt.Errorf("%s: %s", op, msg)
			}
		}
		return body, nil
	})
}
