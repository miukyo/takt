package spotify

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

const (
	spotifyLoginURL = "https://accounts.spotify.com/login?continue=https%3A%2F%2Fopen.spotify.com%2F"
	tokenBridgeMark = "TAKT_SPOTIFY_TOKEN:"
)

// tokenHarvestPreload hooks the web player's own /api/token response and logs
// the compact session token JSON (< 4 KiB to satisfy MyGo's untrusted-origin
// bridge cap) with a sentinel prefix.
const tokenHarvestPreload = `(function() {
  if (window.__taktSpotifyTokenHooks) return;
  window.__taktSpotifyTokenHooks = true;
  var sent = false;
  var lastPayload = "";
  var originalFetch = window.fetch;
  var originalXHROpen = XMLHttpRequest.prototype.open;
  var originalXHRSend = XMLHttpRequest.prototype.send;

  function isAnonymousToken(v) {
    return v === true || String(v || "").toLowerCase() === "true";
  }

  function emitObject(obj) {
    if (sent || !obj || !obj.accessToken || isAnonymousToken(obj.isAnonymous)) return;
    var payload = JSON.stringify({
      accessToken: String(obj.accessToken || ""),
      accessTokenExpirationTimestampMs: Number(obj.accessTokenExpirationTimestampMs || 0),
      clientId: String(obj.clientId || ""),
      isAnonymous: Boolean(obj.isAnonymous)
    });
    lastPayload = payload;
    sent = true;
    console.log("TAKT_SPOTIFY_TOKEN:" + payload);
  }

  function emitBody(body) {
    if (sent || typeof body !== "string" || !body) return;
    try { emitObject(JSON.parse(body)); } catch (_) {}
  }

  function isTokenURL(u) {
    try { return String(u).indexOf("/api/token") !== -1; } catch (_) { return false; }
  }

  window.__taktSpotifyTokenReplay = function() {
    if (lastPayload) console.log("TAKT_SPOTIFY_TOKEN:" + lastPayload);
  };

  if (typeof originalFetch === "function") {
    window.fetch = function(input, init) {
      var url = (input && input.url) ? input.url : input;
      var result = originalFetch.apply(this, arguments);
      if (isTokenURL(url) && result && typeof result.then === "function") {
        try {
          result.then(function(res) {
            try { res.clone().text().then(emitBody).catch(function() {}); } catch (_) {}
          }).catch(function() {});
        } catch (_) {}
      }
      return result;
    };
  }

  XMLHttpRequest.prototype.open = function(method, url) {
    this.__taktSpotifyURL = url;
    return originalXHROpen.apply(this, arguments);
  };
  XMLHttpRequest.prototype.send = function() {
    var xhr = this;
    try {
      xhr.addEventListener("load", function() {
        if (isTokenURL(xhr.__taktSpotifyURL)) {
          try { emitBody(xhr.responseText); } catch (_) {}
        }
      });
    } catch (_) {}
    return originalXHRSend.apply(this, arguments);
  };

  function scan() {
    if (sent) return;
    try {
      var el = document.getElementById("session");
      if (el && el.textContent) {
        var parsed = JSON.parse(el.textContent);
        if (parsed && parsed.accessToken) {
          emitObject(parsed);
          if (sent) return;
        }
      }
    } catch (_) {}
    if (typeof originalFetch !== "function") return;
    try {
      originalFetch("/get_access_token?reason=transport&productType=web_player", { credentials: "include" })
        .then(function(r) { return r.ok ? r.json() : null; })
        .then(function(d) { emitObject(d); })
        .catch(function() {});
    } catch (_) {}
  }
  if (document.readyState === "loading") {
    document.addEventListener("DOMContentLoaded", scan);
  } else {
    scan();
  }
  setTimeout(scan, 1200);
  setTimeout(scan, 3000);
})();`

// OpenSpotifyLogin opens an ephemeral MyGo WebView window for Spotify sign-in,
// captures sp_dc and the full open.spotify.com Cookie header, and closes automatically.
func OpenSpotifyLogin(
	parent *mygo.Window,
	onStatus func(string),
	onDone func(spDc, cookieHeader string, canceled bool, err error),
) func() {
	ctx, cancelCtx := context.WithCancel(context.Background())
	sess := webViewSession()

	win := mygo.NewWindow(mygo.WindowOptions{
		Title:           "Sign in to Spotify",
		URL:             spotifyLoginURL,
		Width:           500,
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

	finish := func(spDc, header string, canceled bool, err error) {
		doneOnce.Do(func() {
			cancelCtx()
			if !closed.Load() {
				go win.Close()
			}
			if onDone != nil {
				onDone(spDc, header, canceled, err)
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
			if !isSpotifyWebURL(raw) {
				return
			}
			list, err := sess.Cookies.List(mygo.CookieFilter{URL: "https://open.spotify.com/"})
			if err != nil || ctx.Err() != nil {
				return
			}
			var spDc string
			parts := make([]string, 0, len(list))
			for _, mc := range list {
				if mc.Name == "" || mc.Value == "" {
					continue
				}
				if mc.Name == "sp_dc" {
					spDc = mc.Value
				}
				parts = append(parts, mc.Name+"="+mc.Value)
			}
			if spDc == "" {
				return
			}
			finish(spDc, strings.Join(parts, "; "), false, nil)
		}()
	}

	if page := win.Page(); page != nil {
		page.OnDidNavigate(func(rawURL string) {
			lastURL.Store(rawURL)
			if isSpotifyWebURL(rawURL) {
				emitStatus("Completing Spotify sign-in…")
				time.AfterFunc(400*time.Millisecond, checkCookies)
			} else {
				emitStatus("Signing in with Spotify…")
			}
		})
		page.OnDidFinishLoad(func() {
			if raw, _ := lastURL.Load().(string); isSpotifyWebURL(raw) {
				checkCookies()
			}
		})
	}

	win.OnClosed(func() {
		closed.Store(true)
		finish("", "", true, nil)
	})

	go func() {
		ticker := time.NewTicker(1 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if raw, _ := lastURL.Load().(string); isSpotifyWebURL(raw) {
					checkCookies()
				}
			}
		}
	}()

	emitStatus("Opening Spotify sign-in window…")
	return func() {
		finish("", "", true, nil)
	}
}

// HarvestSpotifyToken opens a hidden ephemeral WebView seeded with sp_dc (or full cookieHeader)
// and extracts a compact Spotify Web Player access token via PreloadScript + OnConsoleMessage.
func HarvestSpotifyToken(ctx context.Context, spDc, cookieHeader string) (TokenInfo, error) {
	if strings.TrimSpace(spDc) == "" && strings.TrimSpace(cookieHeader) == "" {
		return TokenInfo{}, errors.New("spotify: missing session cookie")
	}
	sess := webViewSession()
	if strings.TrimSpace(cookieHeader) != "" {
		for _, pair := range strings.Split(cookieHeader, ";") {
			name, val, ok := strings.Cut(strings.TrimSpace(pair), "=")
			if !ok || strings.TrimSpace(name) == "" {
				continue
			}
			_ = sess.Cookies.Set(mygo.Cookie{
				Name:     strings.TrimSpace(name),
				Value:    strings.TrimSpace(val),
				Domain:   ".spotify.com",
				Path:     "/",
				Secure:   true,
				HTTPOnly: name == "sp_dc",
			})
		}
	}
	if strings.TrimSpace(spDc) != "" {
		_ = sess.Cookies.Set(mygo.Cookie{
			Name:     "sp_dc",
			Value:    strings.TrimSpace(spDc),
			Domain:   ".spotify.com",
			Path:     "/",
			Secure:   true,
			HTTPOnly: true,
		})
	}

	resCh := make(chan TokenInfo, 1)
	win := mygo.NewWindow(mygo.WindowOptions{
		Title:       "Spotify Token",
		URL:         "https://open.spotify.com/",
		Width:       400,
		Height:      300,
		Hidden:      true,
		SkipTaskbar: true,
		Page: mygo.PageOptions{
			Session:       sess,
			PreloadScript: tokenHarvestPreload,
			DevTools:      mygo.DevToolsDisabled,
			Untrusted:     true,
		},
	})
	defer func() {
		go win.Close()
	}()

	if page := win.Page(); page != nil {
		replay := func() {
			_, _ = page.Eval("window.__taktSpotifyTokenReplay && window.__taktSpotifyTokenReplay()")
		}
		page.OnConsoleMessage(func(msg mygo.ConsoleMessage) {
			if !strings.HasPrefix(msg.Text, tokenBridgeMark) {
				return
			}
			raw := strings.TrimPrefix(msg.Text, tokenBridgeMark)
			var info TokenInfo
			if json.Unmarshal([]byte(raw), &info) == nil && strings.TrimSpace(info.AccessToken) != "" {
				select {
				case resCh <- info:
				default:
				}
			}
		})
		page.OnDidFinishLoad(func() { go replay() })
		go replay()
	}

	timeoutCtx, cancel := context.WithTimeout(ctx, 18*time.Second)
	defer cancel()
	select {
	case tok := <-resCh:
		if tok.IsAnonymous {
			return tok, errors.New("spotify: session cookie expired or invalid (anonymous token returned)")
		}
		return tok, nil
	case <-timeoutCtx.Done():
		return TokenInfo{}, errors.New("spotify: timed out reading Web Player access token")
	}
}

func webViewSession() *mygo.Session {
	if runtime.GOOS == "android" {
		return mygo.DefaultSession()
	}
	return mygo.NewEphemeralSession()
}

func isSpotifyWebURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	return strings.EqualFold(u.Scheme, "https") && strings.EqualFold(u.Hostname(), "open.spotify.com")
}
