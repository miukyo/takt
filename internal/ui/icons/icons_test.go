package icons

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestKubaiIconsValidAndSupported(t *testing.T) {
	all := []struct {
		name string
		svg  *ui.SVG
	}{
		{"Home", Home},
		{"Charts", Charts},
		{"Moods", Moods},
		{"Search", Search},
		{"Heart", Heart},
		{"HeartFill", HeartFill},
		{"Clock", Clock},
		{"Bookmark", Bookmark},
		{"BookmarkFill", BookmarkFill},
		{"Sidebar", Sidebar},
		{"ChevronLeft", ChevronLeft},
		{"ChevronRight", ChevronRight},
		{"Link", Link},
		{"Refresh", Refresh},
		{"MoreHoriz", MoreHoriz},
		{"Close", Close},
		{"Trash", Trash},
		{"Play", Play},
		{"Pause", Pause},
		{"Next", Next},
		{"Prev", Prev},
		{"Shuffle", Shuffle},
		{"Repeat", Repeat},
		{"RepeatOne", RepeatOne},
		{"Volume", Volume},
		{"VolumeMute", VolumeMute},
		{"Queue", Queue},
		{"Lyrics", Lyrics},
		{"MusicNote", MusicNote},
		{"Radio", Radio},
	}

	for _, tc := range all {
		if tc.svg == nil {
			t.Errorf("%s: nil *ui.SVG", tc.name)
			continue
		}
		w, h := tc.svg.Size()
		if w != 24 || h != 24 {
			t.Errorf("%s: size = %.1fx%.1f, want 24x24", tc.name, w, h)
		}
		if unsup := tc.svg.Unsupported(); len(unsup) > 0 {
			t.Errorf("%s: unsupported SVG features: %v", tc.name, unsup)
		}
	}
}
