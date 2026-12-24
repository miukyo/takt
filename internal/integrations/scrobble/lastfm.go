package scrobble

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

const defaultLastFMBase = "https://ws.audioscrobbler.com/2.0/"

// TrackMeta holds metadata submitted to Last.fm / ListenBrainz.
type TrackMeta struct {
	TrackID     string `json:"trackId,omitempty"`
	Title       string `json:"title"`
	Artist      string `json:"artist"`
	Album       string `json:"album,omitempty"`
	DurationSec int    `json:"durationSec,omitempty"`
}

type permanentError struct {
	err error
}

func (p permanentError) Error() string { return p.err.Error() }
func (p permanentError) Unwrap() error { return p.err }

func isPermanent(err error) bool {
	var pe permanentError
	return errors.As(err, &pe)
}

// LastFMClient speaks the pure-Go Last.fm 2.0 Web API with user-supplied API key & secret.
type LastFMClient struct {
	APIKey     string
	APISecret  string
	SessionKey string
	BaseURL    string
	HTTPClient *http.Client
}

// SignParams computes the Last.fm MD5 api_sig over sorted params excluding format and callback.
func SignParams(params map[string]string, secret string) string {
	keys := make([]string, 0, len(params))
	for k := range params {
		if k == "format" || k == "callback" {
			continue
		}
		keys = append(keys, k)
	}
	slices.Sort(keys)
	var b strings.Builder
	for _, k := range keys {
		b.WriteString(k)
		b.WriteString(params[k])
	}
	b.WriteString(secret)
	sum := md5.Sum([]byte(b.String()))
	return hex.EncodeToString(sum[:])
}

func (c *LastFMClient) endpoint() string {
	if strings.TrimSpace(c.BaseURL) != "" {
		return strings.TrimSpace(c.BaseURL)
	}
	return defaultLastFMBase
}

func (c *LastFMClient) client() *http.Client {
	if c.HTTPClient != nil {
		return c.HTTPClient
	}
	return &http.Client{Timeout: 10 * time.Second}
}

func (c *LastFMClient) post(ctx context.Context, params map[string]string, signed bool) ([]byte, error) {
	if strings.TrimSpace(c.APIKey) == "" || strings.TrimSpace(c.APISecret) == "" {
		return nil, permanentError{errors.New("lastfm: API key and secret are required")}
	}
	formMap := make(map[string]string, len(params)+4)
	for k, v := range params {
		formMap[k] = v
	}
	formMap["api_key"] = strings.TrimSpace(c.APIKey)
	if signed {
		formMap["api_sig"] = SignParams(formMap, strings.TrimSpace(c.APISecret))
	}
	formMap["format"] = "json"

	vals := url.Values{}
	for k, v := range formMap {
		vals.Set(k, v)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint(), strings.NewReader(vals.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("User-Agent", "Takt/1.0")
	resp, err := c.client().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 256<<10))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 400 && resp.StatusCode < 500 && resp.StatusCode != http.StatusTooManyRequests {
		return body, permanentError{fmt.Errorf("lastfm: HTTP %d", resp.StatusCode)}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return body, fmt.Errorf("lastfm: HTTP %d", resp.StatusCode)
	}
	return body, nil
}

type lastfmErrResp struct {
	Error   int    `json:"error"`
	Message string `json:"message"`
}

func checkLastFMError(body []byte) (int, error) {
	var er lastfmErrResp
	if json.Unmarshal(body, &er) == nil && er.Error != 0 {
		msg := er.Message
		if msg == "" {
			msg = fmt.Sprintf("error %d", er.Error)
		}
		err := fmt.Errorf("lastfm: %s (code %d)", msg, er.Error)
		switch er.Error {
		case 4, 6, 9, 10, 13, 26:
			return er.Error, permanentError{err}
		default:
			return er.Error, err
		}
	}
	return 0, nil
}

// RequestToken starts the Last.fm web authorization flow and returns the token plus browser URL.
func (c *LastFMClient) RequestToken(ctx context.Context) (token, authURL string, err error) {
	body, err := c.post(ctx, map[string]string{"method": "auth.getToken"}, true)
	if err != nil {
		return "", "", err
	}
	if _, lerr := checkLastFMError(body); lerr != nil {
		return "", "", lerr
	}
	var resp struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(body, &resp); err != nil || strings.TrimSpace(resp.Token) == "" {
		return "", "", errors.New("lastfm: missing auth token in response")
	}
	tok := strings.TrimSpace(resp.Token)
	u := "https://www.last.fm/api/auth/?api_key=" + url.QueryEscape(strings.TrimSpace(c.APIKey)) + "&token=" + url.QueryEscape(tok)
	return tok, u, nil
}

// FetchSession exchanges an approved token for a persistent session key.
// pending=true indicates the user has not approved the token yet (Last.fm code 14).
func (c *LastFMClient) FetchSession(ctx context.Context, token string) (sessionKey, username string, pending bool, err error) {
	body, err := c.post(ctx, map[string]string{
		"method": "auth.getSession",
		"token":  strings.TrimSpace(token),
	}, true)
	if err != nil {
		if code, lerr := checkLastFMError(body); code == 14 {
			return "", "", true, nil
		} else if code == 15 {
			return "", "", false, permanentError{errors.New("lastfm: authorization token expired, please try again")}
		} else if lerr != nil {
			return "", "", false, lerr
		}
		return "", "", false, err
	}
	if code, lerr := checkLastFMError(body); code != 0 {
		if code == 14 {
			return "", "", true, nil
		}
		if code == 15 {
			return "", "", false, permanentError{errors.New("lastfm: authorization token expired, please try again")}
		}
		return "", "", false, lerr
	}
	var resp struct {
		Session struct {
			Name string `json:"name"`
			Key  string `json:"key"`
		} `json:"session"`
	}
	if err := json.Unmarshal(body, &resp); err != nil || strings.TrimSpace(resp.Session.Key) == "" {
		return "", "", false, errors.New("lastfm: missing session key in response")
	}
	return strings.TrimSpace(resp.Session.Key), strings.TrimSpace(resp.Session.Name), false, nil
}

// UpdateNowPlaying sends a track.updateNowPlaying ping to Last.fm.
func (c *LastFMClient) UpdateNowPlaying(ctx context.Context, tr TrackMeta) error {
	if strings.TrimSpace(c.SessionKey) == "" {
		return permanentError{errors.New("lastfm: not signed in")}
	}
	params := map[string]string{
		"method": "track.updateNowPlaying",
		"sk":     strings.TrimSpace(c.SessionKey),
		"artist": PrimaryArtistOnly(tr.Artist),
		"track":  strings.TrimSpace(tr.Title),
	}
	if a := strings.TrimSpace(tr.Album); a != "" {
		params["album"] = a
	}
	if tr.DurationSec > 0 {
		params["duration"] = strconv.Itoa(tr.DurationSec)
	}
	body, err := c.post(ctx, params, true)
	if err != nil {
		return err
	}
	_, lerr := checkLastFMError(body)
	return lerr
}

// Scrobble submits a completed listen to Last.fm.
func (c *LastFMClient) Scrobble(ctx context.Context, tr TrackMeta, timestamp int64) error {
	if strings.TrimSpace(c.SessionKey) == "" {
		return permanentError{errors.New("lastfm: not signed in")}
	}
	params := map[string]string{
		"method":    "track.scrobble",
		"sk":        strings.TrimSpace(c.SessionKey),
		"artist":    PrimaryArtistOnly(tr.Artist),
		"track":     strings.TrimSpace(tr.Title),
		"timestamp": strconv.FormatInt(timestamp, 10),
	}
	if a := strings.TrimSpace(tr.Album); a != "" {
		params["album"] = a
	}
	if tr.DurationSec > 0 {
		params["duration"] = strconv.Itoa(tr.DurationSec)
	}
	body, err := c.post(ctx, params, true)
	if err != nil {
		return err
	}
	_, lerr := checkLastFMError(body)
	return lerr
}
