package scrobble

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

func TestLastFMSignatureAuthAndScrobble(t *testing.T) {
	sig := SignParams(map[string]string{"method": "auth.getToken", "api_key": "k", "format": "json"}, "sec")
	if len(sig) != 32 {
		t.Fatalf("expected 32-hex MD5 api_sig, got %q", sig)
	}

	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		calls.Add(1)
		switch r.FormValue("method") {
		case "auth.getToken":
			_, _ = w.Write([]byte(`{"token":"tok123"}`))
		case "auth.getSession":
			if calls.Load() == 2 {
				_, _ = w.Write([]byte(`{"error":14,"message":"Unauthorized Token - This token has not been authorized"}`))
				return
			}
			_, _ = w.Write([]byte(`{"session":{"name":"ada","key":"sesskey"}}`))
		case "track.updateNowPlaying":
			_, _ = w.Write([]byte(`{"nowplaying":{}}`))
		case "track.scrobble":
			_, _ = w.Write([]byte(`{"scrobbles":{"@attr":{"accepted":1}}}`))
		default:
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer srv.Close()

	lfm := &LastFMClient{APIKey: "k", APISecret: "sec", BaseURL: srv.URL, HTTPClient: srv.Client()}
	tok, urlStr, err := lfm.RequestToken(context.Background())
	if err != nil || tok != "tok123" || urlStr == "" {
		t.Fatalf("RequestToken = (%q, %q, %v)", tok, urlStr, err)
	}
	_, _, pending, err := lfm.FetchSession(context.Background(), tok)
	if err != nil || !pending {
		t.Fatalf("expected pending=true on code 14, got pending=%v err=%v", pending, err)
	}
	sk, user, pending, err := lfm.FetchSession(context.Background(), tok)
	if err != nil || pending || sk != "sesskey" || user != "ada" {
		t.Fatalf("FetchSession = (%q, %q, %v, %v)", sk, user, pending, err)
	}
}

func TestScrobbleManagerThresholdOutboxRetryAndDrop(t *testing.T) {
	var lbHits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/1/validate-token":
			_, _ = w.Write([]byte(`{"valid":true,"user_name":"ada"}`))
		case "/1/submit-listens":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["listen_type"] == "single" {
				if lbHits.Add(1) == 1 {
					w.WriteHeader(http.StatusInternalServerError)
					return
				}
			}
			_, _ = w.Write([]byte(`{"status":"ok"}`))
		}
	}))
	defer srv.Close()

	outboxPath := filepath.Join(t.TempDir(), "scrobble_outbox.json")
	mgr := NewManager(outboxPath)
	now := time.Unix(1_700_000_000, 0)
	mgr.nowFn = func() time.Time { return now }
	mgr.asyncDispatch = func(fn func()) { fn() }

	lb := &ListenBrainzClient{Token: "tok", BaseURL: srv.URL, HTTPClient: srv.Client()}
	if user, valid, err := lb.ValidateToken(context.Background()); err != nil || !valid || user != "ada" {
		t.Fatalf("ValidateToken = (%q, %v, %v)", user, valid, err)
	}
	mgr.Configure(false, nil, true, lb)

	tr := TrackMeta{TrackID: "v1", Title: "Song", Artist: "Artist feat. Guest", DurationSec: 60}
	mgr.UpdatePlayback(tr, 0, 60, true)
	for pos := 2.0; pos <= 32.0; pos += 2.0 {
		mgr.UpdatePlayback(tr, pos, 60, true)
	}
	// First scrobble returned 500 -> must stay in outbox with backoff.
	if got := mgr.Pending(); got != 1 {
		t.Fatalf("expected 1 queued item after transient 500, got %d", got)
	}
	// Before backoff elapses, Flush does not resend.
	if sent := mgr.Flush(context.Background()); sent != 0 || mgr.Pending() != 1 {
		t.Fatalf("expected backoff to delay retry, sent=%d pending=%d", sent, mgr.Pending())
	}
	// After backoff elapses, Flush retries and succeeds.
	now = now.Add(35 * time.Second)
	if sent := mgr.Flush(context.Background()); sent != 1 || mgr.Pending() != 0 {
		t.Fatalf("expected retry success, sent=%d pending=%d", sent, mgr.Pending())
	}

	// Permanent 400 drops item instead of retrying forever.
	srv400 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
	}))
	defer srv400.Close()
	mgr.Configure(false, nil, true, &ListenBrainzClient{Token: "tok", BaseURL: srv400.URL, HTTPClient: srv400.Client()})
	mgr.outbox.Enqueue(OutboxItem{Service: "listenbrainz", Track: tr, Timestamp: now.Unix()})
	mgr.Flush(context.Background())
	if mgr.Pending() != 0 {
		t.Fatalf("expected permanent 400 to drop item, pending=%d", mgr.Pending())
	}
}
