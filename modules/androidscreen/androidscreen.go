// Package androidscreen provides Android window display controls such as keeping
// the screen awake while viewing synced lyrics.
package androidscreen

// Controller controls Android window display flags.
//
//mygo:native
type Controller interface {
	// SetKeepScreenOn enables or disables WindowManager.LayoutParams.FLAG_KEEP_SCREEN_ON.
	SetKeepScreenOn(on bool)
}
