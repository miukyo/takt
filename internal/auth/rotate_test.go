package auth

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestCollectRotatedCookies(t *testing.T) {
	now := time.Date(2026, 7, 27, 12, 0, 0, 0, time.UTC)
	headers := []string{
		`__Secure-1PSIDTS=fresh-1; Domain=.youtube.com; Path=/; Secure; HttpOnly; Max-Age=600`,
		`__Secure-3PSIDTS=old-but-valid; Expires=Fri, 28 Jul 2026 12:00:00 GMT`,
		`__Secure-1PSIDTS=; Max-Age=0`,
		`__Secure-3PSIDTS=deleted; Expires=Thu, 01 Jan 1970 00:00:00 GMT`,
		`__Secure-1PSIDTS=gone; Expires=Wed, 01 Jul 2026 12:00:00 GMT`,
		`__Secure-3PSIDTS="fresh-3"; Domain=.youtube.com; Path=/; Secure; Max-Age=600`,
		`SID=ignore-me; Path=/`,
		`PREF=ignore-me-too; Path=/`,
		`__Secure-1PSIDTS=EXPIRED; Path=/`,
		`__Secure-3PSIDTS=deleted; Path=/; Max-Age=120`,
	}

	got := CollectRotatedCookies(headers, now)
	want := map[string]string{
		"__Secure-1PSIDTS": "fresh-1",
		"__Secure-3PSIDTS": "fresh-3",
	}
	if len(got) != len(want) {
		t.Fatalf("CollectRotatedCookies() = %v, want %v", got, want)
	}
	for k, v := range want {
		if got[k] != v {
			t.Fatalf("CollectRotatedCookies()[%q] = %q, want %q", k, got[k], v)
		}
	}
}

func TestParseRotationInterval(t *testing.T) {
	cases := []struct {
		body string
		want time.Duration
	}{
		{`)]}'[["identity.hfcr",600],["di",9]]`, 600 * time.Second},
		{`)]}'[["identity.hfcr", 300],["di",7]]`, 300 * time.Second},
		{`<!-- no interval -->`, RotationDefaultInterval},
		{`)]}'[["identity.hfcr",0]]`, RotationDefaultInterval},
		{``, RotationDefaultInterval},
	}
	for _, tc := range cases {
		if got := parseRotationInterval([]byte(tc.body)); got != tc.want {
			t.Errorf("parseRotationInterval(%q) = %v, want %v", tc.body, got, tc.want)
		}
	}
}

func TestRotationCookieHelpers(t *testing.T) {
	header := "PREF=tz=UTC; SID=sid-1; SAPISID=sap-1; __Secure-1PSID=psid-1; APISID=api-1; __Secure-3PSID=psid-3; __Secure-1PSIDTS=old-1"
	cookies := ParseCookieHeader(header)
	if !HasRotationPrerequisites(cookies) {
		t.Fatal("expected rotation prerequisites to be present")
	}
	if HasRotationPrerequisites(map[string]string{"SAPISID": "sap-1"}) {
		t.Fatal("expected missing primary session cookie to fail prerequisites")
	}
	if HasRotationPrerequisites(map[string]string{"__Secure-1PSID": "psid-1"}) {
		t.Fatal("expected missing binding cookie to fail prerequisites")
	}

	gotRequestCookie := BuildRotationCookieHeader(cookies)
	wantRequestCookie := "SID=sid-1; APISID=api-1; SAPISID=sap-1; __Secure-1PSID=psid-1; __Secure-3PSID=psid-3; __Secure-1PSIDTS=old-1"
	if gotRequestCookie != wantRequestCookie {
		t.Fatalf("BuildRotationCookieHeader() = %q, want %q", gotRequestCookie, wantRequestCookie)
	}

	merged := MergeCookieHeader(header, map[string]string{
		"__Secure-1PSIDTS": "new-1",
		"__Secure-3PSIDTS": "new-3",
	})
	wantMerged := "PREF=tz=UTC; SID=sid-1; SAPISID=sap-1; __Secure-1PSID=psid-1; APISID=api-1; __Secure-3PSID=psid-3; __Secure-1PSIDTS=new-1; __Secure-3PSIDTS=new-3"
	if merged != wantMerged {
		t.Fatalf("MergeCookieHeader() = %q, want %q", merged, wantMerged)
	}

	if got := nextRotationBackoff(0); got != RotationMinInterval {
		t.Fatalf("nextRotationBackoff(0) = %v, want %v", got, RotationMinInterval)
	}
	if got := nextRotationBackoff(2); got != RotationMinInterval {
		t.Fatalf("nextRotationBackoff(2) = %v, want %v", got, RotationMinInterval)
	}
	if got := nextRotationBackoff(3); got != 2*time.Minute {
		t.Fatalf("nextRotationBackoff(3) = %v, want 2m", got)
	}
	if got := nextRotationBackoff(4); got != 4*time.Minute {
		t.Fatalf("nextRotationBackoff(4) = %v, want 4m", got)
	}
	if got := nextRotationBackoff(100); got != rotationMaxBackoff {
		t.Fatalf("nextRotationBackoff(100) = %v, want %v", got, rotationMaxBackoff)
	}
}

func TestCookieRotatorRotateAndPersistThrottle(t *testing.T) {
	now := time.Date(2026, 7, 27, 12, 0, 0, 0, time.UTC)
	var calls atomic.Int32
	var gotMethod, gotPath, gotCookie, gotOrigin, gotReferer, gotUA, gotBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		call := calls.Add(1)
		gotMethod = r.Method
		gotPath = r.URL.Path
		gotCookie = r.Header.Get("Cookie")
		gotOrigin = r.Header.Get("Origin")
		gotReferer = r.Header.Get("Referer")
		gotUA = r.Header.Get("User-Agent")
		body, _ := io.ReadAll(r.Body)
		gotBody = string(body)
		w.Header().Add("Set-Cookie", fmt.Sprintf("__Secure-1PSIDTS=rotated-1-%d; Domain=.youtube.com; Path=/; Secure; Max-Age=600", call))
		w.Header().Add("Set-Cookie", fmt.Sprintf(`__Secure-3PSIDTS="rotated-3-%d"; Domain=.youtube.com; Path=/; Secure; Max-Age=600`, call))
		w.Header().Add("Set-Cookie", "SID=wrong; Path=/")
		fmt.Fprint(w, `)]}'[["identity.hfcr",300],["di",9]]`)
	}))
	defer srv.Close()

	statePath := filepath.Join(t.TempDir(), "cookie-rotation.json")
	current := now
	newRotator := func() *CookieRotator {
		return NewCookieRotator(CookieRotatorOptions{
			Endpoint:  srv.URL + "/RotateCookies",
			Origin:    srv.URL,
			UserAgent: "TaktTest/1.0",
			StatePath: statePath,
			Now:       func() time.Time { return current },
		})
	}
	header := "PREF=tz=UTC; SID=sid-1; SAPISID=sap-1; __Secure-1PSID=psid-1; __Secure-1PSIDTS=old-1; __Secure-3PSIDTS=old-3"

	rotator := newRotator()
	result, err := rotator.Rotate(context.Background(), header, false)
	if err != nil {
		t.Fatalf("Rotate() error: %v", err)
	}
	if result.Throttled || result.Rejected || result.NetworkError || result.Skipped {
		t.Fatalf("unexpected rotation flags: %+v", result)
	}
	if calls.Load() != 1 {
		t.Fatalf("server calls = %d, want 1", calls.Load())
	}
	if result.Interval != 300*time.Second {
		t.Fatalf("result.Interval = %v, want 5m", result.Interval)
	}
	if len(result.Changed) != 2 || result.Changed["__Secure-1PSIDTS"] != "rotated-1-1" || result.Changed["__Secure-3PSIDTS"] != "rotated-3-1" {
		t.Fatalf("result.Changed = %v", result.Changed)
	}
	wantHeader := "PREF=tz=UTC; SID=sid-1; SAPISID=sap-1; __Secure-1PSID=psid-1; __Secure-1PSIDTS=rotated-1-1; __Secure-3PSIDTS=rotated-3-1"
	if result.CookieHeader != wantHeader {
		t.Fatalf("result.CookieHeader = %q, want %q", result.CookieHeader, wantHeader)
	}
	if gotMethod != http.MethodPost || gotPath != "/RotateCookies" {
		t.Fatalf("request = %s %s, want POST /RotateCookies", gotMethod, gotPath)
	}
	if gotOrigin != srv.URL || gotReferer != srv.URL {
		t.Fatalf("origin/referer = %q/%q, want %q", gotOrigin, gotReferer, srv.URL)
	}
	if gotUA != "TaktTest/1.0" {
		t.Fatalf("User-Agent = %q, want TaktTest/1.0", gotUA)
	}
	if gotBody != rotationPayload {
		t.Fatalf("request body = %q, want %q", gotBody, rotationPayload)
	}
	if gotCookie != "SID=sid-1; SAPISID=sap-1; __Secure-1PSID=psid-1; __Secure-1PSIDTS=old-1; __Secure-3PSIDTS=old-3" {
		t.Fatalf("request Cookie = %q", gotCookie)
	}

	// Second call inside the declared cadence is throttled without a request.
	if result, err = rotator.Rotate(context.Background(), result.CookieHeader, false); err != nil || !result.Throttled {
		t.Fatalf("immediate Rotate() = %+v, err=%v; want Throttled", result, err)
	}
	if calls.Load() != 1 {
		t.Fatalf("server calls after throttled attempt = %d, want 1", calls.Load())
	}

	// Persisted state must survive creating a fresh rotator instance.
	rawState, err := os.ReadFile(statePath)
	if err != nil {
		t.Fatalf("read rotation state: %v", err)
	}
	var st RotationState
	if err := json.Unmarshal(rawState, &st); err != nil {
		t.Fatalf("unmarshal rotation state: %v", err)
	}
	if st.LastRotatedAtMs != now.UnixMilli() || st.RotationIntervalMs != 300_000 || st.ConsecutiveRejections != 0 {
		t.Fatalf("rotation state = %+v", st)
	}

	current = now.Add(301 * time.Second)
	restored := newRotator()
	result, err = restored.Rotate(context.Background(), header, false)
	if err != nil {
		t.Fatalf("Rotate() after interval error: %v", err)
	}
	if calls.Load() != 2 || len(result.Changed) == 0 {
		t.Fatalf("calls=%d result=%+v, want second rotation", calls.Load(), result)
	}

	// Force skips cadence throttling only after the short force floor.
	current = current.Add(5 * time.Second)
	if result, err = restored.Rotate(context.Background(), header, true); err != nil || !result.Throttled {
		t.Fatalf("force Rotate() after 5s = %+v, err=%v; want Throttled", result, err)
	}
	current = current.Add(6 * time.Second)
	if result, err = restored.Rotate(context.Background(), header, true); err != nil || result.Throttled {
		t.Fatalf("force Rotate() after 11s = %+v, err=%v; want request", result, err)
	}
	if calls.Load() != 3 {
		t.Fatalf("server calls after force rotation = %d, want 3", calls.Load())
	}
}

func TestCookieRotatorRejectsAndBacksOff(t *testing.T) {
	now := time.Date(2026, 7, 27, 12, 0, 0, 0, time.UTC)
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		http.Error(w, "unauthorized", http.StatusUnauthorized)
	}))
	defer srv.Close()

	current := now
	statePath := filepath.Join(t.TempDir(), "cookie-rotation.json")
	rotator := NewCookieRotator(CookieRotatorOptions{
		Endpoint:  srv.URL,
		Origin:    srv.URL,
		StatePath: statePath,
		Now:       func() time.Time { return current },
	})
	header := "SAPISID=sap-1; __Secure-1PSID=psid-1"

	result, err := rotator.Rotate(context.Background(), header, false)
	if err != nil {
		t.Fatalf("Rotate() error: %v", err)
	}
	if !result.Rejected || result.StatusCode != http.StatusUnauthorized {
		t.Fatalf("result = %+v, want Rejected 401", result)
	}
	if calls.Load() != 1 {
		t.Fatalf("calls = %d, want 1", calls.Load())
	}

	// Immediate retry is throttled even when forced.
	if result, _ = rotator.Rotate(context.Background(), header, true); !result.Throttled {
		t.Fatalf("immediate forced retry = %+v, want Throttled", result)
	}
	if calls.Load() != 1 {
		t.Fatalf("calls after immediate retry = %d, want 1", calls.Load())
	}

	// After the normal interval, a second rejection is allowed.
	current = current.Add(RotationMinInterval)
	if result, _ = rotator.Rotate(context.Background(), header, false); !result.Rejected {
		t.Fatalf("second retry = %+v, want Rejected", result)
	}
	if calls.Load() != 2 {
		t.Fatalf("calls after second rejection = %d, want 2", calls.Load())
	}

	// State file must preserve rejections for restart backoff.
	fresh := NewCookieRotator(CookieRotatorOptions{
		Endpoint:  srv.URL,
		Origin:    srv.URL,
		StatePath: statePath,
		Now:       func() time.Time { return current },
	})
	if result, _ = fresh.Rotate(context.Background(), header, false); !result.Throttled {
		t.Fatalf("restored rotator immediate retry = %+v, want Throttled", result)
	}
}

func TestCookieRotatorSkipsMissingPrerequisites(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	rotator := NewCookieRotator(CookieRotatorOptions{Endpoint: srv.URL, Origin: srv.URL})
	result, err := rotator.Rotate(context.Background(), "PREF=tz=UTC; SID=sid-1", false)
	if err != nil {
		t.Fatalf("Rotate() error: %v", err)
	}
	if !result.Skipped || calls.Load() != 0 {
		t.Fatalf("result=%+v calls=%d, want skipped with no request", result, calls.Load())
	}
}

func TestCookieRotatorHandlesUnchangedServerValue(t *testing.T) {
	now := time.Date(2026, 7, 27, 12, 0, 0, 0, time.UTC)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Add("Set-Cookie", "__Secure-1PSIDTS=old-1; Path=/; Max-Age=600")
		fmt.Fprint(w, `)]}'[["identity.hfcr",600]]`)
	}))
	defer srv.Close()

	rotator := NewCookieRotator(CookieRotatorOptions{
		Endpoint: srv.URL,
		Origin:   srv.URL,
		Now:      func() time.Time { return now },
	})
	header := "SAPISID=sap-1; __Secure-1PSID=psid-1; __Secure-1PSIDTS=old-1"
	result, err := rotator.Rotate(context.Background(), header, false)
	if err != nil {
		t.Fatalf("Rotate() error: %v", err)
	}
	if len(result.Changed) != 0 || result.CookieHeader != header || result.Rejected {
		t.Fatalf("result = %+v, want unchanged header", result)
	}
	if !strings.Contains(result.CookieHeader, "__Secure-1PSIDTS=old-1") {
		t.Fatalf("header lost cookie: %q", result.CookieHeader)
	}
}
