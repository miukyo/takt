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

	"github.com/miukyo/innertubex"
	"github.com/miukyo/innertubex/extraction"
)

// ErrUnsupportedStream is returned when innertubex returns a stream the pure-Go/native audio pipeline cannot decode.
var ErrUnsupportedStream = errors.New("stream format is not supported by pure-Go audio decoder")

const (
	signedInStreamProfile   = "WEB_REMIX"
	signedInFailureLimit    = 3
	signedInPause           = 30 * time.Minute
	freshVisitorDataTimeout = 4 * time.Second
	fallbackOverrideTimeout = 12 * time.Second
)

var fallbackOverrides = []struct{ id, clientName string }{
	{id: "VISIONOS", clientName: "VISIONOS"},
	{id: "TVHTML5_SAMSUNG", clientName: "TVHTML5"},
}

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
	ext := c.currentExtractor()
	if c == nil || ext == nil {
		return nil, errors.New("YouTube Music stream extractor is unavailable")
	}
	hints := extraction.DefaultContentHints()
	hints.AllowHLS = false
	hints.WantVideo = false

	signedOut := !c.hasSessionCookie()
	if !signedOut && c.shouldTrySignedInFirst(excludedClients) {
		signedHints := hints
		signedHints.PlaybackClientOverrideID = signedInStreamProfile
		stream, err := extractValidated(ctx, ext, videoID, signedHints, excludedClients)
		if err == nil {
			return stream, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if !errors.Is(err, innertubex.ErrSessionChanged) {
			profile := signedInStreamProfile
			var unsupported *UnsupportedStreamError
			if errors.As(err, &unsupported) && unsupported.ProfileID != "" {
				profile = unsupported.ProfileID
			}
			c.ReportStreamPlayable(profile, false)
		}
	}

	stream, err := extractAuto(ctx, ext, videoID, hints, excludedClients, signedOut)
	if errors.Is(err, innertubex.ErrSessionChanged) && ctx.Err() == nil {
		signedOut = !c.hasSessionCookie()
		ext = c.currentExtractor()
		stream, err = extractAuto(ctx, ext, videoID, hints, excludedClients, signedOut)
	}
	if err == nil {
		return stream, nil
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if c.it != nil && shouldRecoverResolveError(err) {
		recStream, recErr := c.recoverAudioStream(ctx, videoID, hints, excludedClients, err)
		if recErr == nil && recStream != nil {
			return recStream, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
	}
	return nil, err
}

func extractValidated(
	ctx context.Context,
	ext *extraction.InnerTubeExtractor,
	videoID string,
	hints extraction.ContentHints,
	excluded map[string]bool,
) (*extraction.ExtractedStream, error) {
	stream, err := ext.Extract(ctx, videoID, hints, excluded, extraction.AudioQualityMP4, "")
	if err != nil {
		return nil, err
	}
	if err := validateAudioStream(stream, videoID); err != nil {
		return nil, err
	}
	return stream, nil
}

func extractAuto(
	ctx context.Context,
	ext *extraction.InnerTubeExtractor,
	videoID string,
	hints extraction.ContentHints,
	excluded map[string]bool,
	avoidWebRemixSabrFirst bool,
) (*extraction.ExtractedStream, error) {
	if avoidWebRemixSabrFirst && !excluded["WEB_REMIX_SABR"] {
		firstExcluded := maps.Clone(excluded)
		if firstExcluded == nil {
			firstExcluded = make(map[string]bool, 1)
		}
		firstExcluded["WEB_REMIX_SABR"] = true
		stream, err := extractValidated(ctx, ext, videoID, hints, firstExcluded)
		if err == nil {
			return stream, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
	}
	return extractValidated(ctx, ext, videoID, hints, excluded)
}

func shouldRecoverResolveError(err error) bool {
	var resolveErr *extraction.StreamResolveError
	if !errors.As(err, &resolveErr) {
		return false
	}
	return resolveErr.Reason == extraction.ReasonUnavailable || resolveErr.Reason == extraction.ReasonNoPlayableStream
}

func isUnavailableResolveError(err error) bool {
	var resolveErr *extraction.StreamResolveError
	return errors.As(err, &resolveErr) && resolveErr.Reason == extraction.ReasonUnavailable
}

func isOverrideExcluded(excluded map[string]bool, manifestID, clientName string) bool {
	return excluded[manifestID] || excluded[clientName] || excluded[manifestID+"__nopo"] || excluded[manifestID+"__po"]
}

func (c *Client) recoverAudioStream(
	ctx context.Context,
	videoID string,
	hints extraction.ContentHints,
	excludedClients map[string]bool,
	origErr error,
) (*extraction.ExtractedStream, error) {
	iso := c.it.CreateIsolatedSession(false)
	defer iso.Close()
	iso.SetVisitorData("")
	vdCtx, vdCancel := context.WithTimeout(ctx, freshVisitorDataTimeout)
	_, _ = iso.FetchFreshVisitorData(vdCtx)
	vdCancel()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}

	isoExt := c.newExtractorFor(iso)
	candidates := []string{videoID}
	if isUnavailableResolveError(origErr) {
		repID, repErr := iso.CurrentMusicVideoID(ctx, videoID)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if repErr == nil && repID != "" && repID != videoID {
			candidates = []string{repID, videoID}
		}
	}

	for _, targetID := range candidates {
		stream, err := extractAuto(ctx, isoExt, targetID, hints, excludedClients, true)
		if err != nil && ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if err == nil && stream != nil {
			if targetID == videoID {
				c.resetExtractor()
			}
			return stream, nil
		}
		for _, ov := range fallbackOverrides {
			if isOverrideExcluded(excludedClients, ov.id, ov.clientName) {
				continue
			}
			ovHints := hints
			ovHints.PlaybackClientOverrideID = ov.id
			ovCtx, ovCancel := context.WithTimeout(ctx, fallbackOverrideTimeout)
			stream, err = extractValidated(ovCtx, isoExt, targetID, ovHints, excludedClients)
			ovCancel()
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if err == nil && stream != nil {
				if targetID == videoID {
					c.resetExtractor()
				}
				return stream, nil
			}
		}
	}
	return nil, origErr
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
