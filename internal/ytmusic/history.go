package ytmusic

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/miukyo/innertubex"
	"github.com/miukyo/innertubex/extraction"
	"github.com/miukyo/innertubex/models"
	"github.com/miukyo/innertubex/models/response"
	"github.com/miukyo/innertubex/pages"

	"takt/internal/domain"
)

const (
	historyBrowseID       = "FEmusic_history"
	maxStatsDrainBytes    = 64 * 1024
	maxPlayerTrackingResp = 4 * 1024 * 1024
)

// HistoryPage holds mapped sections and deduplicated tracks returned by FEmusic_history.
type HistoryPage struct {
	Sections []domain.Section
	Tracks   []domain.Track
}

// ResolvePlaybackTracking returns authenticated WEB_REMIX playback tracking data for videoID.
// When stream was extracted via a non-WEB_REMIX or anonymous client (such as VISIONOS_SABR),
// it fetches fresh playbackTracking URLs via an authenticated WEB_REMIX /youtubei/v1/player call
// so watch history pings are accepted by YouTube Music.
func (c *Client) ResolvePlaybackTracking(ctx context.Context, videoID, playlistID string, stream *extraction.ExtractedStream) (*extraction.PlaybackTrackingData, error) {
	if !c.IsAuthenticated() {
		return nil, nil
	}
	vID := strings.TrimSpace(videoID)
	if vID == "" {
		return nil, nil
	}
	if stream != nil &&
		strings.EqualFold(stream.ClientName, models.ClientWebRemix.ClientName) &&
		stream.PlaybackTracking != nil &&
		strings.TrimSpace(stream.PlaybackTracking.PlaybackURL) != "" &&
		strings.TrimSpace(stream.PlaybackTracking.WatchtimeURL) != "" {
		cp := *stream.PlaybackTracking
		return &cp, nil
	}
	resp, err := c.it.Player(ctx, models.ClientWebRemix, vID, playlistID, nil, "", "", "")
	if err != nil {
		return nil, err
	}
	raw, err := innertubex.ReadTextLimited(resp, maxPlayerTrackingResp)
	if err != nil {
		return nil, err
	}
	var parsed response.PlayerResponse
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
		return nil, err
	}
	pt := parsed.PlaybackTracking
	if pt == nil {
		return nil, nil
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
	if out.PlaybackURL == "" && out.WatchtimeURL == "" {
		return nil, nil
	}
	return out, nil
}

func prepareStatsURL(rawURL string, client models.YouTubeClient, state string, rtSec *float64) (string, error) {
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
	if state != "" {
		q.Set("state", state)
	}
	if rtSec != nil {
		q.Set("rt", formatStatsSeconds(*rtSec))
	}
	u.RawQuery = q.Encode()
	return u.String(), nil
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
	statsURL, err := prepareStatsURL(tracking.PlaybackURL, models.ClientWebRemix, "", &zeroRT)
	if err != nil {
		return err
	}
	var fmtPtr *int
	if itag > 0 {
		v := itag
		fmtPtr = &v
	}
	resp, err := c.it.RegisterPlayback(
		ctx,
		models.ClientWebRemix,
		statsURL,
		tracking.ClientPlaybackNonce,
		playlistID,
		formatStatsSeconds(posSec),
		nil,
		fmtPtr,
	)
	if resp != nil {
		_, _ = innertubex.ReadTextLimited(resp, maxStatsDrainBytes)
	}
	if err != nil {
		return err
	}
	if resp == nil || resp.StatusCode < 200 || resp.StatusCode >= 300 {
		code := 0
		if resp != nil {
			code = resp.StatusCode
		}
		return fmt.Errorf("playback start report failed with HTTP %d", code)
	}
	return nil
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
	statsURL, err := prepareStatsURL(tracking.WatchtimeURL, models.ClientWebRemix, state, nil)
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
	resp, err := c.it.RegisterWatchtimeWithSession(
		ctx,
		models.ClientWebRemix,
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
	if resp != nil {
		_, _ = innertubex.ReadTextLimited(resp, maxStatsDrainBytes)
	}
	if err != nil {
		return err
	}
	if resp == nil || resp.StatusCode < 200 || resp.StatusCode >= 300 {
		code := 0
		if resp != nil {
			code = resp.StatusCode
		}
		return fmt.Errorf("watchtime report failed with HTTP %d", code)
	}
	return nil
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
