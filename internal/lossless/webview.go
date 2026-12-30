package lossless

import (
	"context"
	"errors"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
)

const challengeURL = "https://monochrome.st/challenge"

const hiddenChallengeTimeout = 10 * time.Second

const challengePreload = `(function() {
  if (window.__taktLosslessHooked) return;
  window.__taktLosslessHooked = true;
  window.__taktLosslessToken = "";
  window.__taktLosslessError = "";
  function decorate() {
    if (document.getElementById("takt-heading")) return;
    var style = document.createElement("style");
    style.textContent = "html,body{height:100%;margin:0;background:#fff} body{padding:14px 16px;box-sizing:border-box;font-family:system-ui,-apple-system,'Segoe UI',sans-serif} #takt-heading{font-size:13px;font-weight:600;line-height:1.4;color:#111827;margin:0 0 10px} @media (prefers-color-scheme: dark){html,body{background:#060608} #takt-heading{color:#f3f4f6}}";
    (document.head || document.documentElement).appendChild(style);
    var heading = document.createElement("div");
    heading.id = "takt-heading";
    heading.textContent = "Verify you are human to enable lossless playback";
    document.body.insertBefore(heading, document.body.firstChild);
  }
  if (document.readyState === "loading") {
    document.addEventListener("DOMContentLoaded", decorate);
  } else {
    decorate();
  }
  function patch(v) {
    if (!v || v.__taktPatched || typeof v.render !== "function") return v;
    try {
      var original = v.render;
      v.render = function(el, opts) {
        opts = opts || {};
        var cb = opts.callback;
        opts.callback = function(token) {
          window.__taktLosslessToken = String(token || "");
          if (typeof cb === "function") {
            try { return cb.apply(this, arguments); } catch (_) {}
          }
        };
        var err = opts["error-callback"];
        opts["error-callback"] = function() {
          window.__taktLosslessError = "challenge error";
          if (typeof err === "function") {
            try { return err.apply(this, arguments); } catch (_) {}
          }
        };
        return original.call(this, el, opts);
      };
      v.__taktPatched = true;
    } catch (_) {}
    return v;
  }
  try {
    var currentOnTurnstile;
    Object.defineProperty(window, "onTurnstile", {
      configurable: true,
      get: function() { return currentOnTurnstile; },
      set: function(fn) {
        if (typeof fn !== "function") { currentOnTurnstile = fn; return; }
        currentOnTurnstile = function() {
          try { if (window.turnstile) patch(window.turnstile); } catch (_) {}
          return fn.apply(this, arguments);
        };
      }
    });
  } catch (_) {}
  var tries = 0;
  var timer = setInterval(function() {
    tries++;
    try {
      if (window.turnstile && !window.turnstile.__taktPatched) patch(window.turnstile);
    } catch (_) {}
    if (tries > 480) clearInterval(timer);
  }, 250);
})();`

const challengePoll = `(function() {
  try {
    var token = window.__taktLosslessToken || "";
    if (!token) {
      var inputs = document.querySelectorAll('input[name="cf-turnstile-response"]');
      for (var i = 0; i < inputs.length; i++) {
        if (inputs[i] && inputs[i].value) { token = String(inputs[i].value); break; }
      }
    }
    if (token) return "token:" + token;
    if (window.__taktLosslessError) return "error:" + window.__taktLosslessError;
  } catch (_) {}
  return "";
})();`

func OpenChallenge(
	parent *mygo.Window,
	onStatus func(string),
	onDone func(token string, canceled bool, err error),
) func() {
	return openChallenge(parent, onStatus, onDone, false, 2*time.Minute)
}

func OpenChallengeHidden(
	parent *mygo.Window,
	onStatus func(string),
	onDone func(token string, canceled bool, err error),
) func() {
	return openChallenge(parent, onStatus, onDone, true, hiddenChallengeTimeout)
}

func openChallenge(
	parent *mygo.Window,
	onStatus func(string),
	onDone func(token string, canceled bool, err error),
	hidden bool,
	timeout time.Duration,
) func() {
	ctx, cancelCtx := context.WithTimeout(context.Background(), timeout)
	sess := mygo.NewEphemeralSession()
	if runtime.GOOS == "android" {
		sess = mygo.DefaultSession()
	}
	win := mygo.NewWindow(mygo.WindowOptions{
		Title:           "Verify lossless playback",
		URL:             challengeURL,
		Width:           380,
		Height:          210,
		MinWidth:        340,
		MinHeight:       170,
		Hidden:          hidden,
		SkipTaskbar:     hidden,
		Parent:          parent,
		BackgroundColor: "light-dark(#ffffff, #060608)",
		Page: mygo.PageOptions{
			Session:       sess,
			DevTools:      mygo.DevToolsDisabled,
			PreloadScript: challengePreload,
		},
	})

	var (
		doneOnce sync.Once
		closed   atomic.Bool
	)
	emitStatus := func(msg string) {
		if onStatus != nil && ctx.Err() == nil {
			onStatus(msg)
		}
	}
	finish := func(token string, canceled bool, err error) {
		doneOnce.Do(func() {
			cancelCtx()
			if !closed.Load() {
				go win.Close()
			}
			if onDone != nil {
				onDone(token, canceled, err)
			}
		})
	}

	page := win.Page()
	if page == nil {
		finish("", false, errors.New("lossless: challenge window is unavailable"))
		return func() {}
	}
	page.OnDidFinishLoad(func() {
		emitStatus("Complete the browser check to enable lossless playback.")
	})
	win.OnClosed(func() {
		closed.Store(true)
		finish("", true, nil)
	})

	emitStatus("Opening browser check for lossless playback.")
	go func() {
		ticker := time.NewTicker(350 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				if errors.Is(ctx.Err(), context.DeadlineExceeded) {
					finish("", false, errors.New("lossless: challenge timed out"))
				}
				return
			case <-ticker.C:
				value, err := page.EvalContext(ctx, challengePoll)
				if err != nil {
					continue
				}
				raw, _ := value.(string)
				switch {
				case strings.HasPrefix(raw, "token:"):
					token := strings.TrimSpace(strings.TrimPrefix(raw, "token:"))
					if token != "" {
						finish(token, false, nil)
						return
					}
				case strings.HasPrefix(raw, "error:"):
					finish("", false, errors.New("lossless: challenge failed"))
					return
				}
			}
		}
	}()

	return func() {
		finish("", true, nil)
	}
}
