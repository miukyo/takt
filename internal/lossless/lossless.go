package lossless

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/miukyo/innertubex/extraction"

	"takt/internal/domain"
)

const (
	ProfileID  = "MONOCHROME_LOSSLESS"
	ClientName = "Monochrome"

	defaultCatalogURL = "https://apiv2.monochrome.st/catalog"
	defaultAPIRoot    = "https://apiv2.monochrome.st"
	defaultSessionURL = "https://apiv2.monochrome.st/session"

	expirySkewMargin = 30 * time.Second
	minScore         = 85
	searchLimit      = 6
	maxMatchCache    = 64
	noMatchTTL       = 30 * time.Minute
	maxNoMatchCache  = 256
)

var (
	ErrNoSession       = errors.New("lossless: playback session is required")
	ErrNoMatch         = errors.New("lossless: no matching catalog track")
	ErrSessionRejected = errors.New("lossless: playback session rejected")
)

type Session struct {
	Token     string
	ExpiresAt time.Time
}

type Client struct {
	hc *http.Client

	catalogURL string
	apiRoot    string
	sessionURL string
	now        func() time.Time

	mu         sync.RWMutex
	enabled    bool
	session    string
	expiresAt  time.Time
	lastStatus   string
	matchCache   map[string]string
	noMatchCache map[string]time.Time
	onRejected   func()
	onStatus     func(string)
}

func NewClient(hc *http.Client) *Client {
	if hc == nil {
		hc = &http.Client{Timeout: 15 * time.Second}
	}
	return &Client{
		hc:           hc,
		catalogURL:   defaultCatalogURL,
		apiRoot:      defaultAPIRoot,
		sessionURL:   defaultSessionURL,
		now:          time.Now,
		matchCache:   make(map[string]string),
		noMatchCache: make(map[string]time.Time),
	}
}

func (c *Client) Configure(enabled bool, session string, expiresAt time.Time) {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.enabled = enabled
	c.session = strings.TrimSpace(session)
	c.expiresAt = expiresAt
	c.mu.Unlock()
}

func (c *Client) SetOnSessionRejected(fn func()) {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.onRejected = fn
	c.mu.Unlock()
}

func (c *Client) SetOnStatus(fn func(string)) {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.onStatus = fn
	c.mu.Unlock()
}

func (c *Client) SetLastStatus(msg string) {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.lastStatus = msg
	cb := c.onStatus
	c.mu.Unlock()
	if cb != nil {
		cb(msg)
	}
}

func (c *Client) LastStatus() string {
	if c == nil {
		return ""
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.lastStatus
}

// Enabled reports whether the user has Prefer Lossless enabled regardless of session state.
func (c *Client) Enabled() bool {
	if c == nil {
		return false
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.enabled
}

// MarkUnavailable remembers a track ID as unavailable on Monochrome for noMatchTTL.
func (c *Client) MarkUnavailable(trackID string) {
	id := strings.TrimSpace(trackID)
	if c == nil || id == "" {
		return
	}
	c.mu.Lock()
	if c.noMatchCache == nil || len(c.noMatchCache) >= maxNoMatchCache {
		c.noMatchCache = make(map[string]time.Time, maxNoMatchCache/4)
	}
	c.noMatchCache[id] = c.now()
	c.mu.Unlock()
}

// HasSession reports whether a non-expired session token is configured regardless of Enabled.
func (c *Client) HasSession() bool {
	if c == nil {
		return false
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.session != "" && !c.expiresAt.IsZero() && c.expiresAt.After(c.now().Add(expirySkewMargin))
}

func (c *Client) Available() bool {
	_, ok := c.sessionSnapshot()
	return ok
}

func (c *Client) sessionSnapshot() (string, bool) {
	if c == nil {
		return "", false
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	if !c.enabled || c.session == "" || c.expiresAt.IsZero() || !c.expiresAt.After(c.now().Add(expirySkewMargin)) {
		return "", false
	}
	return c.session, true
}

func (c *Client) InvalidateSession() {
	if c == nil {
		return
	}
	c.mu.Lock()
	had := c.session != "" || !c.expiresAt.IsZero()
	c.session = ""
	c.expiresAt = time.Time{}
	cb := c.onRejected
	c.mu.Unlock()
	if had && cb != nil {
		cb()
	}
}

func (c *Client) CreateSession(ctx context.Context, token string) (Session, error) {
	if c == nil {
		return Session{}, errors.New("lossless: client is nil")
	}
	token = strings.TrimSpace(token)
	if token == "" {
		return Session{}, errors.New("lossless: challenge token is empty")
	}
	body, err := json.Marshal(struct {
		Token string `json:"token"`
	}{Token: token})
	if err != nil {
		return Session{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.sessionURL, strings.NewReader(string(body)))
	if err != nil {
		return Session{}, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.hc.Do(req)
	if err != nil {
		return Session{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return Session{}, fmt.Errorf("lossless: session request failed: HTTP %d", resp.StatusCode)
	}
	var data struct {
		Session string  `json:"session"`
		Expires float64 `json:"expires"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&data); err != nil {
		return Session{}, fmt.Errorf("lossless: decode session response: %w", err)
	}
	session := strings.TrimSpace(data.Session)
	if session == "" {
		return Session{}, errors.New("lossless: session response did not include a session")
	}
	expiresUnix := int64(data.Expires)
	if expiresUnix > 1_000_000_000_000 {
		expiresUnix /= 1000
	}
	if expiresUnix <= 0 {
		expiresUnix = c.now().Add(time.Hour).Unix()
	}
	return Session{Token: session, ExpiresAt: time.Unix(expiresUnix, 0)}, nil
}

func (c *Client) ResolveStream(ctx context.Context, track domain.Track) (*extraction.ExtractedStream, error) {
	return c.ResolveStreamAttempt(ctx, track, 0)
}

func (c *Client) ResolveStreamAttempt(ctx context.Context, track domain.Track, attempt int) (*extraction.ExtractedStream, error) {
	return c.ResolveStreamWithFailed(ctx, track, attempt, "")
}

// CheckAvailable reports whether track matches a playable Monochrome catalog entry without fetching audio.
func (c *Client) CheckAvailable(ctx context.Context, track domain.Track) (bool, error) {
	if _, ok := c.sessionSnapshot(); !ok {
		return false, ErrNoSession
	}
	if track.IsEpisode || strings.TrimSpace(track.ID) == "" || strings.TrimSpace(track.Title) == "" {
		return false, nil
	}
	id, err := c.matchTrackID(ctx, track, 0, false)
	if errors.Is(err, ErrNoMatch) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return id != "", nil
}

func (c *Client) matchTrackID(ctx context.Context, track domain.Track, attempt int, reportStatus bool) (string, error) {
	c.mu.RLock()
	matchID := c.matchCache[track.ID]
	noMatchAt, hasNoMatch := c.noMatchCache[track.ID]
	c.mu.RUnlock()
	if matchID == "" && attempt == 0 && hasNoMatch && c.now().Sub(noMatchAt) < noMatchTTL {
		return "", ErrNoMatch
	}
	if matchID != "" {
		return matchID, nil
	}
	query := searchQueryForTrack(track)
	candidates, err := c.searchTracks(ctx, query, searchLimit)
	if err != nil {
		if reportStatus && ctx.Err() == nil && !errors.Is(err, ErrSessionRejected) {
			c.SetLastStatus(fmt.Sprintf("Monochrome search failed (%v) — using YouTube Music", err))
		}
		return "", err
	}
	match := findTrackMatch(candidates, track)
	if match == nil {
		c.MarkUnavailable(track.ID)
		if reportStatus {
			c.SetLastStatus(fmt.Sprintf("No Monochrome match for %q — using YouTube Music", track.Title))
		}
		return "", ErrNoMatch
	}
	matchID = match.ID
	c.mu.Lock()
	if c.matchCache == nil || len(c.matchCache) >= maxMatchCache {
		c.matchCache = make(map[string]string, maxMatchCache)
	}
	c.matchCache[track.ID] = matchID
	c.mu.Unlock()
	return matchID, nil
}

func (c *Client) ResolveStreamWithFailed(ctx context.Context, track domain.Track, attempt int, failedSource string) (*extraction.ExtractedStream, error) {
	session, ok := c.sessionSnapshot()
	if !ok {
		return nil, ErrNoSession
	}
	if strings.TrimSpace(track.Title) == "" || strings.TrimSpace(track.ID) == "" {
		return nil, ErrNoMatch
	}
	if track.IsEpisode {
		return nil, ErrNoMatch
	}
	matchID, err := c.matchTrackID(ctx, track, attempt, true)
	if err != nil {
		return nil, err
	}
	streamURL, err := c.streamURL(matchID, session, attempt, failedSource)
	if err != nil {
		return nil, err
	}
	return &extraction.ExtractedStream{
		VideoID:    track.ID,
		AudioURL:   streamURL,
		ClientName: ClientName,
		ProfileID:  ProfileID,
	}, nil
}

func (c *Client) searchTracks(ctx context.Context, query string, limit int) ([]Candidate, error) {
	u, err := url.Parse(c.catalogURL + "/search/tracks")
	if err != nil {
		return nil, err
	}
	q := u.Query()
	q.Set("q", query)
	q.Set("limit", fmt.Sprint(limit))
	u.RawQuery = q.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := c.hc.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusUnauthorized {
		c.InvalidateSession()
		return nil, ErrSessionRejected
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("lossless: catalog search failed: HTTP %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, err
	}
	var tracks []apiTrack
	if trimmed := strings.TrimSpace(string(raw)); strings.HasPrefix(trimmed, "[") {
		if err := json.Unmarshal(raw, &tracks); err != nil {
			return nil, fmt.Errorf("lossless: decode catalog search: %w", err)
		}
	} else {
		var data struct {
			Tracks []apiTrack `json:"tracks"`
		}
		if err := json.Unmarshal(raw, &data); err != nil {
			return nil, fmt.Errorf("lossless: decode catalog search: %w", err)
		}
		tracks = data.Tracks
	}
	candidates := make([]Candidate, 0, len(tracks))
	for _, item := range tracks {
		if candidate, ok := normalizeCandidate(item); ok {
			candidates = append(candidates, candidate)
		}
	}
	return candidates, nil
}

func (c *Client) streamURL(id, session string, attempt int, failedSource string) (string, error) {
	escaped := strings.ReplaceAll(url.PathEscape(strings.TrimSpace(id)), ":", "%3A")
	u, err := url.Parse(strings.TrimRight(c.apiRoot, "/") + "/listen/" + escaped)
	if err != nil {
		return "", err
	}
	q := u.Query()
	q.Set("q", "lossless")
	if attempt > 0 {
		q.Set("n", fmt.Sprint(attempt))
	}
	if failed := strings.TrimSpace(failedSource); failed != "" {
		q.Set("failed", failed)
	}
	if session != "" {
		q.Set("s", session)
	}
	u.RawQuery = q.Encode()
	return u.String(), nil
}

type apiTrack struct {
	TrackID     string      `json:"trackId"`
	ID          string      `json:"id"`
	Title       string      `json:"title"`
	ArtistNames []string    `json:"artistNames"`
	Artists     []apiArtist `json:"artists"`
	Duration    float64     `json:"duration"`
	Explicit    bool        `json:"explicit"`
	ISRC        string      `json:"isrc"`
	Playable    *bool       `json:"playable"`
}

type apiArtist struct {
	Name        string `json:"name"`
	DisplayName string `json:"displayName"`
}

type Candidate struct {
	ID          string
	Title       string
	ArtistNames []string
	DurationSec int
	Explicit    bool
	ISRC        string
}

func normalizeCandidate(track apiTrack) (Candidate, bool) {
	id := strings.TrimSpace(track.TrackID)
	if id == "" {
		id = strings.TrimSpace(track.ID)
	}
	if id == "" || (track.Playable != nil && !*track.Playable) {
		return Candidate{}, false
	}
	names := make([]string, 0, len(track.ArtistNames)+len(track.Artists))
	for _, name := range track.ArtistNames {
		if name = strings.TrimSpace(name); name != "" {
			names = append(names, name)
		}
	}
	if len(names) == 0 {
		for _, artist := range track.Artists {
			name := strings.TrimSpace(artist.Name)
			if name == "" {
				name = strings.TrimSpace(artist.DisplayName)
			}
			if name != "" {
				names = append(names, name)
			}
		}
	}
	duration := track.Duration
	if duration > 1000 {
		duration = math.Round(duration / 1000)
	} else {
		duration = math.Round(duration)
	}
	return Candidate{
		ID:          id,
		Title:       strings.TrimSpace(track.Title),
		ArtistNames: names,
		DurationSec: int(duration),
		Explicit:    track.Explicit,
		ISRC:        strings.TrimSpace(track.ISRC),
	}, true
}

func IsAllowedMediaURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	host := strings.ToLower(u.Hostname())
	port := u.Port()
	isHost := host == "monochrome.st" || strings.HasSuffix(host, ".monochrome.st")
	return strings.EqualFold(u.Scheme, "https") &&
		(port == "" || port == "443") &&
		u.User == nil &&
		isHost
}

// IsAllowedRedirectURL verifies that a redirect target from Monochrome /listen/ is a public HTTPS URL.
func IsAllowedRedirectURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	host := strings.ToLower(u.Hostname())
	port := u.Port()
	if !strings.EqualFold(u.Scheme, "https") || (port != "" && port != "443") || u.User != nil || host == "" {
		return false
	}
	if host == "localhost" || strings.HasSuffix(host, ".localhost") ||
		strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".internal") {
		return false
	}
	if addr, err := netip.ParseAddr(host); err == nil {
		addr = addr.Unmap()
		if !addr.IsGlobalUnicast() || addr.IsPrivate() {
			return false
		}
	}
	return true
}
