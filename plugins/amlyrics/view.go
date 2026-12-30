package amlyrics

import (
	"math"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"takt/internal/domain"
	"takt/plugins/squircleglass"
)

// DisableHover suppresses hover fills and hover-unblur interactions on lyric rows and pills.
// Enabled by default on Android where touch interaction should not trigger hover states.
var DisableHover = runtime.GOOS == "android"

var (
	isMobileLyricsOS          = runtime.GOOS == "android" || runtime.GOOS == "ios"
	deferOffscreenWordMeasure = isMobileLyricsOS
	maxAtlasBakesPerFrame     = mobileDefaultInt(2, 0)
	maxBlurBakesPerFrame      = mobileDefaultInt(1, 0)
)

func mobileDefaultInt(mobile, desktop int) int {
	if isMobileLyricsOS {
		return mobile
	}
	return desktop
}

func lyricRenderScale(pScale float32) float32 {
	if isMobileLyricsOS {
		return snapScaleBucket(min(pScale, 2.0))
	}
	return snapScaleBucket(min(pScale*1.15, 3.5))
}

const (
	lyricBlurNearSigma = float32(1.0)
	lyricBlurFarSigma  = float32(1.8)
)

// ViewOptions configures the reusable MyGo am-lyrics component.
type ViewOptions struct {
	State              func() State
	PositionSec        func() float64
	Playing            func() bool
	DurationSec        func() float64
	Compact            bool           // True for right inspector sidebar; false for immersive Full View.
	FontSize           func() float32 // Optional reactive font size (e.g. window-size responsive in Full View); nil uses default.
	OnDarkBackdrop     bool           // True when drawn over a dark cover-art shader backdrop.
	NoBlur             bool
	BlurEnabled        func() bool                          // Optional reactive override controlling unfocused-line blur.
	ShowTranslations   *ui.Signal[bool]                     // Legacy fallback signal for translation/romanization visibility.
	DisplayMode        *ui.Signal[domain.LyricsDisplayMode] // Optional 4-way mode signal (both/romanization/translation/off).
	OnCycleDisplayMode func()                               // Optional callback when clicking the footer mode pill; defaults to cycling DisplayMode.
	Translating        func() bool                          // Optional reactive flag shown as "Translating…" in the footer mode pill.
	SidePadding        float32                              // Optional horizontal padding around lyrics; zero uses the compact/default value.
	BottomPad          float32
	TopMargin          float32
	BottomMargin       float32
	OnSeek             func(time.Duration)
	OnSwitchSource     func()
	SwitchIcon         *ui.SVG
	TranslationsIcon   *ui.SVG
	EmptyIcon          *ui.SVG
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

func lyricHoverColor(c s.Color) s.Color {
	if DisableHover {
		return s.Transparent
	}
	return c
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

type placedSubSyllable struct {
	syl Syllable
	x0  float32
	x1  float32
}

type placedSyllable struct {
	syl     Syllable
	layout  *ui.TextLayout
	subSyls []placedSubSyllable
	x       float32
	y       float32
	w       float32
	h       float32
	isCJK   bool
}

type visualRow struct {
	items []placedSyllable
	width float32
	h     float32
}

const (
	altShowTL uint8 = 1 << iota
	altShowTR
)

func displayModeAltMask(mode domain.LyricsDisplayMode) uint8 {
	var mask uint8
	if mode.ShowRomanization() {
		mask |= altShowTL
	}
	if mode.ShowTranslation() {
		mask |= altShowTR
	}
	return mask
}

type lineLayoutCache struct {
	width      float32
	capW       float32
	boxW       float32
	fontSize   float32
	altMask    uint8
	padX       float32
	padY       float32
	font       string
	exactWords bool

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

type spaceWidthKey struct {
	font     string
	fontSize float32
	weight   s.Weight
}

var spaceWidthCache sync.Map

func cachedSpaceWidth(key spaceWidthKey, st s.Attr, fontSize float32) float32 {
	if key.weight != 0 {
		if v, ok := spaceWidthCache.Load(key); ok {
			return v.(float32)
		}
	}
	// DirectWrite on Windows trims trailing spaces from TextLayout.Width; measure space advance explicitly.
	spaceW := ui.ShapeText("a b", st, 0).Width - ui.ShapeText("ab", st, 0).Width
	if spaceW < fontSize*0.18 {
		spaceW = fontSize * 0.28
	}
	if key.weight != 0 {
		spaceWidthCache.Store(key, spaceW)
	}
	return spaceW
}

func buildWordRows(_ *ui.Painter, syls []Syllable, st s.Attr, fontSize, maxW float32) ([]visualRow, float32) {
	return layoutWordRows(syls, st, fontSize, maxW)
}

func layoutWordRows(syls []Syllable, st s.Attr, fontSize, maxW float32) ([]visualRow, float32) {
	return layoutWordRowsCached(syls, st, spaceWidthKey{}, fontSize, maxW)
}

func layoutWordRowsCached(syls []Syllable, st s.Attr, spaceKey spaceWidthKey, fontSize, maxW float32) ([]visualRow, float32) {
	if len(syls) == 0 || maxW <= 0 {
		return nil, 0
	}
	spaceW := cachedSpaceWidth(spaceKey, st, fontSize)

	type rawWordGroup struct {
		syls       []Syllable
		texts      []string
		hasCJK     bool
		spaceAfter bool
	}
	var rawGroups []rawWordGroup
	var cur rawWordGroup
	for i, sy := range syls {
		drawText := strings.TrimSpace(sy.Text)
		if drawText == "" {
			if len(cur.syls) > 0 {
				cur.spaceAfter = true
				rawGroups = append(rawGroups, cur)
				cur = rawWordGroup{}
			} else if len(rawGroups) > 0 {
				rawGroups[len(rawGroups)-1].spaceAfter = true
			}
			continue
		}
		isCJK := ContainsCJK(drawText)
		cur.syls = append(cur.syls, sy)
		cur.texts = append(cur.texts, drawText)
		if isCJK {
			cur.hasCJK = true
		}
		needSpace := false
		if i < len(syls)-1 {
			next := syls[i+1]
			explicitSpace := endsWithSpace(sy.Text) || startsWithSpace(next.Text)
			cjkPair := isCJK && ContainsCJK(strings.TrimSpace(next.Text))
			needSpace = explicitSpace || (!sy.Part && !cjkPair)
		}
		if needSpace {
			cur.spaceAfter = true
			rawGroups = append(rawGroups, cur)
			cur = rawWordGroup{}
		}
	}
	if len(cur.syls) > 0 {
		rawGroups = append(rawGroups, cur)
	}

	type wordGroup struct {
		items      []placedSyllable
		w          float32
		h          float32
		spaceAfter bool
	}
	shapeSingle := func(sy Syllable, text string) placedSyllable {
		l := ui.ShapeText(text, st, 0)
		w := l.Width
		h := l.Height
		if h <= 0 {
			h = max(fontSize*1.2, 20)
		}
		return placedSyllable{
			syl:     sy,
			layout:  l,
			subSyls: []placedSubSyllable{{syl: sy, x0: 0, x1: w}},
			w:       w,
			h:       h,
			isCJK:   ContainsCJK(text),
		}
	}
	splitOversized := func(dst []wordGroup, it placedSyllable, after bool) []wordGroup {
		if it.w <= maxW {
			return append(dst, wordGroup{
				items:      []placedSyllable{it},
				w:          it.w,
				h:          it.h,
				spaceAfter: after,
			})
		}
		startLen := len(dst)
		drawText := strings.TrimSpace(it.syl.Text)
		made := false
		for _, r := range drawText {
			rs := string(r)
			if strings.TrimSpace(rs) == "" {
				if made {
					dst[len(dst)-1].spaceAfter = true
				}
				continue
			}
			l := ui.ShapeText(rs, st, 0)
			w := l.Width
			h := l.Height
			if h <= 0 {
				h = max(fontSize*1.2, 20)
			}
			sub := placedSyllable{
				syl:     it.syl,
				layout:  l,
				subSyls: []placedSubSyllable{{syl: it.syl, x0: 0, x1: w}},
				w:       w,
				h:       h,
				isCJK:   ContainsCJK(rs),
			}
			dst = append(dst, wordGroup{
				items: []placedSyllable{sub},
				w:     w,
				h:     h,
			})
			made = true
		}
		if !made {
			dst = append(dst, wordGroup{
				items: []placedSyllable{it},
				w:     it.w,
				h:     it.h,
			})
		}
		if after && len(dst) > startLen {
			dst[len(dst)-1].spaceAfter = true
		}
		return dst
	}

	// Group syllables before shaping so multi-syllable Latin words shape the full
	// word and its prefixes directly instead of discarding per-syllable layouts.
	wrapGroups := make([]wordGroup, 0, len(rawGroups))
	for _, rg := range rawGroups {
		if len(rg.syls) == 0 {
			continue
		}
		if len(rg.syls) == 1 {
			it := shapeSingle(rg.syls[0], rg.texts[0])
			wrapGroups = splitOversized(wrapGroups, it, rg.spaceAfter)
			continue
		}
		if !rg.hasCJK {
			fullText := strings.Join(rg.texts, "")
			fullLayout := ui.ShapeText(fullText, st, 0)
			if fullLayout.Width <= maxW {
				glued := buildGluedSyllable(rg.syls, rg.texts, fullText, fullLayout, st, fontSize)
				wrapGroups = append(wrapGroups, wordGroup{
					items:      []placedSyllable{glued},
					w:          glued.w,
					h:          glued.h,
					spaceAfter: rg.spaceAfter,
				})
				continue
			}
			for idx, sy := range rg.syls {
				after := rg.spaceAfter && idx == len(rg.syls)-1
				it := shapeSingle(sy, rg.texts[idx])
				wrapGroups = splitOversized(wrapGroups, it, after)
			}
			continue
		}
		items := make([]placedSyllable, 0, len(rg.syls))
		var totalW, maxH float32
		for idx, sy := range rg.syls {
			it := shapeSingle(sy, rg.texts[idx])
			items = append(items, it)
			totalW += it.w
			if it.h > maxH {
				maxH = it.h
			}
		}
		if totalW <= maxW {
			wrapGroups = append(wrapGroups, wordGroup{
				items:      items,
				w:          totalW,
				h:          maxH,
				spaceAfter: rg.spaceAfter,
			})
			continue
		}
		for idx, it := range items {
			after := rg.spaceAfter && idx == len(items)-1
			wrapGroups = splitOversized(wrapGroups, it, after)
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

func buildGluedSyllable(syls []Syllable, texts []string, fullText string, fullLayout *ui.TextLayout, st s.Attr, fontSize float32) placedSyllable {
	firstStart := syls[0].StartMs
	lastEnd := syls[0].EndMs
	for _, sy := range syls[1:] {
		if sy.StartMs < firstStart {
			firstStart = sy.StartMs
		}
		if sy.EndMs > lastEnd {
			lastEnd = sy.EndMs
		}
	}
	h := fullLayout.Height
	if h <= 0 {
		h = max(fontSize*1.2, 20)
	}
	subs := make([]placedSubSyllable, 0, len(syls))
	var prefix strings.Builder
	prevX := float32(0)
	for i, sy := range syls {
		prefix.WriteString(texts[i])
		x1 := fullLayout.Width
		if i < len(syls)-1 {
			x1 = ui.ShapeText(prefix.String(), st, 0).Width
			if x1 < prevX {
				x1 = prevX
			} else if x1 > fullLayout.Width {
				x1 = fullLayout.Width
			}
		}
		subs = append(subs, placedSubSyllable{
			syl: sy,
			x0:  prevX,
			x1:  x1,
		})
		prevX = x1
	}
	return placedSyllable{
		syl: Syllable{
			Text:    fullText,
			StartMs: firstStart,
			EndMs:   lastEnd,
		},
		layout:  fullLayout,
		subSyls: subs,
		w:       fullLayout.Width,
		h:       h,
	}
}

func rowIsMostlyCJK(row visualRow) bool {
	if len(row.items) == 0 {
		return false
	}
	cjk := 0
	for _, it := range row.items {
		if it.isCJK {
			cjk++
		}
	}
	return cjk*2 > len(row.items)
}

func rowWavefrontX(row visualRow, nowMs float64) float32 {
	if len(row.items) == 0 {
		return 0
	}
	var (
		hasPrev       bool
		prevVisualEnd float64
		prevEndX      float32
	)
	for _, ps := range row.items {
		subs := ps.subSyls
		if len(subs) == 0 {
			subs = []placedSubSyllable{{syl: ps.syl, x0: 0, x1: ps.w}}
		}
		firstStart := float64(subs[0].syl.StartMs)
		if hasPrev && nowMs < firstStart {
			gapW := ps.x - prevEndX
			if gapW > 0 && firstStart > prevVisualEnd {
				prog := min(1.0, max(0.0, (nowMs-prevVisualEnd)/(firstStart-prevVisualEnd)))
				return prevEndX + float32(prog)*gapW
			}
			return prevEndX
		}
		for _, sub := range subs {
			sMs := float64(sub.syl.StartMs)
			eMs := float64(sub.syl.EndMs)
			effStart := sMs
			minDur := minVisualWipeMs
			if hasPrev && prevVisualEnd > effStart {
				effStart = prevVisualEnd
				minDur = minVisualWipeMs * 0.5
			}
			effEnd := max(eMs, effStart+minDur)
			if nowMs < effStart {
				return ps.x + sub.x0
			}
			if nowMs < effEnd {
				prog := (nowMs - effStart) / (effEnd - effStart)
				return ps.x + sub.x0 + float32(prog)*(sub.x1-sub.x0)
			}
			prevVisualEnd = effEnd
			hasPrev = true
		}
		prevEndX = ps.x + ps.w
	}
	return row.width
}

type staggerLayer struct {
	anchorIdx  int
	delta      float32
	durationMs float32
	spanMs     float32
}

type staggerRunInfo struct {
	id          uint64
	cur         staggerLayer
	hasPrev     bool
	prev        staggerLayer
	prevElapsed float32
	totalSpanMs float32
}

func rowInStaggerRange(layer staggerLayer, idx int) bool {
	if layer.durationMs <= 0 || math.Abs(float64(layer.delta)) < 0.5 {
		return false
	}
	behind := idx - layer.anchorIdx
	if layer.delta < 0 {
		behind = layer.anchorIdx - idx
	}
	return behind > 0 && behind <= maxStaggerRows
}

func rowStaggerLayerOffset(layer staggerLayer, idx int, elapsedMs float32) float32 {
	if !rowInStaggerRange(layer, idx) {
		return 0
	}
	behind := idx - layer.anchorIdx
	if layer.delta < 0 {
		behind = layer.anchorIdx - idx
	}
	return StaggerOffsetY(layer.delta, layer.durationMs, behind, elapsedMs)
}

func staggerWaveAnchor(idx int, delta float32, btns []ui.Element, footer ui.Element, viewport ui.Rect, curRun staggerRunInfo, curElapsed float32) int {
	anchor := idx
	if delta > 0 {
		for k := idx - 1; k >= 0 && idx-k <= maxStaggerLeadAbove; k-- {
			if k >= len(btns) || btns[k] == (ui.Element{}) {
				break
			}
			b := btns[k].Bounds()
			if b.H <= 0 {
				break
			}
			if b.Y+b.H-rowStaggerOffset(curRun, k, curElapsed) > viewport.Y {
				anchor = k
			} else {
				break
			}
		}
	} else if delta < 0 {
		for k := idx + 1; k < len(btns) && k-idx <= maxStaggerLeadAbove; k++ {
			if btns[k] == (ui.Element{}) {
				break
			}
			b := btns[k].Bounds()
			if b.H <= 0 {
				break
			}
			if b.Y-rowStaggerOffset(curRun, k, curElapsed) < viewport.Y+viewport.H {
				anchor = k
			} else {
				break
			}
		}
		if anchor == len(btns)-1 && len(btns)-idx <= maxStaggerLeadAbove && footer != (ui.Element{}) {
			b := footer.Bounds()
			if b.H > 0 && b.Y-rowStaggerOffset(curRun, len(btns), curElapsed) < viewport.Y+viewport.H {
				anchor = len(btns)
			}
		}
	}
	return anchor
}

func rowStaggerOffset(run staggerRunInfo, idx int, elapsedMs float32) float32 {
	if run.id == 0 {
		return 0
	}
	dy := rowStaggerLayerOffset(run.cur, idx, elapsedMs)
	if run.hasPrev {
		dy += rowStaggerLayerOffset(run.prev, idx, run.prevElapsed+elapsedMs)
	}
	return dy
}

func makeRowStaggerPose(idx int, runSig *ui.Signal[staggerRunInfo], elapsed *ui.Animated) func() s.Transform {
	return func() s.Transform {
		run := runSig.Get()
		if run.id == 0 {
			return s.Transform{}
		}
		if !rowInStaggerRange(run.cur, idx) && !(run.hasPrev && rowInStaggerRange(run.prev, idx)) {
			return s.Transform{}
		}
		dy := rowStaggerOffset(run, idx, elapsed.Get())
		if dy == 0 {
			return s.Transform{}
		}
		return s.Transform{Y: dy}
	}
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

func (lc *lineLayoutCache) validFor(w, fontSize, padX, padY float32, altMask uint8, font string, requireExact bool) bool {
	return lc.totalH > 0 &&
		lc.fontSize == fontSize &&
		lc.altMask == altMask &&
		lc.padX == padX &&
		lc.padY == padY &&
		lc.font == font &&
		w >= lc.boxW-0.5 &&
		w <= lc.capW+0.5 &&
		(!requireExact || lc.exactWords)
}

func (lc *lineLayoutCache) populate(
	ln Line,
	maxW, fontSize, padX, padY float32,
	altMask uint8,
	font string,
	fastWordEstimate bool,
) (float32, float32) {
	lc.width = maxW
	lc.capW = maxW
	lc.fontSize = fontSize
	lc.altMask = altMask
	lc.padX = padX
	lc.padY = padY
	lc.font = font

	availW := max(maxW-padX*2, 48)
	var maxRowW float32
	leadStyle := lyricTextStyle(font, s.FontSize(fontSize), s.FontWeight(s.Bold), s.LineHeight(1.22))
	lc.leadRows = nil
	lc.leadPlain = nil
	lc.exactWords = true
	if ln.IsWordSynced && len(ln.Syllables) > 0 {
		if fastWordEstimate {
			lc.leadPlain = ui.ShapeText(ln.Text, leadStyle, availW)
			lc.leadH = lc.leadPlain.Height
			if lc.leadPlain.Width > maxRowW {
				maxRowW = lc.leadPlain.Width
			}
			lc.exactWords = false
		} else {
			lc.leadRows, lc.leadH = layoutWordRowsCached(ln.Syllables, leadStyle, spaceWidthKey{font: font, fontSize: fontSize, weight: s.Bold}, fontSize, availW)
			for _, row := range lc.leadRows {
				if row.width > maxRowW {
					maxRowW = row.width
				}
			}
		}
	} else {
		lc.leadPlain = ui.ShapeText(ln.Text, leadStyle, availW)
		lc.leadH = lc.leadPlain.Height
		if lc.leadPlain.Width > maxRowW {
			maxRowW = lc.leadPlain.Width
		}
	}

	bgSize := max(fontSize*0.66, 12)
	bgStyle := lyricTextStyle(font, s.FontSize(bgSize), s.FontWeight(s.Semibold), s.LineHeight(1.2))
	lc.bgRows = nil
	lc.bgPlain = nil
	lc.bgH = 0
	if ln.BackgroundText != "" {
		if len(ln.BackgroundSyllables) > 0 {
			if fastWordEstimate {
				lc.bgPlain = ui.ShapeText(ln.BackgroundText, bgStyle, availW)
				lc.bgH = lc.bgPlain.Height
				if lc.bgPlain.Width > maxRowW {
					maxRowW = lc.bgPlain.Width
				}
				lc.exactWords = false
			} else {
				lc.bgRows, lc.bgH = layoutWordRowsCached(ln.BackgroundSyllables, bgStyle, spaceWidthKey{font: font, fontSize: bgSize, weight: s.Semibold}, bgSize, availW)
				for _, row := range lc.bgRows {
					if row.width > maxRowW {
						maxRowW = row.width
					}
				}
			}
		} else {
			lc.bgPlain = ui.ShapeText(ln.BackgroundText, bgStyle, availW)
			lc.bgH = lc.bgPlain.Height
			if lc.bgPlain.Width > maxRowW {
				maxRowW = lc.bgPlain.Width
			}
		}
	}

	altSize := max(fontSize*0.58, 11.5)
	altStyle := lyricTextStyle(font, s.FontSize(altSize), s.FontWeight(s.Medium), s.LineHeight(1.22))
	lc.tlLayout = nil
	lc.trLayout = nil
	lc.tlH = 0
	lc.trH = 0
	if altMask != 0 {
		if altMask&altShowTL != 0 && ln.Transliteration != "" {
			lc.tlLayout = ui.ShapeText(ln.Transliteration, altStyle, availW)
			lc.tlH = lc.tlLayout.Height
			if lc.tlLayout.Width > maxRowW {
				maxRowW = lc.tlLayout.Width
			}
		}
		if altMask&altShowTR != 0 && ln.Translation != "" {
			lc.trLayout = ui.ShapeText(ln.Translation, altStyle, availW)
			lc.trH = lc.trLayout.Height
			if lc.trLayout.Width > maxRowW {
				maxRowW = lc.trLayout.Width
			}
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
	lc.boxW = min(max(float32(math.Ceil(float64(maxRowW)))+padX*2+2, 48), maxW)
	lc.totalH = max(h, fontSize+padY*2)
	return lc.boxW, lc.totalH
}

func (lc *lineLayoutCache) ensure(
	_ *ui.Painter,
	ln Line,
	maxW, fontSize, padX, padY float32,
	altMask uint8,
	font string,
) {
	if lc.validFor(maxW, fontSize, padX, padY, altMask, font, true) {
		return
	}
	lc.populate(ln, maxW, fontSize, padX, padY, altMask, font, false)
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

func (a activeState) first() int {
	if len(a.indices) > 0 {
		return a.indices[0]
	}
	return a.primary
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
		sameStart := primary >= 0 && ln.StartMs == lines[primary].StartMs
		if i == primary || overlapping || sameStart {
			active = append(active, i)
		}
	}
	return activeState{primary: primary, indices: active}
}

func findActiveLineIndex(lines []Line, posMs float64, wordSynced bool) int {
	if len(lines) == 0 {
		return -1
	}
	cur := -1
	for i, ln := range lines {
		if posMs >= float64(ln.StartMs) {
			cur = i
		} else {
			break
		}
	}
	lookAhead := 0.0
	if cur >= 0 && cur+1 < len(lines) {
		_, curEnd := lineTimeBounds(lines[cur])
		gap := float64(max(lines[cur+1].StartMs-curEnd, 0)) / 1000.0
		lookAhead = LineChangeLookAheadMs(gap, wordSynced)
	} else if cur < 0 && len(lines) > 1 {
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
		maxRisePx = 1.6
		padY = max(float32(math.Ceil(float64(maxRisePx+fontSize*0.09+3))), 7)
		return 8, 8, padY, maxRisePx
	}
	scale := fontSize / 30.0
	lineGap = float32(math.Round(float64(18 * scale)))
	padX = float32(math.Round(float64(12 * scale)))
	maxRisePx = 2.4 * scale
	padY = max(float32(math.Ceil(float64(maxRisePx+fontSize*0.09+4))), float32(math.Round(float64(9*scale))))
	return lineGap, padX, padY, maxRisePx
}

const (
	maxLineSpriteAtlases = 24
	maxSpriteAtlasDim    = 4096
	spritePadDIP         = float32(9)
)

type lineSpriteKey struct {
	width    float32
	fontSize float32
	altMask  uint8
	padX     float32
	padY     float32
	rScale   float32
	font     string
}

type lineSpriteAtlas struct {
	key        lineSpriteKey
	atlasW     int
	atlasH     int
	padPx      float32
	cells      []glyphSpriteCell
	canvas     *ui.Canvas
	blurMu     sync.Mutex
	blurCanvas *ui.Canvas
	leadCells  [][]glyphSpriteCell
	leadPlain  glyphSpriteCell
	bgCells    [][]glyphSpriteCell
	bgPlain    glyphSpriteCell
	tlCell     glyphSpriteCell
	trCell     glyphSpriteCell
}

func (a *lineSpriteAtlas) peekBlurCanvas() *ui.Canvas {
	if a == nil {
		return nil
	}
	a.blurMu.Lock()
	cv := a.blurCanvas
	a.blurMu.Unlock()
	return cv
}

func (a *lineSpriteAtlas) ensureBlurCanvas(p *ui.Painter) *ui.Canvas {
	if a == nil || a.canvas == nil || a.atlasW <= 0 || a.atlasH <= 0 || len(a.cells) == 0 {
		return nil
	}
	a.blurMu.Lock()
	if a.blurCanvas != nil {
		cv := a.blurCanvas
		a.blurMu.Unlock()
		return cv
	}
	a.blurMu.Unlock()

	sigmaNear := (lyricBlurNearSigma / 0.955) * a.key.rScale
	sigmaFar := (lyricBlurFarSigma / 0.955) * a.key.rScale
	tmpH := ui.NewCanvas(a.atlasW, a.atlasH)
	tmpH.Draw(p, func(cp *ui.Painter) {
		BlurGlyphAtlas1D(cp, a.canvas.Bitmap(), a.cells, 1, 0, sigmaNear, sigmaFar, 0)
	})
	blurCv := ui.NewCanvas(a.atlasW, a.atlasH)
	blurCv.Draw(p, func(cp *ui.Painter) {
		BlurGlyphAtlas1D(cp, tmpH.Bitmap(), a.cells, 0, 1, sigmaNear, sigmaFar, 1)
	})
	a.blurMu.Lock()
	if a.blurCanvas == nil {
		a.blurCanvas = blurCv
	} else {
		blurCv = a.blurCanvas
	}
	a.blurMu.Unlock()
	return blurCv
}

type spriteAtlasEntry struct {
	lineIdx int
	atlas   *lineSpriteAtlas
}

type spriteAtlasCache struct {
	mu      sync.Mutex
	entries []*spriteAtlasEntry
}

func (c *spriteAtlasCache) clear() {
	c.mu.Lock()
	c.entries = nil
	c.mu.Unlock()
}

func (c *spriteAtlasCache) peek(lineIdx int, key lineSpriteKey) *lineSpriteAtlas {
	c.mu.Lock()
	defer c.mu.Unlock()
	for i, e := range c.entries {
		if e.lineIdx == lineIdx && e.atlas != nil && e.atlas.key == key {
			if i != len(c.entries)-1 {
				copy(c.entries[i:], c.entries[i+1:])
				c.entries[len(c.entries)-1] = e
			}
			return e.atlas
		}
	}
	return nil
}

func (c *spriteAtlasCache) get(p *ui.Painter, lineIdx int, lc *lineLayoutCache, key lineSpriteKey) *lineSpriteAtlas {
	c.mu.Lock()
	for i, e := range c.entries {
		if e.lineIdx == lineIdx && e.atlas != nil && e.atlas.key == key {
			if i != len(c.entries)-1 {
				copy(c.entries[i:], c.entries[i+1:])
				c.entries[len(c.entries)-1] = e
			}
			atlas := e.atlas
			c.mu.Unlock()
			return atlas
		}
	}
	c.mu.Unlock()

	atlas := buildLineSpriteAtlas(p, lc, key)
	if atlas == nil {
		return nil
	}

	c.mu.Lock()
	for i, e := range c.entries {
		if e.lineIdx == lineIdx {
			c.entries = append(c.entries[:i], c.entries[i+1:]...)
			break
		}
	}
	if len(c.entries) >= maxLineSpriteAtlases {
		copy(c.entries, c.entries[1:])
		c.entries[len(c.entries)-1] = nil
		c.entries = c.entries[:len(c.entries)-1]
	}
	c.entries = append(c.entries, &spriteAtlasEntry{lineIdx: lineIdx, atlas: atlas})
	c.mu.Unlock()
	return atlas
}

func snapScaleBucket(target float32) float32 {
	k := math.Round(math.Log2(float64(max(target, 1.0))) * 8.0)
	return float32(math.Exp2(k / 8.0))
}

func buildLineSpriteAtlas(p *ui.Painter, lc *lineLayoutCache, key lineSpriteKey) *lineSpriteAtlas {
	type packItem struct {
		layout *ui.TextLayout
		cell   *glyphSpriteCell
	}
	atlas := &lineSpriteAtlas{key: key}
	var items []packItem
	add := func(l *ui.TextLayout, dst *glyphSpriteCell) {
		if l == nil || l.Width <= 0 || l.Height <= 0 {
			return
		}
		items = append(items, packItem{layout: l, cell: dst})
	}
	if len(lc.leadRows) > 0 {
		atlas.leadCells = make([][]glyphSpriteCell, len(lc.leadRows))
		for ri, row := range lc.leadRows {
			atlas.leadCells[ri] = make([]glyphSpriteCell, len(row.items))
			for ii, ps := range row.items {
				add(ps.layout, &atlas.leadCells[ri][ii])
			}
		}
	} else {
		add(lc.leadPlain, &atlas.leadPlain)
	}
	if len(lc.bgRows) > 0 {
		atlas.bgCells = make([][]glyphSpriteCell, len(lc.bgRows))
		for ri, row := range lc.bgRows {
			atlas.bgCells[ri] = make([]glyphSpriteCell, len(row.items))
			for ii, ps := range row.items {
				add(ps.layout, &atlas.bgCells[ri][ii])
			}
		}
	} else {
		add(lc.bgPlain, &atlas.bgPlain)
	}
	if key.altMask&altShowTL != 0 {
		add(lc.tlLayout, &atlas.tlCell)
	}
	if key.altMask&altShowTR != 0 {
		add(lc.trLayout, &atlas.trCell)
	}
	if len(items) == 0 {
		return nil
	}

	rScale := key.rScale
	padPx := float32(math.Ceil(float64(spritePadDIP * rScale)))
	maxCellW := float32(0)
	for _, it := range items {
		cw := float32(math.Ceil(float64(it.layout.Width*rScale))) + padPx*2
		if cw > maxCellW {
			maxCellW = cw
		}
	}
	targetW := max(maxCellW, min(float32(2048), float32(math.Ceil(float64(key.width*rScale)))+64))
	if targetW > maxSpriteAtlasDim {
		return nil
	}

	curX, curY, rowH, usedW := float32(0), float32(0), float32(0), float32(0)
	for _, it := range items {
		cw := float32(math.Ceil(float64(it.layout.Width*rScale))) + padPx*2
		ch := float32(math.Ceil(float64(it.layout.Height*rScale))) + padPx*2
		if cw > maxSpriteAtlasDim || ch > maxSpriteAtlasDim {
			return nil
		}
		if curX > 0 && curX+cw > targetW {
			curX = 0
			curY += rowH + 1
			rowH = 0
		}
		*it.cell = glyphSpriteCell{
			sx:       curX,
			sy:       curY,
			sw:       cw,
			sh:       ch,
			padPx:    padPx,
			contentW: it.layout.Width,
			contentH: it.layout.Height,
			texScale: rScale,
		}
		curX += cw + 1
		if curX > usedW {
			usedW = curX
		}
		if ch > rowH {
			rowH = ch
		}
	}
	atlasW := int(math.Ceil(float64(max(usedW, 1))))
	atlasH := int(math.Ceil(float64(max(curY+rowH, 1))))
	if atlasW > maxSpriteAtlasDim || atlasH > maxSpriteAtlasDim {
		return nil
	}

	rawCv := ui.NewCanvas(atlasW, atlasH)
	white := s.RGBA(255, 255, 255, 255)
	cells := make([]glyphSpriteCell, len(items))
	rawCv.Draw(p, func(cp *ui.Painter) {
		for i, it := range items {
			c := *it.cell
			cells[i] = c
			cp.Clip(ui.Rect{X: c.sx, Y: c.sy, W: c.sw, H: c.sh}, 0, func() {
				cp.Transform(ui.Matrix{A: rScale, D: rScale, X: c.sx + c.padPx, Y: c.sy + c.padPx}, func() {
					cp.Text(it.layout, 0, 0, white)
				})
			})
		}
	})
	cv := ui.NewCanvas(atlasW, atlasH)
	cv.Draw(p, func(cp *ui.Painter) {
		BakeGlyphAtlas(cp, rawCv.Bitmap(), cells, rScale)
	})
	atlas.atlasW = atlasW
	atlas.atlasH = atlasH
	atlas.padPx = padPx
	atlas.cells = cells
	atlas.canvas = cv
	return atlas
}

// View renders an Apple Music-style word- and line-synced lyrics view ported from binimum/am-lyrics.
func View(opts ViewOptions) ui.Element {
	c := ui.Current()
	fontFamily := ui.Untrack(func() string { return c.Theme().Font })
	ss := ui.NewScrollState()
	activeIdxSig := ui.NewSignal(-1)
	scrollFocusSig := ui.NewSignal(-1)
	staggerRun := ui.NewSignal(staggerRunInfo{})
	staggerElapsed := ui.NewAnimated(0, ui.Animation{Duration: time.Millisecond, Ease: ui.Linear})
	activeStateSig := ui.NewSignalFunc(activeState{primary: -1}, sameActiveState)
	userScrolling := ui.NewSignal(false)
	showTranslations := opts.ShowTranslations
	if showTranslations == nil {
		showTranslations = ui.NewSignal(true)
	}
	displayModeSig := opts.DisplayMode

	clock := &lyricClock{}
	var alive atomic.Bool
	alive.Store(true)

	var scrollMu sync.Mutex
	var scrollTimer *time.Timer
	var scrollGen uint64
	var lineHeightsMu sync.Mutex
	var lineBtns []ui.Element
	var linePaintEls []ui.Element
	var gapEls []ui.Element
	var footerEl ui.Element
	var clockProbeEl ui.Element
	var activeLinesMu sync.Mutex
	var activeLines []Line
	var activeWordSynced bool
	var activeSynced bool
	var lastPostedAct activeState
	lastPostedAct.primary = -1
	lastPostedFocus := -1
	atlases := &spriteAtlasCache{}
	type frameBakeBudget struct {
		frameNow   time.Time
		atlasBuilt int
		blurBuilt  int
	}
	var bakeBudget frameBakeBudget

	var blurActiveMemo ui.Reader[bool]
	if !opts.NoBlur {
		hasPrimaryMemo := ui.NewMemo(func() bool { return activeIdxSig.Get() >= 0 })
		blurActiveMemo = ui.NewMemo(func() bool {
			scrolling := userScrolling.Get()
			hasPrimary := hasPrimaryMemo.Get()
			blurOn := true
			if opts.BlurEnabled != nil && !opts.BlurEnabled() {
				blurOn = false
			}
			return hasPrimary && blurOn && !scrolling && !c.Preferences().ReduceMotion
		})
		ui.Watch(blurActiveMemo.Get, func(_, _ bool) {
			lineHeightsMu.Lock()
			paintEls := slices.Clone(linePaintEls)
			lineHeightsMu.Unlock()
			for _, el := range paintEls {
				if el.Valid() {
					el.Repaint()
				}
			}
		})
	}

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
		gaps := gapEls
		probe := clockProbeEl
		lineHeightsMu.Unlock()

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
		gapEls = nil
		footerEl = ui.Element{}
		clockProbeEl = ui.Element{}
		lineHeightsMu.Unlock()
		activeLinesMu.Lock()
		activeLines = nil
		activeLinesMu.Unlock()
		atlases.clear()
	})

	pauseAutoScroll := func() {
		if staggerRun.Peek().id != 0 {
			staggerRun.Set(staggerRunInfo{})
			staggerElapsed.Jump(0)
		}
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
	recenterPending := ui.NewSignal(false)
	currentFontSize := defaultFontSize
	peekFontSize := func() float32 { return currentFontSize }
	if opts.FontSize != nil {
		fontSizeMemo = ui.NewMemo(func() float32 { return normalizeLyricFontSize(opts.FontSize()) })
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
	type altSnap struct {
		videoID   string
		activeIdx int
		altCount  int
		mode      domain.LyricsDisplayMode
	}
	ui.Watch(func() altSnap {
		st := opts.State()
		var mode domain.LyricsDisplayMode
		if displayModeSig != nil {
			mode = displayModeSig.Get()
		} else if showTranslations.Get() {
			mode = domain.LyricsModeBoth
		} else {
			mode = domain.LyricsModeOff
		}
		altCount := 0
		if src := st.Active(); src != nil {
			for _, ln := range src.Lines {
				if ln.Transliteration != "" || ln.Translation != "" {
					altCount++
				}
			}
		}
		return altSnap{
			videoID:   st.VideoID,
			activeIdx: st.ActiveIndex,
			altCount:  altCount,
			mode:      mode,
		}
	}, func(cur, prev altSnap) {
		if prev.videoID != "" && cur.videoID == prev.videoID && cur.activeIdx == prev.activeIdx && (cur.altCount != prev.altCount || cur.mode != prev.mode) {
			recenterPending.Set(true)
		}
	})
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
		trackOrSourceChanged := !hasLastSnap || lastSnap.videoID != sn.videoID || lastSnap.active != sn.active
		playingChanged := !hasLastSnap || lastSnap.playing != sn.playing
		jumped := !hasLastSnap || math.Abs(sn.posMs-lastSnap.posMs) > 1200 || sn.posMs < lastSnap.posMs-250
		if hasLastSnap && trackOrSourceChanged && staggerRun.Peek().id != 0 {
			staggerRun.Set(staggerRunInfo{})
			staggerElapsed.Jump(0)
		}
		clock.syncAt(sn.videoID, sn.posMs, sn.playing, c.Now(), jumped)
		evalMs := sn.posMs
		if !trackOrSourceChanged && !jumped && !c.Preferences().ReduceMotion {
			if curMs, ok := clock.currentMs(c.Now()); ok {
				evalMs = curMs
			}
		}
		prevAct := activeStateSig.Peek()
		nextAct := activeState{primary: -1}
		nextFocus := -1
		st := ui.Untrack(opts.State)
		if st.HasSynced() {
			if src := st.Active(); src != nil {
				nextAct = findActiveLines(src.Lines, evalMs, src.IsWordSynced)
				nextFocus = FindScrollFocusIndex(src.Lines, evalMs)
			}
		}
		lastSnap = sn
		hasLastSnap = true

		if nextAct.primary != activeIdxSig.Peek() {
			activeIdxSig.Set(nextAct.primary)
		}
		if nextFocus != scrollFocusSig.Peek() {
			scrollFocusSig.Set(nextFocus)
		}
		if !sameActiveState(prevAct, nextAct) {
			activeStateSig.Set(nextAct)
		}
		activeLinesMu.Lock()
		lastPostedAct = nextAct
		lastPostedFocus = nextFocus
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
	scrollToLine := func(idx int, reduceMotion bool, animateStagger bool) bool {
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
		btns := slices.Clone(lineBtns)
		ftr := footerEl
		lineHeightsMu.Unlock()
		btn := btns[idx]

		line := btn.Bounds()
		if line.H <= 0 {
			return false
		}
		curRun := staggerRun.Peek()
		curElapsed := staggerElapsed.Peek()
		activeShift := rowStaggerOffset(curRun, idx, curElapsed)
		delta := (line.Center().Y - activeShift) - (viewport.Y + viewport.H*scrollRatio)
		curY := ss.Y()
		target := max(curY+delta, 0)
		if maxY := ss.MaxY(); maxY > 0 && target > maxY {
			target = maxY
		}
		actualDelta := target - curY
		if reduceMotion || !animateStagger {
			if curRun.id != 0 {
				staggerRun.Set(staggerRunInfo{})
				staggerElapsed.Jump(0)
			}
			ss.ScrollTo(0, target)
			return true
		}
		if math.Abs(float64(actualDelta)) < 1.0 {
			if curRun.id != 0 {
				staggerRun.Set(staggerRunInfo{})
				staggerElapsed.Jump(0)
			}
			root.ScrollTo(0, target)
			return true
		}
		activeLinesMu.Lock()
		ls := activeLines
		activeLinesMu.Unlock()
		spanMs := ScrollDurationMs(ScrollLeadMs(ls, clock.nowMs(c.Now(), false)), actualDelta)
		dur := time.Duration(math.Round(float64(spanMs))) * time.Millisecond
		root.ScrollTo(0, target, ui.Animation{Duration: dur, Ease: LyricEasing})
		curSpan := StaggerSpanMs(spanMs)
		anchorIdx := staggerWaveAnchor(idx, actualDelta, btns, ftr, viewport, curRun, curElapsed)
		nextRun := staggerRunInfo{
			id: curRun.id + 1,
			cur: staggerLayer{
				anchorIdx:  anchorIdx,
				delta:      actualDelta,
				durationMs: spanMs,
				spanMs:     curSpan,
			},
			totalSpanMs: curSpan,
		}
		if curRun.id != 0 && curElapsed < curRun.cur.spanMs {
			nextRun.hasPrev = true
			nextRun.prev = curRun.cur
			nextRun.prevElapsed = curElapsed
			nextRun.totalSpanMs = max(curSpan, curRun.cur.spanMs-curElapsed)
		}
		staggerRun.Set(nextRun)
		staggerElapsed.Jump(0)
		staggerElapsed.Animate(nextRun.totalSpanMs, ui.Animation{
			Duration: time.Duration(math.Round(float64(nextRun.totalSpanMs))) * time.Millisecond,
			Ease:     ui.Linear,
		})
		return true
	}

	initialScrollPending := ui.NewSignal(true)
	ui.Effect(func() {
		idx := scrollFocusSig.Get()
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
		ui.Untrack(func() bool {
			return scrollToLine(idx, rm, true)
		})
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
			prevFocus := lastPostedFocus
			activeLinesMu.Unlock()
			if !isSynced || p.ReduceMotion() || !clock.isPlaying() {
				return
			}
			nowMs := clock.nowMs(p.Now(), false)
			nextAct := findActiveLines(ls, nowMs, ws)
			nextFocus := FindScrollFocusIndex(ls, nowMs)
			if !sameActiveState(prevAct, nextAct) || nextFocus != prevFocus {
				activeLinesMu.Lock()
				lastPostedAct = nextAct
				lastPostedFocus = nextFocus
				activeLinesMu.Unlock()
				c.Post(func() {
					if !alive.Load() {
						return
					}
					oldAct := activeStateSig.Peek()
					if nextAct.primary != activeIdxSig.Peek() {
						activeIdxSig.Set(nextAct.primary)
					}
					if nextFocus != scrollFocusSig.Peek() {
						scrollFocusSig.Set(nextFocus)
					}
					if !sameActiveState(oldAct, nextAct) {
						activeStateSig.Set(nextAct)
					}
					if !sameActiveState(oldAct, nextAct) {
						repaintActiveElements(oldAct, nextAct)
					}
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
					idx := scrollFocusSig.Peek()
					if idx < 0 {
						idx = activeStateSig.Peek().primary
					}
					st := ui.Untrack(opts.State)
					if idx < 0 || !st.HasSynced() {
						return
					}
					src := st.Active()
					if src != nil && scrollToLine(idx, c.Preferences().ReduceMotion, false) {
						initialScrollPending.Set(false)
					}
				})
			})

			ui.Show(recenterPending.Get, func() {
				ui.AfterFrame(func() {
					if !alive.Load() {
						return
					}
					if !userScrolling.Peek() {
						idx := scrollFocusSig.Peek()
						if idx < 0 {
							idx = activeStateSig.Peek().primary
						}
						st := ui.Untrack(opts.State)
						if idx >= 0 && st.HasSynced() && st.Active() != nil {
							scrollToLine(idx, true, false)
						}
					}
					recenterPending.Set(false)
				})
			})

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
					gapEls = nil
					footerEl = ui.Element{}
					lineHeightsMu.Unlock()
					atlases.clear()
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
					gapEls = nil
					footerEl = ui.Element{}
					lineHeightsMu.Unlock()
					atlases.clear()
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
					gapEls = make([]ui.Element, len(gaps))
					footerEl = ui.Element{}
					lineHeightsMu.Unlock()

					activeLinesMu.Lock()
					activeSynced = synced
					activeWordSynced = src.IsWordSynced
					activeLines = lines
					lastPostedAct = initAct
					lastPostedFocus = scrollFocusSig.Peek()
					activeLinesMu.Unlock()
					atlases.clear()

					hasAlt := hasAnyTranslations(lines)
					var curMode domain.LyricsDisplayMode
					if displayModeSig != nil {
						curMode = displayModeSig.Get()
					} else if showTranslations.Get() {
						curMode = domain.LyricsModeBoth
					} else {
						curMode = domain.LyricsModeOff
					}
					altMask := displayModeAltMask(curMode)
					showTL := altMask&altShowTL != 0
					showTR := altMask&altShowTR != 0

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
								ui.Box().Style(s.Width(s.Fill), s.Overflow(s.Clip), ui.LivePose(makeRowStaggerPose(i, staggerRun, staggerElapsed))).Children(func() {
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

							var cache lineLayoutCache
							var focus focusTween
							var measCapW float32
							var measBoxW float32
							var measBoxH float32
							var measAltMask uint8
							var measFontSize float32
							var rowHovered atomic.Bool

							rowStyle := []s.Attr{s.Width(s.Fill), s.Overflow(s.Clip), ui.LivePose(makeRowStaggerPose(idx, staggerRun, staggerElapsed))}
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
								btn = ui.ButtonBase().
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
										HoverFill:    lyricHoverColor(pal.hoverBg),
										Border:       s.Transparent,
										BottomGlow:   0,
									}).
									Label(line.Text).
									OnClick(func() {
										if synced && opts.OnSeek != nil {
											resumeAutoScrollNow()
											opts.OnSeek(time.Duration(line.StartMs) * time.Millisecond)
										}
									})
								if !DisableHover {
									btn.OnHover(func(h bool) {
										if rowHovered.Swap(h) != h && textBox.Valid() {
											textBox.Repaint()
										}
									})
								}
								btn.Children(func() {
									textBox = ui.Box()
								})
							})

							textBox.Measure(func(maxW, _ float32) (float32, float32) {
								fs := peekFontSize()
								_, px, py, _ := lyricMetricsForFont(fs, opts.Compact)
								if cache.validFor(maxW, fs, px, py, altMask, fontFamily, false) {
									return cache.boxW, cache.totalH
								}
								bw, bh := cache.populate(line, maxW, fs, px, py, altMask, fontFamily, deferOffscreenWordMeasure)
								measCapW = maxW
								measBoxW = bw
								measBoxH = bh
								measAltMask = altMask
								measFontSize = fs
								return bw, bh
							})

							textBox.Draw(func(p *ui.Painter, r ui.Rect) {
								if r.W <= 0 || r.H <= 0 {
									return
								}
								if p.Now() != bakeBudget.frameNow {
									bakeBudget = frameBakeBudget{frameNow: p.Now()}
								}
								rm := p.ReduceMotion()
								pPal := resolvePalette(p.Theme(), opts.OnDarkBackdrop)
								fs := peekFontSize()
								_, px, py, _ := lyricMetricsForFont(fs, opts.Compact)
								wrapW := r.W
								if measCapW > wrapW && measFontSize == fs && measAltMask == altMask {
									wrapW = measCapW
								}
								wasExact := cache.exactWords
								cache.ensure(p, line, wrapW, fs, px, py, altMask, fontFamily)
								if !wasExact && (math.Abs(float64(cache.totalH-measBoxH)) > 1.0 || math.Abs(float64(cache.boxW-measBoxW)) > 1.0) {
									measBoxW = cache.boxW
									measBoxH = cache.totalH
									measCapW = wrapW
									c.Post(func() {
										if alive.Load() && textBox.Valid() {
											textBox.Relayout()
										}
									})
								}

								nowMs := clock.nowMs(p.Now(), rm)
								act := activeStateSig.Peek()
								isActive := !synced || act.isActive(idx)
								isPast := synced && !isActive && act.primary >= 0 && idx < act.first()
								target := float32(0)
								if isActive {
									target = 1
								}
								focusV := focus.at(target, 900*time.Millisecond, p.Now(), rm)
								focusClamped := min(max(focusV, 0), 1)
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
								playing := clock.isPlaying()
								lineScale := float32(1)
								if synced {
									lineScale = 0.955 + 0.045*focusV
								}
								lineCx := r.X + originX*r.W
								lineCy := r.Y + r.H*0.5

								pScale := max(p.Scale(), float32(1.0))
								rScale := lyricRenderScale(pScale)
								atlasKey := lineSpriteKey{
									width:    r.W,
									fontSize: fs,
									altMask:  altMask,
									padX:     px,
									padY:     py,
									rScale:   rScale,
									font:     fontFamily,
								}
								atlas := atlases.peek(idx, atlasKey)
								if atlas == nil {
									limit := maxAtlasBakesPerFrame
									if limit <= 0 || bakeBudget.atlasBuilt < limit || (isActive && bakeBudget.atlasBuilt < limit+1) {
										atlas = atlases.get(p, idx, &cache, atlasKey)
										if atlas != nil {
											bakeBudget.atlasBuilt++
										}
									} else {
										p.AnimationFrame()
									}
								}
								var drawBM *ui.Bitmap
								channelMode := float32(0)
								blurTier := uint8(0)
								if atlas != nil && atlas.canvas != nil {
									drawBM = atlas.canvas.Bitmap()
									if synced && blurActiveMemo != nil && blurActiveMemo.Peek() && !rm && !rowHovered.Load() {
										blurTier = lineBlurTier(synced, act, idx)
									}
									if blurTier > 0 {
										bc := atlas.peekBlurCanvas()
										if bc == nil {
											blurLimit := maxBlurBakesPerFrame
											if blurLimit <= 0 || bakeBudget.blurBuilt < blurLimit {
												bc = atlas.ensureBlurCanvas(p)
												if bc != nil {
													bakeBudget.blurBuilt++
												}
											} else {
												p.AnimationFrame()
											}
										}
										if bc != nil {
											drawBM = bc.Bitmap()
											channelMode = float32(blurTier)
										}
									}
								}

								var batchRects []ui.Rect
								var batchData []float32
								appendSprite := func(
									cell glyphSpriteCell,
									wx, wy float32,
									wordScale float32,
									waveX, feather float32,
									glow float32,
								) {
									totalScale := lineScale * wordScale
									p1x := wx + cell.contentW*0.5*(1-wordScale)
									p1y := wy + cell.contentH*0.5*(1-wordScale)
									dstX := lineCx + (p1x-lineCx)*lineScale
									dstY := lineCy + (p1y-lineCy)*lineScale
									margin := float32(2)
									if glow > 0.001 || blurTier > 0 {
										margin = spritePadDIP
									}
									snapX := float32(math.Floor(float64((dstX-margin)*pScale))) / pScale
									snapY := float32(math.Floor(float64((dstY-margin)*pScale))) / pScale
									snapR := float32(math.Ceil(float64((dstX+cell.contentW*totalScale+margin)*pScale))) / pScale
									snapB := float32(math.Ceil(float64((dstY+cell.contentH*totalScale+margin)*pScale))) / pScale
									drawRect := ui.Rect{X: snapX, Y: snapY, W: snapR - snapX, H: snapB - snapY}
									batchRects = append(batchRects, drawRect)
									batchData = append(batchData,
										cell.sx, cell.sy, cell.sw, cell.sh,
										cell.contentW, cell.contentH,
										dstX-drawRect.X, dstY-drawRect.Y,
										totalScale, waveX, feather, glow,
									)
								}
								flushSprites := func(actC, inactC s.Color) {
									if len(batchRects) == 0 {
										return
									}
									PaintAtlasSprites(p, drawBM, batchRects, batchData, atlas.padPx, rScale, line.RTL, channelMode, actC, inactC)
									batchRects = batchRects[:0]
									batchData = batchData[:0]
								}

								darkSurface := opts.OnDarkBackdrop || p.Theme().Dark
								if drawBM != nil {
									y := r.Y + py
									leadTint := fadedCol
									bgTint := bgCol
									trTint := p.Theme().Resolve(pPal.translation)

									if line.IsWordSynced && len(cache.leadRows) > 0 && len(atlas.leadCells) == len(cache.leadRows) {
										actCol := p.Theme().Resolve(pPal.active)
										inactCol := p.Theme().Resolve(pPal.inactive)
										for ri, row := range cache.leadRows {
											rowX := r.X + alignRowX(line, availW, row.width, px)
											waveX := float32(0)
											effFeather := float32(0)
											if isActive {
												waveX = rowWavefrontX(row, nowMs)
												featherEm := float32(BaseWipeGradientEm)
												if rowIsMostlyCJK(row) {
													featherEm = float32(CJKWipeGradientEm)
												}
												effFeather = min(fs*featherEm, max(waveX, 0))
											}
											for ii, ps := range row.items {
												cell := atlas.leadCells[ri][ii]
												wx := rowX + ps.x
												wy := y
												if isActive {
													wordWaveX := waveX - ps.x
													durMs := max(ps.syl.EndMs-ps.syl.StartMs, 1)
													elapsedSec := (nowMs - float64(ps.syl.StartMs)) / 1000.0
													scale := float32(1)
													empGlow := float32(0)
													if !rm {
														if elapsedSec > 0 && IsEmphasisEligible(ps.syl.Text, durMs) {
															scale, empGlow = EmphasisEnvelope(elapsedSec, float64(durMs)/1000.0)
														}
													}
													glow := empGlow
													if darkSurface && !rm {
														if wordWaveX+effFeather > 0.5 {
															glow = min(float32(1.0), 0.68*focusClamped+empGlow*0.32)
														} else {
															glow = 0
														}
													}
													appendSprite(cell, wx, wy, scale, wordWaveX, effFeather, glow)
												} else {
													glow := float32(0)
													if !rm && isPast && darkSurface && focusClamped > 0.01 {
														glow = 0.42 * focusClamped
													}
													appendSprite(cell, wx, wy, 1, cell.contentW+10, 1, glow)
												}
											}
											y += row.h
										}
										if isActive {
											flushSprites(actCol, inactCol)
										} else {
											flushSprites(leadTint, leadTint)
										}
									} else if cache.leadPlain != nil && atlas.leadPlain.sw > 0 {
										lx := r.X + alignRowX(line, availW, cache.leadPlain.Width, px)
										plainGlow := float32(0)
										if synced && darkSurface && !rm && focusClamped > 0.01 {
											plainGlow = 0.45 * focusClamped
										}
										appendSprite(atlas.leadPlain, lx, y, 1, atlas.leadPlain.contentW+10, 1, plainGlow)
										flushSprites(leadTint, leadTint)
										y += cache.leadH
									}

									if cache.bgH > 0 {
										y += 4
										if len(cache.bgRows) > 0 && len(atlas.bgCells) == len(cache.bgRows) {
											bgActCol := p.Theme().Resolve(pPal.bgVocal)
											bgInactCol := p.Theme().Resolve(pPal.inactive)
											for ri, row := range cache.bgRows {
												rx := r.X + alignRowX(line, availW, row.width, px)
												bgWaveX := float32(0)
												bgFeather := float32(0)
												if isActive {
													bgWaveX = rowWavefrontX(row, nowMs)
													bgFeather = min(max(fs*0.45, 6), max(bgWaveX, 0))
												}
												for ii, ps := range row.items {
													cell := atlas.bgCells[ri][ii]
													if isActive {
														bgWordWaveX := bgWaveX - ps.x
														bgGlow := float32(0)
														if darkSurface && !rm && bgWordWaveX+bgFeather > 0.5 {
															bgGlow = 0.38 * focusClamped
														}
														appendSprite(cell, rx+ps.x, y, 1, bgWordWaveX, bgFeather, bgGlow)
													} else {
														appendSprite(cell, rx+ps.x, y, 1, cell.contentW+10, 1, 0)
													}
												}
												y += row.h
											}
											if isActive {
												flushSprites(bgActCol, bgInactCol)
											} else {
												flushSprites(bgTint, bgTint)
											}
										} else if cache.bgPlain != nil && atlas.bgPlain.sw > 0 {
											bx := r.X + alignRowX(line, availW, cache.bgPlain.Width, px)
											appendSprite(atlas.bgPlain, bx, y, 1, atlas.bgPlain.contentW+10, 1, 0)
											flushSprites(bgTint, bgTint)
											y += cache.bgH
										}
									}

									if showTL && cache.tlLayout != nil && atlas.tlCell.sw > 0 {
										y += 3
										tx := r.X + alignRowX(line, availW, cache.tlLayout.Width, px)
										appendSprite(atlas.tlCell, tx, y, 1, atlas.tlCell.contentW+10, 1, 0)
										y += cache.tlH
									}
									if showTR && cache.trLayout != nil && atlas.trCell.sw > 0 {
										y += 3
										tx := r.X + alignRowX(line, availW, cache.trLayout.Width, px)
										appendSprite(atlas.trCell, tx, y, 1, atlas.trCell.contentW+10, 1, 0)
									}
									flushSprites(trTint, trTint)
								} else {
									// Fallback for extreme lines exceeding maxSpriteAtlasDim.
									y := r.Y + py
									leadTint := fadedCol
									bgTint := bgCol
									trTint := p.Theme().Resolve(pPal.translation)
									if line.IsWordSynced && len(cache.leadRows) > 0 {
										actCol := p.Theme().Resolve(pPal.active)
										inactCol := p.Theme().Resolve(pPal.inactive)
										for _, row := range cache.leadRows {
											rowX := r.X + alignRowX(line, availW, row.width, px)
											waveX := float32(0)
											effFeather := float32(0)
											if isActive {
												waveX = rowWavefrontX(row, nowMs)
												featherEm := float32(BaseWipeGradientEm)
												if rowIsMostlyCJK(row) {
													featherEm = float32(CJKWipeGradientEm)
												}
												effFeather = min(fs*featherEm, max(waveX, 0))
											}
											for _, ps := range row.items {
												if isActive {
													wordWaveX := waveX - ps.x
													glow := float32(0)
													if darkSurface && !rm && wordWaveX+effFeather > 0.5 {
														glow = 0.68 * focusClamped
													}
													PaintWipeTextAt(p, ps.layout, rowX+ps.x, y, wordWaveX, effFeather, line.RTL, actCol, inactCol, glow)
												} else {
													p.Text(ps.layout, rowX+ps.x, y, leadTint)
												}
											}
											y += row.h
										}
									} else if cache.leadPlain != nil {
										lx := r.X + alignRowX(line, availW, cache.leadPlain.Width, px)
										p.Text(cache.leadPlain, lx, y, leadTint)
										y += cache.leadH
									}
									if cache.bgH > 0 {
										y += 4
										if cache.bgPlain != nil {
											bx := r.X + alignRowX(line, availW, cache.bgPlain.Width, px)
											p.Text(cache.bgPlain, bx, y, bgTint)
											y += cache.bgH
										}
									}
									if showTL && cache.tlLayout != nil {
										y += 3
										tx := r.X + alignRowX(line, availW, cache.tlLayout.Width, px)
										p.Text(cache.tlLayout, tx, y, trTint)
										y += cache.tlH
									}
									if showTR && cache.trLayout != nil {
										y += 3
										tx := r.X + alignRowX(line, availW, cache.trLayout.Width, px)
										p.Text(cache.trLayout, tx, y, trTint)
									}
								}
								if line.IsWordSynced && synced && !rm && playing && isActive {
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
						footer := ui.Column().Style(
							s.Width(s.Fill),
							footerPadAttr,
							s.Gap(8),
							ui.LivePose(makeRowStaggerPose(len(lines), staggerRun, staggerElapsed)),
						)
						lineHeightsMu.Lock()
						footerEl = footer
						lineHeightsMu.Unlock()
						footer.Children(func() {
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

								if hasAlt || displayModeSig != nil || opts.OnCycleDisplayMode != nil {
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
											HoverFill:    lyricHoverColor(pal.pillHoverBg),
											Border:       s.Transparent,
											BottomGlow:   0,
										}).
										Label("Lyrics Display Mode").
										OnClick(func() {
											if opts.OnCycleDisplayMode != nil {
												opts.OnCycleDisplayMode()
											} else if displayModeSig != nil {
												displayModeSig.Set(displayModeSig.Peek().Next())
											} else {
												showTranslations.Set(!showTranslations.Peek())
											}
										}).
										Children(func() {
											if opts.TranslationsIcon != nil {
												ui.Icon(opts.TranslationsIcon).Style(s.Width(12), s.Height(12), s.TextColor(pal.pillText))
											}
											ui.Text(func() string {
												if opts.Translating != nil && opts.Translating() {
													return "Translating…"
												}
												return curMode.ShortLabel()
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
											HoverFill:    lyricHoverColor(pal.pillHoverBg),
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
	Animation: ui.Animation{Spring: ui.SpringOptions{Duration: 700 * time.Millisecond, Bounce: 0.30}},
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
	t.v = t.from + (t.to-t.from)*float32(LyricEase(float64(k)))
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
	cur := -1
	for i, ln := range lines {
		if nowMs >= float64(ln.StartMs) {
			cur = i
		} else {
			break
		}
	}
	lookAhead := 0.0
	if cur >= 0 && cur+1 < len(lines) {
		_, curEnd := lineTimeBounds(lines[cur])
		gap := float64(max(lines[cur+1].StartMs-curEnd, 0)) / 1000.0
		lookAhead = LineChangeLookAheadMs(gap, wordSynced)
	} else if cur < 0 && len(lines) > 1 {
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
	scrollLead := ScrollLeadMs(lines, nowMs)
	for _, ln := range lines {
		consider(float64(ln.StartMs) - lookAhead)
		consider(float64(ln.StartMs) - scrollLead)
		startMs, endMs := lineTimeBounds(ln)
		consider(float64(startMs))
		consider(float64(endMs))
		consider(float64(endMs) - scrollLead)
	}
	forEachMainScrollTrigger(lines, func(_ int, trigMs float64) {
		consider(trigMs)
	})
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

func measureLineBox(ln Line, maxW, fontSize, padX, padY float32, altMask uint8, font string) (float32, float32) {
	var lc lineLayoutCache
	return lc.populate(ln, maxW, fontSize, padX, padY, altMask, font, false)
}

func measureLineStatic(ln Line, maxW, fontSize, padX, padY float32, showTr bool, font string) float32 {
	var mask uint8
	if showTr {
		mask = altShowTL | altShowTR
	}
	_, h := measureLineBox(ln, maxW, fontSize, padX, padY, mask, font)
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
