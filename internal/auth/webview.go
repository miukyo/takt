package auth

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
)

// YouTubeMusicSignInURL opens Google Sign-In and redirects back to YouTube Music when finished.
const YouTubeMusicSignInURL = "https://accounts.google.com/ServiceLogin?ltmpl=music&service=youtube&prompt=select_account&continue=https%3A%2F%2Fmusic.youtube.com%2F"

const (
	ytmusicWebViewSessionName     = "ytmusic-auth"
	hiddenRefreshTimeout          = 18 * time.Second
	hiddenRefreshPollInterval     = 350 * time.Millisecond
	hiddenRefreshPostLoadSettle   = 1500 * time.Millisecond
	hiddenRefreshLoggedInFallback = 8 * time.Second
	hiddenGoogleLoginSettle       = 1500 * time.Millisecond
	hiddenSignedOutSettle         = 2 * time.Second
)

var (
	// ErrWebViewSignedOut indicates the persistent WebView session is no longer signed in to YouTube Music.
	ErrWebViewSignedOut = errors.New("webview session is signed out")
	// ErrWebViewUnavailable indicates a hidden WebView refresh cannot run (for example, no parent window).
	ErrWebViewUnavailable = errors.New("webview refresh is unavailable")
)

var youtubeWebViewCookieURLs = []string{
	"https://music.youtube.com/",
	"https://www.youtube.com/",
	"https://youtube.com/",
	"https://accounts.youtube.com/",
	"https://accounts.google.com/",
	"https://www.google.com/",
	"https://google.com/",
}

func ytmusicWebViewSession() *mygo.Session {
	if runtime.GOOS == "android" {
		return mygo.DefaultSession()
	}
	return mygo.NewSession(ytmusicWebViewSessionName)
}

// ClearYouTubeWebViewCookies removes only Google/YouTube cookies from the YouTube
// Music WebView session so other integrations keep their cookies intact.
func ClearYouTubeWebViewCookies() {
	defer func() {
		_ = recover()
	}()
	sess := ytmusicWebViewSession()
	if sess == nil {
		return
	}
	for _, rawURL := range youtubeWebViewCookieURLs {
		list, err := sess.Cookies.List(mygo.CookieFilter{URL: rawURL})
		if err != nil {
			continue
		}
		for _, mc := range list {
			_ = sess.Cookies.Delete(mc)
		}
	}
}

// WebViewLoginResult holds cookies extracted from the persistent YouTube Music WebView session.
type WebViewLoginResult struct {
	CookieHeader       string
	Cookies            []Cookie
	DataSyncID         string
	DelegatedSessionID string
	AuthUser           string
	VisitorData        string
	ClientVersion      string
	Canceled           bool
}

type webViewScopeProbe struct {
	HasCfg             bool   `json:"hasCfg"`
	LoggedInKnown      bool   `json:"loggedInKnown"`
	LoggedIn           bool   `json:"loggedIn"`
	DataSyncID         string `json:"dataSyncId"`
	DelegatedSessionID string `json:"delegatedSessionId"`
	AuthUser           string `json:"authUser"`
	VisitorData        string `json:"visitorData"`
	ClientVersion      string `json:"clientVersion"`
}

const webViewScopeProbeJS = `(() => {
	const cfg = window.ytcfg;
	if (!cfg || typeof cfg.get !== "function") {
		return JSON.stringify({hasCfg: false, loggedInKnown: false, loggedIn: false});
	}
	const li = cfg.get("LOGGED_IN");
	const si = cfg.get("SESSION_INDEX");
	return JSON.stringify({
		hasCfg: true,
		loggedInKnown: typeof li === "boolean",
		loggedIn: li === true,
		dataSyncId: String(cfg.get("DATASYNC_ID") || ""),
		delegatedSessionId: String(cfg.get("DELEGATED_SESSION_ID") || ""),
		authUser: si === undefined || si === null ? "" : String(si),
		visitorData: String(cfg.get("VISITOR_DATA") || ""),
		clientVersion: String(cfg.get("INNERTUBE_CLIENT_VERSION") || "")
	});
})()`

func convertMyGoCookies(list []mygo.Cookie) []Cookie {
	converted := make([]Cookie, 0, len(list))
	for _, mc := range list {
		converted = append(converted, Cookie{
			Name:     mc.Name,
			Value:    mc.Value,
			Domain:   mc.Domain,
			Path:     mc.Path,
			Expires:  mc.Expires,
			Secure:   mc.Secure,
			HTTPOnly: mc.HTTPOnly,
		})
	}
	return converted
}

func captureMusicSessionResult(sess *mygo.Session, probe webViewScopeProbe) (WebViewLoginResult, bool) {
	if !probe.HasCfg || !probe.LoggedIn {
		return WebViewLoginResult{}, false
	}
	list, err := sess.Cookies.List(mygo.CookieFilter{URL: "https://music.youtube.com/"})
	if err != nil {
		return WebViewLoginResult{}, false
	}
	converted := convertMyGoCookies(list)
	header, ok := BuildYouTubeCookieHeader(converted, time.Now())
	if !ok {
		return WebViewLoginResult{}, false
	}
	delegatedID := strings.TrimSpace(probe.DelegatedSessionID)
	return WebViewLoginResult{
		CookieHeader:       header,
		Cookies:            converted,
		DataSyncID:         ResolveDataSyncID(delegatedID, probe.DataSyncID),
		DelegatedSessionID: delegatedID,
		AuthUser:           strings.TrimSpace(probe.AuthUser),
		VisitorData:        strings.TrimSpace(probe.VisitorData),
		ClientVersion:      strings.TrimSpace(probe.ClientVersion),
	}, true
}

func evalScopeProbe(ctx context.Context, page *mygo.Page) (webViewScopeProbe, bool) {
	if page == nil || ctx.Err() != nil {
		return webViewScopeProbe{}, false
	}
	evalCtx, evalCancel := context.WithTimeout(ctx, 2*time.Second)
	defer evalCancel()
	val, evalErr := page.EvalContext(evalCtx, webViewScopeProbeJS)
	if evalErr != nil {
		return webViewScopeProbe{}, false
	}
	rawJSON, ok := val.(string)
	if !ok || rawJSON == "" {
		return webViewScopeProbe{}, false
	}
	var probe webViewScopeProbe
	if err := json.Unmarshal([]byte(rawJSON), &probe); err != nil {
		return webViewScopeProbe{}, false
	}
	return probe, true
}

// OpenWebViewLogin opens a MyGo WebView window backed by the persistent YouTube Music
// session for Google sign-in, clears stale Google cookies first so account selection
// always works cleanly, captures authenticated YouTube Music cookies once ytcfg reports
// LOGGED_IN === true, and closes the window automatically.
func OpenWebViewLogin(parent *mygo.Window, onStatus func(string), onDone func(WebViewLoginResult, error)) func() {
	ctx, cancelCtx := context.WithCancel(context.Background())
	ClearYouTubeWebViewCookies()
	sess := ytmusicWebViewSession()

	win := mygo.NewWindow(mygo.WindowOptions{
		Title:           "Sign in to YouTube Music",
		URL:             YouTubeMusicSignInURL,
		Width:           520,
		Height:          680,
		MinWidth:        420,
		MinHeight:       540,
		Parent:          parent,
		BackgroundColor: "light-dark(#ffffff, #060608)",
		Page: mygo.PageOptions{
			Session:  sess,
			DevTools: mygo.DevToolsDisabled,
		},
	})

	var (
		doneOnce sync.Once
		closed   atomic.Bool
		checking atomic.Bool
		lastURL  atomic.Value
	)
	lastURL.Store("")

	emitStatus := func(msg string) {
		if onStatus != nil && ctx.Err() == nil {
			onStatus(msg)
		}
	}

	finish := func(res WebViewLoginResult, err error) {
		doneOnce.Do(func() {
			cancelCtx()
			if !closed.Load() {
				go win.Close()
			}
			if onDone != nil {
				onDone(res, err)
			}
		})
	}

	checkCookies := func() {
		if ctx.Err() != nil || !checking.CompareAndSwap(false, true) {
			return
		}
		go func() {
			defer checking.Store(false)
			if ctx.Err() != nil {
				return
			}
			raw, _ := lastURL.Load().(string)
			if !isMusicYouTubeURL(raw) {
				return
			}
			probe, ok := evalScopeProbe(ctx, win.Page())
			if !ok || !probe.HasCfg || !probe.LoggedIn {
				return
			}
			res, ok := captureMusicSessionResult(sess, probe)
			if !ok {
				return
			}
			rawNow, _ := lastURL.Load().(string)
			if !isMusicYouTubeURL(rawNow) || ctx.Err() != nil {
				return
			}
			finish(res, nil)
		}()
	}

	if page := win.Page(); page != nil {
		page.SetWindowOpenHandler(func(req mygo.WindowOpenRequest) *mygo.WindowOptions {
			u, err := url.Parse(req.URL)
			if req.UserInitiated && err == nil && strings.EqualFold(u.Scheme, "https") {
				return &mygo.WindowOptions{
					Width:  500,
					Height: 640,
					Parent: win,
				}
			}
			return nil
		})
		page.OnDidNavigate(func(rawURL string) {
			lastURL.Store(rawURL)
			if isMusicYouTubeURL(rawURL) {
				emitStatus("Completing YouTube Music sign-in…")
				time.AfterFunc(1200*time.Millisecond, checkCookies)
			} else {
				emitStatus("Signing in with Google…")
			}
		})
		page.OnDidFinishLoad(func() {
			if raw, _ := lastURL.Load().(string); isMusicYouTubeURL(raw) {
				checkCookies()
			}
		})
		page.OnDidFailLoad(func(le *mygo.LoadError) {
			if le == nil || ctx.Err() != nil {
				return
			}
			// Ignore transient aborted navigations during Google SSO redirects.
			desc := strings.ToLower(le.Description)
			if strings.Contains(desc, "abort") || strings.Contains(desc, "cancel") {
				return
			}
			emitStatus("Waiting for sign-in page…")
		})
	}

	win.OnClosed(func() {
		closed.Store(true)
		finish(WebViewLoginResult{Canceled: true}, nil)
	})

	go func() {
		ticker := time.NewTicker(1 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if raw, _ := lastURL.Load().(string); isMusicYouTubeURL(raw) {
					checkCookies()
				}
			}
		}
	}()

	emitStatus("Opening Google sign-in window…")

	return func() {
		finish(WebViewLoginResult{Canceled: true}, nil)
	}
}

// RefreshWebViewSession silently loads https://music.youtube.com/ in a hidden
// WebView using the persistent YouTube Music session so Chromium can run Google's
// native cookie rotation and passive sign-in without interrupting the user.
func RefreshWebViewSession(ctx context.Context, parent *mygo.Window) (WebViewLoginResult, error) {
	if parent == nil {
		return WebViewLoginResult{}, ErrWebViewUnavailable
	}
	rCtx, cancel := context.WithTimeout(ctx, hiddenRefreshTimeout)
	defer cancel()

	sess := ytmusicWebViewSession()
	if sess == nil {
		return WebViewLoginResult{}, ErrWebViewUnavailable
	}

	win := mygo.NewWindow(mygo.WindowOptions{
		Title:           "Refreshing YouTube Music session",
		URL:             "https://music.youtube.com/",
		Width:           420,
		Height:          320,
		Hidden:          true,
		SkipTaskbar:     true,
		Parent:          parent,
		BackgroundColor: "light-dark(#ffffff, #060608)",
		Page: mygo.PageOptions{
			Session:  sess,
			DevTools: mygo.DevToolsDisabled,
		},
	})

	type refreshOutcome struct {
		res WebViewLoginResult
		err error
	}
	outCh := make(chan refreshOutcome, 1)
	var (
		doneOnce         sync.Once
		closed           atomic.Bool
		checking         atomic.Bool
		mu               sync.Mutex
		lastURL          string
		googleLoginAt    time.Time
		musicSignedOutAt time.Time
		musicLoadedAt    time.Time
		firstLoggedInAt  time.Time
	)

	finish := func(res WebViewLoginResult, err error) {
		doneOnce.Do(func() {
			if !closed.Load() {
				go win.Close()
			}
			outCh <- refreshOutcome{res: res, err: err}
		})
	}

	checkState := func(loaded bool) {
		if rCtx.Err() != nil || !checking.CompareAndSwap(false, true) {
			return
		}
		go func() {
			defer checking.Store(false)
			if rCtx.Err() != nil {
				return
			}
			mu.Lock()
			raw := lastURL
			loginAt := googleLoginAt
			signedOutAt := musicSignedOutAt
			mu.Unlock()

			if isInteractiveGoogleLoginURL(raw) {
				if !loginAt.IsZero() && time.Since(loginAt) >= hiddenGoogleLoginSettle {
					finish(WebViewLoginResult{}, ErrWebViewSignedOut)
				}
				return
			}
			if !isMusicYouTubeURL(raw) {
				return
			}
			probe, ok := evalScopeProbe(rCtx, win.Page())
			if !ok {
				return
			}
			if probe.HasCfg && probe.LoggedIn {
				mu.Lock()
				if firstLoggedInAt.IsZero() {
					firstLoggedInAt = time.Now()
				}
				loadedAt := musicLoadedAt
				loggedInAt := firstLoggedInAt
				mu.Unlock()
				deadline, hasDeadline := rCtx.Deadline()
				nearDeadline := hasDeadline && time.Until(deadline) <= 2*time.Second
				settledAfterLoad := !loadedAt.IsZero() && time.Since(loadedAt) >= hiddenRefreshPostLoadSettle
				fallbackReady := time.Since(loggedInAt) >= hiddenRefreshLoggedInFallback
				if settledAfterLoad || fallbackReady || nearDeadline {
					if res, ok := captureMusicSessionResult(sess, probe); ok {
						finish(res, nil)
					}
				}
				return
			}
			if loaded && probe.HasCfg && probe.LoggedInKnown && !probe.LoggedIn {
				mu.Lock()
				if musicSignedOutAt.IsZero() {
					musicSignedOutAt = time.Now()
					signedOutAt = musicSignedOutAt
				}
				mu.Unlock()
				if time.Since(signedOutAt) >= hiddenSignedOutSettle {
					finish(WebViewLoginResult{}, ErrWebViewSignedOut)
				}
			}
		}()
	}

	if page := win.Page(); page != nil {
		page.OnDidNavigate(func(rawURL string) {
			mu.Lock()
			lastURL = rawURL
			if isInteractiveGoogleLoginURL(rawURL) {
				if googleLoginAt.IsZero() {
					googleLoginAt = time.Now()
				}
			} else {
				googleLoginAt = time.Time{}
			}
			if !isMusicYouTubeURL(rawURL) {
				musicSignedOutAt = time.Time{}
				musicLoadedAt = time.Time{}
				firstLoggedInAt = time.Time{}
			}
			mu.Unlock()
		})
		page.OnDidFinishLoad(func() {
			mu.Lock()
			raw := lastURL
			if isInteractiveGoogleLoginURL(raw) && googleLoginAt.IsZero() {
				googleLoginAt = time.Now()
			}
			scheduleSettle := false
			if isMusicYouTubeURL(raw) && musicLoadedAt.IsZero() {
				musicLoadedAt = time.Now()
				scheduleSettle = true
			}
			mu.Unlock()
			if scheduleSettle {
				time.AfterFunc(hiddenRefreshPostLoadSettle, func() {
					checkState(true)
				})
			}
			checkState(true)
		})
	}

	win.OnClosed(func() {
		closed.Store(true)
		finish(WebViewLoginResult{Canceled: true}, nil)
	})

	go func() {
		ticker := time.NewTicker(hiddenRefreshPollInterval)
		defer ticker.Stop()
		for {
			select {
			case <-rCtx.Done():
				return
			case <-ticker.C:
				checkState(false)
			}
		}
	}()

	select {
	case out := <-outCh:
		return out.res, out.err
	case <-rCtx.Done():
		finish(WebViewLoginResult{}, rCtx.Err())
		return WebViewLoginResult{}, rCtx.Err()
	}
}

func isInteractiveGoogleLoginURL(raw string) bool {
	if raw == "" {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	if !strings.EqualFold(u.Scheme, "https") || !strings.EqualFold(u.Hostname(), "accounts.google.com") {
		return false
	}
	path := strings.ToLower(u.Path)
	if strings.Contains(path, "/v3/signin") ||
		strings.Contains(path, "/signin/v2") ||
		strings.Contains(path, "/interactivelogin") {
		return true
	}
	if strings.Contains(path, "/servicelogin") {
		return !strings.EqualFold(u.Query().Get("passive"), "true")
	}
	return false
}

func isMusicYouTubeURL(raw string) bool {
	if raw == "" {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	return strings.EqualFold(u.Scheme, "https") && strings.EqualFold(u.Hostname(), "music.youtube.com")
}
