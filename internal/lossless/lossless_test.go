package lossless

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"takt/internal/domain"
)

func TestCleanStringAndVersionMatching(t *testing.T) {
	if got := cleanString("Beyoncé - Déjà Vu (Live)"); got != "beyoncedejavu" {
		t.Fatalf("cleanString = %q", got)
	}
	if got := cleanString("夜に駆ける"); got != "夜に駆ける" {
		t.Fatalf("cleanString Japanese = %q, want 夜に駆ける", got)
	}
	if got := cleanString("아이유 - 좋은 날"); got != "아이유좋은날" {
		t.Fatalf("cleanString Korean = %q, want 아이유좋은날", got)
	}
	if got := cleanArtistName("YOASOBI - Topic"); got != "YOASOBI" {
		t.Fatalf("cleanArtistName = %q, want YOASOBI", got)
	}
	if got := searchQueryForTrack(domain.Track{
		Title:   "Get Lucky (Official Audio)",
		Artists: []domain.ArtistRef{{Name: "Daft Punk - Topic"}},
	}); got != "Daft Punk Get Lucky" {
		t.Fatalf("searchQueryForTrack = %q, want Daft Punk Get Lucky", got)
	}
	if !hasUnwantedVersion("Song (Live)", "Song") {
		t.Fatal("expected live version to be rejected")
	}
	if hasUnwantedVersion("Song (Live)", "Song (Live)") {
		t.Fatal("expected requested live version to be allowed")
	}
	if hasUnwantedVersion("Song (Edited)", "Song (Clean)") {
		t.Fatal("edited/censored aliases should match clean")
	}
}

func TestScoreTrackCandidateNonLatinAndMultiArtist(t *testing.T) {
	targetJP := domain.Track{
		Title:       "夜に駆ける (Official Music Video)",
		Artists:     []domain.ArtistRef{{Name: "YOASOBI - Topic"}},
		DurationSec: 261,
	}
	candJP := Candidate{
		ID:          "x:jp1",
		Title:       "夜に駆ける",
		ArtistNames: []string{"YOASOBI"},
		DurationSec: 261,
	}
	if match := findTrackMatch([]Candidate{candJP}, targetJP); match == nil || match.ID != "x:jp1" {
		t.Fatalf("expected Japanese match, got %+v", match)
	}

	targetMulti := domain.Track{
		Title:       "Stay",
		Artists:     []domain.ArtistRef{{Name: "Featured Guest"}, {Name: "The Kid LAROI - Topic"}},
		DurationSec: 141,
	}
	candMulti := Candidate{
		ID:          "x:m1",
		Title:       "Stay",
		ArtistNames: []string{"The Kid LAROI", "Justin Bieber"},
		DurationSec: 141,
	}
	if match := findTrackMatch([]Candidate{candMulti}, targetMulti); match == nil || match.ID != "x:m1" {
		t.Fatalf("expected multi-artist match, got %+v", match)
	}
}

func TestScoreTrackCandidateAndExplicitPreference(t *testing.T) {
	target := domain.Track{
		Title:       "Get Lucky",
		Artists:     []domain.ArtistRef{{Name: "Daft Punk"}},
		DurationSec: 370,
		Explicit:    true,
	}
	clean := Candidate{
		ID:          "clean",
		Title:       "Get Lucky",
		ArtistNames: []string{"Daft Punk"},
		DurationSec: 370,
		Explicit:    false,
	}
	explicit := clean
	explicit.ID = "explicit"
	explicit.Explicit = true
	live := clean
	live.ID = "live"
	live.Title = "Get Lucky (Live)"
	wrongDuration := clean
	wrongDuration.ID = "wrong"
	wrongDuration.DurationSec = 400

	if got := scoreTrackCandidate(clean, target); got != 145 {
		t.Fatalf("clean score = %d, want 145", got)
	}
	if got := scoreTrackCandidate(explicit, target); got != 190 {
		t.Fatalf("explicit score = %d, want 190", got)
	}
	if got := scoreTrackCandidate(live, target); got != 0 {
		t.Fatalf("live score = %d, want 0", got)
	}
	if got := scoreTrackCandidate(wrongDuration, target); got != 0 {
		t.Fatalf("wrong duration score = %d, want 0", got)
	}

	match := findTrackMatch([]Candidate{clean, explicit, live, wrongDuration}, target)
	if match == nil || match.ID != "explicit" {
		t.Fatalf("findTrackMatch = %+v, want explicit", match)
	}
}

func TestIsAllowedMediaURL(t *testing.T) {
	allowed := []string{
		"https://apiv2.monochrome.st/default/track/x:1?s=abc",
		"https://tracks.monochrome.st/audio.flac",
		"https://monochrome.st/challenge",
	}
	for _, raw := range allowed {
		if !IsAllowedMediaURL(raw) {
			t.Fatalf("expected allowed: %s", raw)
		}
	}
	rejected := []string{
		"http://apiv2.monochrome.st/default/track/x:1",
		"https://user:pass@apiv2.monochrome.st/default/track/x:1",
		"https://evilmonochrome.st/track",
		"https://example.com/default/track/x:1",
		"https://apiv2.monochrome.st:8443/default/track/x:1",
	}
	for _, raw := range rejected {
		if IsAllowedMediaURL(raw) {
			t.Fatalf("expected rejected: %s", raw)
		}
	}
}

func TestIsAllowedRedirectURL(t *testing.T) {
	allowed := []string{
		"https://sp-pr-cf.audio.tidal.com/tracks/abc.flac?token=1",
		"https://apiv2.monochrome.st/listen/x%3A1?q=lossless",
		"https://cdn.example.org:443/stream.m4a",
	}
	for _, raw := range allowed {
		if !IsAllowedRedirectURL(raw) {
			t.Fatalf("expected redirect allowed: %s", raw)
		}
	}
	rejected := []string{
		"http://sp-pr-cf.audio.tidal.com/tracks/abc.flac",
		"https://user:pass@sp-pr-cf.audio.tidal.com/tracks/abc.flac",
		"https://sp-pr-cf.audio.tidal.com:8443/tracks/abc.flac",
		"https://localhost/audio.flac",
		"https://sub.localhost/audio.flac",
		"https://box.local/audio.flac",
		"https://svc.internal/audio.flac",
		"https://127.0.0.1/audio.flac",
		"https://10.0.0.1/audio.flac",
		"https://192.168.1.1/audio.flac",
		"https://169.254.169.254/latest/meta-data",
		"https://[::1]/audio.flac",
	}
	for _, raw := range rejected {
		if IsAllowedRedirectURL(raw) {
			t.Fatalf("expected redirect rejected: %s", raw)
		}
	}
}

func TestClientResolveStream(t *testing.T) {
	var gotQuery, gotLimit string
	var searchCalls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/catalog/search/tracks" {
			http.NotFound(w, r)
			return
		}
		searchCalls++
		gotQuery = r.URL.Query().Get("q")
		gotLimit = r.URL.Query().Get("limit")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"tracks": []map[string]any{
				{
					"trackId":     "x:abc",
					"title":       "Get Lucky",
					"artistNames": []string{"Daft Punk"},
					"duration":    369629,
					"explicit":    false,
				},
			},
		})
	}))
	defer srv.Close()

	client := NewClient(srv.Client())
	client.catalogURL = srv.URL + "/catalog"
	client.apiRoot = srv.URL
	client.Configure(true, "session-123", time.Now().Add(10*time.Minute))
	if !client.HasSession() || !client.Available() {
		t.Fatal("expected session expiring in 10 minutes to be valid")
	}

	track := domain.Track{
		ID:          "yt-123",
		Title:       "Get Lucky",
		Artists:     []domain.ArtistRef{{Name: "Daft Punk - Topic"}},
		DurationSec: 370,
	}
	stream, err := client.ResolveStream(context.Background(), track)
	if err != nil {
		t.Fatalf("ResolveStream: %v", err)
	}
	if gotQuery != "Daft Punk Get Lucky" {
		t.Fatalf("search query = %q", gotQuery)
	}
	if gotLimit != "6" {
		t.Fatalf("search limit = %q", gotLimit)
	}
	u, err := url.Parse(stream.AudioURL)
	if err != nil {
		t.Fatalf("parse stream URL: %v", err)
	}
	if !strings.Contains(stream.AudioURL, "/listen/x%3Aabc?") || strings.Contains(stream.AudioURL, "%253A") {
		t.Fatalf("expected escaped /listen/x%%3Aabc URL without double-escape, got %q", stream.AudioURL)
	}
	if u.EscapedPath() != "/listen/x%3Aabc" {
		t.Fatalf("EscapedPath = %q, want /listen/x%%3Aabc", u.EscapedPath())
	}
	if got := u.Query().Get("q"); got != "lossless" {
		t.Fatalf("q query = %q, want lossless", got)
	}
	if got := u.Query().Get("s"); got != "session-123" {
		t.Fatalf("session query = %q, want session-123", got)
	}
	if u.Query().Has("n") {
		t.Fatalf("attempt 0 must not include n parameter, got %q", stream.AudioURL)
	}
	if stream.MimeType != "" || stream.Codecs != "" || stream.ProfileID != ProfileID {
		t.Fatalf("unexpected stream metadata (should not hardcode FLAC): %+v", stream)
	}

	// Retry attempt 1 must include n=1 and reuse cached track match without re-searching.
	retryStream, err := client.ResolveStreamAttempt(context.Background(), track, 1)
	if err != nil {
		t.Fatalf("ResolveStreamAttempt(1): %v", err)
	}
	if searchCalls != 1 {
		t.Fatalf("searchCalls = %d, want 1 (matchCache hit)", searchCalls)
	}
	ru, err := url.Parse(retryStream.AudioURL)
	if err != nil {
		t.Fatalf("parse retry URL: %v", err)
	}
	if ru.Query().Get("n") != "1" || ru.Query().Get("q") != "lossless" || ru.Query().Get("s") != "session-123" {
		t.Fatalf("unexpected retry URL query: %q", retryStream.AudioURL)
	}

	// Failed-source retry must include n=2 and failed=tidal without re-searching.
	failedStream, err := client.ResolveStreamWithFailed(context.Background(), track, 2, "tidal")
	if err != nil {
		t.Fatalf("ResolveStreamWithFailed(2, tidal): %v", err)
	}
	if searchCalls != 1 {
		t.Fatalf("searchCalls = %d, want 1 (matchCache hit)", searchCalls)
	}
	fu, err := url.Parse(failedStream.AudioURL)
	if err != nil {
		t.Fatalf("parse failed-source retry URL: %v", err)
	}
	if fu.Query().Get("n") != "2" || fu.Query().Get("failed") != "tidal" || fu.Query().Get("q") != "lossless" || fu.Query().Get("s") != "session-123" {
		t.Fatalf("unexpected failed-source retry URL query: %q", failedStream.AudioURL)
	}

	// Disabling keeps HasSession true while Available becomes false.
	client.Configure(false, "session-123", time.Now().Add(10*time.Minute))
	if !client.HasSession() || client.Available() {
		t.Fatalf("expected HasSession=true Available=false when disabled, got has=%v avail=%v", client.HasSession(), client.Available())
	}
	// Session within 30s expiry skew margin is invalid.
	client.Configure(true, "session-123", time.Now().Add(10*time.Second))
	if client.HasSession() || client.Available() {
		t.Fatal("expected session within 30s skew margin to be unavailable")
	}
}

func TestClientCreateSession(t *testing.T) {
	var gotToken string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Fatalf("method = %s", r.Method)
		}
		var body struct {
			Token string `json:"token"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatalf("decode request: %v", err)
		}
		gotToken = body.Token
		_ = json.NewEncoder(w).Encode(map[string]any{
			"session": "ok-session",
			"expires": time.Now().Add(2 * time.Hour).Unix(),
		})
	}))
	defer srv.Close()

	client := NewClient(srv.Client())
	client.sessionURL = srv.URL + "/session"
	session, err := client.CreateSession(context.Background(), "turnstile-token")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	if gotToken != "turnstile-token" || session.Token != "ok-session" {
		t.Fatalf("token/session = %q/%q", gotToken, session.Token)
	}
	if !session.ExpiresAt.After(time.Now().Add(90 * time.Minute)) {
		t.Fatalf("unexpected expiry: %v", session.ExpiresAt)
	}
}

func TestClientSessionRejectedAndUnavailable(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer srv.Close()
	client := NewClient(srv.Client())
	client.catalogURL = srv.URL + "/catalog"
	client.apiRoot = srv.URL
	client.Configure(true, "stale", time.Now().Add(3*time.Hour))

	if _, err := client.ResolveStream(context.Background(), domain.Track{ID: "yt", Title: "Song"}); !errors.Is(err, ErrSessionRejected) {
		t.Fatalf("ResolveStream error = %v, want ErrSessionRejected", err)
	}
	if client.Available() {
		t.Fatal("expected rejected session to be cleared")
	}
	if _, err := client.ResolveStream(context.Background(), domain.Track{ID: "yt", Title: "Song"}); !errors.Is(err, ErrNoSession) {
		t.Fatalf("ResolveStream after clear = %v, want ErrNoSession", err)
	}
}

func TestClientSessionWithoutTokenIsUnavailable(t *testing.T) {
	client := NewClient(nil)
	client.Configure(true, "", time.Now().Add(time.Hour))
	if client.Available() {
		t.Fatal("empty session token must not be considered available")
	}
	if _, err := client.ResolveStream(context.Background(), domain.Track{ID: "yt", Title: "Song"}); !errors.Is(err, ErrNoSession) {
		t.Fatalf("ResolveStream error = %v, want ErrNoSession", err)
	}
}

func TestClientCreateSessionRejectsEmptySession(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"session": "",
			"expires": time.Now().Add(2 * time.Hour).Unix(),
		})
	}))
	defer srv.Close()
	client := NewClient(srv.Client())
	client.sessionURL = srv.URL + "/session"

	if _, err := client.CreateSession(context.Background(), "turnstile-token"); err == nil {
		t.Fatal("expected empty session response to fail")
	}
	if client.Available() {
		t.Fatal("empty session response must not make client available")
	}
}

func TestClientEnabledNoMatchCacheAndMarkUnavailable(t *testing.T) {
	var searchCalls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		searchCalls++
		_ = json.NewEncoder(w).Encode(map[string]any{"tracks": []any{}})
	}))
	defer srv.Close()

	client := NewClient(srv.Client())
	client.catalogURL = srv.URL + "/catalog"
	client.apiRoot = srv.URL
	client.Configure(true, "sess-1", time.Now().Add(time.Hour))
	if !client.Enabled() {
		t.Fatal("expected Enabled() = true")
	}

	missTrack := domain.Track{ID: "yt-miss", Title: "Obscure Track", Artists: []domain.ArtistRef{{Name: "Nobody"}}}
	if _, err := client.ResolveStream(context.Background(), missTrack); !errors.Is(err, ErrNoMatch) {
		t.Fatalf("first miss err = %v, want ErrNoMatch", err)
	}
	if _, err := client.ResolveStream(context.Background(), missTrack); !errors.Is(err, ErrNoMatch) {
		t.Fatalf("second miss err = %v, want ErrNoMatch", err)
	}
	if searchCalls != 1 {
		t.Fatalf("searchCalls = %d, want 1 (noMatchCache hit)", searchCalls)
	}

	// MarkUnavailable skips catalog search immediately for attempt 0.
	unavailTrack := domain.Track{ID: "yt-404", Title: "Missing Track", Artists: []domain.ArtistRef{{Name: "Artist"}}}
	client.MarkUnavailable(unavailTrack.ID)
	if _, err := client.ResolveStream(context.Background(), unavailTrack); !errors.Is(err, ErrNoMatch) {
		t.Fatalf("marked unavailable err = %v, want ErrNoMatch", err)
	}
	if searchCalls != 1 {
		t.Fatalf("searchCalls after MarkUnavailable = %d, want 1", searchCalls)
	}

	// Disabling sets Enabled() = false.
	client.Configure(false, "sess-1", time.Now().Add(time.Hour))
	if client.Enabled() {
		t.Fatal("expected Enabled() = false after Configure(false, ...)")
	}
}

func TestCheckAvailableCachesMatchAndRespectsSession(t *testing.T) {
	var searchCalls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		searchCalls++
		if strings.Contains(r.URL.Query().Get("q"), "Missing") {
			_ = json.NewEncoder(w).Encode(map[string]any{"tracks": []any{}})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"tracks": []map[string]any{{
				"trackId":  "mono:42",
				"title":    "Midnight Song",
				"artists":  []map[string]any{{"name": "Ada"}},
				"duration": 200,
			}},
		})
	}))
	defer srv.Close()

	client := NewClient(srv.Client())
	client.catalogURL = srv.URL + "/catalog"
	client.apiRoot = srv.URL

	track := domain.Track{ID: "yt-42", Title: "Midnight Song", Artists: []domain.ArtistRef{{Name: "Ada"}}, DurationSec: 200}
	if ok, err := client.CheckAvailable(context.Background(), track); ok || !errors.Is(err, ErrNoSession) {
		t.Fatalf("without session CheckAvailable = (%v, %v), want (false, ErrNoSession)", ok, err)
	}

	client.Configure(true, "sess-ok", time.Now().Add(time.Hour))
	ok, err := client.CheckAvailable(context.Background(), track)
	if err != nil || !ok {
		t.Fatalf("CheckAvailable hit = (%v, %v), want (true, nil)", ok, err)
	}
	if searchCalls != 1 {
		t.Fatalf("searchCalls after CheckAvailable = %d, want 1", searchCalls)
	}
	// Follow-up ResolveStream must reuse cached match with zero extra catalog search.
	if _, err := client.ResolveStream(context.Background(), track); err != nil {
		t.Fatalf("ResolveStream after CheckAvailable: %v", err)
	}
	if searchCalls != 1 {
		t.Fatalf("searchCalls after ResolveStream = %d, want 1", searchCalls)
	}

	miss := domain.Track{ID: "yt-miss", Title: "Missing Song", Artists: []domain.ArtistRef{{Name: "Ada"}}}
	ok, err = client.CheckAvailable(context.Background(), miss)
	if err != nil || ok {
		t.Fatalf("CheckAvailable miss = (%v, %v), want (false, nil)", ok, err)
	}
	if client.LastStatus() != "" {
		t.Fatalf("CheckAvailable miss must not set LastStatus, got %q", client.LastStatus())
	}
	if ok, err := client.CheckAvailable(context.Background(), miss); err != nil || ok || searchCalls != 2 {
		t.Fatalf("cached miss CheckAvailable = (%v, %v) searchCalls=%d, want (false, nil) calls=2", ok, err, searchCalls)
	}
}
