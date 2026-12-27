package auth

import (
	"context"
	"net/url"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
)

// YouTubeMusicSignInURL opens Google Sign-In and redirects back to YouTube Music when finished.
const YouTubeMusicSignInURL = "https://accounts.google.com/ServiceLogin?service=youtube&uilel=3&passive=true&continue=https%3A%2F%2Fmusic.youtube.com%2F"

// WebViewLoginResult holds cookies extracted from an ephemeral sign-in WebView window.
type WebViewLoginResult struct {
	CookieHeader string
	Cookies      []Cookie
	Canceled     bool
}

// OpenWebViewLogin opens a private, ephemeral MyGo WebView window for Google/YouTube Music
// sign-in, captures authenticated YouTube Music cookies once sign-in finishes, and closes
// the window automatically. Calling the returned cancel function aborts the flow.
func OpenWebViewLogin(parent *mygo.Window, onStatus func(string), onDone func(WebViewLoginResult, error)) func() {
	ctx, cancelCtx := context.WithCancel(context.Background())
	sess := mygo.NewEphemeralSession()
	if runtime.GOOS == "android" {
		sess = mygo.DefaultSession()
	}

	win := mygo.NewWindow(mygo.WindowOptions{
		Title:           "Sign in to YouTube Music",
		URL:             YouTubeMusicSignInURL,
		Width:           520,
		Height:          680,
		MinWidth:        420,
		MinHeight:       540,
		Parent:          parent,
		BackgroundColor: "light-dark(#ffffff, #141416)",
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
			list, err := sess.Cookies.List(mygo.CookieFilter{URL: "https://music.youtube.com/"})
			if err != nil || ctx.Err() != nil {
				return
			}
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
			header, ok := BuildYouTubeCookieHeader(converted, time.Now())
			if !ok {
				return
			}
			rawNow, _ := lastURL.Load().(string)
			if !isMusicYouTubeURL(rawNow) || ctx.Err() != nil {
				return
			}
			// Cookies were read before win.Close destroys the ephemeral session store.
			finish(WebViewLoginResult{
				CookieHeader: header,
				Cookies:      converted,
			}, nil)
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
				time.AfterFunc(350*time.Millisecond, checkCookies)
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
