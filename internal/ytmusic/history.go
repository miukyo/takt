package ytmusic

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/miukyo/innertubex"
	"github.com/miukyo/innertubex/extraction"
	"github.com/miukyo/innertubex/models"
	"github.com/miukyo/innertubex/pages"

	"takt/internal/domain"
)

const (
	historyBrowseID       = "FEmusic_history"
	maxStatsDrainBytes    = 64 * 1024
	maxPlayerTrackingResp = 4 * 1024 * 1024
	stsCacheTTL           = 3 * time.Hour
	stsFailCooldown       = 30 * time.Second
	stsFetchTimeout       = 8 * time.Second
	reuseTrackingMaxAge   = 10 * time.Minute
	maxTrackMetaEntries   = 64
	defaultAtrDelaySec    = 5.0
	statsRetryAttempts    = 3
)

var statsRetryBaseDelay = 500 * time.Millisecond

type atrTrackingMeta struct {
	url      string
	afterSec float64
	storedAt time.Time
}

// HistoryPage holds mapped sections and deduplicated tracks returned by FEmusic_history.
type HistoryPage struct {
	Sections []domain.Section
	Tracks   []domain.Track
}

func (c *Client) effectiveWebRemixClient() models.YouTubeClient {
	client := models.ClientWebRemix
	if c != nil && c.it != nil {
		if v := strings.TrimSpace(c.it.WebRemixClientVersion()); v != "" {
			client.ClientVersion = v
		}
	}
	return client
}

func (c *Client) setCachedSTS(sts int) {
	if c == nil || sts <= 0 {
		return
	}
	c.stsMu.Lock()
	c.cachedSTS = sts
	c.cachedSTSAt = time.Now()
	c.lastSTSFailAt = time.Time{}
	c.stsMu.Unlock()
}

func (c *Client) resolveSignatureTimestamp(ctx context.Context, videoID string, forceRefresh bool) (*int, bool) {
	if c == nil || c.ytCfgParser == nil {
		return nil, false
	}
	for {
		c.stsMu.Lock()
		if !forceRefresh && c.cachedSTS > 0 && time.Since(c.cachedSTSAt) < stsCacheTTL {
			v := c.cachedSTS
			c.stsMu.Unlock()
			return &v, true
		}
		if !forceRefresh && !c.lastSTSFailAt.IsZero() && time.Since(c.lastSTSFailAt) < stsFailCooldown {
			c.stsMu.Unlock()
			return nil, false
		}
		if c.stsInFlight {
			wait := c.stsWait
			c.stsMu.Unlock()
			select {
			case <-wait:
				if forceRefresh {
					forceRefresh = false
				}
				continue
			case <-ctx.Done():
				return nil, false
			}
		}
		wait := make(chan struct{})
		c.stsInFlight = true
		c.stsWait = wait
		c.stsMu.Unlock()

		targetID := strings.TrimSpace(videoID)
		if targetID == "" {
			targetID = "dQw4w9WgXcQ"
		}
		fetchCtx, cancel := context.WithTimeout(ctx, stsFetchTimeout)
		cfg, err := c.ytCfgParser.FetchConfig(fetchCtx, targetID, false)
		cancel()

		var out *int
		c.stsMu.Lock()
		if err == nil && cfg != nil && cfg.SignatureTimestamp != nil && *cfg.SignatureTimestamp > 0 {
			v := *cfg.SignatureTimestamp
			c.cachedSTS = v
			c.cachedSTSAt = time.Now()
			c.lastSTSFailAt = time.Time{}
			out = &v
		} else {
			c.lastSTSFailAt = time.Now()
		}
		c.stsInFlight = false
		close(wait)
		c.stsWait = nil
		c.stsMu.Unlock()
		return out, false
	}
}

func (c *Client) recordAtrMeta(cpn, rawURL string, afterSec int) {
	cpn = strings.TrimSpace(cpn)
	rawURL = strings.TrimSpace(rawURL)
	if c == nil || cpn == "" || rawURL == "" {
		return
	}
	delay := defaultAtrDelaySec
	if afterSec > 0 {
		delay = float64(afterSec)
	}
	now := time.Now()
	c.trackMetaMu.Lock()
	if c.atrByCPN == nil {
		c.atrByCPN = make(map[string]atrTrackingMeta, 8)
	}
	if len(c.atrByCPN) >= maxTrackMetaEntries {
		var oldestKey string
		var oldestTime time.Time
		for k, v := range c.atrByCPN {
			if oldestKey == "" || v.storedAt.Before(oldestTime) {
				oldestKey = k
				oldestTime = v.storedAt
			}
		}
		if oldestKey != "" {
			delete(c.atrByCPN, oldestKey)
		}
	}
	c.atrByCPN[cpn] = atrTrackingMeta{url: rawURL, afterSec: delay, storedAt: now}
	c.trackMetaMu.Unlock()
}

func (c *Client) getAtrMeta(cpn string) (atrTrackingMeta, bool) {
	cpn = strings.TrimSpace(cpn)
	if c == nil || cpn == "" {
		return atrTrackingMeta{}, false
	}
	c.trackMetaMu.Lock()
	meta, ok := c.atrByCPN[cpn]
	c.trackMetaMu.Unlock()
	return meta, ok
}

func (c *Client) markCPNUsed(cpn string) {
	cpn = strings.TrimSpace(cpn)
	if c == nil || cpn == "" {
		return
	}
	now := time.Now()
	c.trackMetaMu.Lock()
	if c.usedCPNs == nil {
		c.usedCPNs = make(map[string]time.Time, 8)
	}
	if len(c.usedCPNs) >= maxTrackMetaEntries {
		var oldestKey string
		var oldestTime time.Time
		for k, t := range c.usedCPNs {
			if oldestKey == "" || t.Before(oldestTime) {
				oldestKey = k
				oldestTime = t
			}
		}
		if oldestKey != "" {
			delete(c.usedCPNs, oldestKey)
		}
	}
	c.usedCPNs[cpn] = now
	c.trackMetaMu.Unlock()
}

func (c *Client) isCPNUsed(cpn string) bool {
	cpn = strings.TrimSpace(cpn)
	if c == nil || cpn == "" {
		return false
	}
	c.trackMetaMu.Lock()
	_, used := c.usedCPNs[cpn]
	c.trackMetaMu.Unlock()
	return used
}

// ResolvePlaybackTracking returns authenticated WEB_REMIX playback tracking data for videoID.
// When stream was extracted via a non-WEB_REMIX or anonymous client (such as VISIONOS_SABR),
// or when its tracking block is stale, pre-auth, or already used, it fetches fresh
// playbackTracking URLs via an authenticated WEB_REMIX /youtubei/v1/player call with a
// current signatureTimestamp so watch history pings are accepted by YouTube Music.
func (c *Client) ResolvePlaybackTracking(ctx context.Context, videoID, playlistID string, stream *extraction.ExtractedStream) (*extraction.PlaybackTrackingData, error) {
	if !c.IsAuthenticated() {
		return nil, nil
	}
	vID := strings.TrimSpace(videoID)
	if vID == "" {
		return nil, nil
	}
	if stream != nil && strings.EqualFold(stream.ClientName, models.ClientWebRemix.ClientName) && stream.PlaybackTracking != nil {
		pt := stream.PlaybackTracking
		authAt := c.lastAuthChangedAtMs.Load()
		preAuth := pt.ResolvedAtEpochMs > 0 && authAt > 0 && pt.ResolvedAtEpochMs < authAt
		stale := pt.ResolvedAtEpochMs > 0 && time.Since(time.UnixMilli(pt.ResolvedAtEpochMs)) > reuseTrackingMaxAge
		if strings.TrimSpace(pt.PlaybackURL) != "" &&
			strings.TrimSpace(pt.WatchtimeURL) != "" &&
			strings.TrimSpace(pt.ClientPlaybackNonce) != "" &&
			!c.isCPNUsed(pt.ClientPlaybackNonce) &&
			!preAuth &&
			!stale {
			cp := *pt
			return &cp, nil
		}
	}

	type rawTrackingURL struct {
		BaseURL                 string `json:"baseUrl"`
		ElapsedMediaTimeSeconds int    `json:"elapsedMediaTimeSeconds,omitempty"`
	}
	type rawPlayerTrackingResp struct {
		PlaybackTracking *struct {
			VideostatsPlaybackURL                 *rawTrackingURL `json:"videostatsPlaybackUrl,omitempty"`
			VideostatsWatchtimeURL                *rawTrackingURL `json:"videostatsWatchtimeUrl,omitempty"`
			AtrURL                                *rawTrackingURL `json:"atrUrl,omitempty"`
			VideostatsScheduledFlushWalltimeSecs  []int           `json:"videostatsScheduledFlushWalltimeSeconds,omitempty"`
			VideostatsDefaultFlushIntervalSeconds *int            `json:"videostatsDefaultFlushIntervalSeconds,omitempty"`
		} `json:"playbackTracking,omitempty"`
	}

	fetchPlayerTracking := func(sts *int) (*extraction.PlaybackTrackingData, string, int, error) {
		resp, err := doWithSessionRetry(ctx, c, func() (*http.Response, error) {
			return c.it.Player(ctx, models.ClientWebRemix, vID, playlistID, sts, "", "", "")
		})
		if err != nil {
			return nil, "", 0, err
		}
		raw, err := innertubex.ReadTextLimited(resp, maxPlayerTrackingResp)
		if err != nil {
			return nil, "", 0, err
		}
		var parsed rawPlayerTrackingResp
		if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
			return nil, "", 0, err
		}
		pt := parsed.PlaybackTracking
		if pt == nil {
			return nil, "", 0, nil
		}
		out := &extraction.PlaybackTrackingData{
			ClientPlaybackNonce:           extraction.GenerateClientPlaybackNonce(),
			ResolvedAtEpochMs:             time.Now().UnixMilli(),
			ScheduledFlushWalltimeSeconds: pt.VideostatsScheduledFlushWalltimeSecs,
			DefaultFlushIntervalSeconds:   pt.VideostatsDefaultFlushIntervalSeconds,
		}
		if pt.VideostatsPlaybackURL != nil {
			out.PlaybackURL = strings.TrimSpace(pt.VideostatsPlaybackURL.BaseURL)
		}
		if pt.VideostatsWatchtimeURL != nil {
			out.WatchtimeURL = strings.TrimSpace(pt.VideostatsWatchtimeURL.BaseURL)
		}
		var atrURL string
		var atrAfterSec int
		if pt.AtrURL != nil {
			atrURL = strings.TrimSpace(pt.AtrURL.BaseURL)
			atrAfterSec = pt.AtrURL.ElapsedMediaTimeSeconds
		}
		if out.PlaybackURL == "" && out.WatchtimeURL == "" {
			return nil, "", 0, nil
		}
		return out, atrURL, atrAfterSec, nil
	}

	sts, fromCache := c.resolveSignatureTimestamp(ctx, vID, false)
	out, atrURL, atrAfterSec, err := fetchPlayerTracking(sts)
	if err != nil {
		return nil, err
	}
	if out == nil && (fromCache || sts == nil) && ctx.Err() == nil {
		freshSTS, _ := c.resolveSignatureTimestamp(ctx, vID, true)
		if freshSTS != nil && (sts == nil || *freshSTS != *sts) {
			out, atrURL, atrAfterSec, err = fetchPlayerTracking(freshSTS)
			if err != nil {
				return nil, err
			}
		}
	}
	if out != nil && atrURL != "" {
		c.recordAtrMeta(out.ClientPlaybackNonce, atrURL, atrAfterSec)
	}
	return out, nil
}

func prepareStatsURL(rawURL string, client models.YouTubeClient, locale models.YouTubeLocale, state string, rtSec *float64) (string, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return "", err
	}
	if client.ClientName == models.ClientWebRemix.ClientName && strings.EqualFold(u.Hostname(), "s.youtube.com") {
		u.Host = "music.youtube.com"
	}
	q := u.Query()
	q.Set("cver", client.ClientVersion)
	q.Set("muted", "0")
	if q.Get("el") == "" {
		q.Set("el", "detailpage")
	}
	if q.Get("ns") == "" {
		q.Set("ns", "yt")
	}
	if q.Get("cplayer") == "" {
		q.Set("cplayer", "UNIPLAYER")
	}
	if q.Get("cbr") == "" {
		q.Set("cbr", "Chrome")
	}
	if q.Get("cbrver") == "" {
		q.Set("cbrver", "141.0.0.0")
	}
	if q.Get("cos") == "" {
		q.Set("cos", "Windows")
	}
	if q.Get("cosver") == "" {
		q.Set("cosver", "10.0")
	}
	if locale.HL != "" && q.Get("hl") == "" {
		q.Set("hl", strings.ReplaceAll(locale.HL, "-", "_"))
	}
	if locale.GL != "" && q.Get("cr") == "" {
		q.Set("cr", locale.GL)
	}
	if state != "" {
		q.Set("state", state)
	}
	if rtSec != nil {
		q.Set("rt", formatStatsSeconds(*rtSec))
	}
	u.RawQuery = q.Encode()
	return u.String(), nil
}

func isRetryableStatsStatus(code int) bool {
	switch code {
	case http.StatusRequestTimeout,
		http.StatusTooEarly,
		http.StatusTooManyRequests,
		http.StatusInternalServerError,
		http.StatusBadGateway,
		http.StatusServiceUnavailable,
		http.StatusGatewayTimeout:
		return true
	default:
		return false
	}
}

func doStatsWithRetry(ctx context.Context, c *Client, op string, call func(context.Context) (*http.Response, error)) error {
	if c != nil && c.isAutoScopeEnabled() && c.IsAuthenticated() {
		c.EnsureSessionScope(ctx)
	}
	delay := statsRetryBaseDelay
	authRefreshed := false
	for attempt := 0; attempt < statsRetryAttempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		resp, err := call(ctx)
		if resp != nil {
			_, _ = innertubex.ReadTextLimited(resp, maxStatsDrainBytes)
		}
		if err == nil && resp != nil && resp.StatusCode >= 200 && resp.StatusCode < 300 {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if errors.Is(err, innertubex.ErrSessionChanged) {
			if attempt+1 < statsRetryAttempts {
				continue
			}
			return err
		}
		code := 0
		if resp != nil {
			code = resp.StatusCode
		}
		if !authRefreshed && c != nil && c.IsAuthenticated() && (code == http.StatusUnauthorized || code == http.StatusForbidden || isHTTPAuthStatusError(err)) {
			authRefreshed = true
			if c.refreshSessionScope(ctx) {
				continue
			}
		}
		retryable := false
		if err != nil {
			retryable = !errors.Is(err, innertubex.ErrClosed) && !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded)
		} else {
			retryable = isRetryableStatsStatus(code)
		}
		if retryable && attempt+1 < statsRetryAttempts {
			if delay > 0 {
				t := time.NewTimer(delay)
				select {
				case <-t.C:
				case <-ctx.Done():
					t.Stop()
					return ctx.Err()
				}
				delay *= 2
			}
			continue
		}
		if err != nil {
			return err
		}
		return fmt.Errorf("%s failed with HTTP %d", op, code)
	}
	return fmt.Errorf("%s failed", op)
}

func validateAtrURL(raw, cpn string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return "", err
	}
	host := strings.ToLower(u.Hostname())
	port := u.Port()
	if !strings.EqualFold(u.Scheme, "https") || (port != "" && port != "443") || u.User != nil || u.EscapedPath() != "/api/stats/atr" {
		return "", errors.New("atr URL must use an approved YouTube HTTPS endpoint")
	}
	switch host {
	case "s.youtube.com", "www.youtube.com", "music.youtube.com":
	default:
		return "", errors.New("atr URL must use an approved YouTube host")
	}
	if host == "s.youtube.com" {
		u.Host = "music.youtube.com"
	}
	q := u.Query()
	q.Set("cpn", cpn)
	u.RawQuery = q.Encode()
	return u.String(), nil
}

// AtrDelaySeconds returns the delay in seconds before firing /api/stats/atr for tracking.
func (c *Client) AtrDelaySeconds(tracking *extraction.PlaybackTrackingData) float64 {
	if tracking == nil {
		return defaultAtrDelaySec
	}
	if meta, ok := c.getAtrMeta(tracking.ClientPlaybackNonce); ok && meta.afterSec > 0 {
		return meta.afterSec
	}
	return defaultAtrDelaySec
}

// ReportPlaybackAtr fires YouTube Music's /api/stats/atr ping when recorded for tracking.
func (c *Client) ReportPlaybackAtr(ctx context.Context, tracking *extraction.PlaybackTrackingData) error {
	if !c.IsAuthenticated() || tracking == nil {
		return nil
	}
	cpn := strings.TrimSpace(tracking.ClientPlaybackNonce)
	meta, ok := c.getAtrMeta(cpn)
	if !ok || strings.TrimSpace(meta.url) == "" {
		return nil
	}
	atrURL, err := validateAtrURL(meta.url, cpn)
	if err != nil {
		return err
	}
	return doStatsWithRetry(ctx, c, "atr report", func(callCtx context.Context) (*http.Response, error) {
		dc, err := c.it.NoRedirectClient()
		if err != nil {
			return nil, err
		}
		effClient := c.effectiveWebRemixClient()
		snap := c.it.SessionSnapshot()
		req, err := http.NewRequestWithContext(callCtx, http.MethodGet, atrURL, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("User-Agent", effClient.UserAgent)
		req.Header.Set("X-Goog-Api-Format-Version", "1")
		req.Header.Set("X-YouTube-Client-Name", effClient.ClientID)
		req.Header.Set("X-YouTube-Client-Version", effClient.ClientVersion)
		req.Header.Set("Origin", musicOrigin)
		req.Header.Set("X-Origin", musicOrigin)
		req.Header.Set("Referer", musicOrigin+"/")
		req.Header.Set("Accept-Language", snap.Locale.AcceptLanguageHeader())
		req.Header.Set("Cache-Control", "no-cache")
		if snap.VisitorData != "" {
			req.Header.Set("X-Goog-Visitor-Id", snap.VisitorData)
		}
		if snap.Cookie != "" {
			req.Header.Set("Cookie", snap.Cookie)
			req.Header.Set("X-Goog-AuthUser", snap.AuthUser)
			if snap.DelegatedSessionID != "" {
				req.Header.Set("X-Goog-PageId", snap.DelegatedSessionID)
			}
			if auth := sapisidAuthHeader(musicOrigin, snap.Sapisid, time.Now()); auth != "" {
				req.Header.Set("Authorization", auth)
			}
		}
		return dc.Do(req)
	})
}

// ReportPlaybackStart notifies YouTube Music's /api/stats/playback endpoint when authenticated.
func (c *Client) ReportPlaybackStart(ctx context.Context, tracking *extraction.PlaybackTrackingData, playlistID string, itag int, posSec float64) error {
	if !c.IsAuthenticated() || tracking == nil {
		return nil
	}
	if strings.TrimSpace(tracking.PlaybackURL) == "" || strings.TrimSpace(tracking.ClientPlaybackNonce) == "" {
		return nil
	}
	zeroRT := 0.0
	statsURL, err := prepareStatsURL(tracking.PlaybackURL, c.effectiveWebRemixClient(), c.it.SessionSnapshot().Locale, "", &zeroRT)
	if err != nil {
		return err
	}
	var fmtPtr *int
	if itag > 0 {
		v := itag
		fmtPtr = &v
	}
	err = doStatsWithRetry(ctx, c, "playback start report", func(callCtx context.Context) (*http.Response, error) {
		return c.it.RegisterPlayback(
			callCtx,
			c.effectiveWebRemixClient(),
			statsURL,
			tracking.ClientPlaybackNonce,
			playlistID,
			formatStatsSeconds(posSec),
			nil,
			fmtPtr,
		)
	})
	if err == nil {
		c.markCPNUsed(tracking.ClientPlaybackNonce)
	}
	return err
}

// ReportWatchtime sends a watchtime progress/final segment to /api/stats/watchtime when authenticated.
func (c *Client) ReportWatchtime(ctx context.Context, tracking *extraction.PlaybackTrackingData, startSec, endSec, currentSec, realElapsedSec float64, itag int, final bool) error {
	return c.ReportWatchtimeWithState(ctx, tracking, startSec, endSec, currentSec, realElapsedSec, itag, final, "")
}

// ReportWatchtimeWithState sends a watchtime segment with an explicit player state ("playing" or "paused").
func (c *Client) ReportWatchtimeWithState(ctx context.Context, tracking *extraction.PlaybackTrackingData, startSec, endSec, currentSec, realElapsedSec float64, itag int, final bool, state string) error {
	if !c.IsAuthenticated() || tracking == nil {
		return nil
	}
	if strings.TrimSpace(tracking.WatchtimeURL) == "" || strings.TrimSpace(tracking.ClientPlaybackNonce) == "" {
		return nil
	}
	if state == "" {
		if final {
			state = "paused"
		} else {
			state = "playing"
		}
	}
	statsURL, err := prepareStatsURL(tracking.WatchtimeURL, c.effectiveWebRemixClient(), c.it.SessionSnapshot().Locale, state, nil)
	if err != nil {
		return err
	}
	if startSec < 0 {
		startSec = 0
	}
	if endSec < startSec {
		endSec = startSec
	}
	if currentSec < 0 {
		currentSec = 0
	}
	if realElapsedSec < 0 {
		realElapsedSec = 0
	}
	var fmtPtr *int
	if itag > 0 {
		v := itag
		fmtPtr = &v
	}
	return doStatsWithRetry(ctx, c, "watchtime report", func(callCtx context.Context) (*http.Response, error) {
		return c.it.RegisterWatchtimeWithSession(
			callCtx,
			c.effectiveWebRemixClient(),
			statsURL,
			tracking.ClientPlaybackNonce,
			formatStatsSeconds(startSec),
			formatStatsSeconds(endSec),
			formatStatsSeconds(currentSec),
			formatStatsSeconds(realElapsedSec),
			final,
			fmtPtr,
			c.it.SessionSnapshot(),
		)
	})
}

// History fetches the signed-in user's YouTube Music listening history (FEmusic_history).
func (c *Client) History(ctx context.Context) (HistoryPage, error) {
	if !c.IsAuthenticated() {
		return HistoryPage{}, ErrNotAuthenticated
	}
	page, err := doWithSessionRetry(ctx, c, func() (pages.BrowsePage, error) {
		return pages.GetBrowsePage(ctx, c.it, historyBrowseID, "", true)
	})
	if err != nil {
		return HistoryPage{}, err
	}
	sections := mapSections(page.Sections)
	tracks := flattenUniqueTracks(sections)

	if page.Continuation != nil && len(tracks) < 50 && ctx.Err() == nil {
		if next, nextErr := pages.MoreSections(ctx, c.it, *page.Continuation, true); nextErr == nil {
			incoming := mapSections(next.Sections)
			if len(incoming) > 0 {
				sections = MergeUniqueSections(sections, incoming)
				tracks = flattenUniqueTracks(sections)
			}
		}
	}

	return HistoryPage{
		Sections: sections,
		Tracks:   tracks,
	}, nil
}

func flattenUniqueTracks(sections []domain.Section) []domain.Track {
	seen := make(map[string]struct{})
	var tracks []domain.Track
	for _, sec := range sections {
		for _, item := range sec.Items {
			if item.Kind != domain.KindSong && item.Kind != domain.KindEpisode {
				continue
			}
			var tr domain.Track
			if item.Track != nil {
				tr = *item.Track
			} else {
				tr = domain.Track{
					ID:          item.ID,
					Title:       item.Title,
					Artists:     item.Artists,
					Album:       item.Album,
					Thumbnail:   item.Thumbnail,
					DurationSec: item.DurationSec,
					Explicit:    item.Explicit,
					IsEpisode:   item.Kind == domain.KindEpisode,
				}
			}
			if tr.ID == "" {
				continue
			}
			if _, dup := seen[tr.ID]; dup {
				continue
			}
			seen[tr.ID] = struct{}{}
			tracks = append(tracks, tr)
		}
	}
	return tracks
}

func formatStatsSeconds(sec float64) string {
	if sec < 0 {
		sec = 0
	}
	return strconv.FormatFloat(sec, 'f', 3, 64)
}
