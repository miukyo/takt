package fonts

import (
	"fmt"
	"sync"

	"github.com/egoist/mygo/ui"

	"takt/internal/ui/assets"
)

// Family is the registered font family name for Inter Tight across Takt's UI.
const Family = "Inter Tight"

var (
	registerOnce sync.Once
	registerErr  error

	interTightFonts = []struct {
		name string
		data []byte
	}{
		{"Regular", assets.InterTightRegular},
		{"Medium", assets.InterTightMedium},
		{"SemiBold", assets.InterTightSemiBold},
		{"Bold", assets.InterTightBold},
	}
)

// Register registers the embedded OFL-licensed Inter Tight static weight fonts
// with MyGo under one family. Android cannot select a variable font's weight
// axis from Typeface.createFromFile, so each weight is registered separately.
// Safe to call repeatedly from startup and view initialization.
func Register() error {
	registerOnce.Do(func() {
		for _, font := range interTightFonts {
			if err := ui.RegisterFont(font.data, Family); err != nil {
				registerErr = fmt.Errorf("register Inter Tight %s: %w", font.name, err)
				return
			}
		}
	})
	return registerErr
}
