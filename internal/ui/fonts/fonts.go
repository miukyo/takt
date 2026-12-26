package fonts

import (
	"sync"

	"github.com/egoist/mygo/ui"

	"takt/internal/ui/assets"
)

// Family is the registered font family name for Inter Tight across Takt's UI.
const Family = "Inter Tight"

var (
	registerOnce sync.Once
	registerErr  error
)

// Register registers the embedded OFL-licensed Inter Tight variable font with MyGo.
// Safe to call repeatedly from startup and view initialization.
func Register() error {
	registerOnce.Do(func() {
		registerErr = ui.RegisterFont(assets.InterTightFont, Family)
	})
	return registerErr
}
