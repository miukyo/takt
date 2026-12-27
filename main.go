package main

import (
	"context"
	"log"
	"runtime"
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
)

func main() {
	isMobileOS := runtime.GOOS == "android" || runtime.GOOS == "ios"
	if !isMobileOS {
		mygo.Use(updater.Plugin)
	}
	if err := fonts.Register(); err != nil {
		log.Printf("register font: %v", err)
	}
	cache.CleanDir(cache.DefaultDir("streams"))

	yt := ytmusic.NewClient()
	art := artwork.NewCache()
	libStore := storage.NewDefaultStore()
	defer libStore.Close()
	saved := libStore.Load()

	eng := player.NewEngine(yt, art, saved)
	st := state.NewStore(yt, eng, art, libStore, saved)
	if runtime.GOOS == "android" {
		st.InitAndroidUpdater(nil)
		defer st.CloseAndroidUpdater()
	}
	authStore := auth.NewDefaultStore()
	st.SetAuthStore(authStore)
	st.RestoreSavedSession()
	integStore := integrations.NewDefaultStore()
	st.SetIntegrationsStore(integStore)
	st.RestoreIntegrations()
	eng.InitSystemControls()

	prewarmCtx, cancelPrewarm := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancelPrewarm()
	go yt.Prewarm(prewarmCtx)
	go st.PruneCaches()

	defer st.CloseIntegrations()
	defer st.CancelPendingAuth()
	defer eng.Close()
	defer yt.Close()
	defer st.FlushPlayback()
	stopCookieRotation := st.StartCookieRotation()
	defer stopCookieRotation()

	mygo.App.WhenReady(func() {
		var winOpts mygo.WindowOptions
		switch {
		case isMobileOS:
			winOpts = mygo.WindowOptions{
				Title:           "Takt",
				BackgroundColor: "light-dark(#ffffff, #141416)",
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
				BackgroundColor: "light-dark(#ffffff, #141416)",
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
				BackgroundColor: "light-dark(#ffffff, #141416)",
				TitleBarStyle:   mygo.TitleBarHiddenInset,
				TitleBarHeight:  theme.TitleBarHeight,
				Content:         ui.View(appui.AppView(st)),
			}
		}
		win := mygo.NewWindow(winOpts)
		st.SetWindow(win)
		st.TryAutoConnectLossless()
		st.LoadInitial()
		if runtime.GOOS == "android" {
			st.StartAndroidUpdateCheck()
		}
	})

	if err := mygo.App.Run(); err != nil {
		log.Fatal(err)
	}
}
