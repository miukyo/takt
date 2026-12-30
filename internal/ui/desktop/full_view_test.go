package desktop

import (
	"image"
	"path/filepath"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"takt/internal/domain"
	"takt/internal/state"
	"takt/internal/storage"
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

func TestFullViewSharedTextTransitionNoSquishOrJump(t *testing.T) {
	const (
		winW = 1220
		winH = 780
	)
	mount := func(title string) (*state.Store, *ui.Tester) {
		lib := storage.NewStore(filepath.Join(t.TempDir(), "library.json"))
		t.Cleanup(lib.Close)
		tr := domain.Track{
			ID:      "shared-short",
			Title:   title,
			Artists: []domain.ArtistRef{{ID: "ar1", Name: "Linkin Park"}},
		}
		st := state.NewStore(nil, nil, nil, lib, domain.LibrarySnapshot{Volume: 0.75})
		st.SetLyricsTranslator(nil)
		st.CurrentTrack.Set(&tr)
		view := func() {
			ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(s.RGB(12, 12, 16))).Children(func() {
				ui.Show(func() bool { return !st.FullViewOpen.Get() }, func() {
					PlayerBar(st)
				})
				FullView(st)
			})
		}
		tt := ui.NewTester(view, winW, winH)
		tt.SetDark(true)
		tt.Advance(64 * time.Millisecond)
		return st, tt
	}

	diffBounds := func(a, b *image.RGBA, minDiff int) (ui.Rect, bool) {
		minX, minY := winW, winH
		maxX, maxY := -1, -1
		for y := range winH {
			for x := range winW {
				pa := a.RGBAAt(x, y)
				pb := b.RGBAAt(x, y)
				d := absInt(int(pa.R)-int(pb.R)) + absInt(int(pa.G)-int(pb.G)) + absInt(int(pa.B)-int(pb.B))
				if d >= minDiff {
					if x < minX {
						minX = x
					}
					if x > maxX {
						maxX = x
					}
					if y < minY {
						minY = y
					}
					if y > maxY {
						maxY = y
					}
				}
			}
		}
		if maxX < 0 {
			return ui.Rect{}, false
		}
		return ui.Rect{X: float32(minX), Y: float32(minY), W: float32(maxX - minX + 1), H: float32(maxY - minY + 1)}, true
	}

	st, tt := mount("Numb")
	stBase, ttBase := mount("\u00a0")

	barTitleBox, ok := tt.Find("Numb")
	if !ok {
		t.Fatalf("missing PlayerBar title 'Numb'")
	}
	barInk, ok := diffBounds(tt.Image(), ttBase.Image(), 80)
	if !ok {
		t.Fatalf("no title ink diff in PlayerBar")
	}

	// Open FullView and let it settle to measure destination resting ink bounds.
	st.OpenFullView(0)
	stBase.OpenFullView(0)
	tt.Advance(700 * time.Millisecond)
	ttBase.Advance(700 * time.Millisecond)
	fullTitleBox, ok := tt.Find("Numb")
	if !ok {
		t.Fatalf("missing FullView title 'Numb'")
	}
	fullInk, ok := diffBounds(tt.Image(), ttBase.Image(), 80)
	if !ok {
		t.Fatalf("no title ink diff in FullView")
	}

	// Close back to resting PlayerBar before measuring open/close flights.
	st.CloseFullView()
	stBase.CloseFullView()
	tt.Advance(700 * time.Millisecond)
	ttBase.Advance(700 * time.Millisecond)

	hullX0 := min(barInk.X, fullInk.X) - 12
	hullY0 := min(barInk.Y, fullInk.Y) - 12
	hullX1 := max(barInk.X+barInk.W, fullInk.X+fullInk.W) + 12
	hullY1 := max(barInk.Y+barInk.H, fullInk.Y+fullInk.H) + 12
	minW := min(barInk.W, fullInk.W) - 4
	maxW := max(barInk.W, fullInk.W) + 6
	minH := min(barInk.H, fullInk.H) - 4
	maxH := max(barInk.H, fullInk.H) + 6

	// Open: check frame 1 starts at PlayerBar's ink position (not jumped sideways to box center).
	st.OpenFullView(0)
	stBase.OpenFullView(0)
	tt.Frame()
	ttBase.Frame()
	openStartInk, ok := diffBounds(tt.Image(), ttBase.Image(), 80)
	if !ok {
		t.Fatalf("missing title ink on open frame 1")
	}
	if dx := openStartInk.X - barInk.X; dx < -12 || dx > 12 {
		t.Fatalf("open frame 1 title X jumped: got=%.1f src=%.1f (dx=%.1f)", openStartInk.X, barInk.X, dx)
	}
	if dy := openStartInk.Y - barInk.Y; dy < -12 || dy > 12 {
		t.Fatalf("open frame 1 title Y jumped: got=%.1f src=%.1f (dy=%.1f)", openStartInk.Y, barInk.Y, dy)
	}

	// Check mid-flight bounding box stays inside the convex hull and is never squished.
	tt.Advance(120 * time.Millisecond)
	ttBase.Advance(120 * time.Millisecond)
	openMidInk, ok := diffBounds(tt.Image(), ttBase.Image(), 80)
	if !ok {
		t.Fatalf("missing mid-flight title ink on open")
	}
	if openMidInk.X < hullX0 || openMidInk.Y < hullY0 || openMidInk.X+openMidInk.W > hullX1 || openMidInk.Y+openMidInk.H > hullY1 {
		t.Fatalf("open mid-flight title escaped hull: got=%+v bar=%+v full=%+v", openMidInk, barInk, fullInk)
	}
	if openMidInk.W < minW || openMidInk.W > maxW || openMidInk.H < minH || openMidInk.H > maxH {
		t.Fatalf("open mid-flight title squished/stretched: got=%+v bar=%+v full=%+v", openMidInk, barInk, fullInk)
	}

	tt.Advance(700 * time.Millisecond)
	ttBase.Advance(700 * time.Millisecond)
	openSettledBox, ok := tt.Find("Numb")
	if !ok {
		t.Fatalf("missing settled FullView title 'Numb'")
	}
	if openSettledBox != fullTitleBox {
		t.Fatalf("open settled FullView box mismatch: got=%+v want=%+v", openSettledBox, fullTitleBox)
	}

	// Close: check frame 1 starts at FullView ink and mid-flight stays unsquished inside the hull.
	st.CloseFullView()
	stBase.CloseFullView()
	tt.Frame()
	ttBase.Frame()
	closeStartInk, ok := diffBounds(tt.Image(), ttBase.Image(), 80)
	if !ok {
		t.Fatalf("missing title ink on close frame 1")
	}
	if dx := closeStartInk.X - fullInk.X; dx < -12 || dx > 12 {
		t.Fatalf("close frame 1 title X jumped: got=%.1f src=%.1f (dx=%.1f)", closeStartInk.X, fullInk.X, dx)
	}
	if dy := closeStartInk.Y - fullInk.Y; dy < -12 || dy > 12 {
		t.Fatalf("close frame 1 title Y jumped: got=%.1f src=%.1f (dy=%.1f)", closeStartInk.Y, fullInk.Y, dy)
	}

	tt.Advance(120 * time.Millisecond)
	ttBase.Advance(120 * time.Millisecond)
	closeMidInk, ok := diffBounds(tt.Image(), ttBase.Image(), 80)
	if !ok {
		t.Fatalf("missing mid-flight title ink on close")
	}
	if closeMidInk.X < hullX0 || closeMidInk.Y < hullY0 || closeMidInk.X+closeMidInk.W > hullX1 || closeMidInk.Y+closeMidInk.H > hullY1 {
		t.Fatalf("close mid-flight title escaped hull: got=%+v bar=%+v full=%+v", closeMidInk, barInk, fullInk)
	}
	if closeMidInk.W < minW || closeMidInk.W > maxW || closeMidInk.H < minH || closeMidInk.H > maxH {
		t.Fatalf("close mid-flight title squished/stretched: got=%+v bar=%+v full=%+v", closeMidInk, barInk, fullInk)
	}

	tt.Advance(700 * time.Millisecond)
	ttBase.Advance(700 * time.Millisecond)
	closeSettledBox, ok := tt.Find("Numb")
	if !ok {
		t.Fatalf("missing settled PlayerBar title 'Numb'")
	}
	if closeSettledBox != barTitleBox {
		t.Fatalf("close settled PlayerBar box mismatch: got=%+v want=%+v", closeSettledBox, barTitleBox)
	}
	if _, ok := tt.Find("Linkin Park"); !ok {
		t.Fatalf("missing settled PlayerBar artist 'Linkin Park'")
	}

	// Also exercise a long title that ellipsizes in PlayerBar through open + close.
	longTrack := domain.Track{
		ID:      "shared-long",
		Title:   "Bohemian Rhapsody - Remastered 2011 Extended Edition",
		Artists: []domain.ArtistRef{{ID: "ar2", Name: "Queen"}},
	}
	st.CurrentTrack.Set(&longTrack)
	tt.Advance(64 * time.Millisecond)
	st.OpenFullView(0)
	tt.Frame()
	tt.Advance(120 * time.Millisecond)
	tt.Advance(700 * time.Millisecond)
	if _, ok := tt.Find(longTrack.Title); !ok {
		t.Fatalf("missing settled FullView long title")
	}
	st.CloseFullView()
	tt.Frame()
	tt.Advance(120 * time.Millisecond)
	tt.Advance(700 * time.Millisecond)
	if _, ok := tt.Find(longTrack.Title); !ok {
		t.Fatalf("missing settled PlayerBar long title")
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Errorf("untracked reads: %v", u)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Errorf("static effects: %v", se)
	}
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}
