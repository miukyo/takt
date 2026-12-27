package assets

import (
	_ "embed"

	"github.com/egoist/mygo/ui"
)

//go:embed InterTight-Regular.ttf
var InterTightRegular []byte

//go:embed InterTight-Medium.ttf
var InterTightMedium []byte

//go:embed InterTight-SemiBold.ttf
var InterTightSemiBold []byte

//go:embed InterTight-Bold.ttf
var InterTightBold []byte

//go:embed apple_lossless.svg
var appleLosslessSVG []byte

//go:embed spotify.svg
var spotifySVG []byte

//go:embed logo.png
var SidebarLogoPNG []byte

//go:embed logo-black.png
var SidebarLogoBlackPNG []byte

var (
	AppleLosslessIcon = ui.MustParseSVG(appleLosslessSVG)
	SpotifyIcon       = ui.MustParseSVG(spotifySVG)
)
