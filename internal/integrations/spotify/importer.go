package spotify

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

const (
	defaultEmbedBase      = "https://open.spotify.com"
	defaultAPIPartnerBase = "https://api-partner.spotify.com"
	publicPlaylistHash    = "19ff1327c29e99c208c86d7a9d8f1929cfdf3d3202a0ff4253c821f1901aa94d"
	maxSpotifyBodyBytes   = 8 << 20
)

var (
	spotifyPlaylistURLRe = regexp.MustCompile(`(?i)(?:open\.spotify\.com/(?:intl-[a-z-]+/)?playlist/|spotify:playlist:)([A-Za-z0-9]+)`)
	nextDataScriptRe     = regexp.MustCompile(`(?s)<script[^>]*id="__NEXT_DATA__"[^>]*>(.*?)</script>`)
)

// TrackItem represents a track imported from Spotify before matching on YouTube Music.
type TrackItem struct {
	ID          string   `json:"id"`
	Title       string   `json:"title"`
	Artists     []string `json:"artists"`
	Album       string   `json:"album,omitempty"`
	DurationMs  int      `json:"durationMs,omitempty"`
	Thumbnail   string   `json:"thumbnail,omitempty"`
}

// PrimaryArtist returns the first artist name or empty string.
func (t TrackItem) PrimaryArtist() string {
	for _, a := range t.Artists {
		if s := strings.TrimSpace(a); s != "" {
			return s
		}
	}
	return ""
}

// ArtistsLine joins all artist names for display.
func (t TrackItem) ArtistsLine() string {
	return strings.Join(t.Artists, ", ")
}

// PlaylistSummary represents a playlist in the user's Spotify library.
type PlaylistSummary struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Owner      string `json:"owner,omitempty"`
	Thumbnail  string `json:"thumbnail,omitempty"`
	TrackCount int    `json:"trackCount,omitempty"`
	IsLiked    bool   `json:"isLiked,omitempty"`
}

// PlaylistDetail holds full playlist metadata and tracks.
type PlaylistDetail struct {
	ID        string      `json:"id"`
	Name      string      `json:"name"`
	Owner     string      `json:"owner,omitempty"`
	Thumbnail string      `json:"thumbnail,omitempty"`
	Total     int         `json:"total,omitempty"`
	Tracks    []TrackItem `json:"tracks"`
}

// LibraryData holds the authenticated user's Spotify playlists (including Liked Songs).
type LibraryData struct {
	DisplayName string            `json:"displayName,omitempty"`
	Playlists   []PlaylistSummary `json:"playlists"`
}

// TokenInfo holds an extracted Spotify Web Player access token.
type TokenInfo struct {
	AccessToken string `json:"accessToken"`
	ExpiresAtMs int64  `json:"accessTokenExpirationTimestampMs"`
	ClientID    string `json:"clientId"`
	IsAnonymous bool   `json:"isAnonymous"`
}

// Valid reports whether the token is non-empty and not expired.
func (t TokenInfo) Valid(now time.Time) bool {
	if strings.TrimSpace(t.AccessToken) == "" {
		return false
	}
	if t.ExpiresAtMs > 0 && now.UnixMilli() >= t.ExpiresAtMs-30_000 {
		return false
	}
	return true
}

// ParseSpotifyPlaylistURL extracts a Spotify playlist ID from share URLs or URIs.
func ParseSpotifyPlaylistURL(raw string) (string, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", false
	}
	m := spotifyPlaylistURLRe.FindStringSubmatch(s)
	if len(m) != 2 || m[1] == "" {
		return "", false
	}
	return m[1], true
}

// IsSpotifyURL reports whether raw looks like a Spotify link or URI.
func IsSpotifyURL(raw string) bool {
	low := strings.ToLower(strings.TrimSpace(raw))
	return strings.Contains(low, "open.spotify.com/") || strings.HasPrefix(low, "spotify:")
}

// FetchPublicPlaylist reads a public Spotify playlist from its embed page (__NEXT_DATA__)
// and optionally paginates remaining items via Pathfinder v1/query when token is provided.
func (c *Client) FetchPublicPlaylist(ctx context.Context, rawURLOrID string, accessToken, clientToken string) (*PlaylistDetail, error) {
	id, ok := ParseSpotifyPlaylistURL(rawURLOrID)
	if !ok {
		trimmed := strings.TrimSpace(rawURLOrID)
		if trimmed != "" && !strings.ContainsAny(trimmed, "/:?& ") {
			id = trimmed
		} else {
			return nil, errors.New("spotify: invalid playlist URL")
		}
	}

	embedURL := c.embedBase() + "/embed/playlist/" + url.PathEscape(id)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, embedURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) Takt/1.0")
	resp, err := c.httpClient().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("spotify: embed HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxSpotifyBodyBytes))
	if err != nil {
		return nil, err
	}

	detail, err := parseEmbedNextData(id, string(body))
	if err != nil {
		return nil, err
	}

	if accessToken != "" && detail.Total > len(detail.Tracks) {
		if paged, pErr := c.paginatePublicPlaylist(ctx, id, accessToken, clientToken, len(detail.Tracks), detail.Total); pErr == nil {
			detail.Tracks = append(detail.Tracks, paged...)
		}
	}
	return detail, nil
}

func parseEmbedNextData(playlistID, htmlBody string) (*PlaylistDetail, error) {
	m := nextDataScriptRe.FindStringSubmatch(htmlBody)
	if len(m) != 2 {
		return nil, errors.New("spotify: embed page missing __NEXT_DATA__")
	}
	var root struct {
		Props struct {
			PageProps struct {
				State struct {
					Data struct {
						Entity struct {
							Name       string `json:"name"`
							Title      string `json:"title"`
							Subtitle   string `json:"subtitle"`
							CoverArt   struct {
								Sources []struct {
									URL string `json:"url"`
								} `json:"sources"`
							} `json:"coverArt"`
							TrackList []struct {
								URI      string `json:"uri"`
								Title    string `json:"title"`
								Subtitle string `json:"subtitle"`
								Duration int    `json:"duration"`
							} `json:"trackList"`
						} `json:"entity"`
					} `json:"data"`
				} `json:"state"`
			} `json:"pageProps"`
		} `json:"props"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(m[1])), &root); err != nil {
		return nil, fmt.Errorf("spotify: decode embed data: %w", err)
	}
	ent := root.Props.PageProps.State.Data.Entity
	name := strings.TrimSpace(ent.Name)
	if name == "" {
		name = strings.TrimSpace(ent.Title)
	}
	if name == "" {
		name = "Spotify Playlist"
	}
	thumb := ""
	if len(ent.CoverArt.Sources) > 0 {
		thumb = ent.CoverArt.Sources[0].URL
	}
	tracks := make([]TrackItem, 0, len(ent.TrackList))
	for _, tr := range ent.TrackList {
		title := strings.TrimSpace(tr.Title)
		if title == "" {
			continue
		}
		var artists []string
		for _, part := range strings.Split(tr.Subtitle, ",") {
			if a := strings.TrimSpace(part); a != "" {
				artists = append(artists, a)
			}
		}
		tid := strings.TrimPrefix(tr.URI, "spotify:track:")
		tracks = append(tracks, TrackItem{
			ID:         tid,
			Title:      title,
			Artists:    artists,
			DurationMs: tr.Duration,
			Thumbnail:  thumb,
		})
	}
	return &PlaylistDetail{
		ID:        playlistID,
		Name:      name,
		Owner:     strings.TrimSpace(ent.Subtitle),
		Thumbnail: thumb,
		Total:     len(tracks),
		Tracks:    tracks,
	}, nil
}

func (c *Client) paginatePublicPlaylist(ctx context.Context, id, accessToken, clientToken string, offset, total int) ([]TrackItem, error) {
	var out []TrackItem
	for off := offset; off < total; off += 100 {
		vars := map[string]any{
			"uri":                       "spotify:playlist:" + id,
			"offset":                    off,
			"limit":                     100,
			"enableWatchFeedEntrypoint": false,
		}
		body, err := c.pathfinderQuery(ctx, "/pathfinder/v1/query", "fetchPlaylist", publicPlaylistHash, vars, accessToken, clientToken)
		if err != nil {
			return out, err
		}
		items, pageTotal, _ := parsePathfinderPlaylist(body)
		if pageTotal > total {
			total = pageTotal
		}
		if len(items) == 0 {
			break
		}
		out = append(out, items...)
	}
	return out, nil
}
