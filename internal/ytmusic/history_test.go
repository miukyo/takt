package ytmusic

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/miukyo/innertubex/extraction"
)

func TestReportPlaybackStartAndWatchtime(t *testing.T) {
	var seen []*http.Request
	hc := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		seen = append(seen, r)
		return &http.Response{
			StatusCode: http.StatusNoContent,
			Header:     http.Header{},
			Body:       io.NopCloser(strings.NewReader("")),
		}, nil
	})}
	c := newClientWithHTTP(hc)
	defer c.Close()

	tracking := &extraction.PlaybackTrackingData{
		ClientPlaybackNonce: "cpn-123",
		PlaybackURL:         "https://s.youtube.com/api/stats/playback?ns=yt",
		WatchtimeURL:        "https://s.youtube.com/api/stats/watchtime?ns=yt",
	}

	// Signed out: silent no-op with zero requests.
	if err := c.ReportPlaybackStart(context.Background(), tracking, "PL1", 140, 0); err != nil {
		t.Fatalf("signed-out start: %v", err)
	}
	if err := c.ReportWatchtime(context.Background(), tracking, 0, 12.5, 12.5, 12.4, 140, true); err != nil {
		t.Fatalf("signed-out watchtime: %v", err)
	}
	if len(seen) != 0 {
		t.Fatalf("expected 0 requests when signed out, got %d", len(seen))
	}

	if err := c.SetAuthSession("SAPISID=sap-val; SID=sid-val", "", "", "0"); err != nil {
		t.Fatalf("SetAuthSession: %v", err)
	}
	if err := c.ReportPlaybackStart(context.Background(), tracking, "PL1", 140, 2.5); err != nil {
		t.Fatalf("ReportPlaybackStart: %v", err)
	}
	if err := c.ReportWatchtime(context.Background(), tracking, 2.5, 15.0, 15.0, 12.5, 140, true); err != nil {
		t.Fatalf("ReportWatchtime: %v", err)
	}
	if len(seen) != 2 {
		t.Fatalf("expected 2 stats requests, got %d", len(seen))
	}

	startReq := seen[0]
	if startReq.Method != http.MethodGet || startReq.URL.Host != "music.youtube.com" || startReq.URL.Path != "/api/stats/playback" {
		t.Fatalf("unexpected start request: %s %s", startReq.Method, startReq.URL.String())
	}
	sq := startReq.URL.Query()
	if sq.Get("cpn") != "cpn-123" || sq.Get("list") != "PL1" || sq.Get("fmt") != "140" || sq.Get("cmt") != "2.500" || sq.Get("cver") == "" || sq.Get("muted") != "0" || sq.Get("el") != "detailpage" {
		t.Fatalf("unexpected start query: %v", sq)
	}
	if !strings.HasPrefix(startReq.Header.Get("Authorization"), "SAPISIDHASH ") {
		t.Fatalf("missing SAPISIDHASH Authorization header on playback start: %q", startReq.Header.Get("Authorization"))
	}
	if startReq.Header.Get("Cookie") != "SAPISID=sap-val; SID=sid-val" {
		t.Fatalf("unexpected raw Cookie header: %q", startReq.Header.Get("Cookie"))
	}

	wtReq := seen[1]
	if wtReq.Method != http.MethodGet || wtReq.URL.Host != "music.youtube.com" || wtReq.URL.Path != "/api/stats/watchtime" {
		t.Fatalf("unexpected watchtime request: %s %s", wtReq.Method, wtReq.URL.String())
	}
	wq := wtReq.URL.Query()
	if wq.Get("cpn") != "cpn-123" || wq.Get("st") != "2.500" || wq.Get("et") != "15.000" || wq.Get("cmt") != "15.000" || wq.Get("rt") != "12.500" || wq.Get("final") != "1" || wq.Get("fmt") != "140" || wq.Get("state") != "paused" || wq.Get("cver") == "" || wq.Get("muted") != "0" || wq.Get("el") != "detailpage" {
		t.Fatalf("unexpected watchtime query: %v", wq)
	}
	if !strings.HasPrefix(wtReq.Header.Get("Authorization"), "SAPISIDHASH ") {
		t.Fatalf("missing SAPISIDHASH Authorization header on watchtime: %q", wtReq.Header.Get("Authorization"))
	}
}

func TestResolvePlaybackTrackingFetchesAuthenticatedWebRemix(t *testing.T) {
	playerCalls := 0
	var lastAuth string
	hc := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.Body != nil && strings.Contains(r.URL.Path, "/youtubei/v1/player") {
			playerCalls++
			lastAuth = r.Header.Get("Authorization")
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": {"application/json"}},
				Body: io.NopCloser(strings.NewReader(`{
					"playbackTracking": {
						"videostatsPlaybackUrl": {"baseUrl": "https://s.youtube.com/api/stats/playback?docid=vid11111111&ei=abc"},
						"videostatsWatchtimeUrl": {"baseUrl": "https://s.youtube.com/api/stats/watchtime?docid=vid11111111&ei=abc"},
						"videostatsScheduledFlushWalltimeSeconds": [5, 15]
					}
				}`)),
			}, nil
		}
		return &http.Response{StatusCode: http.StatusNotFound, Body: io.NopCloser(strings.NewReader(`{}`))}, nil
	})}
	c := newClientWithHTTP(hc)
	defer c.Close()

	if err := c.SetAuthSession("SAPISID=sap-val; SID=sid-val", "", "", "0"); err != nil {
		t.Fatalf("SetAuthSession: %v", err)
	}

	// Non-WEB_REMIX stream must fetch fresh authenticated WEB_REMIX tracking.
	anonStream := &extraction.ExtractedStream{
		VideoID:    "vid11111111",
		ClientName: "VISIONOS",
		PlaybackTracking: &extraction.PlaybackTrackingData{
			ClientPlaybackNonce: "anon-cpn",
			PlaybackURL:         "https://s.youtube.com/api/stats/playback?docid=old",
			WatchtimeURL:        "https://s.youtube.com/api/stats/watchtime?docid=old",
		},
	}
	got, err := c.ResolvePlaybackTracking(context.Background(), "vid11111111", "PL1", anonStream)
	if err != nil {
		t.Fatalf("ResolvePlaybackTracking(VISIONOS): %v", err)
	}
	if playerCalls != 1 || !strings.HasPrefix(lastAuth, "SAPISIDHASH ") {
		t.Fatalf("expected 1 authenticated WEB_REMIX player call, got calls=%d auth=%q", playerCalls, lastAuth)
	}
	if got == nil || !strings.Contains(got.PlaybackURL, "ei=abc") || got.ClientPlaybackNonce == "" || got.ClientPlaybackNonce == "anon-cpn" {
		t.Fatalf("unexpected resolved tracking: %+v", got)
	}

	// Already WEB_REMIX stream reuses tracking without extra network call.
	remixStream := &extraction.ExtractedStream{
		VideoID:          "vid11111111",
		ClientName:       "WEB_REMIX",
		PlaybackTracking: got,
	}
	reused, err := c.ResolvePlaybackTracking(context.Background(), "vid11111111", "PL1", remixStream)
	if err != nil || playerCalls != 1 || reused == nil || reused.ClientPlaybackNonce != got.ClientPlaybackNonce {
		t.Fatalf("expected WEB_REMIX tracking reused with playerCalls=1, got calls=%d reused=%+v err=%v", playerCalls, reused, err)
	}
}

func TestHistoryFetchAndDedupe(t *testing.T) {
	calls := 0
	hc := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if !strings.Contains(r.URL.Path, "browse") {
			return &http.Response{StatusCode: http.StatusNotFound, Body: io.NopCloser(strings.NewReader(`{}`))}, nil
		}
		calls++
		var body string
		if calls == 1 {
			body = `{
				"contents": {
					"singleColumnBrowseResultsRenderer": {
						"tabs": [{
							"tabRenderer": {
								"content": {
									"sectionListRenderer": {
										"contents": [{
											"musicShelfRenderer": {
												"title": {"runs": [{"text": "Today"}]},
												"contents": [
													{
														"musicResponsiveListItemRenderer": {
															"flexColumns": [
																{"musicResponsiveListItemFlexColumnRenderer": {"text": {"runs": [{"text": "Track One", "navigationEndpoint": {"watchEndpoint": {"videoId": "vid11111111"}}}]}}},
																{"musicResponsiveListItemFlexColumnRenderer": {"text": {"runs": [{"text": "Artist A"}]}}}
															]
														}
													},
													{
														"musicResponsiveListItemRenderer": {
															"flexColumns": [
																{"musicResponsiveListItemFlexColumnRenderer": {"text": {"runs": [{"text": "Track Two", "navigationEndpoint": {"watchEndpoint": {"videoId": "vid22222222"}}}]}}},
																{"musicResponsiveListItemFlexColumnRenderer": {"text": {"runs": [{"text": "Artist B"}]}}}
															]
														}
													}
												]
											}
										}],
										"continuations": [{"nextContinuationData": {"continuation": "cont-page-2"}}]
									}
								}
							}
						}]
					}
				}
			}`
		} else {
			body = `{
				"continuationContents": {
					"sectionListContinuation": {
						"contents": [{
							"musicShelfRenderer": {
								"title": {"runs": [{"text": "Yesterday"}]},
								"contents": [
									{
										"musicResponsiveListItemRenderer": {
											"flexColumns": [
												{"musicResponsiveListItemFlexColumnRenderer": {"text": {"runs": [{"text": "Track One", "navigationEndpoint": {"watchEndpoint": {"videoId": "vid11111111"}}}]}}},
												{"musicResponsiveListItemFlexColumnRenderer": {"text": {"runs": [{"text": "Artist A"}]}}}
											]
										}
									},
									{
										"musicResponsiveListItemRenderer": {
											"flexColumns": [
												{"musicResponsiveListItemFlexColumnRenderer": {"text": {"runs": [{"text": "Track Three", "navigationEndpoint": {"watchEndpoint": {"videoId": "vid33333333"}}}]}}},
												{"musicResponsiveListItemFlexColumnRenderer": {"text": {"runs": [{"text": "Artist C"}]}}}
											]
										}
									}
								]
							}
						}]
					}
				}
			}`
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": {"application/json"}},
			Body:       io.NopCloser(strings.NewReader(body)),
		}, nil
	})}
	c := newClientWithHTTP(hc)
	defer c.Close()

	if _, err := c.History(context.Background()); !errors.Is(err, ErrNotAuthenticated) {
		t.Fatalf("signed-out History() = %v, want ErrNotAuthenticated", err)
	}

	if err := c.SetAuthSession("SAPISID=sap-val; SID=sid-val", "", "", "0"); err != nil {
		t.Fatalf("SetAuthSession: %v", err)
	}
	page, err := c.History(context.Background())
	if err != nil {
		t.Fatalf("History() error: %v", err)
	}
	if len(page.Tracks) != 3 {
		t.Fatalf("len(History.Tracks) = %d, want 3 (%+v)", len(page.Tracks), page.Tracks)
	}
	if page.Tracks[0].ID != "vid11111111" || page.Tracks[1].ID != "vid22222222" || page.Tracks[2].ID != "vid33333333" {
		t.Fatalf("unexpected history track order: %+v", page.Tracks)
	}
}

func TestResolvePlaybackTrackingSendsSignatureTimestampAndRetriesOnStaleSTS(t *testing.T) {
	var watchCalls atomic.Int32
	var playerBodies []string
	var serveNewSTS atomic.Bool
	hc := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/watch":
			watchCalls.Add(1)
			sts := "20111"
			if serveNewSTS.Load() {
				sts = "20222"
			}
			body := `<html><script>ytcfg.set({"VISITOR_DATA":"vd","INNERTUBE_CLIENT_VERSION":"2.20261201.00.00","PLAYER_JS_URL":"/s/player/abcd1234/player_ias.vflset/en_US/base.js","STS":` + sts + `});</script></html>`
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": {"text/html"}},
				Body:       io.NopCloser(strings.NewReader(body)),
			}, nil
		case strings.Contains(r.URL.Path, "/youtubei/v1/player"):
			raw, _ := io.ReadAll(r.Body)
			bodyStr := string(raw)
			playerBodies = append(playerBodies, bodyStr)
			if strings.Contains(bodyStr, `"signatureTimestamp":20222`) {
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": {"application/json"}},
					Body: io.NopCloser(strings.NewReader(`{
						"playbackTracking": {
							"videostatsPlaybackUrl": {"baseUrl": "https://s.youtube.com/api/stats/playback?docid=vid11111111&ei=fresh"},
							"videostatsWatchtimeUrl": {"baseUrl": "https://s.youtube.com/api/stats/watchtime?docid=vid11111111&ei=fresh"},
							"atrUrl": {"baseUrl": "https://s.youtube.com/api/stats/atr?docid=vid11111111&ei=fresh", "elapsedMediaTimeSeconds": 7}
						}
					}`)),
				}, nil
			}
			// Simulate stale STS: HTTP 200 without playbackTracking.
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": {"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"playabilityStatus":{"status":"UNPLAYABLE"}}`)),
			}, nil
		default:
			return &http.Response{StatusCode: http.StatusNotFound, Body: io.NopCloser(strings.NewReader(`{}`))}, nil
		}
	})}
	c := newClientWithHTTP(hc)
	defer c.Close()
	if err := c.SetAuthSession("SAPISID=sap-val; SID=sid-val", "", "", "0"); err != nil {
		t.Fatalf("SetAuthSession: %v", err)
	}

	// Fresh watch-page fetch sends STS 20111 in the player body and caches it.
	if _, err := c.ResolvePlaybackTracking(context.Background(), "vid11111111", "PL1", nil); err != nil {
		t.Fatalf("ResolvePlaybackTracking initial error: %v", err)
	}
	if len(playerBodies) != 1 || !strings.Contains(playerBodies[0], `"signatureTimestamp":20111`) || watchCalls.Load() != 1 {
		t.Fatalf("expected fresh watch STS 20111 sent on first call, watch=%d bodies=%v", watchCalls.Load(), playerBodies)
	}

	// When cached STS 20111 is stale and YouTube omits playbackTracking, force-refresh fetches 20222 and retries.
	serveNewSTS.Store(true)
	got, err := c.ResolvePlaybackTracking(context.Background(), "vid11111111", "PL1", nil)
	if err != nil {
		t.Fatalf("ResolvePlaybackTracking stale-cache retry error: %v", err)
	}
	if len(playerBodies) != 3 {
		t.Fatalf("expected 3 total player calls (initial + stale cache + refreshed STS), got %d: %v", len(playerBodies), playerBodies)
	}
	if !strings.Contains(playerBodies[1], `"signatureTimestamp":20111`) || !strings.Contains(playerBodies[2], `"signatureTimestamp":20222`) || watchCalls.Load() != 2 {
		t.Fatalf("unexpected signatureTimestamp retry sequence: watch=%d bodies=%v", watchCalls.Load(), playerBodies)
	}
	if got == nil || !strings.Contains(got.PlaybackURL, "ei=fresh") {
		t.Fatalf("unexpected tracking: %+v", got)
	}
	if delay := c.AtrDelaySeconds(got); delay != 7 {
		t.Fatalf("AtrDelaySeconds = %.1f, want 7", delay)
	}
}

func TestResolvePlaybackTrackingSkipsUsedCPNStaleAndCachedStream(t *testing.T) {
	var playerCalls atomic.Int32
	hc := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/watch":
			return &http.Response{StatusCode: http.StatusNotFound, Body: io.NopCloser(strings.NewReader(""))}, nil
		case strings.Contains(r.URL.Path, "/youtubei/v1/player"):
			playerCalls.Add(1)
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": {"application/json"}},
				Body: io.NopCloser(strings.NewReader(`{
					"playbackTracking": {
						"videostatsPlaybackUrl": {"baseUrl": "https://s.youtube.com/api/stats/playback?docid=vid11111111&ei=new"},
						"videostatsWatchtimeUrl": {"baseUrl": "https://s.youtube.com/api/stats/watchtime?docid=vid11111111&ei=new"}
					}
				}`)),
			}, nil
		case strings.Contains(r.URL.Path, "/api/stats/"):
			return &http.Response{StatusCode: http.StatusNoContent, Body: io.NopCloser(strings.NewReader(""))}, nil
		default:
			return &http.Response{StatusCode: http.StatusNotFound, Body: io.NopCloser(strings.NewReader(""))}, nil
		}
	})}
	c := newClientWithHTTP(hc)
	defer c.Close()
	if err := c.SetAuthSession("SAPISID=sap-val; SID=sid-val", "", "", "0"); err != nil {
		t.Fatalf("SetAuthSession: %v", err)
	}

	orig := &extraction.ExtractedStream{
		VideoID:    "vid11111111",
		ClientName: "WEB_REMIX",
		AudioURL:   "https://example.com/audio.m4a",
		PlaybackTracking: &extraction.PlaybackTrackingData{
			ClientPlaybackNonce: "cpn-reused",
			PlaybackURL:         "https://s.youtube.com/api/stats/playback?docid=vid11111111",
			WatchtimeURL:        "https://s.youtube.com/api/stats/watchtime?docid=vid11111111",
			ResolvedAtEpochMs:   time.Now().UnixMilli(),
		},
	}

	// Caching a resolved stream must strip PlaybackTracking so replays mint fresh CPNs.
	c.storeCachedStream("vid11111111", orig)
	cached := c.cachedStream("vid11111111", nil)
	if cached == nil || cached.PlaybackTracking != nil {
		t.Fatalf("expected cached stream PlaybackTracking stripped, got %+v", cached)
	}

	// Reporting start marks CPN as used, so subsequent ResolvePlaybackTracking fetches fresh tracking.
	if err := c.ReportPlaybackStart(context.Background(), orig.PlaybackTracking, "PL1", 140, 0); err != nil {
		t.Fatalf("ReportPlaybackStart: %v", err)
	}
	fresh, err := c.ResolvePlaybackTracking(context.Background(), "vid11111111", "PL1", orig)
	if err != nil {
		t.Fatalf("ResolvePlaybackTracking(used CPN): %v", err)
	}
	if playerCalls.Load() != 1 || fresh == nil || fresh.ClientPlaybackNonce == "cpn-reused" {
		t.Fatalf("expected fresh tracking for used CPN, calls=%d fresh=%+v", playerCalls.Load(), fresh)
	}

	// Pre-auth tracking must not be reused.
	preAuthStream := &extraction.ExtractedStream{
		VideoID:    "vid11111111",
		ClientName: "WEB_REMIX",
		PlaybackTracking: &extraction.PlaybackTrackingData{
			ClientPlaybackNonce: "cpn-preauth",
			PlaybackURL:         "https://s.youtube.com/api/stats/playback?docid=vid11111111",
			WatchtimeURL:        "https://s.youtube.com/api/stats/watchtime?docid=vid11111111",
			ResolvedAtEpochMs:   c.lastAuthChangedAtMs.Load() - 5000,
		},
	}
	fresh2, err := c.ResolvePlaybackTracking(context.Background(), "vid11111111", "PL1", preAuthStream)
	if err != nil || playerCalls.Load() != 2 || fresh2 == nil || fresh2.ClientPlaybackNonce == "cpn-preauth" {
		t.Fatalf("expected pre-auth tracking refreshed, calls=%d fresh2=%+v err=%v", playerCalls.Load(), fresh2, err)
	}
}

func TestReportStatsRetriesTransientAuthAndSendsAtr(t *testing.T) {
	prevDelay := statsRetryBaseDelay
	statsRetryBaseDelay = time.Millisecond
	t.Cleanup(func() { statsRetryBaseDelay = prevDelay })

	var startCalls, wtCalls, atrCalls, scopeCalls atomic.Int32
	var gotStartCver, gotStartHeaderVer, gotAtrAuth string
	hc := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		switch {
		case r.Method == http.MethodGet && r.URL.Host == "music.youtube.com" && r.URL.Path == "/":
			scopeCalls.Add(1)
			body := `<script>ytcfg.set({"LOGGED_IN":true,"INNERTUBE_CLIENT_VERSION":"1.20261230.99.00"});</script>`
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": {"text/html"}},
				Body:       io.NopCloser(strings.NewReader(body)),
			}, nil
		case strings.Contains(r.URL.Path, "/api/stats/playback"):
			if startCalls.Add(1) == 1 {
				return &http.Response{StatusCode: http.StatusServiceUnavailable, Body: io.NopCloser(strings.NewReader(""))}, nil
			}
			gotStartCver = r.URL.Query().Get("cver")
			gotStartHeaderVer = r.Header.Get("X-YouTube-Client-Version")
			return &http.Response{StatusCode: http.StatusNoContent, Body: io.NopCloser(strings.NewReader(""))}, nil
		case strings.Contains(r.URL.Path, "/api/stats/watchtime"):
			if wtCalls.Add(1) == 1 {
				return &http.Response{StatusCode: http.StatusUnauthorized, Body: io.NopCloser(strings.NewReader(""))}, nil
			}
			return &http.Response{StatusCode: http.StatusNoContent, Body: io.NopCloser(strings.NewReader(""))}, nil
		case strings.Contains(r.URL.Path, "/api/stats/atr"):
			atrCalls.Add(1)
			gotAtrAuth = r.Header.Get("Authorization")
			if r.URL.Host != "music.youtube.com" || r.URL.Query().Get("cpn") != "cpn-atr" {
				t.Errorf("unexpected atr URL: %s", r.URL.String())
			}
			return &http.Response{StatusCode: http.StatusNoContent, Body: io.NopCloser(strings.NewReader(""))}, nil
		default:
			return &http.Response{StatusCode: http.StatusNotFound, Body: io.NopCloser(strings.NewReader(""))}, nil
		}
	})}
	c := newClientWithHTTP(hc)
	defer c.Close()
	if err := c.SetAuthSession("SAPISID=sap-val; SID=sid-val", "", "", "0"); err != nil {
		t.Fatalf("SetAuthSession: %v", err)
	}
	c.it.SetWebRemixClientVersion("1.20261230.99.00")

	tracking := &extraction.PlaybackTrackingData{
		ClientPlaybackNonce: "cpn-atr",
		PlaybackURL:         "https://s.youtube.com/api/stats/playback?ns=yt",
		WatchtimeURL:        "https://s.youtube.com/api/stats/watchtime?ns=yt",
	}
	c.recordAtrMeta("cpn-atr", "https://s.youtube.com/api/stats/atr?docid=vid11111111", 5)

	if err := c.ReportPlaybackStart(context.Background(), tracking, "PL1", 140, 0); err != nil {
		t.Fatalf("ReportPlaybackStart with 503 retry: %v", err)
	}
	if startCalls.Load() != 2 || gotStartCver != "1.20261230.99.00" || gotStartHeaderVer != "1.20261230.99.00" {
		t.Fatalf("unexpected start retry/version: calls=%d cver=%q hdr=%q", startCalls.Load(), gotStartCver, gotStartHeaderVer)
	}

	if err := c.ReportWatchtime(context.Background(), tracking, 0, 10, 10, 10, 140, false); err != nil {
		t.Fatalf("ReportWatchtime with 401 refresh retry: %v", err)
	}
	if wtCalls.Load() != 2 || scopeCalls.Load() != 1 {
		t.Fatalf("expected 401 to trigger scope refresh and retry, wt=%d scope=%d", wtCalls.Load(), scopeCalls.Load())
	}

	if err := c.ReportPlaybackAtr(context.Background(), tracking); err != nil {
		t.Fatalf("ReportPlaybackAtr: %v", err)
	}
	if atrCalls.Load() != 1 || !strings.HasPrefix(gotAtrAuth, "SAPISIDHASH ") {
		t.Fatalf("unexpected atr call: calls=%d auth=%q", atrCalls.Load(), gotAtrAuth)
	}
}
