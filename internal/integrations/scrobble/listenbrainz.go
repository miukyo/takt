package scrobble

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

const defaultListenBrainzBase = "https://api.listenbrainz.org"

// ListenBrainzClient submits playing_now and single listens to ListenBrainz.
type ListenBrainzClient struct {
	Token      string
	BaseURL    string
	HTTPClient *http.Client
}

func (c *ListenBrainzClient) base() string {
	b := strings.TrimRight(strings.TrimSpace(c.BaseURL), "/")
	if b == "" {
		return defaultListenBrainzBase
	}
	return b
}

func (c *ListenBrainzClient) client() *http.Client {
	if c.HTTPClient != nil {
		return c.HTTPClient
	}
	return &http.Client{Timeout: 10 * time.Second}
}

// ValidateToken verifies the user token against /1/validate-token.
func (c *ListenBrainzClient) ValidateToken(ctx context.Context) (username string, valid bool, err error) {
	tok := strings.TrimSpace(c.Token)
	if tok == "" {
		return "", false, errors.New("listenbrainz: token is required")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base()+"/1/validate-token", nil)
	if err != nil {
		return "", false, err
	}
	req.Header.Set("Authorization", "Token "+tok)
	req.Header.Set("User-Agent", "Takt/1.0")
	resp, err := c.client().Do(req)
	if err != nil {
		return "", false, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 128<<10))
	if err != nil {
		return "", false, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", false, fmt.Errorf("listenbrainz: HTTP %d", resp.StatusCode)
	}
	var out struct {
		Valid    bool   `json:"valid"`
		UserName string `json:"user_name"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return "", false, err
	}
	return strings.TrimSpace(out.UserName), out.Valid, nil
}

// SubmitPlayingNow notifies ListenBrainz of the currently playing track.
func (c *ListenBrainzClient) SubmitPlayingNow(ctx context.Context, tr TrackMeta) error {
	return c.submit(ctx, "playing_now", tr, 0)
}

// SubmitScrobble records a completed single listen on ListenBrainz.
func (c *ListenBrainzClient) SubmitScrobble(ctx context.Context, tr TrackMeta, timestamp int64) error {
	return c.submit(ctx, "single", tr, timestamp)
}

func (c *ListenBrainzClient) submit(ctx context.Context, listenType string, tr TrackMeta, timestamp int64) error {
	tok := strings.TrimSpace(c.Token)
	if tok == "" {
		return permanentError{errors.New("listenbrainz: token is required")}
	}
	info := map[string]any{
		"submission_client": "Takt",
	}
	if tr.DurationSec > 0 {
		info["duration_ms"] = tr.DurationSec * 1000
	}
	meta := map[string]any{
		"artist_name":     PrimaryArtistOnly(tr.Artist),
		"track_name":      strings.TrimSpace(tr.Title),
		"additional_info": info,
	}
	if a := strings.TrimSpace(tr.Album); a != "" {
		meta["release_name"] = a
	}
	entry := map[string]any{
		"track_metadata": meta,
	}
	if listenType == "single" {
		entry["listened_at"] = timestamp
	}
	payload := map[string]any{
		"listen_type": listenType,
		"payload":     []map[string]any{entry},
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base()+"/1/submit-listens", bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Token "+tok)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "Takt/1.0")
	resp, err := c.client().Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode >= 400 && resp.StatusCode < 500 && resp.StatusCode != http.StatusTooManyRequests {
		return permanentError{fmt.Errorf("listenbrainz: HTTP %d", resp.StatusCode)}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("listenbrainz: HTTP %d", resp.StatusCode)
	}
	return nil
}
