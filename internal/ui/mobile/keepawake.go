package mobile

import (
	"runtime"
	"sync"

	"takt/modules/androidscreen"
)

var (
	keepScreenOnHook func(bool)

	screenCtrlOnce sync.Once
	screenCtrl     androidscreen.Controller
)

func setKeepScreenOn(on bool) {
	if keepScreenOnHook != nil {
		keepScreenOnHook(on)
		return
	}
	if runtime.GOOS != "android" {
		return
	}
	screenCtrlOnce.Do(func() {
		ctrl, err := androidscreen.NewController()
		if err == nil {
			screenCtrl = ctrl
		}
	})
	if screenCtrl != nil {
		screenCtrl.SetKeepScreenOn(on)
	}
}
