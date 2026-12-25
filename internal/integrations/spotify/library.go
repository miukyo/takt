package spotify

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"
)

const (
	// DefaultLikedSongsCover is the official Spotify Liked Songs cover image URL.
	DefaultLikedSongsCover  = "https://misc.scdn.co/liked-songs/liked-songs-640.png"
	defaultClientTokenBase  = "https://clienttoken.spotify.com"
	libraryV3Hash           = "973e511ca44261fda7eebac8b653155e7caee3675abb4fb110cc1b8c78b091c3"
	authedFetchPlaylistHash = "346811f856fb0b7e4f6c59f8ebea78dd081c6e2fb01b77c954b26259d5fc6763"
	fetchLibraryTracksHash  = "087278b20b743578a6262c2b0b4bcd20d879c503cc359a2285baf083ef944240"
	spotifyWebUserAgent     = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/122.0.0.0 Safari/537.36"
	fallbackClientVersion   = "1.2.50.0"
)

var (
	appServerConfigRe = regexp.MustCompile(`<script id="appServerConfig" type="text/plain">([^<]+)</script>`)
	spTCookieRe       = regexp.MustCompile(`(?:^|;\s*)sp_t=([^;]+)`)
)

type webPlayerSession struct {
	clientVersion string
	deviceID      string
}

// Client interacts with Spotify's embed endpoint, clienttoken endpoint, and Pathfinder GraphQL API.
type Client struct {
	HTTPClient      *http.Client
	EmbedBase       string
	APIPartnerBase  string
	ClientTokenBase string
}

func (c *Client) httpClient() *http.Client {
	if c != nil && c.HTTPClient != nil {
		return c.HTTPClient
	}
	return &http.Client{Timeout: 12 * time.Second}
}

func (c *Client) embedBase() string {
	if c != nil && strings.TrimSpace(c.EmbedBase) != "" {
		return strings.TrimRight(strings.TrimSpace(c.EmbedBase), "/")
	}
	return defaultEmbedBase
}

func (c *Client) apiPartnerBase() string {
	if c != nil && strings.TrimSpace(c.APIPartnerBase) != "" {
		return strings.TrimRight(strings.TrimSpace(c.APIPartnerBase), "/")
	}
	return defaultAPIPartnerBase
}

func (c *Client) clientTokenBase() string {
	if c != nil && strings.TrimSpace(c.ClientTokenBase) != "" {
		return strings.TrimRight(strings.TrimSpace(c.ClientTokenBase), "/")
	}
	return defaultClientTokenBase
}

// MintClientToken obtains a Spotify client-token required by Pathfinder v2/query.
// IMPORTANT: Spotify rejects Content-Type values containing "; charset=utf-8" with HTTP 400.
func (c *Client) MintClientToken(ctx context.Context, clientID string) (string, error) {
	cid := strings.TrimSpace(clientID)
	if cid == "" {
		return "", errors.New("spotify: missing client ID")
	}
	session, err := c.fetchWebPlayerSession(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		session = webPlayerSession{}
	}
	clientVersion := session.clientVersion
	if clientVersion == "" {
		clientVersion = fallbackClientVersion
	}
	deviceID := session.deviceID
	if deviceID == "" {
		deviceID = randomDeviceID()
	}
	payload := map[string]any{
		"client_data": map[string]any{
			"client_version": clientVersion,
			"client_id":      cid,
			"js_sdk_data": map[string]any{
				"device_brand": "unknown",
				"device_model": "unknown",
				"os":           "windows",
				"os_version":   "NT 10.0",
				"device_id":    deviceID,
				"device_type":  "computer",
			},
		},
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.clientTokenBase()+"/v1/clienttoken", bytes.NewReader(raw))
	if err != nil {
		return "", err
	}
	// Bare Content-Type required by clienttoken.spotify.com.
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", spotifyWebUserAgent)
	resp, err := c.httpClient().Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 256<<10))
	if err != nil {
		return "", err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("spotify: clienttoken HTTP %d", resp.StatusCode)
	}
	var out struct {
		ResponseType string `json:"response_type"`
		GrantedToken struct {
			Token string `json:"token"`
		} `json:"granted_token"`
	}
	if err := json.Unmarshal(body, &out); err != nil || strings.TrimSpace(out.GrantedToken.Token) == "" {
		return "", errors.New("spotify: missing granted_token in clienttoken response")
	}
	if out.ResponseType != "RESPONSE_GRANTED_TOKEN_RESPONSE" {
		return "", fmt.Errorf("spotify: clienttoken rejected (%s)", out.ResponseType)
	}
	return strings.TrimSpace(out.GrantedToken.Token), nil
}

func (c *Client) fetchWebPlayerSession(ctx context.Context) (webPlayerSession, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.embedBase()+"/", nil)
	if err != nil {
		return webPlayerSession{}, err
	}
	req.Header.Set("Accept", "text/html,application/xhtml+xml")
	req.Header.Set("User-Agent", spotifyWebUserAgent)
	resp, err := c.httpClient().Do(req)
	if err != nil {
		return webPlayerSession{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return webPlayerSession{}, fmt.Errorf("spotify: web player HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxSpotifyBodyBytes))
	if err != nil {
		return webPlayerSession{}, err
	}
	var session webPlayerSession
	for _, header := range resp.Header.Values("Set-Cookie") {
		if m := spTCookieRe.FindStringSubmatch(header); len(m) == 2 {
			session.deviceID = strings.TrimSpace(m[1])
			break
		}
	}
	m := appServerConfigRe.FindSubmatch(body)
	if len(m) != 2 {
		return session, errors.New("spotify: web player page missing appServerConfig")
	}
	decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(m[1])))
	if err != nil {
		return session, fmt.Errorf("spotify: decode appServerConfig: %w", err)
	}
	var config struct {
		ClientVersion string `json:"clientVersion"`
	}
	if err := json.Unmarshal(decoded, &config); err != nil {
		return session, fmt.Errorf("spotify: decode appServerConfig JSON: %w", err)
	}
	session.clientVersion = strings.TrimSpace(config.ClientVersion)
	if session.clientVersion == "" {
		return session, errors.New("spotify: appServerConfig missing clientVersion")
	}
	return session, nil
}

func randomDeviceID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "takt-desktop"
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x",
		b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

func (c *Client) pathfinderQuery(ctx context.Context, path, opName, sha256Hash string, variables map[string]any, accessToken, clientToken string) ([]byte, error) {
	bodyPayload, err := json.Marshal(map[string]any{
		"variables":     variables,
		"operationName": opName,
		"extensions": map[string]any{
			"persistedQuery": map[string]any{
				"version":    1,
				"sha256Hash": sha256Hash,
			},
		},
	})
	if err != nil {
		return nil, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.apiPartnerBase()+path, bytes.NewReader(bodyPayload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(accessToken))
	if strings.TrimSpace(clientToken) != "" {
		req.Header.Set("Client-Token", strings.TrimSpace(clientToken))
	}
	req.Header.Set("App-Platform", "WebPlayer")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Origin", "https://open.spotify.com")
	req.Header.Set("Referer", "https://open.spotify.com/")
	req.Header.Set("User-Agent", spotifyWebUserAgent)

	resp, err := c.httpClient().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxSpotifyBodyBytes))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("spotify: %s HTTP %d", opName, resp.StatusCode)
	}
	return body, nil
}

// FetchLibrary loads the authenticated user's Spotify playlists plus Liked Songs.
func (c *Client) FetchLibrary(ctx context.Context, accessToken, clientToken string) (LibraryData, error) {
	vars := map[string]any{
		"filters":                      []string{"Playlists"},
		"order":                        nil,
		"textFilter":                   "",
		"features":                     []string{"LIKED_SONGS", "YOUR_EPISODES"},
		"limit":                        100,
		"offset":                       0,
		"flatten":                      false,
		"expandedFolders":              []string{},
		"folderUri":                    nil,
		"includeFoldersWhenFlattening": true,
	}
	body, err := c.pathfinderQuery(ctx, "/pathfinder/v2/query", "libraryV3", libraryV3Hash, vars, accessToken, clientToken)
	if err != nil {
		return LibraryData{}, err
	}
	var root struct {
		Data struct {
			Me struct {
				Profile struct {
					Name string `json:"name"`
				} `json:"profile"`
				LibraryV3 struct {
					Items []struct {
						Item struct {
							URI  string `json:"_uri"`
							Data struct {
								Typename string `json:"__typename"`
								URI      string `json:"uri"`
								Name     string `json:"name"`
								OwnerV2  struct {
									Data struct {
										Name string `json:"name"`
									} `json:"data"`
								} `json:"ownerV2"`
								Images struct {
									Items []struct {
										Sources []struct {
											URL string `json:"url"`
										} `json:"sources"`
									} `json:"items"`
								} `json:"images"`
								Count int `json:"count"`
							} `json:"data"`
						} `json:"item"`
					} `json:"items"`
				} `json:"libraryV3"`
			} `json:"me"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &root); err != nil {
		return LibraryData{}, fmt.Errorf("spotify: decode libraryV3: %w", err)
	}
	out := LibraryData{
		DisplayName: strings.TrimSpace(root.Data.Me.Profile.Name),
	}
	for _, entry := range root.Data.Me.LibraryV3.Items {
		d := entry.Item.Data
		if d.Typename == "PseudoPlaylist" || strings.Contains(strings.ToLower(d.Name), "liked songs") && d.URI == "" {
			out.Playlists = append(out.Playlists, PlaylistSummary{
				ID:         "__liked__",
				Name:       "Liked Songs",
				Owner:      out.DisplayName,
				Thumbnail:  DefaultLikedSongsCover,
				TrackCount: d.Count,
				IsLiked:    true,
			})
			continue
		}
		id := strings.TrimPrefix(d.URI, "spotify:playlist:")
		if id == "" || !strings.HasPrefix(d.URI, "spotify:playlist:") {
			continue
		}
		thumb := ""
		if len(d.Images.Items) > 0 && len(d.Images.Items[0].Sources) > 0 {
			thumb = d.Images.Items[0].Sources[0].URL
		}
		out.Playlists = append(out.Playlists, PlaylistSummary{
			ID:        id,
			Name:      strings.TrimSpace(d.Name),
			Owner:     strings.TrimSpace(d.OwnerV2.Data.Name),
			Thumbnail: thumb,
		})
	}
	return out, nil
}

// FetchPlaylist loads all tracks for an authenticated user's Spotify playlist (or Liked Songs when id == "__liked__").
func (c *Client) FetchPlaylist(ctx context.Context, accessToken, clientToken, playlistID string) (*PlaylistDetail, error) {
	if playlistID == "__liked__" {
		return c.FetchLikedSongs(ctx, accessToken, clientToken)
	}
	var detail *PlaylistDetail
	for offset := 0; ; offset += 100 {
		vars := map[string]any{
			"uri":                       "spotify:playlist:" + playlistID,
			"offset":                    offset,
			"limit":                     100,
			"enableWatchFeedEntrypoint": false,
		}
		body, err := c.pathfinderQuery(ctx, "/pathfinder/v2/query", "fetchPlaylist", authedFetchPlaylistHash, vars, accessToken, clientToken)
		if err != nil {
			if detail != nil {
				return detail, nil
			}
			return nil, err
		}
		tracks, total, meta := parsePathfinderPlaylist(body)
		if detail == nil {
			meta.ID = playlistID
			meta.Total = total
			detail = &meta
		}
		detail.Tracks = append(detail.Tracks, tracks...)
		if len(tracks) == 0 || len(detail.Tracks) >= total {
			break
		}
	}
	return detail, nil
}

// FetchLikedSongs fetches the user's saved tracks via fetchLibraryTracks.
func (c *Client) FetchLikedSongs(ctx context.Context, accessToken, clientToken string) (*PlaylistDetail, error) {
	detail := &PlaylistDetail{
		ID:        "__liked__",
		Name:      "Liked Songs",
		Thumbnail: DefaultLikedSongsCover,
	}
	for offset := 0; ; offset += 100 {
		vars := map[string]any{
			"offset": offset,
			"limit":  100,
		}
		body, err := c.pathfinderQuery(ctx, "/pathfinder/v2/query", "fetchLibraryTracks", fetchLibraryTracksHash, vars, accessToken, clientToken)
		if err != nil {
			if len(detail.Tracks) > 0 {
				return detail, nil
			}
			return nil, err
		}
		var root struct {
			Data struct {
				Me struct {
					Library struct {
						Tracks struct {
							TotalCount int `json:"totalCount"`
							Items      []struct {
								Track pfTrackWrap `json:"track"`
							} `json:"items"`
						} `json:"tracks"`
					} `json:"library"`
				} `json:"me"`
			} `json:"data"`
		}
		if err := json.Unmarshal(body, &root); err != nil {
			return nil, err
		}
		tr := root.Data.Me.Library.Tracks
		detail.Total = tr.TotalCount
		added := 0
		for _, it := range tr.Items {
			if ti, ok := it.Track.toTrackItem(); ok {
				detail.Tracks = append(detail.Tracks, ti)
				added++
			}
		}
		if added == 0 || len(detail.Tracks) >= detail.Total {
			break
		}
	}
	return detail, nil
}

type pfTrackWrap struct {
	URI  string `json:"_uri"`
	Data struct {
		URI           string `json:"uri"`
		Name          string `json:"name"`
		TrackDuration struct {
			TotalMilliseconds int `json:"totalMilliseconds"`
		} `json:"trackDuration"`
		Duration struct {
			TotalMilliseconds int `json:"totalMilliseconds"`
		} `json:"duration"`
		AlbumOfTrack struct {
			Name     string `json:"name"`
			CoverArt struct {
				Sources []struct {
					URL string `json:"url"`
				} `json:"sources"`
			} `json:"coverArt"`
		} `json:"albumOfTrack"`
		Artists struct {
			Items []struct {
				Profile struct {
					Name string `json:"name"`
				} `json:"profile"`
			} `json:"items"`
		} `json:"artists"`
	} `json:"data"`
}

func (w pfTrackWrap) toTrackItem() (TrackItem, bool) {
	title := strings.TrimSpace(w.Data.Name)
	if title == "" {
		return TrackItem{}, false
	}
	var artists []string
	for _, a := range w.Data.Artists.Items {
		if n := strings.TrimSpace(a.Profile.Name); n != "" {
			artists = append(artists, n)
		}
	}
	dur := w.Data.TrackDuration.TotalMilliseconds
	if dur == 0 {
		dur = w.Data.Duration.TotalMilliseconds
	}
	thumb := ""
	if len(w.Data.AlbumOfTrack.CoverArt.Sources) > 0 {
		thumb = w.Data.AlbumOfTrack.CoverArt.Sources[0].URL
	}
	id := strings.TrimPrefix(w.Data.URI, "spotify:track:")
	return TrackItem{
		ID:         id,
		Title:      title,
		Artists:    artists,
		Album:      strings.TrimSpace(w.Data.AlbumOfTrack.Name),
		DurationMs: dur,
		Thumbnail:  thumb,
	}, true
}

func parsePathfinderPlaylist(body []byte) ([]TrackItem, int, PlaylistDetail) {
	var root struct {
		Data struct {
			PlaylistV2 struct {
				Name    string `json:"name"`
				OwnerV2 struct {
					Data struct {
						Name string `json:"name"`
					} `json:"data"`
				} `json:"ownerV2"`
				Images struct {
					Items []struct {
						Sources []struct {
							URL string `json:"url"`
						} `json:"sources"`
					} `json:"items"`
				} `json:"images"`
				Content struct {
					TotalCount int `json:"totalCount"`
					Items      []struct {
						ItemV2 pfTrackWrap `json:"itemV2"`
					} `json:"items"`
				} `json:"content"`
			} `json:"playlistV2"`
		} `json:"data"`
	}
	if json.Unmarshal(body, &root) != nil {
		return nil, 0, PlaylistDetail{}
	}
	pl := root.Data.PlaylistV2
	thumb := ""
	if len(pl.Images.Items) > 0 && len(pl.Images.Items[0].Sources) > 0 {
		thumb = pl.Images.Items[0].Sources[0].URL
	}
	tracks := make([]TrackItem, 0, len(pl.Content.Items))
	for _, it := range pl.Content.Items {
		if ti, ok := it.ItemV2.toTrackItem(); ok {
			tracks = append(tracks, ti)
		}
	}
	return tracks, pl.Content.TotalCount, PlaylistDetail{
		Name:      strings.TrimSpace(pl.Name),
		Owner:     strings.TrimSpace(pl.OwnerV2.Data.Name),
		Thumbnail: thumb,
		Total:     pl.Content.TotalCount,
	}
}
