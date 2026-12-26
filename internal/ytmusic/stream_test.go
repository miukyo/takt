package ytmusic

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/miukyo/innertubex/extraction"
)

func TestValidateAudioStreamCodecsAndContainers(t *testing.T) {
	tests := []struct {
		name        string
		stream      *extraction.ExtractedStream
		wantErr     bool
		unsupported bool
		wantProfile string
	}{
		{
			name: "aac lc",
			stream: &extraction.ExtractedStream{
				AudioURL:  "https://example.googlevideo.com/videoplayback",
				MimeType:  "audio/mp4",
				Codecs:    "mp4a.40.2",
				ProfileID: "ANDROID_VR__nopo",
			},
		},
		{
			name: "aac lc with leading zero object type",
			stream: &extraction.ExtractedStream{
				AudioURL: "https://example.googlevideo.com/videoplayback",
				MimeType: "audio/mp4",
				Codecs:   "mp4a.40.02",
			},
		},
		{
			name: "aac lc in mime only",
			stream: &extraction.ExtractedStream{
				AudioURL: "https://example.googlevideo.com/videoplayback",
				MimeType: `audio/mp4; codecs="mp4a.40.2"`,
			},
		},
		{
			name: "he aac",
			stream: &extraction.ExtractedStream{
				AudioURL:  "https://example.googlevideo.com/videoplayback",
				MimeType:  "audio/mp4",
				Codecs:    "mp4a.40.5",
				ProfileID: "WEB_REMIX_SABR__nopo",
			},
			wantErr:     true,
			unsupported: true,
			wantProfile: "WEB_REMIX_SABR__nopo",
		},
		{
			name: "he aac v2",
			stream: &extraction.ExtractedStream{
				AudioURL: "https://example.googlevideo.com/videoplayback",
				MimeType: "audio/mp4",
				Codecs:   "mp4a.40.29",
			},
			wantErr:     true,
			unsupported: true,
		},
		{
			name: "he aac only in mime",
			stream: &extraction.ExtractedStream{
				AudioURL: "https://example.googlevideo.com/videoplayback",
				MimeType: `audio/mp4; codecs="mp4a.40.5"`,
			},
			wantErr:     true,
			unsupported: true,
		},
		{
			name: "webm opus",
			stream: &extraction.ExtractedStream{
				AudioURL: "https://example.googlevideo.com/videoplayback",
				MimeType: "audio/webm",
				Codecs:   "opus",
			},
			wantErr:     true,
			unsupported: true,
		},
		{
			name: "hls manifest",
			stream: &extraction.ExtractedStream{
				AudioURL: "https://example.googlevideo.com/videoplayback",
				MimeType: "application/x-mpegURL",
			},
			wantErr:     true,
			unsupported: true,
		},
		{
			name: "missing url",
			stream: &extraction.ExtractedStream{
				MimeType: "audio/mp4",
				Codecs:   "mp4a.40.2",
			},
			wantErr: true,
		},
		{
			name:    "nil stream",
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validateAudioStream(tt.stream, "vid12345678")
			if (err != nil) != tt.wantErr {
				t.Fatalf("validateAudioStream error = %v, wantErr %v", err, tt.wantErr)
			}
			if !tt.unsupported {
				if errors.Is(err, ErrUnsupportedStream) {
					t.Fatalf("did not expect ErrUnsupportedStream, got %v", err)
				}
				return
			}
			if !errors.Is(err, ErrUnsupportedStream) {
				t.Fatalf("expected ErrUnsupportedStream, got %v", err)
			}
			var unsupported *UnsupportedStreamError
			if !errors.As(err, &unsupported) {
				t.Fatalf("expected UnsupportedStreamError, got %T", err)
			}
			if tt.wantProfile != "" && unsupported.ProfileID != tt.wantProfile {
				t.Fatalf("ProfileID = %q, want %q", unsupported.ProfileID, tt.wantProfile)
			}
		})
	}
}

func TestSignedInFirstCooldownAndExclusions(t *testing.T) {
	c := newClientWithHTTP(&http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return nil, errors.New("unexpected network call")
	})})
	if c.shouldTrySignedInFirst(nil) {
		t.Fatal("signed-out client must not try signed-in-first")
	}
	if err := c.SetAuthSession("SAPISID=sap; SID=sid", "", "", "0"); err != nil {
		t.Fatalf("SetAuthSession: %v", err)
	}
	if !c.shouldTrySignedInFirst(nil) {
		t.Fatal("signed-in client should try signed-in-first")
	}
	if c.shouldTrySignedInFirst(map[string]bool{"WEB_REMIX__nopo": true}) {
		t.Fatal("excluded signed-in profile must disable signed-in-first")
	}
	if c.shouldTrySignedInFirst(map[string]bool{"WEB_REMIX": true}) {
		t.Fatal("excluded signed-in client must disable signed-in-first")
	}
	if !c.shouldTrySignedInFirst(map[string]bool{"WEB_REMIX_SABR": true}) {
		t.Fatal("excluding WEB_REMIX_SABR must not disable signed-in WEB_REMIX override")
	}

	c.ReportStreamPlayable("ANDROID_VR__nopo", false)
	c.ReportStreamPlayable("ANDROID_VR__nopo", false)
	c.ReportStreamPlayable("ANDROID_VR__nopo", false)
	if !c.shouldTrySignedInFirst(nil) {
		t.Fatal("other clients' failures must not pause signed-in-first")
	}

	c.ReportStreamPlayable("WEB_REMIX__nopo", false)
	c.ReportStreamPlayable("WEB_REMIX__po", false)
	if !c.shouldTrySignedInFirst(nil) {
		t.Fatal("two signed-in failures should not pause yet")
	}
	c.ReportStreamPlayable("WEB_REMIX", false)
	if c.shouldTrySignedInFirst(nil) {
		t.Fatal("three signed-in failures should pause signed-in-first")
	}
	c.streamMu.Lock()
	pausedUntil := c.signedInPausedUntil
	c.signedInPausedUntil = time.Now().Add(-time.Second)
	c.signedInFailures = 2
	c.streamMu.Unlock()
	if pausedUntil.Before(time.Now()) {
		t.Fatal("expected cooldown deadline in the future")
	}
	if !c.shouldTrySignedInFirst(nil) {
		t.Fatal("expired cooldown should allow signed-in-first again")
	}
	c.ReportStreamPlayable("WEB_REMIX__nopo", true)
	c.ReportStreamPlayable("WEB_REMIX__nopo", false)
	c.ReportStreamPlayable("WEB_REMIX__nopo", false)
	if !c.shouldTrySignedInFirst(nil) {
		t.Fatal("playable report should reset consecutive failure count")
	}

	c.ClearAuthSession()
	if c.shouldTrySignedInFirst(nil) {
		t.Fatal("cleared auth must not try signed-in-first")
	}
}

func testWatchHTML(visitorData string) string {
	return `<html><script>ytcfg.set({"INNERTUBE_CLIENT_VERSION":"2.20260708.00.00","VISITOR_DATA":"` + visitorData + `","PLAYER_JS_URL":"/s/player/abcd1234/player_ias.vflset/en_US/base.js"});var playerConfig={"signatureTimestamp":20123};</script></html>`
}

func testSWData(visitorData string) string {
	return ")]}'\n" + `[[null,null,[[["","","","","","","","","","","","","","` + visitorData + `"]]]]]`
}

func testMP4PlayerResponse(videoID string) string {
	b, _ := json.Marshal(map[string]any{
		"playabilityStatus": map[string]any{"status": "OK"},
		"videoDetails": map[string]any{
			"videoId":       videoID,
			"lengthSeconds": "180",
		},
		"streamingData": map[string]any{
			"expiresInSeconds": "21600",
			"adaptiveFormats": []map[string]any{
				{
					"itag":            140,
					"mimeType":        `audio/mp4; codecs="mp4a.40.2"`,
					"bitrate":         130500,
					"audioSampleRate": "44100",
					"contentLength":   "2800000",
					"url":             "https://rr1.googlevideo.com/videoplayback?itag=140&expire=2000000000",
				},
			},
		},
	})
	return string(b)
}

func testPlayabilityErrorResponse(videoID, status, reason string, ageReason *int) string {
	ps := map[string]any{"status": status, "reason": reason}
	if ageReason != nil {
		ps["desktopLegacyAgeGateReason"] = *ageReason
	}
	b, _ := json.Marshal(map[string]any{
		"playabilityStatus": ps,
		"videoDetails":      map[string]any{"videoId": videoID},
	})
	return string(b)
}

func testHTTPResponse(status int, contentType, body string) *http.Response {
	hdr := make(http.Header)
	if contentType != "" {
		hdr.Set("Content-Type", contentType)
	}
	return &http.Response{
		StatusCode: status,
		Header:     hdr,
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}

type decodedPlayerReq struct {
	VideoID string `json:"videoId"`
	Context struct {
		Client struct {
			ClientName    string `json:"clientName"`
			ClientVersion string `json:"clientVersion"`
			VisitorData   string `json:"visitorData"`
			DeviceModel   string `json:"deviceModel"`
		} `json:"client"`
	} `json:"context"`
}

func TestResolveAudioStreamRecoversFromUnavailableWithFreshAnonymousSession(t *testing.T) {
	var sawFreshAnon atomic.Bool
	var swCalls atomic.Int32
	hc := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		switch {
		case r.URL.Path == "/sw.js_data":
			swCalls.Add(1)
			return testHTTPResponse(http.StatusOK, "application/json", testSWData("FRESH_VD")), nil
		case strings.HasPrefix(r.URL.Path, "/watch"):
			return testHTTPResponse(http.StatusOK, "text/html", testWatchHTML("STALE_VD")), nil
		case strings.HasPrefix(r.URL.Path, "/embed/"):
			return testHTTPResponse(http.StatusNotFound, "text/plain", ""), nil
		case strings.HasSuffix(r.URL.Path, "/navigation/resolve_url"):
			return testHTTPResponse(http.StatusOK, "application/json", `{}`), nil
		case strings.HasSuffix(r.URL.Path, "/youtubei/v1/player"):
			var req decodedPlayerReq
			_ = json.NewDecoder(r.Body).Decode(&req)
			cookie := r.Header.Get("Cookie")
			if cookie == "" && req.Context.Client.VisitorData == "FRESH_VD" {
				sawFreshAnon.Store(true)
				return testHTTPResponse(http.StatusOK, "application/json", testMP4PlayerResponse(req.VideoID)), nil
			}
			return testHTTPResponse(http.StatusOK, "application/json", testPlayabilityErrorResponse(req.VideoID, "UNPLAYABLE", "Sign in to confirm you're not a bot", nil)), nil
		default:
			return testHTTPResponse(http.StatusNotFound, "text/plain", ""), nil
		}
	})}

	c := newClientWithHTTP(hc)
	defer c.Close()
	if err := c.SetAuthSession("SAPISID=sap; SID=sid", "", "", "0"); err != nil {
		t.Fatalf("SetAuthSession: %v", err)
	}
	c.it.SetVisitorData("STALE_VD")
	origExt := c.currentExtractor()

	stream, err := c.ResolveAudioStream(context.Background(), "vid12345678", nil)
	if err != nil {
		t.Fatalf("ResolveAudioStream error = %v, want recovery", err)
	}
	if stream == nil || stream.VideoID != "vid12345678" {
		t.Fatalf("unexpected stream: %+v", stream)
	}
	if !sawFreshAnon.Load() || swCalls.Load() == 0 {
		t.Fatalf("expected fresh anonymous visitor recovery (sawFreshAnon=%v swCalls=%d)", sawFreshAnon.Load(), swCalls.Load())
	}
	if c.currentExtractor() == origExt {
		t.Fatal("expected c.resetExtractor() to replace poisoned extractor")
	}
}

func TestResolveAudioStreamRecoversReplacementVideoIDWithFullBudget(t *testing.T) {
	var mu sync.Mutex
	newIDAttempts := 0
	hc := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		switch {
		case r.URL.Path == "/sw.js_data":
			return testHTTPResponse(http.StatusOK, "application/json", testSWData("FRESH_VD")), nil
		case strings.HasPrefix(r.URL.Path, "/watch"):
			return testHTTPResponse(http.StatusOK, "text/html", testWatchHTML("INIT_VD")), nil
		case strings.HasPrefix(r.URL.Path, "/embed/"):
			return testHTTPResponse(http.StatusNotFound, "text/plain", ""), nil
		case strings.HasSuffix(r.URL.Path, "/navigation/resolve_url"):
			return testHTTPResponse(http.StatusOK, "application/json", `{"endpoint":{"watchEndpoint":{"videoId":"newVid67890"}}}`), nil
		case strings.HasSuffix(r.URL.Path, "/youtubei/v1/player"):
			var req decodedPlayerReq
			_ = json.NewDecoder(r.Body).Decode(&req)
			if req.VideoID == "oldVid12345" {
				return testHTTPResponse(http.StatusOK, "application/json", testPlayabilityErrorResponse(req.VideoID, "ERROR", "Video unavailable", nil)), nil
			}
			mu.Lock()
			newIDAttempts++
			n := newIDAttempts
			mu.Unlock()
			if n <= 1 {
				return testHTTPResponse(http.StatusOK, "application/json", testPlayabilityErrorResponse(req.VideoID, "UNPLAYABLE", "Not available", nil)), nil
			}
			return testHTTPResponse(http.StatusOK, "application/json", testMP4PlayerResponse(req.VideoID)), nil
		default:
			return testHTTPResponse(http.StatusNotFound, "text/plain", ""), nil
		}
	})}

	c := newClientWithHTTP(hc)
	defer c.Close()
	c.it.SetVisitorData("INIT_VD")

	stream, err := c.ResolveAudioStream(context.Background(), "oldVid12345", nil)
	if err != nil {
		t.Fatalf("ResolveAudioStream error = %v, want replacement recovery", err)
	}
	if stream == nil || stream.VideoID != "newVid67890" {
		t.Fatalf("expected replacement VideoID newVid67890, got %+v", stream)
	}
}

func TestResolveAudioStreamRecoversViaFallbackOverrideWhenAutoUnavailable(t *testing.T) {
	newMock := func(allowVisionOS, allowSamsung bool, hitVisionOS, hitSamsung *atomic.Bool) *http.Client {
		return &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			switch {
			case r.URL.Path == "/sw.js_data":
				return testHTTPResponse(http.StatusOK, "application/json", testSWData("FRESH_VD")), nil
			case strings.HasPrefix(r.URL.Path, "/watch"):
				return testHTTPResponse(http.StatusOK, "text/html", testWatchHTML("INIT_VD")), nil
			case strings.HasPrefix(r.URL.Path, "/embed/"):
				return testHTTPResponse(http.StatusNotFound, "text/plain", ""), nil
			case strings.HasSuffix(r.URL.Path, "/navigation/resolve_url"):
				return testHTTPResponse(http.StatusOK, "application/json", `{}`), nil
			case strings.HasSuffix(r.URL.Path, "/youtubei/v1/player"):
				var req decodedPlayerReq
				_ = json.NewDecoder(r.Body).Decode(&req)
				isVisionOS := req.Context.Client.ClientName == "VISIONOS" && req.Context.Client.ClientVersion == "1.02"
				isSamsung := req.Context.Client.ClientName == "TVHTML5" && req.Context.Client.DeviceModel == "UKS9800"
				if isVisionOS {
					hitVisionOS.Store(true)
					if allowVisionOS {
						return testHTTPResponse(http.StatusOK, "application/json", testMP4PlayerResponse(req.VideoID)), nil
					}
				}
				if isSamsung {
					hitSamsung.Store(true)
					if allowSamsung {
						return testHTTPResponse(http.StatusOK, "application/json", testMP4PlayerResponse(req.VideoID)), nil
					}
				}
				return testHTTPResponse(http.StatusOK, "application/json", testPlayabilityErrorResponse(req.VideoID, "UNPLAYABLE", "Video unavailable", nil)), nil
			default:
				return testHTTPResponse(http.StatusNotFound, "text/plain", ""), nil
			}
		})}
	}

	var hitV, hitS atomic.Bool
	c1 := newClientWithHTTP(newMock(true, true, &hitV, &hitS))
	defer c1.Close()
	c1.it.SetVisitorData("INIT_VD")
	s1, err := c1.ResolveAudioStream(context.Background(), "vid12345678", nil)
	if err != nil {
		t.Fatalf("VISIONOS override failed: %v", err)
	}
	if s1.ProfileID != "VISIONOS__nopo" {
		t.Fatalf("ProfileID = %q, want VISIONOS__nopo", s1.ProfileID)
	}

	hitV.Store(false)
	hitS.Store(false)
	c2 := newClientWithHTTP(newMock(false, true, &hitV, &hitS))
	defer c2.Close()
	c2.it.SetVisitorData("INIT_VD")
	s2, err := c2.ResolveAudioStream(context.Background(), "vid12345678", map[string]bool{"VISIONOS": true})
	if err != nil {
		t.Fatalf("TVHTML5_SAMSUNG override failed: %v", err)
	}
	if hitV.Load() {
		t.Fatal("excluded VISIONOS override must not be attempted")
	}
	if s2.ProfileID != "TVHTML5_SAMSUNG__nopo" {
		t.Fatalf("ProfileID = %q, want TVHTML5_SAMSUNG__nopo", s2.ProfileID)
	}

	hitV.Store(false)
	hitS.Store(false)
	c3 := newClientWithHTTP(newMock(true, true, &hitV, &hitS))
	defer c3.Close()
	c3.it.SetVisitorData("INIT_VD")
	_, err = c3.ResolveAudioStream(context.Background(), "vid12345678", map[string]bool{"VISIONOS": true, "TVHTML5_SAMSUNG": true})
	if err == nil {
		t.Fatal("expected error when both fallback overrides are excluded")
	}
	if hitV.Load() || hitS.Load() {
		t.Fatalf("excluded overrides must not be called (visionOS=%v samsung=%v)", hitV.Load(), hitS.Load())
	}
}

func TestResolveAudioStreamDoesNotRecoverAgeRestricted(t *testing.T) {
	var swCalls atomic.Int32
	ageReason := 1
	hc := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		switch {
		case r.URL.Path == "/sw.js_data":
			swCalls.Add(1)
			return testHTTPResponse(http.StatusOK, "application/json", testSWData("FRESH_VD")), nil
		case strings.HasPrefix(r.URL.Path, "/watch"):
			return testHTTPResponse(http.StatusOK, "text/html", testWatchHTML("INIT_VD")), nil
		case strings.HasSuffix(r.URL.Path, "/youtubei/v1/player"):
			var req decodedPlayerReq
			_ = json.NewDecoder(r.Body).Decode(&req)
			return testHTTPResponse(http.StatusOK, "application/json", testPlayabilityErrorResponse(req.VideoID, "LOGIN_REQUIRED", "Sign in to confirm your age", &ageReason)), nil
		default:
			return testHTTPResponse(http.StatusNotFound, "text/plain", ""), nil
		}
	})}

	c := newClientWithHTTP(hc)
	defer c.Close()
	c.it.SetVisitorData("INIT_VD")

	_, err := c.ResolveAudioStream(context.Background(), "vid12345678", nil)
	var rErr *extraction.StreamResolveError
	if !errors.As(err, &rErr) || rErr.Reason != extraction.ReasonAgeRestricted {
		t.Fatalf("expected ReasonAgeRestricted, got %v", err)
	}
	if swCalls.Load() != 0 {
		t.Fatalf("expected 0 recovery /sw.js_data calls for age-restricted track, got %d", swCalls.Load())
	}
}
