package amlyrics

import (
	"math"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"takt/plugins/squircleglass"
)

const (
	lyricBlurNearSigma = float32(1.0)
	lyricBlurFarSigma  = float32(1.8)
)

// ViewOptions configures the reusable MyGo am-lyrics component.
type ViewOptions struct {
	State            func() State
	PositionSec      func() float64
	Playing          func() bool
	DurationSec      func() float64
	Compact          bool           // True for right inspector sidebar; false for immersive Full View.
	FontSize         func() float32 // Optional reactive font size (e.g. window-size responsive in Full View); nil uses default.
	OnDarkBackdrop   bool           // True when drawn over a dark cover-art shader backdrop.
	NoBlur           bool
	BlurEnabled      func() bool      // Optional reactive override controlling unfocused-line blur.
	ShowTranslations *ui.Signal[bool] // Optional shared signal for translation/romanization visibility.
	SidePadding      float32          // Optional horizontal padding around lyrics; zero uses the compact/default value.
	BottomPad        float32
	TopMargin        float32
	BottomMargin     float32
	OnSeek           func(time.Duration)
	OnSwitchSource   func()
	SwitchIcon       *ui.SVG
	TranslationsIcon *ui.SVG
	EmptyIcon        *ui.SVG
}

type lyricPalette struct {
	active      s.Color
	inactive    s.Color
	past        s.Color
	bgVocal     s.Color
	translation s.Color
	muted       s.Color
	hoverBg     s.Color
	pillBg      s.Color
	pillHoverBg s.Color
	pillText    s.Color
	dot         s.Color
	emptyIconBg s.Color
}

func resolvePalette(t *ui.Theme, onDark bool) lyricPalette {
	if onDark {
		return lyricPalette{
			active:      s.RGBA(255, 255, 255, 0.98),
			inactive:    s.RGBA(255, 255, 255, 0.42),
			past:        s.RGBA(255, 255, 255, 0.34),
			bgVocal:     s.RGBA(255, 255, 255, 0.68),
			translation: s.RGBA(255, 255, 255, 0.56),
			muted:       s.RGBA(255, 255, 255, 0.58),
			hoverBg:     s.RGBA(255, 255, 255, 0.08),
			pillBg:      s.RGBA(255, 255, 255, 0.12),
			pillHoverBg: s.RGBA(255, 255, 255, 0.20),
			pillText:    s.RGBA(255, 255, 255, 0.90),
			dot:         s.RGBA(255, 255, 255, 0.92),
			emptyIconBg: s.RGBA(255, 255, 255, 0.10),
		}
	}
	if t != nil && t.Dark {
		return lyricPalette{
			active:      s.RGBA(255, 255, 255, 0.96),
			inactive:    s.RGBA(255, 255, 255, 0.38),
			past:        s.RGBA(255, 255, 255, 0.30),
			bgVocal:     s.RGBA(255, 255, 255, 0.62),
			translation: s.RGBA(255, 255, 255, 0.52),
			muted:       s.RGBA(255, 255, 255, 0.50),
			hoverBg:     s.RGBA(255, 255, 255, 0.06),
			pillBg:      s.RGBA(255, 255, 255, 0.09),
			pillHoverBg: s.RGBA(255, 255, 255, 0.15),
			pillText:    s.RGBA(255, 255, 255, 0.88),
			dot:         s.RGBA(255, 255, 255, 0.85),
			emptyIconBg: s.RGBA(255, 255, 255, 0.08),
		}
	}
	return lyricPalette{
		active:      s.RGBA(20, 20, 24, 0.96),
		inactive:    s.RGBA(20, 20, 24, 0.34),
		past:        s.RGBA(20, 20, 24, 0.28),
		bgVocal:     s.RGBA(20, 20, 24, 0.58),
		translation: s.RGBA(20, 20, 24, 0.50),
		muted:       s.RGBA(20, 20, 24, 0.54),
		hoverBg:     s.RGBA(0, 0, 0, 0.045),
		pillBg:      s.RGBA(0, 0, 0, 0.06),
		pillHoverBg: s.RGBA(0, 0, 0, 0.11),
		pillText:    s.RGBA(20, 20, 24, 0.86),
		dot:         s.RGBA(20, 20, 24, 0.78),
		emptyIconBg: s.RGBA(0, 0, 0, 0.06),
	}
}

type lyricClock struct {
	mu            sync.Mutex
	videoID       string
	reportedPosMs float64
	anchorPosMs   float64
	anchorWall    time.Time
	playing       bool
	hasAnchor     bool
	dirty         bool
	hardSnap      bool
}

func (ck *lyricClock) sync(videoID string, posMs float64, playing bool) {
	ck.mu.Lock()
	defer ck.mu.Unlock()
	if !ck.hasAnchor || ck.videoID != videoID || ck.playing != playing {
		ck.videoID = videoID
		ck.reportedPosMs = posMs
		ck.playing = playing
		ck.dirty = true
		ck.hardSnap = true
		return
	}
	prevReported := ck.reportedPosMs
	ck.reportedPosMs = posMs
	ck.dirty = true
	if !playing || math.Abs(posMs-prevReported) > 450 || posMs < prevReported-50 {
		ck.hardSnap = true
	}
}

func (ck *lyricClock) nowMs(wall time.Time, reduceMotion bool) float64 {
	ck.mu.Lock()
	defer ck.mu.Unlock()
	if ck.dirty {
		if !ck.hasAnchor || ck.hardSnap || !ck.playing || reduceMotion {
			ck.anchorPosMs = ck.reportedPosMs
		} else {
			elapsed := float64(wall.Sub(ck.anchorWall).Microseconds()) / 1000.0
			if elapsed < 0 {
				elapsed = 0
			} else if elapsed > 1500 {
				elapsed = 1500
			}
			cur := ck.anchorPosMs + elapsed
			if math.Abs(ck.reportedPosMs-cur) > 250 {
				ck.anchorPosMs = ck.reportedPosMs
			} else {
				ck.anchorPosMs = cur + (ck.reportedPosMs-cur)*0.35
			}
		}
		ck.anchorWall = wall
		ck.hasAnchor = true
		ck.dirty = false
		ck.hardSnap = false
	}
	if !ck.hasAnchor {
		return 0
	}
	if !ck.playing || reduceMotion {
		return ck.anchorPosMs
	}
	elapsed := float64(wall.Sub(ck.anchorWall).Microseconds()) / 1000.0
	if elapsed < 0 {
		elapsed = 0
	} else if elapsed > 1500 {
		elapsed = 1500
	}
	return ck.anchorPosMs + elapsed
}

func (ck *lyricClock) isPlaying() bool {
	ck.mu.Lock()
	defer ck.mu.Unlock()
	return ck.playing
}

type wordRiseReturnState struct {
	offset    float32
	from      float32
	started   time.Time
	returning bool
}

type placedSyllable struct {
	syl    Syllable
	layout *ui.TextLayout
	x      float32
	y      float32
	w      float32
	h      float32
	isCJK  bool
}

type visualRow struct {
	items []placedSyllable
	width float32
	h     float32
}

type lineLayoutCache struct {
	width    float32
	fontSize float32
	showTr   bool
	padX     float32
	padY     float32
	font     string

	leadRows  []visualRow
	leadPlain *ui.TextLayout
	bgRows    []visualRow
	bgPlain   *ui.TextLayout
	trLayout  *ui.TextLayout
	tlLayout  *ui.TextLayout

	leadH  float32
	bgH    float32
	tlH    float32
	trH    float32
	totalH float32
}

func buildWordRows(_ *ui.Painter, syls []Syllable, st s.Attr, fontSize, maxW float32) ([]visualRow, float32) {
	return layoutWordRows(syls, st, fontSize, maxW)
}

func layoutWordRows(syls []Syllable, st s.Attr, fontSize, maxW float32) ([]visualRow, float32) {
	if len(syls) == 0 || maxW <= 0 {
		return nil, 0
	}
	// DirectWrite on Windows trims trailing spaces from TextLayout.Width; measure space advance explicitly.
	spaceW := ui.ShapeText("a b", st, 0).Width - ui.ShapeText("ab", st, 0).Width
	if spaceW < fontSize*0.18 {
		spaceW = fontSize * 0.28
	}

	type wordGroup struct {
		items      []placedSyllable
		w          float32
		h          float32
		spaceAfter bool
	}
	var groups []wordGroup
	var cur wordGroup
	for i, sy := range syls {
		drawText := strings.TrimSpace(sy.Text)
		if drawText == "" {
			if len(cur.items) > 0 {
				cur.spaceAfter = true
				groups = append(groups, cur)
				cur = wordGroup{}
			} else if len(groups) > 0 {
				groups[len(groups)-1].spaceAfter = true
			}
			continue
		}
		l := ui.ShapeText(drawText, st, 0)
		w := l.Width
		h := l.Height
		if h <= 0 {
			h = max(fontSize*1.2, 20)
		}
		ps := placedSyllable{
			syl:    sy,
			layout: l,
			w:      w,
			h:      h,
			isCJK:  ContainsCJK(drawText),
		}
		cur.items = append(cur.items, ps)
		cur.w += w
		if h > cur.h {
			cur.h = h
		}
		needSpace := false
		if i < len(syls)-1 {
			next := syls[i+1]
			explicitSpace := endsWithSpace(sy.Text) || startsWithSpace(next.Text)
			cjkPair := ContainsCJK(drawText) && ContainsCJK(strings.TrimSpace(next.Text))
			needSpace = explicitSpace || (!sy.Part && !cjkPair)
		}
		if needSpace {
			cur.spaceAfter = true
			groups = append(groups, cur)
			cur = wordGroup{}
		}
	}
	if len(cur.items) > 0 {
		groups = append(groups, cur)
	}

	// A word group may be wider than the line (for example an unspaced CJK
	// phrase or a long single token). Split oversized groups into breakable
	// units so they wrap instead of overflowing the lyrics column.
	wrapGroups := make([]wordGroup, 0, len(groups))
	for _, g := range groups {
		if g.w <= maxW || len(g.items) == 0 {
			wrapGroups = append(wrapGroups, g)
			continue
		}
		for idx, it := range g.items {
			after := g.spaceAfter && idx == len(g.items)-1
			if it.w <= maxW {
				wrapGroups = append(wrapGroups, wordGroup{
					items:      []placedSyllable{it},
					w:          it.w,
					h:          it.h,
					spaceAfter: after,
				})
				continue
			}
			drawText := strings.TrimSpace(it.syl.Text)
			made := false
			for _, r := range drawText {
				if strings.TrimSpace(string(r)) == "" {
					if made {
						wrapGroups[len(wrapGroups)-1].spaceAfter = true
					}
					continue
				}
				l := ui.ShapeText(string(r), st, 0)
				w := l.Width
				h := l.Height
				if h <= 0 {
					h = max(fontSize*1.2, 20)
				}
				sub := placedSyllable{
					syl:    it.syl,
					layout: l,
					w:      w,
					h:      h,
					isCJK:  ContainsCJK(string(r)),
				}
				wrapGroups = append(wrapGroups, wordGroup{
					items: []placedSyllable{sub},
					w:     w,
					h:     h,
				})
				made = true
			}
			if !made {
				wrapGroups = append(wrapGroups, wordGroup{
					items: []placedSyllable{it},
					w:     it.w,
					h:     it.h,
				})
			}
			if after && len(wrapGroups) > 0 {
				wrapGroups[len(wrapGroups)-1].spaceAfter = true
			}
		}
	}

	var rows []visualRow
	var row visualRow
	var totalH float32
	prevSpace := false
	for _, g := range wrapGroups {
		gap := float32(0)
		if len(row.items) > 0 && prevSpace {
			gap = spaceW
		}
		if len(row.items) > 0 && row.width+gap+g.w > maxW {
			rows = append(rows, row)
			totalH += row.h
			row = visualRow{}
			gap = 0
		}
		row.width += gap
		for _, it := range g.items {
			it.x = row.width
			row.width += it.w
			if it.h > row.h {
				row.h = it.h
			}
			row.items = append(row.items, it)
		}
		prevSpace = g.spaceAfter
	}
	if len(row.items) > 0 {
		rows = append(rows, row)
		totalH += row.h
	}
	return rows, totalH
}

func lyricTextStyle(font string, attrs ...s.Attr) s.Attr {
	if font == "" {
		return s.Of(attrs...)
	}
	all := make([]s.Attr, 0, len(attrs)+1)
	all = append(all, s.Font(font))
	all = append(all, attrs...)
	return s.Of(all...)
}

func (lc *lineLayoutCache) ensure(
	p *ui.Painter,
	ln Line,
	maxW, fontSize, padX, padY float32,
	showTr bool,
	font string,
) {
	if lc.width == maxW && lc.fontSize == fontSize && lc.showTr == showTr && lc.padX == padX && lc.padY == padY && lc.font == font && lc.totalH > 0 {
		return
	}
	lc.width = maxW
	lc.fontSize = fontSize
	lc.showTr = showTr
	lc.padX = padX
	lc.padY = padY
	lc.font = font

	availW := max(maxW-padX*2, 48)
	leadStyle := lyricTextStyle(font, s.FontSize(fontSize), s.FontWeight(s.Bold), s.LineHeight(1.22))
	if ln.IsWordSynced && len(ln.Syllables) > 0 {
		lc.leadRows, lc.leadH = buildWordRows(p, ln.Syllables, leadStyle, fontSize, availW)
		lc.leadPlain = nil
	} else {
		lc.leadPlain = p.ShapeText(ln.Text, leadStyle, availW)
		lc.leadH = lc.leadPlain.Height
		lc.leadRows = nil
	}

	bgSize := max(fontSize*0.66, 12)
	bgStyle := lyricTextStyle(font, s.FontSize(bgSize), s.FontWeight(s.Semibold), s.LineHeight(1.2))
	lc.bgRows = nil
	lc.bgPlain = nil
	lc.bgH = 0
	if ln.BackgroundText != "" {
		if len(ln.BackgroundSyllables) > 0 {
			lc.bgRows, lc.bgH = buildWordRows(p, ln.BackgroundSyllables, bgStyle, bgSize, availW)
		} else {
			lc.bgPlain = p.ShapeText(ln.BackgroundText, bgStyle, availW)
			lc.bgH = lc.bgPlain.Height
		}
	}

	altSize := max(fontSize*0.58, 11.5)
	altStyle := lyricTextStyle(font, s.FontSize(altSize), s.FontWeight(s.Medium), s.LineHeight(1.22))
	lc.tlLayout = nil
	lc.trLayout = nil
	lc.tlH = 0
	lc.trH = 0
	if showTr {
		if ln.Transliteration != "" {
			lc.tlLayout = p.ShapeText(ln.Transliteration, altStyle, availW)
			lc.tlH = lc.tlLayout.Height
		}
		if ln.Translation != "" {
			lc.trLayout = p.ShapeText(ln.Translation, altStyle, availW)
			lc.trH = lc.trLayout.Height
		}
	}

	h := padY*2 + lc.leadH
	if lc.bgH > 0 {
		h += 4 + lc.bgH
	}
	if lc.tlH > 0 {
		h += 3 + lc.tlH
	}
	if lc.trH > 0 {
		h += 3 + lc.trH
	}
	lc.totalH = max(h, fontSize+padY*2)
}

func alignRowX(ln Line, availW, rowW, padX float32) float32 {
	if ln.OppositeTurn || ln.RTL {
		return padX + max(availW-rowW, 0)
	}
	return padX
}

func lineTimeBounds(ln Line) (startMs, endMs int64) {
	startMs = ln.StartMs
	endMs = ln.EndMs
	if ln.BackgroundStartMs > 0 && (startMs == 0 || ln.BackgroundStartMs < startMs) {
		startMs = ln.BackgroundStartMs
	}
	if ln.BackgroundEndMs > endMs {
		endMs = ln.BackgroundEndMs
	}
	for _, sy := range ln.Syllables {
		if sy.StartMs > 0 && (startMs == 0 || sy.StartMs < startMs) {
			startMs = sy.StartMs
		}
		if sy.EndMs > endMs {
			endMs = sy.EndMs
		}
	}
	for _, sy := range ln.BackgroundSyllables {
		if sy.StartMs > 0 && (startMs == 0 || sy.StartMs < startMs) {
			startMs = sy.StartMs
		}
		if sy.EndMs > endMs {
			endMs = sy.EndMs
		}
	}
	return startMs, endMs
}

type activeState struct {
	primary int
	indices []int // Sorted indices of all currently active (focused) lines, including overlapping sublyrics.
}

func (a activeState) isActive(idx int) bool {
	if idx < 0 {
		return false
	}
	_, ok := slices.BinarySearch(a.indices, idx)
	return ok
}

func sameActiveState(a, b activeState) bool {
	return a.primary == b.primary && slices.Equal(a.indices, b.indices)
}

func findActiveLines(lines []Line, posMs float64, wordSynced bool) activeState {
	if len(lines) == 0 {
		return activeState{primary: -1}
	}
	primary := findActiveLineIndex(lines, posMs, wordSynced)
	var active []int
	for i, ln := range lines {
		startMs, endMs := lineTimeBounds(ln)
		overlapping := endMs > startMs && posMs >= float64(startMs) && posMs < float64(endMs)
		if i == primary || overlapping {
			active = append(active, i)
		}
	}
	return activeState{primary: primary, indices: active}
}

func findActiveLineIndex(lines []Line, posMs float64, wordSynced bool) int {
	if len(lines) == 0 {
		return -1
	}
	lookAhead := 0.0
	if len(lines) > 1 {
		gap := float64(max(lines[1].StartMs-lines[0].EndMs, 0)) / 1000.0
		lookAhead = LineChangeLookAheadMs(gap, wordSynced)
	}
	queryMs := posMs + lookAhead
	best := -1
	for i, ln := range lines {
		if queryMs >= float64(ln.StartMs) {
			best = i
		} else {
			break
		}
	}
	return best
}

func hasAnyTranslations(lines []Line) bool {
	for _, ln := range lines {
		if ln.Translation != "" || ln.Transliteration != "" {
			return true
		}
	}
	return false
}

func normalizeLyricFontSize(sz float32) float32 {
	if sz <= 0 {
		return 30
	}
	return float32(math.Round(float64(min(max(sz, 16), 56))))
}

func lyricMetricsForFont(fontSize float32, compact bool) (lineGap, padX, padY, maxRisePx float32) {
	if compact {
		return 8, 8, 5, 1.6
	}
	scale := fontSize / 30.0
	lineGap = float32(math.Round(float64(18 * scale)))
	padX = float32(math.Round(float64(12 * scale)))
	padY = float32(math.Round(float64(7 * scale)))
	maxRisePx = 2.4 * scale
	return lineGap, padX, padY, maxRisePx
}

// View renders an Apple Music-style word- and line-synced lyrics view ported from binimum/am-lyrics.
func View(opts ViewOptions) ui.Element {
	c := ui.Current()
	fontFamily := ui.Untrack(func() string { return c.Theme().Font })
	ss := ui.NewScrollState()
	activeIdxSig := ui.NewSignal(-1)
	hasPrimaryMemo := ui.NewMemo(func() bool { return activeIdxSig.Get() >= 0 })
	activeStateSig := ui.NewSignalFunc(activeState{primary: -1}, sameActiveState)
	userScrolling := ui.NewSignal(false)
	showTranslations := opts.ShowTranslations
	if showTranslations == nil {
		showTranslations = ui.NewSignal(true)
	}

	clock := &lyricClock{}
	var alive atomic.Bool
	alive.Store(true)

	var scrollMu sync.Mutex
	var scrollTimer *time.Timer
	var scrollGen uint64
	var lineHeightsMu sync.Mutex
	var lineBtns []ui.Element
	var linePaintEls []ui.Element
	var lineTiers []*ui.Signal[uint8]
	var gapEls []ui.Element
	var clockProbeEl ui.Element
	var activeLinesMu sync.Mutex
	var activeLines []Line
	var activeWordSynced bool
	var activeSynced bool
	var lastPostedAct activeState
	lastPostedAct.primary = -1

	repaintClockAndActive := func(act activeState) {
		lineHeightsMu.Lock()
		paintEls := linePaintEls
		gaps := gapEls
		probe := clockProbeEl
		lineHeightsMu.Unlock()

		if probe != (ui.Element{}) {
			probe.Repaint()
		}
		seen := make(map[int]struct{}, len(act.indices)+1)
		repaintIdx := func(i int) {
			if i < 0 || i >= len(paintEls) {
				return
			}
			if _, ok := seen[i]; ok {
				return
			}
			seen[i] = struct{}{}
			if paintEls[i] != (ui.Element{}) {
				paintEls[i].Repaint()
			}
		}
		repaintIdx(act.primary)
		for _, i := range act.indices {
			repaintIdx(i)
		}
		for _, g := range gaps {
			if g != (ui.Element{}) {
				g.Repaint()
			}
		}
	}

	repaintActiveElements := func(prev, next activeState) {
		lineHeightsMu.Lock()
		paintEls := linePaintEls
		sigs := lineTiers
		gaps := gapEls
		probe := clockProbeEl
		lineHeightsMu.Unlock()

		activeLinesMu.Lock()
		synced := activeSynced
		activeLinesMu.Unlock()

		syncLineTiersSlice(sigs, synced, prev, next)

		if probe != (ui.Element{}) {
			probe.Repaint()
		}
		seen := make(map[int]struct{}, (len(prev.indices)+len(next.indices)+2)*5)
		repaintNeighbors := func(center int) {
			if center < 0 {
				return
			}
			for i := center - 2; i <= center+2; i++ {
				if i < 0 || i >= len(paintEls) {
					continue
				}
				if _, ok := seen[i]; ok {
					continue
				}
				seen[i] = struct{}{}
				if paintEls[i] != (ui.Element{}) {
					paintEls[i].Repaint()
				}
			}
		}
		repaintNeighbors(prev.primary)
		repaintNeighbors(next.primary)
		for _, i := range prev.indices {
			repaintNeighbors(i)
		}
		for _, i := range next.indices {
			repaintNeighbors(i)
		}
		for _, g := range gaps {
			if g != (ui.Element{}) {
				g.Repaint()
			}
		}
	}

	ui.OnCleanup(func() {
		alive.Store(false)
		scrollMu.Lock()
		if scrollTimer != nil {
			scrollTimer.Stop()
			scrollTimer = nil
		}
		scrollMu.Unlock()
		lineHeightsMu.Lock()
		lineBtns = nil
		linePaintEls = nil
		lineTiers = nil
		gapEls = nil
		clockProbeEl = ui.Element{}
		lineHeightsMu.Unlock()
		activeLinesMu.Lock()
		activeLines = nil
		activeLinesMu.Unlock()
	})

	pauseAutoScroll := func() {
		if !userScrolling.Peek() {
			userScrolling.Set(true)
		}
		scrollMu.Lock()
		scrollGen++
		gen := scrollGen
		if scrollTimer != nil {
			scrollTimer.Stop()
		}
		scrollTimer = time.AfterFunc(UserScrollResumeDelay, func() {
			if !alive.Load() {
				return
			}
			c.Post(func() {
				if !alive.Load() {
					return
				}
				scrollMu.Lock()
				match := scrollGen == gen
				scrollMu.Unlock()
				if match {
					userScrolling.Set(false)
				}
			})
		})
		scrollMu.Unlock()
	}

	resumeAutoScrollNow := func() {
		scrollMu.Lock()
		scrollGen++
		if scrollTimer != nil {
			scrollTimer.Stop()
			scrollTimer = nil
		}
		scrollMu.Unlock()
		if userScrolling.Peek() {
			userScrolling.Set(false)
		}
	}

	defaultFontSize := float32(30)
	topPad := float32(36)
	sidePad := float32(12)
	if opts.Compact {
		defaultFontSize = 19
		topPad = 16
		sidePad = 10
	}
	if opts.SidePadding > 0 {
		sidePad = opts.SidePadding
	}
	defaultLineGap, defaultPadX, _, _ := lyricMetricsForFont(defaultFontSize, opts.Compact)
	var fontSizeMemo ui.Reader[float32]
	var recenterPending *ui.Signal[bool]
	currentFontSize := defaultFontSize
	peekFontSize := func() float32 { return currentFontSize }
	if opts.FontSize != nil {
		fontSizeMemo = ui.NewMemo(func() float32 { return normalizeLyricFontSize(opts.FontSize()) })
		recenterPending = ui.NewSignal(false)
		currentFontSize = fontSizeMemo.Peek()
		ui.Watch(fontSizeMemo.Get, func(next, _ float32) {
			currentFontSize = next
			lineHeightsMu.Lock()
			paintEls := slices.Clone(linePaintEls)
			gaps := slices.Clone(gapEls)
			lineHeightsMu.Unlock()
			for _, el := range paintEls {
				if el.Valid() {
					el.Relayout()
				}
			}
			for _, g := range gaps {
				if g.Valid() {
					g.Relayout()
				}
			}
			recenterPending.Set(true)
		})
	}
	bottomPad := opts.BottomMargin
	if bottomPad <= 0 {
		bottomPad = opts.BottomPad
	}
	if bottomPad <= 0 {
		if opts.Compact {
			bottomPad = 32
		} else {
			bottomPad = 48
		}
	}
	if opts.TopMargin > 0 {
		topPad = opts.TopMargin
	} else if !opts.Compact {
		topPad = 56
	}

	// Keep clock and active line synchronized whenever player signals change.
	type clockSnap struct {
		videoID string
		active  int
		posMs   float64
		playing bool
	}
	readSnap := func() clockSnap {
		st := opts.State()
		pos := 0.0
		if opts.PositionSec != nil {
			pos = opts.PositionSec()
		}
		playing := false
		if opts.Playing != nil {
			playing = opts.Playing()
		}
		return clockSnap{
			videoID: st.VideoID,
			active:  st.ActiveIndex,
			posMs:   pos * 1000.0,
			playing: playing,
		}
	}
	var (
		lastSnap    clockSnap
		hasLastSnap bool
	)
	applySnap := func(sn clockSnap) {
		clock.sync(sn.videoID, sn.posMs, sn.playing)
		prevAct := activeStateSig.Peek()
		nextAct := activeState{primary: -1}
		st := ui.Untrack(opts.State)
		if st.HasSynced() {
			if src := st.Active(); src != nil {
				nextAct = findActiveLines(src.Lines, sn.posMs, src.IsWordSynced)
			}
		}
		trackOrSourceChanged := !hasLastSnap || lastSnap.videoID != sn.videoID || lastSnap.active != sn.active
		playingChanged := !hasLastSnap || lastSnap.playing != sn.playing
		jumped := !hasLastSnap || math.Abs(sn.posMs-lastSnap.posMs) > 450 || sn.posMs < lastSnap.posMs-50
		lastSnap = sn
		hasLastSnap = true

		if nextAct.primary != activeIdxSig.Peek() {
			activeIdxSig.Set(nextAct.primary)
		}
		if !sameActiveState(prevAct, nextAct) {
			activeStateSig.Set(nextAct)
		}
		activeLinesMu.Lock()
		lastPostedAct = nextAct
		activeLinesMu.Unlock()
		switch {
		case trackOrSourceChanged || !sameActiveState(prevAct, nextAct):
			repaintActiveElements(prevAct, nextAct)
		case playingChanged || jumped:
			repaintClockAndActive(nextAct)
		case sn.playing:
			lineHeightsMu.Lock()
			probe := clockProbeEl
			lineHeightsMu.Unlock()
			if probe != (ui.Element{}) {
				probe.Repaint()
			}
		}
	}
	applySnap(ui.Untrack(readSnap))
	ui.Watch(readSnap, func(sn, _ clockSnap) {
		applySnap(sn)
	})

	host := ui.Box().Style(
		s.Direction(s.Vertical),
		s.Grow(1),
		s.MinHeight(0),
		s.Width(s.Fill),
		s.Position(s.Relative),
	)

	var root ui.Element
	scrollRatio := float32(0.34)
	if opts.Compact {
		scrollRatio = 0.38
	}
	scrollToLine := func(idx int, reduceMotion bool) bool {
		if idx < 0 || userScrolling.Peek() || root == (ui.Element{}) {
			return false
		}
		viewport := root.Bounds()
		if viewport.H <= 0 {
			return false
		}
		lineHeightsMu.Lock()
		if idx >= len(lineBtns) || lineBtns[idx] == (ui.Element{}) {
			lineHeightsMu.Unlock()
			return false
		}
		btn := lineBtns[idx]
		lineHeightsMu.Unlock()

		line := btn.Bounds()
		if line.H <= 0 {
			return false
		}
		delta := line.Center().Y - (viewport.Y + viewport.H*scrollRatio)
		target := max(ss.Y()+delta, 0)
		if reduceMotion {
			ss.ScrollTo(0, target)
			return true
		}
		ss.ScrollTo(0, target, ui.Animation{
			Spring: ui.SpringOptions{Duration: 760 * time.Millisecond, Bounce: 0.0},
		})
		return true
	}

	initialScrollPending := ui.NewSignal(true)
	ui.Effect(func() {
		idx := activeIdxSig.Get()
		if idx < 0 || userScrolling.Get() || ui.Untrack(initialScrollPending.Get) {
			return
		}
		st := opts.State()
		if !st.HasSynced() {
			return
		}
		src := st.Active()
		if src == nil {
			return
		}
		rm := c.Preferences().ReduceMotion
		scrollToLine(idx, rm)
	})

	host.Children(func() {
		// Zero-size boundary probe sits outside ScrollView so it is never viewport-culled
		// when scrolled down; it schedules RepaintAfter only until the next lyric boundary
		// instead of calling AnimationFrame on the ScrollView.
		probe := ui.Box().
			Style(s.Position(s.Absolute), s.Top(0), s.Left(0), s.Width(0), s.Height(0)).
			PassThrough(true)
		lineHeightsMu.Lock()
		clockProbeEl = probe
		lineHeightsMu.Unlock()
		probe.Draw(func(p *ui.Painter, _ ui.Rect) {
			activeLinesMu.Lock()
			isSynced := activeSynced
			ws := activeWordSynced
			ls := activeLines
			prevAct := lastPostedAct
			activeLinesMu.Unlock()
			if !isSynced || p.ReduceMotion() || !clock.isPlaying() {
				return
			}
			nowMs := clock.nowMs(p.Now(), false)
			nextAct := findActiveLines(ls, nowMs, ws)
			if !sameActiveState(prevAct, nextAct) {
				activeLinesMu.Lock()
				lastPostedAct = nextAct
				activeLinesMu.Unlock()
				c.Post(func() {
					if !alive.Load() {
						return
					}
					oldAct := activeStateSig.Peek()
					if nextAct.primary != activeIdxSig.Peek() {
						activeIdxSig.Set(nextAct.primary)
					}
					if !sameActiveState(oldAct, nextAct) {
						activeStateSig.Set(nextAct)
					}
					repaintActiveElements(oldAct, nextAct)
				})
			}
			p.RepaintAfter(nextBoundaryDelay(ls, nowMs, ws))
		})

		root = ui.ScrollView().
			Scrollbars(false).
			TrackScroll(ss).
			OnScroll(func(_ ui.ScrollEvent) bool {
				pauseAutoScroll()
				return false
			}).
			Style(
				s.Grow(1),
				s.MinHeight(0),
				s.Width(s.Fill),
			)

		root.Children(func() {
			ui.Show(initialScrollPending.Get, func() {
				ui.AfterFrame(func() {
					if userScrolling.Peek() {
						return
					}
					idx := activeIdxSig.Peek()
					st := ui.Untrack(opts.State)
					if idx < 0 || !st.HasSynced() {
						return
					}
					src := st.Active()
					if src != nil && scrollToLine(idx, c.Preferences().ReduceMotion) {
						initialScrollPending.Set(false)
					}
				})
			})

			if fontSizeMemo != nil {
				ui.Show(recenterPending.Get, func() {
					ui.AfterFrame(func() {
						if !alive.Load() {
							return
						}
						if !userScrolling.Peek() {
							idx := activeIdxSig.Peek()
							st := ui.Untrack(opts.State)
							if idx >= 0 && st.HasSynced() && st.Active() != nil {
								scrollToLine(idx, true)
							}
						}
						recenterPending.Set(false)
					})
				})
			}

			ui.Dynamic(func() {
				st := opts.State()
				pal := resolvePalette(c.Theme(), opts.OnDarkBackdrop)

				switch {
				case st.Loading:
					activeLinesMu.Lock()
					activeSynced = false
					activeLines = nil
					activeLinesMu.Unlock()
					lineHeightsMu.Lock()
					lineBtns = nil
					linePaintEls = nil
					lineTiers = nil
					gapEls = nil
					lineHeightsMu.Unlock()
					ui.Column().Style(
						s.Width(s.Fill),
						s.Margin(topPad+48, 0, bottomPad, 0),
						s.Padding(0, sidePad),
						s.Gap(10),
						s.Align(s.Center),
						s.Justify(s.Center),
					).Children(func() {
						ui.Spinner().Label("Loading lyrics")
						ui.Text("Loading lyrics…").Style(s.FontSize(13), s.TextColor(pal.muted))
					})

				case st.Active() == nil:
					activeLinesMu.Lock()
					activeSynced = false
					activeLines = nil
					activeLinesMu.Unlock()
					lineHeightsMu.Lock()
					lineBtns = nil
					linePaintEls = nil
					lineTiers = nil
					gapEls = nil
					lineHeightsMu.Unlock()
					msg := st.Err
					if msg == "" {
						msg = "Play a song to view synced or plain lyrics."
					}
					title := "No Lyrics"
					if st.Err != "" {
						title = "Lyrics Unavailable"
					}
					ui.Column().Style(
						s.Width(s.Fill),
						s.Margin(topPad+40, 0, bottomPad, 0),
						s.Padding(0, sidePad+12),
						s.Gap(10),
						s.Align(s.Center),
						s.Justify(s.Center),
					).Children(func() {
						if opts.EmptyIcon != nil {
							ui.Box().Style(
								s.Width(48),
								s.Height(48),
								s.Align(s.Center),
								s.Justify(s.Center),
							).Material(squircleglass.Surface{
								CornerRadius: 14,
								Fill:         pal.emptyIconBg,
								Border:       s.Transparent,
								BottomGlow:   0,
							}).Children(func() {
								ui.Icon(opts.EmptyIcon).Style(s.Width(22), s.Height(22), s.TextColor(pal.muted))
							})
						}
						ui.Text(title).Style(s.FontSize(16), s.FontWeight(s.Semibold), s.TextColor(pal.active))
						ui.Text(msg).Style(s.FontSize(13), s.TextColor(pal.muted), s.TextAlign(s.Center))
					})

				default:
					src := st.Active()
					lines := src.Lines
					synced := src.IsWordSynced || src.IsLineSynced
					gaps := []InstrumentalGap(nil)
					if synced {
						gaps = FindInstrumentalGaps(lines)
					}
					gapByLine := make(map[int]int, len(gaps))
					for gi, g := range gaps {
						gapByLine[g.InsertBeforeIndex] = gi
					}
					initAct := activeStateSig.Peek()
					lineHeightsMu.Lock()
					lineBtns = make([]ui.Element, len(lines))
					linePaintEls = make([]ui.Element, len(lines))
					lineTiers = make([]*ui.Signal[uint8], len(lines))
					gapEls = make([]ui.Element, len(gaps))
					lineHeightsMu.Unlock()

					activeLinesMu.Lock()
					activeSynced = synced
					activeWordSynced = src.IsWordSynced
					activeLines = lines
					lastPostedAct = initAct
					activeLinesMu.Unlock()

					hasAlt := hasAnyTranslations(lines)
					trShown := showTranslations.Get()

					colGapAttr := s.Gap(defaultLineGap)
					if fontSizeMemo != nil {
						colGapAttr = s.Dynamic(func() s.Attr {
							lg, _, _, _ := lyricMetricsForFont(fontSizeMemo.Get(), opts.Compact)
							return s.Gap(lg)
						})
					}
					ui.Column().Style(
						s.Width(s.Fill),
						s.Margin(topPad, 0, bottomPad, 0),
						s.Padding(0, sidePad),
						colGapAttr,
					).OnScroll(func(_ ui.ScrollEvent) bool {
						pauseAutoScroll()
						return false
					}).Children(func() {
						for i, ln := range lines {
							if gi, hasGap := gapByLine[i]; hasGap {
								var gapEl ui.Element
								ui.Box().Style(s.Width(s.Fill), s.Overflow(s.Clip)).Children(func() {
									gapEl = renderInstrumentalGap(gaps[gi], clock, opts.OnDarkBackdrop, opts.Compact, peekFontSize)
								})
								lineHeightsMu.Lock()
								if gi < len(gapEls) {
									gapEls[gi] = gapEl
								}
								lineHeightsMu.Unlock()
							}

							idx := i
							line := ln
							originX := float32(0)
							btnAlign := s.Start
							if line.OppositeTurn || line.RTL {
								originX = 1
								btnAlign = s.End
							}
							tierSig := ui.NewSignal(lineBlurTier(synced, initAct, idx))
							lineHeightsMu.Lock()
							if idx < len(lineTiers) {
								lineTiers[idx] = tierSig
							}
							lineHeightsMu.Unlock()

							var cache lineLayoutCache
							var focus focusTween
							riseStates := make(map[int64]*wordRiseReturnState)
							var measCapW float32
							var measBoxW float32
							var measBoxH float32
							var measTr bool
							var measFontSize float32

							rowStyle := []s.Attr{s.Width(s.Fill), s.Overflow(s.Clip)}
							if line.ParagraphBreak {
								if fontSizeMemo != nil {
									rowStyle = append(rowStyle, s.Dynamic(func() s.Attr {
										lg, _, _, _ := lyricMetricsForFont(fontSizeMemo.Get(), opts.Compact)
										return s.MarginTop(lg * 0.9)
									}))
								} else {
									rowStyle = append(rowStyle, s.MarginTop(defaultLineGap*0.9))
								}
							}
							var btn ui.Element
							var textBox ui.Element
							ui.Box().Style(rowStyle...).Children(func() {
								btn = ui.ButtonBase().Group().
									Style(
										s.Direction(s.Vertical),
										s.Width(s.Fill),
										s.Align(btnAlign),
										s.Cursor(s.CursorPointer),
										ui.Animate(lyricLineTransition),
										s.Pressed(s.Scale(0.95)),
									).
									Material(squircleglass.Surface{
										CornerRadius: 14,
										Fill:         s.Transparent,
										HoverFill:    pal.hoverBg,
										Border:       s.Transparent,
										BottomGlow:   0,
									}).
									Label(line.Text).
									OnClick(func() {
										if synced && opts.OnSeek != nil {
											resumeAutoScrollNow()
											opts.OnSeek(time.Duration(line.StartMs) * time.Millisecond)
										}
									}).
									Children(func() {
										// Keep s.Blur on a wrapper element so Repaint/AnimationFrame
										// on the child textBox marks dirtyPaint<<16 on the blur layer.
										ui.Box().Style(
											s.Direction(s.Vertical),
											s.MaxWidth(s.Fill),
											s.GroupHover(s.Blur(0)),
											s.Dynamic(func() s.Attr {
												tier := tierSig.Get()
												scrolling := userScrolling.Get()
												hasPrimary := hasPrimaryMemo.Get()
												blurOn := !opts.NoBlur
												if opts.BlurEnabled != nil && !opts.BlurEnabled() {
													blurOn = false
												}
												rm := c.Preferences().ReduceMotion
												sigma := float32(0)
												if synced && hasPrimary && blurOn && !scrolling && !rm {
													switch tier {
													case 1:
														sigma = lyricBlurNearSigma
													case 2:
														sigma = lyricBlurFarSigma
													}
												}
												return s.Blur(sigma)
											}),
										).Children(func() {
											textBox = ui.Box()
										})
									})
							})

							textBox.Measure(func(maxW, _ float32) (float32, float32) {
								fs := peekFontSize()
								if measBoxH > 0 && measTr == trShown && measFontSize == fs && maxW >= measBoxW && maxW <= measCapW {
									return measBoxW, measBoxH
								}
								_, px, py, _ := lyricMetricsForFont(fs, opts.Compact)
								bw, bh := measureLineBox(line, maxW, fs, px, py, trShown, fontFamily)
								measCapW = maxW
								measBoxW = bw
								measBoxH = bh
								measTr = trShown
								measFontSize = fs
								return bw, bh
							})

							textBox.Draw(func(p *ui.Painter, r ui.Rect) {
								if r.W <= 0 || r.H <= 0 {
									return
								}
								rm := p.ReduceMotion()
								pPal := resolvePalette(p.Theme(), opts.OnDarkBackdrop)
								fs := peekFontSize()
								_, px, py, risePx := lyricMetricsForFont(fs, opts.Compact)
								cache.ensure(p, line, r.W, fs, px, py, trShown, fontFamily)

								nowMs := clock.nowMs(p.Now(), rm)
								act := activeStateSig.Peek()
								isActive := !synced || act.isActive(idx)
								isPast := synced && !isActive && act.primary >= 0 && idx < act.primary
								target := float32(0)
								if isActive {
									target = 1
								}
								focusV := focus.at(target, 280*time.Millisecond, p.Now(), rm)
								if focus.moving() {
									p.AnimationFrame()
								}
								restCol := pPal.inactive
								if isPast {
									restCol = pPal.past
								}
								fadedCol := lerpColor(p.Theme().Resolve(restCol), p.Theme().Resolve(pPal.active), focusV)
								bgCol := lerpColor(p.Theme().Resolve(pPal.inactive), p.Theme().Resolve(pPal.bgVocal), focusV)

								availW := max(r.W-px*2, 48)
								returningRise := false
								drawLineText := func(tp *ui.Painter, baseX, baseY float32) {
									y := baseY + py
									leadTint := fadedCol
									bgTint := bgCol
									trTint := p.Theme().Resolve(pPal.translation)

									if line.IsWordSynced && len(cache.leadRows) > 0 {
										for _, row := range cache.leadRows {
											rowX := baseX + alignRowX(line, availW, row.width, px)
											for _, ps := range row.items {
												wx := rowX + ps.x
												wy := y
												if isActive {
													durMs := max(ps.syl.EndMs-ps.syl.StartMs, 1)
													elapsedMs := nowMs - float64(ps.syl.StartMs)
													prog := float32(min(max(elapsedMs/float64(durMs), 0.0), 1.0))
													featherEm := float32(BaseWipeGradientEm)
													if ps.isCJK {
														featherEm = float32(CJKWipeGradientEm)
													}
													featherPx := fs * featherEm
													elapsedSec := elapsedMs / 1000.0
													dy := float32(0)
													scale := float32(1)
													glow := float32(0)
													if !rm && elapsedSec > 0 {
														dy = WordRiseOffset(elapsedSec, risePx)
														if IsEmphasisEligible(ps.syl.Text, durMs) {
															scale, glow = EmphasisEnvelope(elapsedSec, float64(durMs)/1000.0)
														}
													}
													riseState := riseStates[ps.syl.StartMs]
													if riseState == nil {
														riseState = &wordRiseReturnState{}
														riseStates[ps.syl.StartMs] = riseState
													}
													riseState.offset = dy
													riseState.returning = false
													actCol := p.Theme().Resolve(pPal.active)
													inactCol := p.Theme().Resolve(pPal.inactive)
													drawWord := func() {
														PaintWipeText(tp, ps.layout, wx, wy, prog, featherPx, line.RTL, actCol, inactCol, glow)
													}
													if dy != 0 || scale != 1 {
														cx := wx + ps.w*0.5
														cy := wy + ps.h*0.5
														m := ui.Matrix{
															A: scale,
															D: scale,
															X: cx * (1 - scale),
															Y: cy*(1-scale) + dy,
														}
														tp.Transform(m, drawWord)
													} else {
														drawWord()
													}
												} else {
													dy := float32(0)
													if riseState := riseStates[ps.syl.StartMs]; riseState != nil && riseState.offset != 0 {
														now := p.Now()
														if !riseState.returning {
															riseState.from = riseState.offset
															riseState.started = now
															riseState.returning = true
														}
														progress := min(max(float32(now.Sub(riseState.started))/float32(240*time.Millisecond), 0), 1)
														dy = riseState.from * (1 - ui.EaseOut(progress))
														if progress >= 1 {
															delete(riseStates, ps.syl.StartMs)
														} else {
															returningRise = true
														}
													}
													if dy != 0 {
														m := ui.Matrix{A: 1, D: 1, Y: dy}
														tp.Transform(m, func() { tp.Text(ps.layout, wx, wy, leadTint) })
													} else {
														tp.Text(ps.layout, wx, wy, leadTint)
													}
												}
											}
											y += row.h
										}
									} else if cache.leadPlain != nil {
										lx := baseX + alignRowX(line, availW, cache.leadPlain.Width, px)
										tp.Text(cache.leadPlain, lx, y, leadTint)
										y += cache.leadH
									}

									if cache.bgH > 0 {
										y += 4
										if len(cache.bgRows) > 0 {
											for _, row := range cache.bgRows {
												rx := baseX + alignRowX(line, availW, row.width, px)
												for _, ps := range row.items {
													if isActive {
														durMs := max(ps.syl.EndMs-ps.syl.StartMs, 1)
														prog := float32(min(max((nowMs-float64(ps.syl.StartMs))/float64(durMs), 0.0), 1.0))
														PaintWipeText(
															tp,
															ps.layout,
															rx+ps.x,
															y,
															prog,
															max(fs*0.45, 6),
															line.RTL,
															p.Theme().Resolve(pPal.bgVocal),
															p.Theme().Resolve(pPal.inactive),
															0,
														)
													} else {
														tp.Text(ps.layout, rx+ps.x, y, bgTint)
													}
												}
												y += row.h
											}
										} else if cache.bgPlain != nil {
											bx := baseX + alignRowX(line, availW, cache.bgPlain.Width, px)
											tp.Text(cache.bgPlain, bx, y, bgTint)
											y += cache.bgH
										}
									}

									if trShown && cache.tlLayout != nil {
										y += 3
										tx := baseX + alignRowX(line, availW, cache.tlLayout.Width, px)
										tp.Text(cache.tlLayout, tx, y, trTint)
										y += cache.tlH
									}
									if trShown && cache.trLayout != nil {
										y += 3
										tx := baseX + alignRowX(line, availW, cache.trLayout.Width, px)
										tp.Text(cache.trLayout, tx, y, trTint)
									}
								}

								lineScale := float32(1)
								if synced {
									lineScale = 0.97 + 0.03*focusV
								}
								if synced && lineScale < 0.999 {
									cx := r.X + originX*r.W
									cy := r.Y + r.H*0.5
									m := ui.Matrix{
										A: lineScale,
										D: lineScale,
										X: cx * (1 - lineScale),
										Y: cy * (1 - lineScale),
									}
									p.Transform(m, func() { drawLineText(p, r.X, r.Y) })
								} else {
									drawLineText(p, r.X, r.Y)
								}
								if line.IsWordSynced && synced && !rm &&
									((isActive && clock.isPlaying()) || returningRise) {
									p.AnimationFrame()
								}
							})
							lineHeightsMu.Lock()
							if idx < len(lineBtns) {
								lineBtns[idx] = btn
							}
							if idx < len(linePaintEls) {
								linePaintEls[idx] = textBox
							}
							lineHeightsMu.Unlock()
						}

						// Attribution footer & optional Switch / Translations controls.
						footerPadAttr := s.Padding(20, defaultPadX, 6, defaultPadX)
						if fontSizeMemo != nil {
							footerPadAttr = s.Dynamic(func() s.Attr {
								_, px, _, _ := lyricMetricsForFont(fontSizeMemo.Get(), opts.Compact)
								return s.Padding(20, px, 6, px)
							})
						}
						ui.Column().Style(
							s.Width(s.Fill),
							footerPadAttr,
							s.Gap(8),
						).Children(func() {
							if len(src.Songwriters) > 0 {
								ui.Text("Written by "+strings.Join(src.Songwriters, ", ")).
									Style(s.FontSize(11.5), s.TextColor(pal.muted))
							}
							ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8), s.Wrap(true)).Children(func() {
								badge := "Lyrics via " + src.Provider
								if src.IsWordSynced {
									badge += " · Word-synced"
								}
								ui.Text(badge).Style(s.FontSize(11.5), s.TextColor(pal.muted), s.Grow(1), s.MinWidth(0))

								if hasAlt {
									ui.ButtonBase().
										Style(
											s.Height(26),
											s.Padding(0, 10),
											s.Gap(5),
											s.Align(s.Center),
											s.Cursor(s.CursorPointer),
										).
										Material(squircleglass.Surface{
											CornerRadius: 13,
											Fill:         pal.pillBg,
											HoverFill:    pal.pillHoverBg,
											Border:       s.Transparent,
											BottomGlow:   0,
										}).
										Label("Toggle Translations").
										OnClick(func() {
											showTranslations.Set(!showTranslations.Peek())
										}).
										Children(func() {
											if opts.TranslationsIcon != nil {
												ui.Icon(opts.TranslationsIcon).Style(s.Width(12), s.Height(12), s.TextColor(pal.pillText))
											}
											ui.Text(func() string {
												if trShown {
													return "Hide Translation"
												}
												return "Translation"
											}).Style(s.FontSize(11), s.FontWeight(s.Semibold), s.TextColor(pal.pillText))
										})
								}

								if len(st.Sources) > 1 && opts.OnSwitchSource != nil {
									ui.ButtonBase().
										Style(
											s.Height(26),
											s.Padding(0, 10),
											s.Gap(5),
											s.Align(s.Center),
											s.Cursor(s.CursorPointer),
										).
										Material(squircleglass.Surface{
											CornerRadius: 13,
											Fill:         pal.pillBg,
											HoverFill:    pal.pillHoverBg,
											Border:       s.Transparent,
											BottomGlow:   0,
										}).
										Label("Switch Lyrics Source").
										OnClick(opts.OnSwitchSource).
										Children(func() {
											if opts.SwitchIcon != nil {
												ui.Icon(opts.SwitchIcon).Style(s.Width(12), s.Height(12), s.TextColor(pal.pillText))
											}
											ui.Text("Switch").Style(s.FontSize(11), s.FontWeight(s.Semibold), s.TextColor(pal.pillText))
										})
								}
							})
						})
					})
				}
			})
		})
	})

	return host
}

var lyricLineTransition = &ui.Transition{
	Animation: ui.Animation{Spring: ui.SpringOptions{Duration: 340 * time.Millisecond, Bounce: 0.0}},
	Pose:      true,
	Colors:    true,
}

type focusTween struct {
	from, to, v float32
	start       time.Time
	set         bool
}

func (t *focusTween) at(target float32, d time.Duration, now time.Time, jump bool) float32 {
	if !t.set || jump {
		t.from, t.to, t.v, t.start, t.set = target, target, target, now, true
		return target
	}
	if target != t.to {
		t.from, t.to, t.start = t.v, target, now
	}
	k := min(max(float32(now.Sub(t.start))/float32(d), 0), 1)
	t.v = t.from + (t.to-t.from)*ui.EaseOut(k)
	if k >= 1 {
		t.v, t.from = t.to, t.to
	}
	return t.v
}

func (t *focusTween) moving() bool { return t.v != t.to }

func lerpColor(a, b s.Color, k float32) s.Color {
	return a.Mix(b, min(max(k, 0), 1))
}

func lyricDistance(idx int, act activeState) int {
	best := -1
	for _, ai := range act.indices {
		d := idx - ai
		if d < 0 {
			d = -d
		}
		if best < 0 || d < best {
			best = d
		}
	}
	if best < 0 && act.primary >= 0 {
		d := idx - act.primary
		if d < 0 {
			d = -d
		}
		best = d
	}
	if best < 0 {
		return 0
	}
	return best
}

func lineIsFocused(synced bool, act activeState, idx int) bool {
	return !synced || act.isActive(idx) || (act.primary < 0 && idx == 0)
}

func lineBlurTier(synced bool, act activeState, idx int) uint8 {
	if lineIsFocused(synced, act, idx) {
		return 0
	}
	if lyricDistance(idx, act) == 1 {
		return 1
	}
	return 2
}

func syncLineTiersSlice(sigs []*ui.Signal[uint8], synced bool, prev, next activeState) int {
	if len(sigs) == 0 {
		return 0
	}
	update := func(i int) int {
		if i < 0 || i >= len(sigs) || sigs[i] == nil {
			return 0
		}
		want := lineBlurTier(synced, next, i)
		if sigs[i].Peek() != want {
			sigs[i].Set(want)
			return 1
		}
		return 0
	}
	changed := 0
	if (prev.primary < 0) != (next.primary < 0) {
		for i := range sigs {
			changed += update(i)
		}
		return changed
	}
	touched := make(map[int]struct{}, (len(prev.indices)+len(next.indices)+2)*5+1)
	addAround := func(center int) {
		if center < 0 {
			return
		}
		for i := center - 2; i <= center+2; i++ {
			if i >= 0 && i < len(sigs) {
				touched[i] = struct{}{}
			}
		}
	}
	touched[0] = struct{}{}
	addAround(prev.primary)
	addAround(next.primary)
	for _, i := range prev.indices {
		addAround(i)
	}
	for _, i := range next.indices {
		addAround(i)
	}
	for i := range touched {
		changed += update(i)
	}
	return changed
}

func nextBoundaryDelay(lines []Line, nowMs float64, wordSynced bool) time.Duration {
	lookAhead := 0.0
	if len(lines) > 1 {
		gap := float64(max(lines[1].StartMs-lines[0].EndMs, 0)) / 1000.0
		lookAhead = LineChangeLookAheadMs(gap, wordSynced)
	}
	nextMs := -1.0
	consider := func(ms float64) {
		delta := ms - nowMs
		if delta > 0 && (nextMs < 0 || delta < nextMs) {
			nextMs = delta
		}
	}
	for _, ln := range lines {
		consider(float64(ln.StartMs) - lookAhead)
		startMs, endMs := lineTimeBounds(ln)
		consider(float64(startMs))
		consider(float64(endMs))
	}
	if nextMs < 0 {
		return 250 * time.Millisecond
	}
	d := time.Duration(math.Ceil(nextMs)) * time.Millisecond
	if d < 16*time.Millisecond {
		return 16 * time.Millisecond
	}
	if d > 250*time.Millisecond {
		return 250 * time.Millisecond
	}
	return d
}

func measureLineBox(ln Line, maxW, fontSize, padX, padY float32, showTr bool, font string) (float32, float32) {
	availW := max(maxW-padX*2, 48)
	var maxRowW float32
	leadStyle := lyricTextStyle(font, s.FontSize(fontSize), s.FontWeight(s.Bold), s.LineHeight(1.22))
	leadH := float32(0)
	if ln.IsWordSynced && len(ln.Syllables) > 0 {
		var rows []visualRow
		rows, leadH = layoutWordRows(ln.Syllables, leadStyle, fontSize, availW)
		for _, row := range rows {
			if row.width > maxRowW {
				maxRowW = row.width
			}
		}
	} else {
		l := ui.ShapeText(ln.Text, leadStyle, availW)
		leadH = l.Height
		if l.Width > maxRowW {
			maxRowW = l.Width
		}
	}
	total := padY*2 + leadH
	if ln.BackgroundText != "" {
		bgSize := max(fontSize*0.66, 12)
		bgStyle := lyricTextStyle(font, s.FontSize(bgSize), s.FontWeight(s.Semibold), s.LineHeight(1.2))
		bgH := float32(0)
		if len(ln.BackgroundSyllables) > 0 {
			var rows []visualRow
			rows, bgH = layoutWordRows(ln.BackgroundSyllables, bgStyle, bgSize, availW)
			for _, row := range rows {
				if row.width > maxRowW {
					maxRowW = row.width
				}
			}
		} else {
			l := ui.ShapeText(ln.BackgroundText, bgStyle, availW)
			bgH = l.Height
			if l.Width > maxRowW {
				maxRowW = l.Width
			}
		}
		total += 4 + bgH
	}
	if showTr {
		altStyle := lyricTextStyle(font, s.FontSize(max(fontSize*0.58, 11.5)), s.FontWeight(s.Medium), s.LineHeight(1.22))
		if ln.Transliteration != "" {
			l := ui.ShapeText(ln.Transliteration, altStyle, availW)
			total += 3 + l.Height
			if l.Width > maxRowW {
				maxRowW = l.Width
			}
		}
		if ln.Translation != "" {
			l := ui.ShapeText(ln.Translation, altStyle, availW)
			total += 3 + l.Height
			if l.Width > maxRowW {
				maxRowW = l.Width
			}
		}
	}
	boxW := min(max(float32(math.Ceil(float64(maxRowW)))+padX*2+2, 48), maxW)
	return boxW, max(total, fontSize+padY*2)
}

func measureLineStatic(ln Line, maxW, fontSize, padX, padY float32, showTr bool, font string) float32 {
	_, h := measureLineBox(ln, maxW, fontSize, padX, padY, showTr, font)
	return h
}

func renderInstrumentalGap(
	gap InstrumentalGap,
	clock *lyricClock,
	onDarkBackdrop bool,
	compact bool,
	peekFontSize func() float32,
) ui.Element {
	gapMetrics := func() (baseH, dotRadius, dotSpacing, insetX float32) {
		if compact {
			return 26, 4.0, 14, 8
		}
		fs := float32(30)
		if peekFontSize != nil {
			fs = peekFontSize()
		}
		scale := fs / 30.0
		_, px, _, _ := lyricMetricsForFont(fs, false)
		return 34 * scale, 5.2 * scale, 18 * scale, px
	}
	el := ui.Box().Style(s.Width(s.Fill))
	el.Measure(func(maxW, _ float32) (float32, float32) {
		baseH, _, _, _ := gapMetrics()
		return maxW, baseH
	})
	el.Draw(func(p *ui.Painter, r ui.Rect) {
		rm := p.ReduceMotion()
		nowMs := clock.nowMs(p.Now(), rm)
		if clock.isPlaying() && !rm && nowMs >= float64(gap.StartMs)-250 && nowMs <= float64(gap.EndMs)+400 {
			p.AnimationFrame()
		}
		elapsed := nowMs - float64(gap.StartMs)
		dur := float64(gap.EndMs - gap.StartMs)
		visible, layerA, scales, alphas := InstrumentalDotState(elapsed, dur, rm)
		if !visible {
			return
		}
		_, dotRadius, dotSpacing, insetX := gapMetrics()
		pPal := resolvePalette(p.Theme(), onDarkBackdrop)
		baseX := r.X + insetX + dotRadius
		cy := r.Y + r.H*0.5
		var radii, dotAlphas [3]float32
		for i := range 3 {
			radii[i] = dotRadius * scales[i]
			dotAlphas[i] = layerA * alphas[i]
		}
		// Render all 3 dots in one fixed-bounds SDF shader pass for sub-pixel smoothness.
		stripX := float32(math.Floor(float64(baseX - dotRadius*1.6)))
		stripW := float32(math.Ceil(float64(dotSpacing*2 + dotRadius*3.2)))
		strip := ui.Rect{X: stripX, Y: r.Y, W: stripW, H: r.H}
		PaintInstrumentalDots(p, strip, baseX, cy, dotSpacing, radii, dotAlphas, pPal.dot)
	})
	return el
}
