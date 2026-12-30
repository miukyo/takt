package main

import (
	"context"
	"log"
	"runtime"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/updater"
	"github.com/egoist/mygo/ui"

	"takt/internal/artwork"
	"takt/internal/auth"
	"takt/internal/cache"
	"takt/internal/integrations"
	"takt/internal/player"
	"takt/internal/state"
	"takt/internal/storage"
	appui "takt/internal/ui"
	"takt/internal/ui/fonts"
	"takt/internal/ui/theme"
	"takt/internal/ytmusic"
	"takt/plugins/amlyrics"
	"takt/plugins/squircleglass"
)

func main() {
	isMobileOS := runtime.GOOS == "android" || runtime.GOOS == "ios"
	if !isMobileOS {
		mygo.Use(updater.Plugin)
	}
	if err := fonts.Register(); err != nil {
		log.Printf("register font: %v", err)
	}

	yt := ytmusic.NewClient()
	art := artwork.NewCache()
	libStore := storage.NewDefaultStore()
	defer libStore.Close()
	saved := libStore.Load()

	eng := player.NewEngine(yt, art, saved)
	st := state.NewStore(yt, eng, art, libStore, saved)
	st.InitPageCache(cache.DefaultDir("pages"))
	defer st.ClosePageCache()
	if runtime.GOOS == "android" {
		defer st.CloseAndroidUpdater()
	}
	authStore := auth.NewDefaultStore()
	st.SetAuthStore(authStore)
	integStore := integrations.NewDefaultStore()
	st.SetIntegrationsStore(integStore)

	startupCtx, cancelStartup := context.WithCancel(context.Background())
	var timersMu sync.Mutex
	var timers []*time.Timer
	var offBecomeActive func()
	after := func(d time.Duration, fn func()) {
		if d <= 0 {
			go fn()
			return
		}
		timersMu.Lock()
		if startupCtx.Err() != nil {
			timersMu.Unlock()
			return
		}
		t := time.AfterFunc(d, func() {
			if startupCtx.Err() != nil {
				return
			}
			fn()
		})
		timers = append(timers, t)
		timersMu.Unlock()
	}

	defer st.CloseIntegrations()
	defer st.StopAuthAutoRefresh()
	defer st.CancelPendingAuth()
	defer eng.Close()
	defer yt.Close()
	defer st.FlushPlayback()
	defer func() {
		cancelStartup()
		timersMu.Lock()
		off := offBecomeActive
		offBecomeActive = nil
		for _, t := range timers {
			t.Stop()
		}
		timers = nil
		timersMu.Unlock()
		if off != nil {
			off()
		}
	}()

	mygo.App.WhenReady(func() {
		off := mygo.App.OnDidBecomeActive(st.RefreshAuthSessionOnResume)
		timersMu.Lock()
		if startupCtx.Err() == nil {
			offBecomeActive = off
			timersMu.Unlock()
		} else {
			timersMu.Unlock()
			if off != nil {
				off()
			}
		}
		var winOpts mygo.WindowOptions
		switch {
		case isMobileOS:
			winOpts = mygo.WindowOptions{
				Title:           "Takt",
				BackgroundColor: "light-dark(#ffffff, #060608)",
				Content:         ui.View(appui.AppView(st)),
			}
		case appui.IsMobilePlatform():
			mygo.App.SetMenu(appui.BuildMenuWithUpdateItem(st, updater.MenuItem()))
			winOpts = mygo.WindowOptions{
				Title:           "Takt",
				Width:           390,
				Height:          844,
				MinWidth:        320,
				MinHeight:       568,
				StateKey:        "takt-mobile-preview",
				BackgroundColor: "light-dark(#ffffff, #060608)",
				TitleBarStyle:   mygo.TitleBarHiddenInset,
				TitleBarHeight:  theme.TitleBarHeight,
				Content:         ui.View(appui.AppView(st)),
			}
		case appui.IsTabletPlatform():
			mygo.App.SetMenu(appui.BuildMenuWithUpdateItem(st, updater.MenuItem()))
			winOpts = mygo.WindowOptions{
				Title:           "Takt",
				Width:           840,
				Height:          1080,
				MinWidth:        360,
				MinHeight:       500,
				StateKey:        "takt-tablet-preview",
				BackgroundColor: "light-dark(#ffffff, #060608)",
				TitleBarStyle:   mygo.TitleBarHiddenInset,
				TitleBarHeight:  theme.TitleBarHeight,
				Content:         ui.View(appui.AppView(st)),
			}
		default:
			mygo.App.SetMenu(appui.BuildMenuWithUpdateItem(st, updater.MenuItem()))
			winOpts = mygo.WindowOptions{
				Title:           "Takt",
				Width:           1220,
				Height:          780,
				MinWidth:        720,
				MinHeight:       500,
				StateKey:        "takt-main",
				BackgroundColor: "light-dark(#ffffff, #060608)",
				TitleBarStyle:   mygo.TitleBarHiddenInset,
				TitleBarHeight:  theme.TitleBarHeight,
				Content:         ui.View(appui.AppView(st)),
			}
		}
		win := mygo.NewWindow(winOpts)
		st.SetWindow(win)
		after(400*time.Millisecond, func() {
			squircleglass.PrewarmShaders()
			amlyrics.PrewarmShaders()
		})

		hasCachedHome := st.HasCachedRoute(st.Route.Peek())
		hasSavedAuth := authStore.HasSavedSession()
		switch {
		case hasCachedHome:
			st.LoadInitialCachedOnly()
		case !hasSavedAuth:
			st.LoadInitial()
		default:
			st.BrowseLoading.Set(true)
		}

		go func() {
			if startupCtx.Err() != nil {
				return
			}
			eng.InitSystemControls()
			eng.InitAndroidAudio()
			st.RestoreSavedSession()
			st.StartAuthAutoRefresh()
			st.RestoreIntegrations()
			cache.CleanDir(cache.DefaultDir("streams"))
		}()

		prewarmDelay := time.Duration(0)
		if isMobileOS {
			prewarmDelay = 1500 * time.Millisecond
		}
		after(prewarmDelay, func() {
			prewarmCtx, cancelPrewarm := context.WithTimeout(startupCtx, 20*time.Second)
			defer cancelPrewarm()
			yt.Prewarm(prewarmCtx)
		})
		after(2500*time.Millisecond, st.TryAutoConnectLossless)
		if runtime.GOOS == "android" {
			after(3*time.Second, func() {
				st.InitAndroidUpdater(nil)
				st.StartAndroidUpdateCheck()
			})
		}
		after(8*time.Second, st.PruneCaches)
	})

	if err := mygo.App.Run(); err != nil {
		log.Fatal(err)
	}
}
