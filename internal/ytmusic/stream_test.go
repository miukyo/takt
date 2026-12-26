package ytmusic

import (
	"errors"
	"net/http"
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
