package amlyrics

import (
	"math"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
)

const (
	// InstrumentalThresholdMs is the minimum silence gap required to show 3-dot instrumental cues.
	InstrumentalThresholdMs = 7000
	// BaseWipeGradientEm is the wipe feather width in ems for Latin/alphabetic scripts.
	BaseWipeGradientEm = 0.75
	// CJKWipeGradientEm is the wipe feather width in ems for CJK scripts.
	CJKWipeGradientEm = 0.30
	// UserScrollResumeDelay pauses auto-scroll after manual user scrolling.
	UserScrollResumeDelay = 3 * time.Second

	// Smooth staggered scroll handover timing and row delay curve.
	ScrollLeadMinMs         = 380.0
	ScrollLeadMaxMs         = 580.0
	LyricSettleMs           = 1450
	LyricScrollMaxMs        = 1650
	scrollDistBaseDIP       = 80.0
	scrollDistExtraMsPerDIP = 0.45
	StaggerSteps            = 7
	StaggerFraction         = 0.03
	maxStaggerRows          = 18
	maxStaggerLeadAbove     = 4
	minVisualWipeMs         = 160.0

	gapEntryFadeMs       = 800.0
	gapDotStaggerMs      = 60.0
	gapCountdownStartMs  = 1000.0
	gapBreathSettlePadMs = 200.0
	gapCollapseLeadMs    = 500.0
	gapExitLeadMs        = 1300.0
	gapExitStage1Ms      = 1000.0
	gapExitScaleStage2Ms = 300.0
	gapExitOpacityStage2 = 500.0
	gapBreathMinScale    = 0.9
	gapBreathMaxScale    = 1.2
	gapExitMinScale      = 0.2
)

var lyricScrollSpring = ui.SpringOptions{
	Duration: 900 * time.Millisecond,
	Bounce:   0.36,
}

const lyricSpringHorizon = time.Duration(LyricSettleMs) * time.Millisecond

// LyricEase evaluates the shared damped spring handover curve for t in [0, 1].
func LyricEase(t float64) float64 {
	if t <= 0 {
		return 0
	}
	if t >= 1 {
		return 1
	}
	raw := lyricScrollSpring.Progress(time.Duration(t * float64(lyricSpringHorizon)))
	if t > 0.85 {
		fade := 1.0 - smoothstep01((t-0.85)/0.15)
		return 1.0 + (raw-1.0)*fade
	}
	return raw
}

// LyricEasing is the shared handover curve matching LyricEase for ui.Animation.
var LyricEasing ui.Easing = func(t float32) float32 {
	return float32(LyricEase(float64(t)))
}

// ScrollLeadMs computes how far ahead of the next line the panel starts moving
// (and how long the handover takes), bounded to [ScrollLeadMinMs, ScrollLeadMaxMs].
func ScrollLeadMs(lines []Line, posMs float64) float64 {
	cur := -1
	for i, ln := range lines {
		if float64(ln.StartMs) <= posMs {
			cur = i
		} else {
			break
		}
	}
	if cur < 0 || cur+1 >= len(lines) {
		return ScrollLeadMinMs
	}
	_, curEnd := lineTimeBounds(lines[cur])
	gap := float64(lines[cur+1].StartMs - curEnd)
	return min(ScrollLeadMaxMs, max(ScrollLeadMinMs, gap))
}

// ScrollDurationMs returns the scroll handover duration in milliseconds,
// starting from at least LyricSettleMs and stretching smoothly for longer jumps.
func ScrollDurationMs(leadMs float64, deltaDIP float32) float32 {
	base := max(float32(LyricSettleMs), float32(leadMs))
	dist := float32(math.Abs(float64(deltaDIP)))
	if dist <= scrollDistBaseDIP {
		return min(base, float32(LyricScrollMaxMs))
	}
	return min(float32(LyricScrollMaxMs), base+(dist-scrollDistBaseDIP)*scrollDistExtraMsPerDIP)
}

func lineMainEndMs(ln Line) int64 {
	endMs := ln.EndMs
	for _, sy := range ln.Syllables {
		if sy.EndMs > endMs {
			endMs = sy.EndMs
		}
	}
	return endMs
}

func forEachMainScrollTrigger(lines []Line, fn func(idx int, trigMs float64)) {
	var (
		hasPrev        bool
		prevStartMs    int64
		maxPrevMainEnd int64
		prevTrig       float64
	)
	for i, ln := range lines {
		if ln.IsBackground {
			continue
		}
		var trig float64
		switch {
		case !hasPrev:
			trig = float64(ln.StartMs) - ScrollLeadMinMs
			maxPrevMainEnd = lineMainEndMs(ln)
		case ln.StartMs == prevStartMs:
			trig = prevTrig
			maxPrevMainEnd = max(maxPrevMainEnd, lineMainEndMs(ln))
		default:
			gap := float64(ln.StartMs - maxPrevMainEnd)
			lead := min(ScrollLeadMaxMs, max(ScrollLeadMinMs, gap))
			trig = max(prevTrig, float64(ln.StartMs)-lead)
			maxPrevMainEnd = max(maxPrevMainEnd, lineMainEndMs(ln))
		}
		hasPrev = true
		prevStartMs = ln.StartMs
		prevTrig = trig
		fn(i, trig)
	}
}

// FindScrollFocusIndex returns the latest active (or lead-in) main lyric line at posMs.
// Triggers are monotonically non-decreasing so focus never jumps backward when multiple
// lines overlap, background vocals linger, or inter-line gaps tighten.
func FindScrollFocusIndex(lines []Line, posMs float64) int {
	if len(lines) == 0 {
		return -1
	}
	bestMain := -1
	forEachMainScrollTrigger(lines, func(idx int, trigMs float64) {
		if posMs >= trigMs {
			bestMain = idx
		}
	})
	if bestMain >= 0 {
		return bestMain
	}
	bestBG := -1
	for i, ln := range lines {
		if float64(ln.StartMs)-ScrollLeadMinMs > posMs {
			break
		}
		if ln.IsBackground {
			bestBG = i
		}
	}
	return bestBG
}

// StaggerSpanMs returns how long after a handover starts the furthest staggered row settles.
func StaggerSpanMs(durationMs float32) float32 {
	return durationMs * (1.0 + StaggerFraction*StaggerSteps)
}

// StaggerOffsetY returns the counter-translation applied to a trailing lyric row
// so rows behind the focus fan out and settle one after another, matching BitChord.
func StaggerOffsetY(delta, durationMs float32, behind int, elapsedMs float32) float32 {
	if behind <= 0 || behind > maxStaggerRows || durationMs <= 0 || math.Abs(float64(delta)) < 0.5 {
		return 0
	}
	step := min(behind, StaggerSteps)
	delay := float32(step) * StaggerFraction * durationMs
	span := StaggerSpanMs(durationMs)
	if elapsedMs <= 0 || elapsedMs >= span {
		return 0
	}
	pList := LyricEase(min(1.0, max(0.0, float64(elapsedMs)/float64(durationMs))))
	pRow := LyricEase(min(1.0, max(0.0, float64(elapsedMs-delay)/float64(durationMs))))
	return delta * float32(pList-pRow)
}

// SampleSpring evaluates the exact analytical position of a damped harmonic oscillator
// ported directly from binimum/am-lyrics/src/LyricMotion.ts.
func SampleSpring(pos, vel, t, freq, damp float64) float64 {
	if t <= 0 {
		return pos
	}
	diff := freq*freq - damp*damp
	if math.Abs(diff) < 1e-6 {
		decay := math.Exp(-damp * t)
		c2 := vel + damp*pos
		return decay * (pos + c2*t)
	}
	if diff < 0 {
		root := math.Sqrt(-diff)
		r1 := -damp + root
		r2 := -damp - root
		denom := r2 - r1
		a := (r2*pos - vel) / denom
		b := (vel - r1*pos) / denom
		return a*math.Exp(r1*t) + b*math.Exp(r2*t)
	}
	omega := math.Sqrt(diff)
	decay := math.Exp(-damp * t)
	return decay * (pos*math.Cos(omega*t) + ((vel+damp*pos)/omega)*math.Sin(omega*t))
}

// SpringProgress returns a unit-mass critically damped step response for t >= 0.
func SpringProgress(t, response float64) float64 {
	if t <= 0 {
		return 0
	}
	phase := (2 * math.Pi * t) / max(0.001, response)
	return 1 - (1+phase)*math.Exp(-phase)
}

// LineChangeLookAheadMs computes the gap-adaptive scroll lead time in milliseconds.
func LineChangeLookAheadMs(gapSec float64, wordSynced bool) float64 {
	var freq, damp float64
	if !wordSynced {
		freq, damp = 10, 9
	} else {
		clamped := min(0.75, max(0.2, gapSec))
		norm := (clamped - 0.2) / 0.55
		dampingRatio := 0.82 + (1-norm)*0.1
		response := 0.58 + norm*0.17
		freq = (2 * math.Pi) / response
		damp = dampingRatio * freq
	}
	zeta := damp / freq
	var settlingMs float64
	if zeta < 1 {
		settlingSec := math.Log(1000/math.Sqrt(1-zeta*zeta)) / max(1e-6, damp)
		settlingMs = settlingSec * 1000
	} else {
		settlingMs = 450
		for t := 0.01; t <= 1.2; t += 0.01 {
			if math.Abs(SampleSpring(1, 0, t, freq, damp)) < 0.01 {
				settlingMs = t * 1000
				break
			}
		}
	}
	return min(160, max(0, math.Round(settlingMs*0.24)))
}

// IsEmphasisEligible reports whether a word qualifies for Apple Music's sustained emphasis swell.
func IsEmphasisEligible(text string, durationMs int64) bool {
	if durationMs <= 1000 {
		return false
	}
	trimmed := trimWord(text)
	if trimmed == "" || ContainsCJK(trimmed) {
		return false
	}
	return utf8.RuneCountInString(trimmed) <= 7
}

func trimWord(s string) string {
	start, end := 0, len(s)
	for start < end && s[start] == ' ' {
		start++
	}
	for end > start && s[end-1] == ' ' {
		end--
	}
	return s[start:end]
}

// EmphasisEnvelope returns (scale, glow) for a sustained word during playback.
func EmphasisEnvelope(elapsedSec, durationSec float64) (scale, glow float32) {
	if elapsedSec <= 0 || durationSec <= 1.0 {
		return 1.0, 0
	}
	emphasis := min(durationSec-1.0, 1.0)
	if emphasis <= 0 {
		return 1.0, 0
	}
	response := min(3.0, max(0.2, durationSec*0.6))
	hold := durationSec * 0.72
	env := SpringProgress(elapsedSec, response) * (1 - SpringProgress(elapsedSec-hold, response*0.85))
	if env < 0 {
		env = 0
	} else if env > 1 {
		env = 1
	}
	return float32(1.0 + 0.14*emphasis*env), float32(emphasis * env)
}

// ContainsCJK reports whether s contains Han, Hiragana, Katakana, or Hangul runes.
func ContainsCJK(s string) bool {
	for _, r := range s {
		if unicode.Is(unicode.Han, r) || unicode.Is(unicode.Hiragana, r) || unicode.Is(unicode.Katakana, r) || unicode.Is(unicode.Hangul, r) {
			return true
		}
	}
	return false
}

// IsRTL reports whether s begins with a right-to-left script character (Arabic, Hebrew).
func IsRTL(s string) bool {
	for _, r := range s {
		if unicode.IsSpace(r) || unicode.IsPunct(r) {
			continue
		}
		return unicode.Is(unicode.Arabic, r) || unicode.Is(unicode.Hebrew, r)
	}
	return false
}

// FindInstrumentalGaps mirrors am-lyrics InstrumentalMotion.findInstrumentalGaps.
func FindInstrumentalGaps(lines []Line) []InstrumentalGap {
	if len(lines) == 0 {
		return nil
	}
	var gaps []InstrumentalGap
	if lines[0].StartMs >= InstrumentalThresholdMs {
		gaps = append(gaps, InstrumentalGap{
			InsertBeforeIndex: 0,
			StartMs:           0,
			EndMs:             lines[0].StartMs,
		})
	}
	var vocalEnd int64
	for i, ln := range lines {
		if i > 0 && ln.StartMs-vocalEnd >= InstrumentalThresholdMs {
			gaps = append(gaps, InstrumentalGap{
				InsertBeforeIndex: i,
				StartMs:           vocalEnd,
				EndMs:             ln.StartMs,
			})
		}
		if ln.EndMs > vocalEnd {
			vocalEnd = ln.EndMs
		}
		for _, sy := range ln.Syllables {
			if sy.EndMs > vocalEnd {
				vocalEnd = sy.EndMs
			}
		}
		for _, sy := range ln.BackgroundSyllables {
			if sy.EndMs > vocalEnd {
				vocalEnd = sy.EndMs
			}
		}
	}
	return gaps
}

func cubicBezierY(progress, x1, y1, x2, y2 float64) float64 {
	tClamp := min(1.0, max(0.0, progress))
	low, high, u := 0.0, 1.0, tClamp
	for range 24 {
		inv := 1 - u
		x := 3*inv*inv*u*x1 + 3*inv*u*u*x2 + u*u*u - tClamp
		if math.Abs(x) < 1e-6 {
			break
		}
		if x < 0 {
			low = u
		} else {
			high = u
		}
		u = (low + high) * 0.5
	}
	inv := 1 - u
	return 3*inv*inv*u*y1 + 3*inv*u*u*y2 + u*u*u
}

func smoothstep01(t float64) float64 {
	t = min(1.0, max(0.0, t))
	return t * t * (3.0 - 2.0*t)
}

func quantizedBreathScale(tMs, exitStart float64) float64 {
	usableSec := max(0.8, exitStart/1000)
	breathCount := max(1.0, math.Round(usableSec*0.25))
	halfBreathMs := (usableSec / breathCount) * 0.5 * 1000
	cycleMs := halfBreathMs * 2
	clamped := min(max(0.0, tMs), exitStart)
	// Continuous cosine wave eliminates dead pauses and velocity kinks at peaks/troughs.
	phase := (clamped / cycleMs) * 2.0 * math.Pi
	wave := 0.5 * (1.0 - math.Cos(phase))
	return gapBreathMinScale + (gapBreathMaxScale-gapBreathMinScale)*wave
}

// InstrumentalDotState computes the exact breathing scale and countdown opacity
// for the 3-dot instrumental indicator inside a gap of durationMs.
func InstrumentalDotState(elapsedMs, durationMs float64, reduceMotion bool) (visible bool, layerAlpha float32, scales [3]float32, alphas [3]float32) {
	if durationMs < InstrumentalThresholdMs || elapsedMs < 0 || elapsedMs > durationMs {
		return false, 0, [3]float32{1, 1, 1}, [3]float32{}
	}
	safeExitLead := max(gapExitStage1Ms, gapExitLeadMs)
	exitStart := max(gapEntryFadeMs, durationMs-gapCollapseLeadMs-safeExitLead)
	stage1End := min(durationMs, exitStart+gapExitStage1Ms)
	stage2End := min(durationMs, stage1End+gapExitScaleStage2Ms)
	fadeOutStart := exitStart + gapExitStage1Ms
	end := min(durationMs, fadeOutStart+gapExitOpacityStage2)
	if elapsedMs > end {
		return false, 0, [3]float32{gapExitMinScale, gapExitMinScale, gapExitMinScale}, [3]float32{}
	}

	layerA := 1.0
	if elapsedMs < gapEntryFadeMs && reduceMotion {
		layerA = smoothstep01(elapsedMs / gapEntryFadeMs)
	} else if elapsedMs >= fadeOutStart {
		p := (elapsedMs - fadeOutStart) / max(1.0, end-fadeOutStart)
		layerA = max(0.0, 1.0-smoothstep01(p))
	}

	scale := 1.0
	if !reduceMotion {
		if elapsedMs < exitStart {
			scale = quantizedBreathScale(elapsedMs, exitStart)
		} else if elapsedMs <= stage1End {
			breathAtExit := quantizedBreathScale(exitStart, exitStart)
			s1 := cubicBezierY((elapsedMs-exitStart)/max(1.0, stage1End-exitStart), 0.42, 0, 0.58, 1)
			scale = breathAtExit + (gapBreathMaxScale-breathAtExit)*s1
		} else if elapsedMs <= stage2End {
			s2 := cubicBezierY((elapsedMs-stage1End)/max(1.0, stage2End-stage1End), 0.42, 0, 1, 1)
			scale = gapBreathMaxScale + (gapExitMinScale-gapBreathMaxScale)*s2
		} else {
			scale = gapExitMinScale
		}
	}

	countdownStart := min(exitStart, gapCountdownStartMs)
	usableFill := max(300.0, exitStart-countdownStart)
	slotDur := usableFill / 3.0
	for i := range 3 {
		dotDelay := min(exitStart*0.5, float64(i)*gapDotStaggerMs)
		fadeInEnd := min(end, dotDelay+gapEntryFadeMs)
		slotDelay := max(fadeInEnd, countdownStart+float64(i)*slotDur)
		fillEnd := min(end, slotDelay+max(50.0, slotDur-100.0))

		var a float64
		switch {
		case elapsedMs <= dotDelay:
			a = 0
		case elapsedMs < fadeInEnd:
			a = 0.25 * smoothstep01((elapsedMs-dotDelay)/max(1.0, fadeInEnd-dotDelay))
		case elapsedMs < slotDelay:
			a = 0.25
		case elapsedMs < fillEnd:
			a = 0.25 + 0.75*smoothstep01((elapsedMs-slotDelay)/max(1.0, fillEnd-slotDelay))
		default:
			a = 1.0
		}
		scales[i] = float32(scale)
		alphas[i] = float32(a)
	}
	return true, float32(layerA), scales, alphas
}
