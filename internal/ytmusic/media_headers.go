package ytmusic

import (
	"maps"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/miukyo/innertubex/extraction"
	"github.com/miukyo/innertubex/models"
)

const (
	youtubeOrigin       = "https://www.youtube.com"
	youtubeReferer      = youtubeOrigin + "/"
	mediaRangeBytes     = int64(1024 * 1024)
	narrowRangeBytes    = int64(512 * 1024)
	maxStreamHeaderCopy = 16
)

// MediaHeadersFor returns HTTP headers tailored to the InnerTube client that
// minted stream.AudioURL. It preserves any headers already set on stream and
// avoids Go net/http falling back to "Go-http-client/2.0" on googlevideo.com
// URLs where innertubex intentionally leaves stream.Headers empty.
func MediaHeadersFor(stream *extraction.ExtractedStream) map[string]string {
	if stream == nil {
		return nil
	}
	var out map[string]string
	if len(stream.Headers) > 0 {
		out = maps.Clone(stream.Headers)
		for k, v := range out {
			if strings.EqualFold(k, "User-Agent") && strings.TrimSpace(v) != "" {
				return out
			}
		}
	}

	rawURL := strings.TrimSpace(stream.AudioURL)
	var (
		clientParam string
		clientVer   string
	)
	if u, err := url.Parse(rawURL); err == nil {
		q := u.Query()
		clientParam = strings.ToUpper(strings.TrimSpace(q.Get("c")))
		clientVer = strings.TrimSpace(q.Get("cver"))
	}
	if clientParam == "" && !IsAllowedMediaURL(rawURL) {
		return out
	}

	clientName := clientParam
	if clientName == "" {
		clientName = strings.ToUpper(strings.TrimSpace(stream.ClientName))
	}
	profileID := strings.ToUpper(strings.TrimSpace(stream.ProfileID))

	var (
		ua      string
		origin  string
		referer string
	)
	switch {
	case clientName == "VISIONOS" || strings.HasPrefix(profileID, "VISIONOS"):
		if clientVer == "0.1" || strings.HasPrefix(profileID, "VISIONOS_0_1") {
			ua = models.ClientVisionOS01.UserAgent
		} else {
			ua = models.ClientVisionOS.UserAgent
		}
	case clientName == "ANDROID_VR":
		switch clientVer {
		case "1.43.32":
			ua = models.ClientAndroidVR14332.UserAgent
		case "1.61.48":
			ua = models.ClientAndroidVR16148.UserAgent
		default:
			ua = models.ClientAndroidVR16510.UserAgent
		}
	case strings.HasPrefix(clientName, "TVHTML5"):
		ua = models.ClientTVHTML5.UserAgent
		origin = youtubeOrigin
		referer = youtubeReferer
	case clientName == "WEB_REMIX":
		ua = models.ClientWebRemix.UserAgent
		origin = models.OriginYouTubeMusic
		referer = models.RefererYouTubeMusic
	case clientName == "MWEB" || strings.HasPrefix(clientName, "WEB"):
		ua = models.ClientWeb.UserAgent
		origin = youtubeOrigin
		referer = youtubeReferer
	default:
		// Native fallback (IOS, ANDROID, ANDROID_MUSIC, or unrecognized c= on googlevideo.com):
		// send a native client UA without browser Origin/Referer headers.
		ua = models.ClientVisionOS01.UserAgent
	}

	if out == nil {
		out = make(map[string]string, maxStreamHeaderCopy)
	}
	out["User-Agent"] = ua
	if origin != "" {
		out["Origin"] = origin
		out["Referer"] = referer
	}
	return out
}

// RangeChunkBytesFor returns the largest single Range span googlevideo reliably
// serves for rawURL's minting client, mirroring BitChord's PlayerClient.rangeBytesFor.
// Returns 0 for non-googlevideo URLs.
func RangeChunkBytesFor(rawURL string) int64 {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return 0
	}
	host := strings.ToLower(u.Hostname())
	if host != "googlevideo.com" && !strings.HasSuffix(host, ".googlevideo.com") {
		return 0
	}
	c := strings.ToUpper(strings.TrimSpace(u.Query().Get("c")))
	if c == "ANDROID_VR" || strings.HasPrefix(c, "TVHTML5_SIMPLY") {
		return narrowRangeBytes
	}
	return mediaRangeBytes
}

// ContentLengthFromURL parses the `clen` query parameter from a media URL if present.
func ContentLengthFromURL(rawURL string) int64 {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return 0
	}
	raw := strings.TrimSpace(u.Query().Get("clen"))
	if raw == "" {
		return 0
	}
	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || n <= 0 {
		return 0
	}
	return n
}

// StreamURLExpiry parses the `expire` unix-seconds query parameter from a media URL.
func StreamURLExpiry(rawURL string) (time.Time, bool) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return time.Time{}, false
	}
	raw := strings.TrimSpace(u.Query().Get("expire"))
	if raw == "" {
		return time.Time{}, false
	}
	secs, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || secs <= 0 {
		return time.Time{}, false
	}
	return time.Unix(secs, 0), true
}
