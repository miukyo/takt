package icons

//go:generate go run ../../../tools/genkubai -out kubai_gen.go

import "github.com/egoist/mygo/ui"

func mustIcon(raw string) *ui.SVG {
	return ui.MustParseSVG([]byte(raw))
}
