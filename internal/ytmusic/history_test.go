package ytmusic

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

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
