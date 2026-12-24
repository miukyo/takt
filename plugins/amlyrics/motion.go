package amlyrics

import (
	"math"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	// InstrumentalThresholdMs is the minimum silence gap required to show 3-dot instrumental cues.
	InstrumentalThresholdMs = 7000
	// BaseWipeGradientEm is the wipe feather width in ems for Latin/alphabetic scripts.
	BaseWipeGradientEm = 0.75
	// CJKWipeGradientEm is the wipe feather width in ems for CJK scripts.
	CJKWipeGradientEm = 0.30
	// NormalWordSpringDurationSec is the analytic spring horizon for word rise motion.
	NormalWordSpringDurationSec = 2.0
	// UserScrollResumeDelay pauses auto-scroll after manual user scrolling.
	UserScrollResumeDelay = 3 * time.Second

	gapEntryFadeMs        = 800.0
	gapDotStaggerMs       = 60.0
	gapCountdownStartMs   = 1000.0
	gapBreathSettlePadMs  = 200.0
	gapCollapseLeadMs     = 500.0
	gapExitLeadMs         = 1300.0
	gapExitStage1Ms       = 1000.0
	gapExitScaleStage2Ms  = 300.0
	gapExitOpacityStage2  = 500.0
	gapBreathMinScale     = 0.9
	gapBreathMaxScale     = 1.2
	gapExitMinScale       = 0.2
)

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

// WordRiseOffset evaluates the vertical lift (negative Y in DIPs) for an active word.
// Matches am-lyrics whole-word spring: mass 1, stiffness 14, damping 7 (freq=sqrt(14), damp=3.5).
func WordRiseOffset(elapsedSec float64, maxRisePx float32) float32 {
	if elapsedSec <= 0 {
		return 0
	}
	if elapsedSec >= NormalWordSpringDurationSec {
		return -maxRisePx
	}
	progress := 1 - SampleSpring(1, 0, elapsedSec, math.Sqrt(14), 3.5)
	if progress < 0 {
		progress = 0
	} else if progress > 1.2 {
		progress = 1.2
	}
	return -maxRisePx * float32(progress)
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
	for range 10 {
		inv := 1 - u
		x := 3*inv*inv*u*x1 + 3*inv*u*u*x2 + u*u*u - tClamp
		if math.Abs(x) < 1e-4 {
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
