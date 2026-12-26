package ytmusic

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/miukyo/innertubex/extraction"
)

// ErrUnsupportedStream is returned when innertubex returns a stream the pure-Go/native audio pipeline cannot decode.
var ErrUnsupportedStream = errors.New("stream format is not supported by pure-Go audio decoder")

const (
	signedInStreamProfile = "WEB_REMIX"
	signedInFailureLimit  = 3
	signedInPause         = 30 * time.Minute
)

// UnsupportedStreamError identifies a stream whose container or codec cannot be decoded locally.
type UnsupportedStreamError struct {
	ProfileID  string
	ClientName string
	Codec      string
	Reason     string
}

func (e *UnsupportedStreamError) Error() string {
	reason := strings.TrimSpace(e.Reason)
	if reason == "" {
		reason = "unsupported audio stream"
	}
	if e.ProfileID != "" {
		return fmt.Sprintf("%s: %s (via %s)", ErrUnsupportedStream, reason, e.ProfileID)
	}
	if e.ClientName != "" {
		return fmt.Sprintf("%s: %s (via %s)", ErrUnsupportedStream, reason, e.ClientName)
	}
	return fmt.Sprintf("%s: %s", ErrUnsupportedStream, reason)
}

func (e *UnsupportedStreamError) Unwrap() error { return ErrUnsupportedStream }

// ResolveAudioStream resolves a playable MP4/AAC-LC audio stream (direct or SABR) without HLS.
// Signed-in accounts first try WEB_REMIX for higher-quality account streams, with automatic
// cooldown after repeated failures. Signed-out requests avoid WEB_REMIX_SABR first because
// that client can halt around ~1 minute with attestation-required status when no PO token is supplied.
func (c *Client) ResolveAudioStream(ctx context.Context, videoID string, excludedClients map[string]bool) (*extraction.ExtractedStream, error) {
	if strings.TrimSpace(videoID) == "" {
		return nil, errors.New("missing video ID")
	}
	if c == nil || c.extractor == nil {
		return nil, errors.New("YouTube Music stream extractor is unavailable")
	}
	hints := extraction.DefaultContentHints()
	hints.AllowHLS = false
	hints.WantVideo = false

	signedOut := !c.hasSessionCookie()
	if !signedOut && c.shouldTrySignedInFirst(excludedClients) {
		signedHints := hints
		signedHints.PlaybackClientOverrideID = signedInStreamProfile
		stream, err := c.extractor.Extract(ctx, videoID, signedHints, excludedClients, extraction.AudioQualityMP4, "")
		if err == nil {
			err = validateAudioStream(stream, videoID)
		}
		if err == nil {
			return stream, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		profile := signedInStreamProfile
		var unsupported *UnsupportedStreamError
		if errors.As(err, &unsupported) && unsupported.ProfileID != "" {
			profile = unsupported.ProfileID
		}
		c.ReportStreamPlayable(profile, false)
	}

	var stream *extraction.ExtractedStream
	var err error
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
	if err := validateAudioStream(stream, videoID); err != nil {
		return nil, err
	}
	return stream, nil
}

func (c *Client) hasSessionCookie() bool {
	return c != nil && c.it != nil && strings.TrimSpace(c.it.SessionSnapshot().Cookie) != ""
}

func isSignedInProfile(profileID string) bool {
	profileID = strings.TrimSpace(profileID)
	return profileID == signedInStreamProfile || strings.HasPrefix(profileID, signedInStreamProfile+"__")
}

func (c *Client) shouldTrySignedInFirst(excludedClients map[string]bool) bool {
	if c == nil || c.extractor == nil || !c.hasSessionCookie() {
		return false
	}
	c.streamMu.Lock()
	paused := time.Now().Before(c.signedInPausedUntil)
	c.streamMu.Unlock()
	if paused {
		return false
	}
	for profile := range excludedClients {
		if isSignedInProfile(profile) {
			return false
		}
	}
	return true
}

// ReportStreamPlayable records whether a WEB_REMIX stream actually opened and played.
// Repeated failures temporarily pause signed-in-first resolution to avoid paying for it on every track.
func (c *Client) ReportStreamPlayable(profileID string, playable bool) {
	if c == nil || !isSignedInProfile(profileID) {
		return
	}
	c.streamMu.Lock()
	defer c.streamMu.Unlock()
	if playable {
		c.signedInFailures = 0
		return
	}
	c.signedInFailures++
	if c.signedInFailures >= signedInFailureLimit {
		c.signedInFailures = 0
		c.signedInPausedUntil = time.Now().Add(signedInPause)
	}
}

func validateAudioStream(stream *extraction.ExtractedStream, videoID string) error {
	if stream == nil {
		return fmt.Errorf("no stream returned for %s", videoID)
	}
	if reason, codec := unsupportedAudioStreamReason(stream); reason != "" {
		return &UnsupportedStreamError{
			ProfileID:  stream.ProfileID,
			ClientName: stream.ClientName,
			Codec:      codec,
			Reason:     reason,
		}
	}
	if stream.SabrBootstrap == nil && strings.TrimSpace(stream.AudioURL) == "" {
		return fmt.Errorf("empty audio stream URL for %s", videoID)
	}
	return nil
}

func unsupportedAudioStreamReason(stream *extraction.ExtractedStream) (reason, codec string) {
	mime := baseAudioMimeType(stream.MimeType)
	switch mime {
	case "application/x-mpegurl", "application/vnd.apple.mpegurl", "audio/mpegurl":
		return "HLS manifests are not supported", ""
	}
	if mime != "" && mime != "audio/mp4" && mime != "audio/m4a" && mime != "audio/x-m4a" {
		return "container " + mime, ""
	}
	codecs := strings.TrimSpace(stream.Codecs)
	if codecs == "" {
		codecs = codecsFromMime(stream.MimeType)
	}
	if codecs != "" && !audioCodecsSupported(codecs) {
		return "codec " + codecs, codecs
	}
	return "", ""
}

func baseAudioMimeType(mime string) string {
	base, _, _ := strings.Cut(mime, ";")
	return strings.ToLower(strings.TrimSpace(base))
}

func codecsFromMime(mime string) string {
	lower := strings.ToLower(mime)
	idx := strings.Index(lower, "codecs=")
	if idx < 0 {
		return ""
	}
	value := strings.TrimSpace(mime[idx+len("codecs="):])
	if value == "" {
		return ""
	}
	if value[0] == '"' || value[0] == '\'' {
		quote := value[0]
		if end := strings.IndexByte(value[1:], quote); end >= 0 {
			return value[1 : 1+end]
		}
		return strings.Trim(value[1:], `"'`)
	}
	if end := strings.IndexAny(value, "; "); end >= 0 {
		value = value[:end]
	}
	return strings.Trim(value, `"'`)
}

func audioCodecsSupported(codecs string) bool {
	for _, raw := range strings.Split(codecs, ",") {
		codec := strings.ToLower(strings.TrimSpace(raw))
		if codec == "" {
			continue
		}
		if !isAACLCCodec(codec) {
			return false
		}
	}
	return true
}

func isAACLCCodec(codec string) bool {
	rest, ok := strings.CutPrefix(codec, "mp4a.40.")
	if !ok {
		return false
	}
	objectType, err := strconv.Atoi(rest)
	return err == nil && objectType == 2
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
