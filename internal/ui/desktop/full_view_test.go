package desktop

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestComputeFullViewMetricsScaling(t *testing.T) {
	sizes := []ui.Size{
		{Width: 720, Height: 500},
		{Width: 1220, Height: 780},
		{Width: 1440, Height: 900},
		{Width: 1920, Height: 1080},
		{Width: 2560, Height: 1440},
	}

	var prev fullViewMetrics
	for i, sz := range sizes {
		m := computeFullViewMetrics(sz)
		if i > 0 {
			if m.padLeft < prev.padLeft {
				t.Fatalf("padLeft regressed at %.0fx%.0f: %.1f < %.1f", sz.Width, sz.Height, m.padLeft, prev.padLeft)
			}
			if m.coverSize < prev.coverSize {
				t.Fatalf("coverSize regressed at %.0fx%.0f: %.1f < %.1f", sz.Width, sz.Height, m.coverSize, prev.coverSize)
			}
			if m.lyricFontSize < prev.lyricFontSize {
				t.Fatalf("lyricFontSize regressed at %.0fx%.0f: %.1f < %.1f", sz.Width, sz.Height, m.lyricFontSize, prev.lyricFontSize)
			}
		}

		rightW := sz.Width - m.padLeft - m.padRight - m.splitGap - m.leftColW
		if rightW < 300 {
			t.Fatalf("right column too narrow at %.0fx%.0f: %.1fpx (metrics=%+v)", sz.Width, sz.Height, rightW, m)
		}

		usedH := m.leftTopPad + m.leftBottomPad + 184 + 4*m.leftGap + m.coverSize
		if usedH > sz.Height+0.5 {
			t.Fatalf("left column overflows vertically at %.0fx%.0f: used=%.1f > h=%.1f (metrics=%+v)", sz.Width, sz.Height, usedH, sz.Height, m)
		}

		if sz.Width == 1220 && sz.Height == 780 {
			if m.padLeft < 96 {
				t.Fatalf("expected padLeft >= 96 at 1220x780, got %.1f", m.padLeft)
			}
			if m.coverSize <= 308 {
				t.Fatalf("expected coverSize > 308 at 1220x780, got %.1f", m.coverSize)
			}
		}

		prev = m
	}

	sm := computeFullViewMetrics(sizes[0])
	mid := computeFullViewMetrics(sizes[1])
	lg := computeFullViewMetrics(sizes[3])
	if !(sm.padLeft < mid.padLeft && mid.padLeft < lg.padLeft) {
		t.Fatalf("expected strictly increasing padLeft: small=%.1f mid=%.1f large=%.1f", sm.padLeft, mid.padLeft, lg.padLeft)
	}
	if !(sm.coverSize < mid.coverSize && mid.coverSize < lg.coverSize) {
		t.Fatalf("expected strictly increasing coverSize: small=%.1f mid=%.1f large=%.1f", sm.coverSize, mid.coverSize, lg.coverSize)
	}
	if !(sm.lyricFontSize < mid.lyricFontSize && mid.lyricFontSize < lg.lyricFontSize) {
		t.Fatalf("expected strictly increasing lyricFontSize: small=%.1f mid=%.1f large=%.1f", sm.lyricFontSize, mid.lyricFontSize, lg.lyricFontSize)
	}
}
