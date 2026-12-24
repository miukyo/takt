package ytmusic

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"strings"

	"github.com/miukyo/innertubex/extraction"
)

// ErrUnsupportedStream is returned when innertubex returns an HLS or non-playable stream.
var ErrUnsupportedStream = errors.New("stream format is not supported by pure-Go audio decoder")

// ResolveAudioStream resolves a playable MP4/AAC audio stream (direct or SABR) without HLS.
// When signed out, it avoids WEB_REMIX_SABR first because that client can halt around ~1 minute
// with attestation-required status when no PO token is supplied.
func (c *Client) ResolveAudioStream(ctx context.Context, videoID string, excludedClients map[string]bool) (*extraction.ExtractedStream, error) {
	if strings.TrimSpace(videoID) == "" {
		return nil, errors.New("missing video ID")
	}
	hints := extraction.DefaultContentHints()
	hints.AllowHLS = false
	hints.WantVideo = false

	var stream *extraction.ExtractedStream
	var err error
	signedOut := strings.TrimSpace(c.it.SessionSnapshot().Cookie) == ""
	if signedOut && !excludedClients["WEB_REMIX_SABR"] {
		firstExcluded := maps.Clone(excludedClients)
		if firstExcluded == nil {
			firstExcluded = make(map[string]bool, 1)
		}
		firstExcluded["WEB_REMIX_SABR"] = true
		stream, err = c.extractor.Extract(ctx, videoID, hints, firstExcluded, extraction.AudioQualityMP4, "")
		if err != nil && ctx.Err() == nil {
			stream, err = c.extractor.Extract(ctx, videoID, hints, excludedClients, extraction.AudioQualityMP4, "")
		}
	} else {
		stream, err = c.extractor.Extract(ctx, videoID, hints, excludedClients, extraction.AudioQualityMP4, "")
	}
	if err != nil {
		return nil, err
	}
	if stream == nil {
		return nil, fmt.Errorf("no stream returned for %s", videoID)
	}
	if strings.EqualFold(stream.MimeType, "application/x-mpegURL") {
		return nil, ErrUnsupportedStream
	}
	if stream.SabrBootstrap == nil && stream.AudioURL == "" {
		return nil, fmt.Errorf("empty audio stream URL for %s", videoID)
	}
	return stream, nil
}

// IsAllowedMediaURL verifies that a media URL or redirect target uses HTTPS on a YouTube/GoogleVideo host.
func IsAllowedMediaURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	host := strings.ToLower(u.Hostname())
	port := u.Port()
	isHost := host == "googlevideo.com" || strings.HasSuffix(host, ".googlevideo.com") ||
		host == "youtube.com" || strings.HasSuffix(host, ".youtube.com")
	return strings.EqualFold(u.Scheme, "https") &&
		(port == "" || port == "443") &&
		u.User == nil &&
		isHost &&
		u.EscapedPath() == "/videoplayback"
}
