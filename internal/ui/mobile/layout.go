package mobile

import (
	"github.com/egoist/mygo/ui"

	"takt/internal/ui/theme"
)

func isTabletWidth(w float32) bool {
	return w >= theme.MobileBreakpoint
}

func mobileContentWidth(c *ui.Context) float32 {
	w := c.Size().Get().Width
	if w <= 0 {
		w = 390
	}
	in := c.SafeArea().Get()
	return max(w-in.Left-in.Right, 280)
}

func mobileMoodColumns(w float32) int {
	switch {
	case w < 600:
		return 2
	case w < 820:
		return 3
	case w < 1080:
		return 4
	default:
		return 5
	}
}

func mobileCardGridColumns(w float32) int {
	switch {
	case w < 600:
		return 2
	case w < 780:
		return 3
	case w < 1000:
		return 4
	case w < 1220:
		return 5
	default:
		return 6
	}
}

func mobileCardGridSize(w float32, cols int, gap float32) float32 {
	return max((w-2*theme.MobilePageGutter-float32(cols-1)*gap)/float32(max(cols, 1)), 120)
}

func mobileListColumns(w float32) int {
	switch {
	case w < 720:
		return 1
	case w < 1140:
		return 2
	default:
		return 3
	}
}

func mobileSettingsColumns(w float32) int {
	if w < 760 {
		return 1
	}
	return 2
}
