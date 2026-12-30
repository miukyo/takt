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
	"github.com/miukyo/innertubex/models"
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

func TestResolveAudioStreamPrefersDirectOverSabrWhenSignedIn(t *testing.T) {
	var sawWebRemix, sawDirectNonRemix atomic.Bool
	var mu sync.Mutex
	var clients []string
	hc := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/watch"):
			return testHTTPResponse(http.StatusOK, "text/html", testWatchHTML("INIT_VD")), nil
		case strings.HasSuffix(r.URL.Path, "/youtubei/v1/player"):
			var req decodedPlayerReq
			_ = json.NewDecoder(r.Body).Decode(&req)
			name := req.Context.Client.ClientName
			mu.Lock()
			clients = append(clients, name)
			mu.Unlock()
			if name == "WEB_REMIX" {
				sawWebRemix.Store(true)
				// Return SABR-only response so signed-in direct WEB_REMIX fails and triggers auto pool.
				return testHTTPResponse(http.StatusOK, "application/json", `{"playabilityStatus":{"status":"OK"},"videoDetails":{"videoId":"vid12345678","lengthSeconds":"180"},"streamingData":{"serverAbrStreamingUrl":"https://rr1.googlevideo.com/sabr"}}`), nil
			}
			sawDirectNonRemix.Store(true)
			return testHTTPResponse(http.StatusOK, "application/json", testMP4PlayerResponse(req.VideoID)), nil
		default:
			return testHTTPResponse(http.StatusNotFound, "text/plain", ""), nil
		}
	})}

	c := newClientWithHTTP(hc)
	defer c.Close()
	if err := c.SetAuthSession("SAPISID=sap1; SID=sid1", "", "", "0"); err != nil {
		t.Fatal(err)
	}
	c.it.SetVisitorData("INIT_VD")

	stream, err := c.ResolveAudioStream(context.Background(), "vid12345678", nil)
	if err != nil {
		t.Fatalf("ResolveAudioStream() error: %v (clients=%v)", err, clients)
	}
	if !sawWebRemix.Load() || !sawDirectNonRemix.Load() {
		t.Fatalf("expected signed-in WEB_REMIX attempt then direct fallback, sawWebRemix=%v sawDirect=%v clients=%v", sawWebRemix.Load(), sawDirectNonRemix.Load(), clients)
	}
	if strings.Contains(stream.ProfileID, "SABR") || stream.SabrBootstrap != nil {
		t.Fatalf("expected direct stream instead of SABR, got profile=%q sabr=%v (clients=%v)", stream.ProfileID, stream.SabrBootstrap != nil, clients)
	}
}

func TestMediaHeadersAndRangeSizing(t *testing.T) {
	vStream := &extraction.ExtractedStream{
		AudioURL:   "https://rr1.googlevideo.com/videoplayback?c=VISIONOS&cver=0.1&clen=4567890&expire=2000000000",
		ClientName: "VISIONOS",
		ProfileID:  "VISIONOS_0_1__nopo",
	}
	vh := MediaHeadersFor(vStream)
	if vh["User-Agent"] != models.ClientVisionOS01.UserAgent {
		t.Fatalf("VISIONOS UA = %q, want %q", vh["User-Agent"], models.ClientVisionOS01.UserAgent)
	}
	if vh["Origin"] != "" || vh["Referer"] != "" {
		t.Fatalf("native VISIONOS client must not send Origin/Referer, got %+v", vh)
	}
	if got := RangeChunkBytesFor(vStream.AudioURL); got != 1024*1024 {
		t.Fatalf("RangeChunkBytesFor(VISIONOS) = %d, want 1048576", got)
	}
	if got := ContentLengthFromURL(vStream.AudioURL); got != 4567890 {
		t.Fatalf("ContentLengthFromURL = %d, want 4567890", got)
	}
	if exp, ok := StreamURLExpiry(vStream.AudioURL); !ok || exp.Unix() != 2000000000 {
		t.Fatalf("StreamURLExpiry = (%v, %v), want unix 2000000000", exp, ok)
	}

	vrStream := &extraction.ExtractedStream{
		AudioURL:   "https://rr1.googlevideo.com/videoplayback?c=ANDROID_VR&cver=1.43.32",
		ClientName: "ANDROID_VR",
	}
	vrh := MediaHeadersFor(vrStream)
	if vrh["User-Agent"] != models.ClientAndroidVR14332.UserAgent {
		t.Fatalf("ANDROID_VR UA = %q, want %q", vrh["User-Agent"], models.ClientAndroidVR14332.UserAgent)
	}
	if vrh["Origin"] != "" || vrh["Referer"] != "" {
		t.Fatalf("native ANDROID_VR client must not send Origin/Referer, got %+v", vrh)
	}
	if got := RangeChunkBytesFor(vrStream.AudioURL); got != 512*1024 {
		t.Fatalf("RangeChunkBytesFor(ANDROID_VR) = %d, want 524288", got)
	}

	webStream := &extraction.ExtractedStream{
		AudioURL:   "https://rr1.googlevideo.com/videoplayback?c=WEB_REMIX",
		ClientName: "WEB_REMIX",
	}
	wh := MediaHeadersFor(webStream)
	if wh["User-Agent"] != models.ClientWebRemix.UserAgent || wh["Origin"] != models.OriginYouTubeMusic || wh["Referer"] != models.RefererYouTubeMusic {
		t.Fatalf("unexpected WEB_REMIX headers: %+v", wh)
	}
	if got := RangeChunkBytesFor("https://rr1.googlevideo.com/videoplayback?c=TVHTML5_SIMPLY"); got != 512*1024 {
		t.Fatalf("RangeChunkBytesFor(TVHTML5_SIMPLY) = %d, want 524288", got)
	}

	custom := &extraction.ExtractedStream{
		AudioURL: "https://rr1.googlevideo.com/videoplayback?c=WEB_REMIX",
		Headers:  map[string]string{"User-Agent": "CustomAgent/1.0"},
	}
	if ch := MediaHeadersFor(custom); ch["User-Agent"] != "CustomAgent/1.0" {
		t.Fatalf("expected existing User-Agent preserved, got %+v", ch)
	}
	local := &extraction.ExtractedStream{
		AudioURL: "http://127.0.0.1:8080/audio.flac",
	}
	if lh := MediaHeadersFor(local); len(lh) != 0 {
		t.Fatalf("expected non-YouTube URL without c= untouched, got %+v", lh)
	}
	if got := RangeChunkBytesFor("http://127.0.0.1:8080/audio.flac"); got != 0 {
		t.Fatalf("RangeChunkBytesFor(localhost) = %d, want 0", got)
	}
}

func testMP4PlayerResponseWithURL(videoID, mediaURL string) string {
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
					"url":             mediaURL,
				},
			},
		},
	})
	return string(b)
}

func TestResolveAudioStreamProbeAuthBoundaryRefusalFallsBack(t *testing.T) {
	var sawBoundaryProbe atomic.Bool
	audioBytes := strings.Repeat("A", 32*1024)
	hc := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/watch"):
			return testHTTPResponse(http.StatusOK, "text/html", testWatchHTML("INIT_VD")), nil
		case strings.HasSuffix(r.URL.Path, "/youtubei/v1/player"):
			var req decodedPlayerReq
			_ = json.NewDecoder(r.Body).Decode(&req)
			if req.Context.Client.ClientName == "WEB_REMIX" {
				return testHTTPResponse(http.StatusOK, "application/json", testMP4PlayerResponseWithURL(req.VideoID, "https://rr1.googlevideo.com/videoplayback?c=WEB_REMIX&itag=140&expire=2000000000")), nil
			}
			return testHTTPResponse(http.StatusOK, "application/json", testMP4PlayerResponseWithURL(req.VideoID, "https://rr1.googlevideo.com/videoplayback?c=VISIONOS&cver=0.1&itag=140&expire=2000000000")), nil
		case r.URL.Path == "/videoplayback":
			rng := r.Header.Get("Range")
			if strings.HasPrefix(rng, "bytes=1048576-") {
				sawBoundaryProbe.Store(true)
			}
			if r.URL.Query().Get("c") == "WEB_REMIX" && strings.HasPrefix(rng, "bytes=1048576-") {
				return testHTTPResponse(http.StatusForbidden, "text/plain", "forbidden"), nil
			}
			return testHTTPResponse(http.StatusPartialContent, "audio/mp4", audioBytes), nil
		default:
			return testHTTPResponse(http.StatusNotFound, "text/plain", ""), nil
		}
	})}

	c := newClientWithHTTP(hc)
	defer c.Close()
	c.setStreamProbe(true)
	c.setHedgeDelay(0)
	if err := c.SetAuthSession("SAPISID=sap1; SID=sid1", "", "", "0"); err != nil {
		t.Fatal(err)
	}
	c.it.SetVisitorData("INIT_VD")

	stream, err := c.ResolveAudioStream(context.Background(), "vid12345678", nil)
	if err != nil {
		t.Fatalf("ResolveAudioStream() error = %v", err)
	}
	if !sawBoundaryProbe.Load() {
		t.Fatal("expected probe request at 1 MiB auth boundary")
	}
	if isSignedInProfile(stream.ProfileID) {
		t.Fatalf("expected fallback off refused WEB_REMIX stream, got %q", stream.ProfileID)
	}
}

func TestResolveAudioStreamHedgedAskWinsWhenPrimarySlow(t *testing.T) {
	hc := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/watch"):
			return testHTTPResponse(http.StatusOK, "text/html", testWatchHTML("INIT_VD")), nil
		case strings.HasSuffix(r.URL.Path, "/youtubei/v1/player"):
			var req decodedPlayerReq
			_ = json.NewDecoder(r.Body).Decode(&req)
			if req.Context.Client.ClientName == "WEB_REMIX" {
				timer := time.NewTimer(400 * time.Millisecond)
				defer timer.Stop()
				select {
				case <-timer.C:
				case <-r.Context().Done():
					return nil, r.Context().Err()
				}
				return testHTTPResponse(http.StatusOK, "application/json", testMP4PlayerResponseWithURL(req.VideoID, "https://rr1.googlevideo.com/videoplayback?c=WEB_REMIX&itag=140&expire=2000000000")), nil
			}
			if req.Context.Client.ClientName == "VISIONOS" && req.Context.Client.ClientVersion == "0.1" {
				return testHTTPResponse(http.StatusOK, "application/json", testMP4PlayerResponseWithURL(req.VideoID, "https://rr1.googlevideo.com/videoplayback?c=VISIONOS&cver=0.1&itag=140&expire=2000000000")), nil
			}
			return testHTTPResponse(http.StatusOK, "application/json", testPlayabilityErrorResponse(req.VideoID, "UNPLAYABLE", "nope", nil)), nil
		default:
			return testHTTPResponse(http.StatusNotFound, "text/plain", ""), nil
		}
	})}

	c := newClientWithHTTP(hc)
	defer c.Close()
	c.setHedgeDelay(40 * time.Millisecond)
	if err := c.SetAuthSession("SAPISID=sap1; SID=sid1", "", "", "0"); err != nil {
		t.Fatal(err)
	}
	c.it.SetVisitorData("INIT_VD")

	start := time.Now()
	stream, err := c.ResolveAudioStream(context.Background(), "vid12345678", nil)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("ResolveAudioStream() error = %v", err)
	}
	if !strings.HasPrefix(stream.ProfileID, "VISIONOS_0_1") {
		t.Fatalf("expected hedged VISIONOS_0_1 to win, got %q", stream.ProfileID)
	}
	if elapsed >= 300*time.Millisecond {
		t.Fatalf("expected hedged ask to finish quickly, took %v", elapsed)
	}
}

func TestResolveAudioStreamCoalesceCacheAndRefusalInvalidation(t *testing.T) {
	var playerCalls atomic.Int32
	var mu sync.Mutex
	var lastClients []string
	hc := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/watch"):
			return testHTTPResponse(http.StatusOK, "text/html", testWatchHTML("INIT_VD")), nil
		case strings.HasSuffix(r.URL.Path, "/youtubei/v1/player"):
			var req decodedPlayerReq
			_ = json.NewDecoder(r.Body).Decode(&req)
			playerCalls.Add(1)
			mu.Lock()
			lastClients = append(lastClients, req.Context.Client.ClientName)
			mu.Unlock()
			time.Sleep(30 * time.Millisecond)
			return testHTTPResponse(http.StatusOK, "application/json", testMP4PlayerResponseWithURL(req.VideoID, "https://rr1.googlevideo.com/videoplayback?c="+req.Context.Client.ClientName+"&itag=140&expire=2000000000")), nil
		default:
			return testHTTPResponse(http.StatusNotFound, "text/plain", ""), nil
		}
	})}

	c := newClientWithHTTP(hc)
	defer c.Close()
	c.setHedgeDelay(0)
	if err := c.SetAuthSession("SAPISID=sap1; SID=sid1", "", "", "0"); err != nil {
		t.Fatal(err)
	}
	c.it.SetVisitorData("INIT_VD")

	const n = 5
	var wg sync.WaitGroup
	results := make([]*extraction.ExtractedStream, n)
	errs := make([]error, n)
	for i := range n {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			results[idx], errs[idx] = c.ResolveAudioStream(context.Background(), "vid12345678", nil)
		}(i)
	}
	wg.Wait()
	for i := range n {
		if errs[i] != nil || results[i] == nil {
			t.Fatalf("caller %d failed: stream=%v err=%v", i, results[i], errs[i])
		}
	}
	if got := playerCalls.Load(); got != 1 {
		t.Fatalf("expected coalesced resolves to make 1 player call, got %d", got)
	}

	// Warm cache serves subsequent resolve without another player call.
	cached, err := c.ResolveAudioStream(context.Background(), "vid12345678", nil)
	if err != nil || cached == nil {
		t.Fatalf("cached resolve failed: %v", err)
	}
	if got := playerCalls.Load(); got != 1 {
		t.Fatalf("expected warm cache hit (1 call total), got %d", got)
	}

	// Refusing the cached profile evicts cache and excludes that profile for this videoID.
	c.ReportStreamRefused("vid12345678", cached.ProfileID, http.StatusForbidden)
	fresh, err := c.ResolveAudioStream(context.Background(), "vid12345678", nil)
	if err != nil || fresh == nil {
		t.Fatalf("post-refusal resolve failed: %v", err)
	}
	if got := playerCalls.Load(); got != 2 {
		t.Fatalf("expected re-resolve after refusal (2 calls total), got %d", got)
	}
	if fresh.ProfileID == cached.ProfileID {
		t.Fatalf("expected refused profile %q to be excluded, got %q again", cached.ProfileID, fresh.ProfileID)
	}
}

func TestReportStreamRefusedTransientDoesNotExcludeProfile(t *testing.T) {
	var playerCalls atomic.Int32
	hc := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/watch"):
			return testHTTPResponse(http.StatusOK, "text/html", testWatchHTML("INIT_VD")), nil
		case strings.HasSuffix(r.URL.Path, "/youtubei/v1/player"):
			var req decodedPlayerReq
			_ = json.NewDecoder(r.Body).Decode(&req)
			playerCalls.Add(1)
			return testHTTPResponse(http.StatusOK, "application/json", testMP4PlayerResponseWithURL(req.VideoID, "https://rr1.googlevideo.com/videoplayback?c="+req.Context.Client.ClientName+"&itag=140&expire=2000000000")), nil
		default:
			return testHTTPResponse(http.StatusNotFound, "text/plain", ""), nil
		}
	})}
	c := newClientWithHTTP(hc)
	defer c.Close()
	c.setHedgeDelay(0)
	c.it.SetVisitorData("INIT_VD")

	first, err := c.ResolveAudioStream(context.Background(), "vid12345678", nil)
	if err != nil {
		t.Fatalf("first resolve error: %v", err)
	}
	c.ReportStreamRefused("vid12345678", first.ProfileID, 0)
	second, err := c.ResolveAudioStream(context.Background(), "vid12345678", nil)
	if err != nil {
		t.Fatalf("second resolve error: %v", err)
	}
	if playerCalls.Load() != 2 {
		t.Fatalf("expected cache eviction without profile exclusion (2 calls), got %d", playerCalls.Load())
	}
	if second.ProfileID != first.ProfileID {
		t.Fatalf("transient statusCode=0 must not exclude %q, got %q", first.ProfileID, second.ProfileID)
	}
}

func TestExtractAndProbeSkipsUnsupportedStreamClient(t *testing.T) {
	hc := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/watch"):
			return testHTTPResponse(http.StatusOK, "text/html", testWatchHTML("INIT_VD")), nil
		case strings.HasSuffix(r.URL.Path, "/youtubei/v1/player"):
			var req decodedPlayerReq
			_ = json.NewDecoder(r.Body).Decode(&req)
			if req.Context.Client.ClientName == "VISIONOS" && req.Context.Client.ClientVersion == "0.1" {
				// Return HE-AAC (unsupported by pure-Go AAC-LC decoder).
				body := `{"playabilityStatus":{"status":"OK"},"videoDetails":{"videoId":"vid12345678","lengthSeconds":"180"},"streamingData":{"expiresInSeconds":"21600","adaptiveFormats":[{"itag":139,"mimeType":"audio/mp4; codecs=\"mp4a.40.5\"","bitrate":64000,"audioSampleRate":"44100","contentLength":"1200000","url":"https://rr1.googlevideo.com/videoplayback?c=VISIONOS&itag=139&expire=2000000000"}]}}`
				return testHTTPResponse(http.StatusOK, "application/json", body), nil
			}
			return testHTTPResponse(http.StatusOK, "application/json", testMP4PlayerResponseWithURL(req.VideoID, "https://rr1.googlevideo.com/videoplayback?c="+req.Context.Client.ClientName+"&itag=140&expire=2000000000")), nil
		default:
			return testHTTPResponse(http.StatusNotFound, "text/plain", ""), nil
		}
	})}
	c := newClientWithHTTP(hc)
	defer c.Close()
	c.setHedgeDelay(0)
	c.it.SetVisitorData("INIT_VD")

	stream, err := c.ResolveAudioStream(context.Background(), "vid12345678", nil)
	if err != nil {
		t.Fatalf("ResolveAudioStream() error = %v, want fallback past unsupported codec", err)
	}
	if stream.ProfileID == "VISIONOS_0_1__nopo" {
		t.Fatalf("expected unsupported VISIONOS_0_1 skipped, got %q", stream.ProfileID)
	}
}

func TestResolveAudioStreamRecoversViaAndroidVRAndTVHTML5Downgraded(t *testing.T) {
	hcFor := func(allowClient, allowVersion string) *http.Client {
		return &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			switch {
			case r.URL.Path == "/sw.js_data":
				return testHTTPResponse(http.StatusOK, "application/json", testSWData("FRESH_VD")), nil
			case strings.HasPrefix(r.URL.Path, "/watch"):
				return testHTTPResponse(http.StatusOK, "text/html", testWatchHTML("INIT_VD")), nil
			case strings.HasSuffix(r.URL.Path, "/navigation/resolve_url"):
				return testHTTPResponse(http.StatusOK, "application/json", `{}`), nil
			case strings.HasSuffix(r.URL.Path, "/youtubei/v1/player"):
				var req decodedPlayerReq
				_ = json.NewDecoder(r.Body).Decode(&req)
				if req.Context.Client.ClientName == allowClient && (allowVersion == "" || req.Context.Client.ClientVersion == allowVersion) {
					return testHTTPResponse(http.StatusOK, "application/json", testMP4PlayerResponse(req.VideoID)), nil
				}
				return testHTTPResponse(http.StatusOK, "application/json", testPlayabilityErrorResponse(req.VideoID, "UNPLAYABLE", "Video unavailable", nil)), nil
			default:
				return testHTTPResponse(http.StatusNotFound, "text/plain", ""), nil
			}
		})}
	}

	c1 := newClientWithHTTP(hcFor("ANDROID_VR", "1.43.32"))
	defer c1.Close()
	c1.it.SetVisitorData("INIT_VD")
	s1, err := c1.ResolveAudioStream(context.Background(), "vid12345678", nil)
	if err != nil {
		t.Fatalf("ANDROID_VR_1_43_32 recovery failed: %v", err)
	}
	if s1.ProfileID != "ANDROID_VR_1_43_32__nopo" {
		t.Fatalf("ProfileID = %q, want ANDROID_VR_1_43_32__nopo", s1.ProfileID)
	}

	c2 := newClientWithHTTP(hcFor("TVHTML5", "5.20260707"))
	defer c2.Close()
	c2.it.SetVisitorData("INIT_VD")
	s2, err := c2.ResolveAudioStream(context.Background(), "vid12345678", nil)
	if err != nil {
		t.Fatalf("TVHTML5_DOWNGRADED recovery failed: %v", err)
	}
	if s2.ProfileID != "TVHTML5_DOWNGRADED__nopo" {
		t.Fatalf("ProfileID = %q, want TVHTML5_DOWNGRADED__nopo", s2.ProfileID)
	}
}

type partialErrBody struct {
	sent bool
	data []byte
	err  error
}

func (p *partialErrBody) Read(dst []byte) (int, error) {
	if !p.sent {
		p.sent = true
		n := copy(dst, p.data)
		return n, nil
	}
	return 0, p.err
}

func (p *partialErrBody) Close() error { return nil }

func TestProbeStreamRejectsPartialStalledBody(t *testing.T) {
	hc := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Query().Get("case") {
		case "stalled":
			return &http.Response{
				StatusCode: http.StatusPartialContent,
				Header:     http.Header{"Content-Type": {"audio/mp4"}},
				Body:       &partialErrBody{data: []byte("tiny"), err: context.DeadlineExceeded},
			}, nil
		case "short_eof":
			return &http.Response{
				StatusCode: http.StatusPartialContent,
				Header:     http.Header{"Content-Type": {"audio/mp4"}},
				Body:       io.NopCloser(strings.NewReader("short")),
			}, nil
		case "ok":
			return &http.Response{
				StatusCode: http.StatusPartialContent,
				Header:     http.Header{"Content-Type": {"audio/mp4"}},
				Body:       io.NopCloser(strings.NewReader(strings.Repeat("A", int(probeReadBytes)))),
			}, nil
		default:
			return testHTTPResponse(http.StatusNotFound, "text/plain", ""), nil
		}
	})}
	c := newClientWithHTTP(hc)
	defer c.Close()

	cl := int64(2 * 1024 * 1024)
	if out, _, _ := c.probeStreamOnce(context.Background(), &extraction.ExtractedStream{
		AudioURL:           "https://rr1.googlevideo.com/videoplayback?case=stalled",
		ContentLengthBytes: &cl,
	}); out == probeOK {
		t.Fatal("expected partial stalled body to be rejected")
	}
	if out, _, _ := c.probeStreamOnce(context.Background(), &extraction.ExtractedStream{
		AudioURL:           "https://rr1.googlevideo.com/videoplayback?case=short_eof",
		ContentLengthBytes: &cl,
	}); out == probeOK {
		t.Fatal("expected truncated short EOF body to be rejected")
	}
	if out, _, err := c.probeStreamOnce(context.Background(), &extraction.ExtractedStream{
		AudioURL:           "https://rr1.googlevideo.com/videoplayback?case=ok",
		ContentLengthBytes: &cl,
	}); out != probeOK || err != nil {
		t.Fatalf("expected full 16 KiB probe body to pass, got out=%v err=%v", out, err)
	}
}

type closeTrackingBody struct {
	io.Reader
	closed *atomic.Bool
}

func (b *closeTrackingBody) Close() error {
	b.closed.Store(true)
	return nil
}

func TestResolveAudioStreamForPlaybackOverlapsChunk0WithProbe(t *testing.T) {
	t.Run("returns StartupChunk alongside probe", func(t *testing.T) {
		payload := strings.Repeat("Z", 128*1024)
		var sawProbe, sawChunk0 atomic.Bool
		hc := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			switch {
			case strings.HasPrefix(r.URL.Path, "/watch"):
				return testHTTPResponse(http.StatusOK, "text/html", testWatchHTML("INIT_VD")), nil
			case strings.HasSuffix(r.URL.Path, "/youtubei/v1/player"):
				var req decodedPlayerReq
				_ = json.NewDecoder(r.Body).Decode(&req)
				return testHTTPResponse(http.StatusOK, "application/json", testMP4PlayerResponseWithURL(req.VideoID, "https://rr1.googlevideo.com/videoplayback?c=VISIONOS&cver=0.1&itag=140&expire=2000000000")), nil
			case r.URL.Path == "/videoplayback":
				rng := r.Header.Get("Range")
				if strings.HasPrefix(rng, "bytes=1048576-") {
					sawProbe.Store(true)
					return testHTTPResponse(http.StatusPartialContent, "audio/mp4", payload[:32*1024]), nil
				}
				if strings.HasPrefix(rng, "bytes=0-") {
					sawChunk0.Store(true)
					return &http.Response{
						StatusCode: http.StatusPartialContent,
						Header: http.Header{
							"Content-Type":  {"audio/mp4"},
							"Content-Range": {"bytes 0-1048575/2800000"},
						},
						Body: io.NopCloser(strings.NewReader(payload)),
					}, nil
				}
				return testHTTPResponse(http.StatusBadRequest, "text/plain", "unexpected range"), nil
			default:
				return testHTTPResponse(http.StatusNotFound, "text/plain", ""), nil
			}
		})}
		c := newClientWithHTTP(hc)
		defer c.Close()
		c.setStreamProbe(true)
		c.setHedgeDelay(0)
		c.it.SetVisitorData("INIT_VD")

		stream, sc, err := c.ResolveAudioStreamForPlayback(context.Background(), "vid12345678", nil)
		if err != nil {
			t.Fatalf("ResolveAudioStreamForPlayback error = %v", err)
		}
		if sc == nil {
			t.Fatal("expected non-nil StartupChunk")
		}
		defer sc.Close()
		if !sawProbe.Load() || !sawChunk0.Load() {
			t.Fatalf("expected both 1 MiB probe and chunk 0 GET, sawProbe=%v sawChunk0=%v", sawProbe.Load(), sawChunk0.Load())
		}
		if sc.AudioURL != stream.AudioURL {
			t.Fatalf("StartupChunk.AudioURL = %q, want %q", sc.AudioURL, stream.AudioURL)
		}
		if int64(len(sc.Head)) != StartupChunkTargetBytes {
			t.Fatalf("len(sc.Head) = %d, want %d", len(sc.Head), StartupChunkTargetBytes)
		}
		rem, err := io.ReadAll(sc.Body)
		if err != nil {
			t.Fatalf("read remaining StartupChunk.Body: %v", err)
		}
		if len(sc.Head)+len(rem) != len(payload) {
			t.Fatalf("total startup bytes = %d, want %d", len(sc.Head)+len(rem), len(payload))
		}
	})

	t.Run("closes discarded StartupChunk when probe returns 403", func(t *testing.T) {
		var refusedClosed atomic.Bool
		payload := strings.Repeat("B", 128*1024)
		hc := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			switch {
			case strings.HasPrefix(r.URL.Path, "/watch"):
				return testHTTPResponse(http.StatusOK, "text/html", testWatchHTML("INIT_VD")), nil
			case strings.HasSuffix(r.URL.Path, "/youtubei/v1/player"):
				var req decodedPlayerReq
				_ = json.NewDecoder(r.Body).Decode(&req)
				if req.Context.Client.ClientName == "WEB_REMIX" {
					return testHTTPResponse(http.StatusOK, "application/json", testMP4PlayerResponseWithURL(req.VideoID, "https://rr1.googlevideo.com/videoplayback?c=WEB_REMIX&itag=140&expire=2000000000")), nil
				}
				return testHTTPResponse(http.StatusOK, "application/json", testMP4PlayerResponseWithURL(req.VideoID, "https://rr1.googlevideo.com/videoplayback?c=VISIONOS&cver=0.1&itag=140&expire=2000000000")), nil
			case r.URL.Path == "/videoplayback":
				rng := r.Header.Get("Range")
				isWebRemix := r.URL.Query().Get("c") == "WEB_REMIX"
				if isWebRemix && strings.HasPrefix(rng, "bytes=1048576-") {
					return testHTTPResponse(http.StatusForbidden, "text/plain", "forbidden"), nil
				}
				if isWebRemix && strings.HasPrefix(rng, "bytes=0-") {
					return &http.Response{
						StatusCode: http.StatusPartialContent,
						Header: http.Header{
							"Content-Type":  {"audio/mp4"},
							"Content-Range": {"bytes 0-1048575/2800000"},
						},
						Body: &closeTrackingBody{Reader: strings.NewReader(payload), closed: &refusedClosed},
					}, nil
				}
				return &http.Response{
					StatusCode: http.StatusPartialContent,
					Header: http.Header{
						"Content-Type":  {"audio/mp4"},
						"Content-Range": {"bytes 0-1048575/2800000"},
					},
					Body: io.NopCloser(strings.NewReader(payload)),
				}, nil
			default:
				return testHTTPResponse(http.StatusNotFound, "text/plain", ""), nil
			}
		})}
		c := newClientWithHTTP(hc)
		defer c.Close()
		c.setStreamProbe(true)
		c.setHedgeDelay(0)
		if err := c.SetAuthSession("SAPISID=sap1; SID=sid1", "", "", "0"); err != nil {
			t.Fatal(err)
		}
		c.it.SetVisitorData("INIT_VD")

		stream, sc, err := c.ResolveAudioStreamForPlayback(context.Background(), "vid12345678", nil)
		if err != nil {
			t.Fatalf("ResolveAudioStreamForPlayback error = %v", err)
		}
		if sc != nil {
			defer sc.Close()
		}
		if isSignedInProfile(stream.ProfileID) {
			t.Fatalf("expected fallback off refused WEB_REMIX, got %q", stream.ProfileID)
		}
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) && !refusedClosed.Load() {
			time.Sleep(5 * time.Millisecond)
		}
		if !refusedClosed.Load() {
			t.Fatal("expected discarded WEB_REMIX StartupChunk body to be closed after 403 probe")
		}
	})
}

func TestResolveAudioStreamSlowSessionScopeHedgesToVisionOS(t *testing.T) {
	hc := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		switch {
		case r.URL.Host == "music.youtube.com" && r.URL.Path == "/":
			timer := time.NewTimer(500 * time.Millisecond)
			defer timer.Stop()
			select {
			case <-timer.C:
			case <-r.Context().Done():
				return nil, r.Context().Err()
			}
			return testHTTPResponse(http.StatusOK, "text/html", testWatchHTML("SCOPE_VD")), nil
		case strings.HasPrefix(r.URL.Path, "/watch"):
			return testHTTPResponse(http.StatusOK, "text/html", testWatchHTML("INIT_VD")), nil
		case strings.HasSuffix(r.URL.Path, "/youtubei/v1/player"):
			var req decodedPlayerReq
			_ = json.NewDecoder(r.Body).Decode(&req)
			if req.Context.Client.ClientName == "VISIONOS" && req.Context.Client.ClientVersion == "0.1" {
				return testHTTPResponse(http.StatusOK, "application/json", testMP4PlayerResponseWithURL(req.VideoID, "https://rr1.googlevideo.com/videoplayback?c=VISIONOS&cver=0.1&itag=140&expire=2000000000")), nil
			}
			return testHTTPResponse(http.StatusOK, "application/json", testMP4PlayerResponseWithURL(req.VideoID, "https://rr1.googlevideo.com/videoplayback?c=WEB_REMIX&itag=140&expire=2000000000")), nil
		default:
			return testHTTPResponse(http.StatusNotFound, "text/plain", ""), nil
		}
	})}
	c := newClientWithHTTP(hc)
	defer c.Close()
	c.setAutoScope(true)
	c.setHedgeDelay(40 * time.Millisecond)
	if err := c.SetAuthSession("SAPISID=sap1; SID=sid1", "", "", "0"); err != nil {
		t.Fatal(err)
	}
	c.it.SetVisitorData("INIT_VD")

	start := time.Now()
	stream, err := c.ResolveAudioStream(context.Background(), "vid12345678", nil)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("ResolveAudioStream() error = %v", err)
	}
	if !strings.HasPrefix(stream.ProfileID, "VISIONOS_0_1") {
		t.Fatalf("expected VISIONOS_0_1 hedge to beat slow session scope, got %q", stream.ProfileID)
	}
	if elapsed >= 350*time.Millisecond {
		t.Fatalf("expected slow session scope not to block hedge, took %v", elapsed)
	}
}
