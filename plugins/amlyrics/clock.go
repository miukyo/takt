package amlyrics

import (
	"math"
	"sync"
	"time"
)

const (
	clockOutlierMs          = 250.0
	clockRateSlack          = 0.20
	clockUnsettledRateSlack = 0.75
	clockMaxRejections      = 2

	clockCorrectionMs = 600.0
	clockMaxSlew      = 0.25
	clockMaxSlow      = 0.50

	clockGlideFromMs = 300.0
	clockGlideMs     = 260.0
	clockGlideMaxMs  = 2000.0
	clockLostMs      = 3000.0

	clockMinRateSpanMs = 900.0
	clockRateWindowMs  = 4000.0
	clockMinPairSpanMs = 300.0
	clockPairLearning  = 0.5
	clockHistoryCap    = 16
	clockMinRate       = 0.5
	clockMaxRate       = 2.0
	clockMaxStepMs     = 150.0
)

// lyricClock runs on frame timestamps and is steered by periodic player reports
// rather than snapped to them, matching BitChord's LyricClock.kt.
type lyricClock struct {
	mu sync.Mutex

	videoID       string
	reportedPosMs float64
	reportedAt    time.Time
	reportSeq     uint64
	consumedSeq   uint64
	playing       bool
	hasReport     bool
	hardReset     bool
	jumpPending   bool

	displayedMs float64
	lastWall    time.Time
	hasLastWall bool
	heldAt      time.Time
	hasHeldAt   bool

	anchorAt    time.Time
	anchorMs    float64
	hasAnchor   bool
	rate        float64
	rateSettled bool
	historyAt   [clockHistoryCap]time.Time
	historyMs   [clockHistoryCap]float64
	historySize int

	hasSuspect bool
	suspectAt  time.Time
	suspectMs  float64
	rejections int

	glideActive     bool
	glideCorrection bool
	glideStart      time.Time
	glideOffsetMs   float64
}

func (ck *lyricClock) sync(videoID string, posMs float64, playing bool) {
	ck.syncAt(videoID, posMs, playing, time.Time{}, false)
}

func (ck *lyricClock) syncAt(videoID string, posMs float64, playing bool, sampledAt time.Time, announcedJump bool) {
	ck.mu.Lock()
	defer ck.mu.Unlock()

	if ck.rate == 0 {
		ck.rate = 1.0
	}
	if !ck.hasReport || ck.videoID != videoID {
		ck.videoID = videoID
		ck.reportedPosMs = posMs
		ck.reportedAt = sampledAt
		ck.playing = playing
		ck.hasReport = true
		ck.reportSeq++
		ck.hardReset = true
		ck.jumpPending = false
		ck.clearSuspectLocked()
		ck.glideActive = false
		return
	}

	prevReported := ck.reportedPosMs
	wasPlaying := ck.playing
	ck.reportedPosMs = posMs
	ck.reportedAt = sampledAt
	ck.playing = playing
	ck.reportSeq++

	if !playing {
		if announcedJump || math.Abs(posMs-prevReported) > 1200 || posMs < prevReported-250 {
			ck.hardReset = true
		}
		ck.clearSuspectLocked()
		ck.glideActive = false
		if wasPlaying {
			ck.hasLastWall = false
			if !sampledAt.IsZero() {
				ck.heldAt = sampledAt
				ck.hasHeldAt = true
			}
		}
		return
	}

	if !wasPlaying {
		ck.hasLastWall = false
		ck.clearSuspectLocked()
		ck.glideActive = false
		if announcedJump || math.Abs(posMs-prevReported) > 1200 || posMs < prevReported-250 {
			ck.jumpPending = true
		}
		return
	}

	if announcedJump || math.Abs(posMs-prevReported) > 1200 || posMs < prevReported-250 {
		ck.jumpPending = true
	}
}

func (ck *lyricClock) nowMs(wall time.Time, reduceMotion bool) float64 {
	ck.mu.Lock()
	defer ck.mu.Unlock()

	if ck.rate == 0 {
		ck.rate = 1.0
	}
	if !ck.hasReport {
		return 0
	}
	if !ck.playing || reduceMotion {
		if ck.hardReset || !ck.hasAnchor || ck.jumpPending {
			ck.displayedMs = ck.reportedPosMs
			ck.anchorAt = wall
			ck.anchorMs = ck.reportedPosMs
			ck.hasAnchor = true
			ck.hardReset = false
			ck.jumpPending = false
			ck.consumedSeq = ck.reportSeq
			ck.clearSuspectLocked()
			ck.glideActive = false
		}
		if !ck.playing && !ck.hasHeldAt {
			ck.heldAt = wall
			ck.hasHeldAt = true
		}
		ck.hasLastWall = false
		return ck.displayedMs
	}

	firstOfRun := !ck.hasLastWall
	if ck.hardReset || !ck.hasAnchor || firstOfRun {
		takenAt := wall
		if !ck.reportedAt.IsZero() && ck.reportedAt.Before(wall) && wall.Sub(ck.reportedAt) < 2*time.Second {
			if !ck.hasHeldAt || ck.reportedAt.After(ck.heldAt) {
				takenAt = ck.reportedAt
			}
		}
		ck.hasHeldAt = false
		ck.lastWall = wall
		ck.hasLastWall = true
		ck.consumedSeq = ck.reportSeq
		ck.anchorLocked(takenAt, ck.reportedPosMs, false)
		target := ck.targetAtLocked(wall)
		if ck.hardReset || !ck.hasAnchor || ck.jumpPending || target >= ck.displayedMs || math.Abs(target-ck.displayedMs) > clockGlideMaxMs {
			ck.displayedMs = target
		}
		ck.hardReset = false
		ck.jumpPending = false
		ck.glideActive = false
		return ck.displayedMs
	}

	dt := float64(wall.Sub(ck.lastWall).Microseconds()) / 1000.0
	if dt < 0 {
		dt = 0
	} else if dt > clockMaxStepMs {
		dt = clockMaxStepMs
	}
	ck.lastWall = wall
	ck.advanceLocked(wall, dt)

	if ck.reportSeq != ck.consumedSeq {
		ck.consumedSeq = ck.reportSeq
		takenAt := wall
		usedSynthetic := true
		if !ck.reportedAt.IsZero() {
			usedSynthetic = false
			if ck.reportedAt.Before(wall) && wall.Sub(ck.reportedAt) < 2*time.Second {
				takenAt = ck.reportedAt
			}
		}
		if !ck.jumpPending && takenAt.Before(ck.anchorAt) {
			return ck.displayedMs
		}
		prevTarget := ck.targetAtLocked(wall)
		accepted, wasJump := ck.takeLocked(wall, takenAt, ck.reportedPosMs)
		newTarget := ck.targetAtLocked(wall)
		if ck.glideActive && ck.glideCorrection && newTarget < prevTarget {
			ck.glideActive = false
		}
		if accepted && !wasJump && !ck.glideActive && usedSynthetic && dt > 0 {
			errMs := newTarget - ck.displayedMs
			if errMs > -clockGlideFromMs && errMs < clockGlideFromMs && errMs != 0 {
				step := dt * ck.rate
				closing := errMs * (dt / (dt + clockCorrectionMs))
				minC := -clockMaxSlow * step
				maxC := clockMaxSlew * step
				if closing < minC {
					closing = minC
				} else if closing > maxC {
					closing = maxC
				}
				ck.displayedMs += closing
			}
		}
	}
	return ck.displayedMs
}

func (ck *lyricClock) currentMs(wall time.Time) (float64, bool) {
	ck.mu.Lock()
	defer ck.mu.Unlock()
	if !ck.hasReport || !ck.hasAnchor || !ck.hasLastWall || ck.hardReset || ck.jumpPending {
		return 0, false
	}
	if !ck.playing {
		return ck.displayedMs, true
	}
	dt := float64(wall.Sub(ck.lastWall).Microseconds()) / 1000.0
	if dt < 0 {
		dt = 0
	} else if dt > clockMaxStepMs {
		dt = clockMaxStepMs
	}
	return ck.displayedMs + dt*ck.rate, true
}

func (ck *lyricClock) advanceLocked(wall time.Time, dt float64) {
	target := ck.targetAtLocked(wall)
	step := dt * ck.rate
	errMs := target - (ck.displayedMs + step)

	switch {
	case ck.glideActive:
		elapsed := float64(wall.Sub(ck.glideStart).Microseconds()) / 1000.0
		progress := elapsed / clockGlideMs
		if progress >= 1.0 {
			ck.displayedMs = target
			ck.glideActive = false
		} else {
			ck.displayedMs = target + ck.glideOffsetMs*(1.0-smoothstep01(progress))
		}
	case errMs <= -clockLostMs || errMs >= clockLostMs:
		ck.displayedMs = target
	case errMs >= clockGlideFromMs:
		startWall := wall.Add(-time.Duration(math.Round(dt * float64(time.Millisecond))))
		prevTarget := target - step
		ck.startGlideLocked(startWall, ck.displayedMs-prevTarget, true)
		ck.displayedMs = target + ck.glideOffsetMs*(1.0-smoothstep01(dt/clockGlideMs))
	default:
		closing := errMs * (dt / (dt + clockCorrectionMs))
		minC := -clockMaxSlow * step
		maxC := clockMaxSlew * step
		if closing < minC {
			closing = minC
		} else if closing > maxC {
			closing = maxC
		}
		ck.displayedMs += step + closing
	}
}

func (ck *lyricClock) takeLocked(wall, takenAt time.Time, reportedMs float64) (accepted, wasJump bool) {
	if ck.jumpPending {
		ck.jumpPending = false
		ck.clearSuspectLocked()
		ck.anchorLocked(takenAt, reportedMs, false)
		ck.jumpToLocked(wall)
		return true, true
	}
	elapsed := float64(takenAt.Sub(ck.anchorAt).Microseconds()) / 1000.0
	if math.Abs(reportedMs-(ck.anchorMs+elapsed*ck.rate)) <= ck.toleranceLocked(elapsed) {
		ck.clearSuspectLocked()
		ck.anchorLocked(takenAt, reportedMs, true)
		return true, false
	}
	agrees := false
	if ck.hasSuspect && !takenAt.Before(ck.suspectAt) {
		sinceSuspect := float64(takenAt.Sub(ck.suspectAt).Microseconds()) / 1000.0
		agrees = math.Abs(reportedMs-(ck.suspectMs+sinceSuspect*ck.rate)) <= ck.toleranceLocked(sinceSuspect)
	}
	ck.rejections++
	if agrees {
		firstAt := ck.suspectAt
		firstMs := ck.suspectMs
		ck.clearSuspectLocked()
		ck.anchorLocked(firstAt, firstMs, false)
		ck.anchorLocked(takenAt, reportedMs, true)
		return true, false
	}
	if ck.rejections > clockMaxRejections {
		ck.clearSuspectLocked()
		ck.anchorLocked(takenAt, reportedMs, false)
		return true, false
	}
	ck.hasSuspect = true
	ck.suspectAt = takenAt
	ck.suspectMs = reportedMs
	return false, false
}

func (ck *lyricClock) toleranceLocked(elapsedMs float64) float64 {
	slack := clockUnsettledRateSlack
	if ck.rateSettled {
		slack = clockRateSlack
	}
	return clockOutlierMs + math.Abs(elapsedMs)*slack
}

func (ck *lyricClock) anchorLocked(at time.Time, posMs float64, continues bool) {
	ck.anchorAt = at
	ck.anchorMs = posMs
	ck.hasAnchor = true
	if !continues {
		ck.historySize = 0
		ck.rateSettled = false
	}
	if ck.historySize == clockHistoryCap {
		copy(ck.historyAt[:], ck.historyAt[1:])
		copy(ck.historyMs[:], ck.historyMs[1:])
		ck.historySize--
	}
	ck.historyAt[ck.historySize] = at
	ck.historyMs[ck.historySize] = posMs
	ck.historySize++
	ck.learnRateLocked()
}

func (ck *lyricClock) learnRateLocked() {
	newest := ck.historySize - 1
	if newest < 1 {
		return
	}
	oldest := 0
	for oldest < newest && float64(ck.historyAt[newest].Sub(ck.historyAt[oldest]).Microseconds())/1000.0 > clockRateWindowMs {
		oldest++
	}
	span := float64(ck.historyAt[newest].Sub(ck.historyAt[oldest]).Microseconds()) / 1000.0
	if span >= clockMinRateSpanMs {
		measured := (ck.historyMs[newest] - ck.historyMs[oldest]) / span
		ck.rate = min(clockMaxRate, max(clockMinRate, measured))
		ck.rateSettled = true
		return
	}
	pairSpan := float64(ck.historyAt[newest].Sub(ck.historyAt[newest-1]).Microseconds()) / 1000.0
	if !ck.rateSettled && pairSpan >= clockMinPairSpanMs {
		measured := (ck.historyMs[newest] - ck.historyMs[newest-1]) / pairSpan
		measured = min(clockMaxRate, max(clockMinRate, measured))
		ck.rate += (measured - ck.rate) * clockPairLearning
	}
}

func (ck *lyricClock) jumpToLocked(wall time.Time) {
	target := ck.targetAtLocked(wall)
	offset := ck.displayedMs - target
	if math.Abs(offset) > clockGlideMaxMs {
		ck.displayedMs = target
		ck.glideActive = false
	} else {
		ck.startGlideLocked(wall, offset, false)
	}
}

func (ck *lyricClock) startGlideLocked(start time.Time, offsetMs float64, correction bool) {
	ck.glideActive = true
	ck.glideCorrection = correction
	ck.glideStart = start
	ck.glideOffsetMs = offsetMs
}

func (ck *lyricClock) clearSuspectLocked() {
	ck.hasSuspect = false
	ck.rejections = 0
}

func (ck *lyricClock) targetAtLocked(at time.Time) float64 {
	elapsed := float64(at.Sub(ck.anchorAt).Microseconds()) / 1000.0
	return ck.anchorMs + elapsed*ck.rate
}

func (ck *lyricClock) isPlaying() bool {
	ck.mu.Lock()
	defer ck.mu.Unlock()
	return ck.playing
}
