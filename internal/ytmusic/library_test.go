package ytmusic

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestNormalizeArtistID(t *testing.T) {
	cases := []struct {
		in, want string
	}{
		{"MPLAUC123abc", "UC123abc"},
		{"UC123abc", "UC123abc"},
		{"  MPLAUCxyz  ", "UCxyz"},
		{"MPLA_other", "MPLA_other"},
	}
	for _, tc := range cases {
		if got := NormalizeArtistID(tc.in); got != tc.want {
			t.Errorf("NormalizeArtistID(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestParseLibraryTokensJSON(t *testing.T) {
	raw := `{
		"contents": {
			"items": [
				{
					"playlistPanelVideoRenderer": {
						"videoId": "otherVid",
						"menu": {"menuRenderer": {"items": [{
							"toggleMenuServiceItemRenderer": {
								"defaultIcon": {"iconType": "LIBRARY_ADD"},
								"defaultServiceEndpoint": {"feedbackEndpoint": {"feedbackToken": "WRONG_ADD"}},
								"toggledServiceEndpoint": {"feedbackEndpoint": {"feedbackToken": "WRONG_REM"}}
							}
						}]}}
					}
				},
				{
					"playlistPanelVideoRenderer": {
						"videoId": "targetVid",
						"menu": {"menuRenderer": {"items": [{
							"toggleMenuServiceItemRenderer": {
								"defaultIcon": {"iconType": "LIBRARY_SAVED"},
								"toggledIcon": {"iconType": "LIBRARY_ADD"},
								"defaultServiceEndpoint": {"feedbackEndpoint": {"feedbackToken": "TOK_REM"}},
								"toggledServiceEndpoint": {"feedbackEndpoint": {"feedbackToken": "TOK_ADD"}}
							}
						}]}}
					}
				}
			]
		}
	}`
	add, rem := parseLibraryTokensJSON([]byte(raw), "targetVid")
	if add != "TOK_ADD" || rem != "TOK_REM" {
		t.Fatalf("got (add=%q, rem=%q), want (TOK_ADD, TOK_REM)", add, rem)
	}
}

func TestLibraryMutationsUseExpectedEndpoints(t *testing.T) {
	var paths []string
	var bodies []string
	hc := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.Body != nil && (strings.Contains(r.URL.Path, "subscription/") || strings.Contains(r.URL.Path, "feedback")) {
			b, _ := io.ReadAll(r.Body)
			paths = append(paths, r.URL.Path)
			bodies = append(bodies, string(b))
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(`{}`)),
				Header:     make(http.Header),
			}, nil
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(strings.NewReader(`{}`)),
			Header:     make(http.Header),
		}, nil
	})}

	c := newClientWithHTTP(hc)
	if err := c.SetAuthSession("SAPISID=abc; SID=xyz", "", "", "0"); err != nil {
		t.Fatalf("SetAuthSession: %v", err)
	}
	if err := c.SubscribeArtist(context.Background(), "MPLAUCchan1"); err != nil {
		t.Fatalf("SubscribeArtist: %v", err)
	}
	if err := c.UnsubscribeArtist(context.Background(), "MPLAUCchan1"); err != nil {
		t.Fatalf("UnsubscribeArtist: %v", err)
	}
	if err := c.EditSongLibraryStatus(context.Background(), "TOK_ADD"); err != nil {
		t.Fatalf("EditSongLibraryStatus: %v", err)
	}

	if len(paths) != 3 {
		t.Fatalf("expected 3 mutation calls, got %d: %v", len(paths), paths)
	}
	if !strings.Contains(paths[0], "subscription/subscribe") || !strings.Contains(bodies[0], `"UCchan1"`) {
		t.Errorf("unexpected subscribe call: path=%s body=%s", paths[0], bodies[0])
	}
	if !strings.Contains(paths[1], "subscription/unsubscribe") || !strings.Contains(bodies[1], `"UCchan1"`) {
		t.Errorf("unexpected unsubscribe call: path=%s body=%s", paths[1], bodies[1])
	}
	if !strings.Contains(paths[2], "feedback") || !strings.Contains(bodies[2], `"TOK_ADD"`) {
		t.Errorf("unexpected feedback call: path=%s body=%s", paths[2], bodies[2])
	}
}
