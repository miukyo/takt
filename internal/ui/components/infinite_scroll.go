package components

import "github.com/egoist/mygo/ui"

const (
	infiniteScrollThreshold = float32(360)
	infiniteScrollRearmGap  = float32(80)
)

// AttachInfiniteScroll invokes onLoad when scroll approaches within the bottom threshold
// and re-arms once content height changes or the user scrolls back up past the re-arm gap.
func AttachInfiniteScroll(
	scroll *ui.ScrollState,
	hasMore, loading, loadingMore func() bool,
	onLoad func(),
) {
	if scroll == nil || hasMore == nil || loading == nil || loadingMore == nil || onLoad == nil {
		return
	}
	c := ui.Current()
	armed := true
	lastMaxY := float32(-1)

	ui.Effect(func() {
		hm := hasMore()
		ld := loading()
		lm := loadingMore()
		y := scroll.Y()
		maxY := scroll.MaxY()

		if !hm || ld {
			armed = true
			lastMaxY = -1
			return
		}
		if lm {
			return
		}
		if lastMaxY >= 0 && (maxY > lastMaxY+20 || maxY < lastMaxY-20) {
			armed = true
		}
		if maxY <= 0 {
			return
		}
		rem := maxY - y
		if rem > infiniteScrollThreshold+infiniteScrollRearmGap {
			armed = true
			return
		}
		if armed && y > 0 && rem <= infiniteScrollThreshold {
			armed = false
			lastMaxY = maxY
			c.Post(onLoad)
		}
	})
}
