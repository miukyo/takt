package player

import (
	"context"
	"sync"
	"time"

	"github.com/miukyo/innertubex/extraction"
)

const (
	maxTrackingResolveAttempts = 3
	defaultAtrDelaySeconds     = 5.0
	statsTaskTimeout           = 15 * time.Second
)

type historyReporter interface {
	IsAuthenticated() bool
	ResolvePlaybackTracking(ctx context.Context, videoID, playlistID string, stream *extraction.ExtractedStream) (*extraction.PlaybackTrackingData, error)
	ReportPlaybackStart(ctx context.Context, tracking *extraction.PlaybackTrackingData, playlistID string, itag int, posSec float64) error
	ReportWatchtime(ctx context.Context, tracking *extraction.PlaybackTrackingData, startSec, endSec, currentSec, realElapsedSec float64, itag int, final bool) error
}

type watchtimeStateReporter interface {
	ReportWatchtimeWithState(ctx context.Context, tracking *extraction.PlaybackTrackingData, startSec, endSec, currentSec, realElapsedSec float64, itag int, final bool, state string) error
}

type atrReporter interface {
	ReportPlaybackAtr(ctx context.Context, tracking *extraction.PlaybackTrackingData) error
	AtrDelaySeconds(tracking *extraction.PlaybackTrackingData) float64
}

type playbackSession struct {
	reporter        historyReporter
	videoID         string
	stream          *extraction.ExtractedStream
	trackMu         sync.Mutex
	tracking        *extraction.PlaybackTrackingData
	resolveAttempts int
	resolveDone     bool
	startDelivered  bool
	atrSent         bool
	playlistID      string
	itag            int
	initialPosSec   float64
	startedAt       time.Time
	lastFlushAt     time.Time
	startSent       bool
	atrQueued       bool
	segActive       bool
	segStartSec     float64
	lastPosSec      float64
	nextFlushAt     time.Time
	flushIdx        int
	finalized       bool
	now             func() time.Time
	dispatch        func(func())

	queueMu sync.Mutex
	pending []func()
	running bool
	idleCh  chan struct{}
}

func newPlaybackSession(
	reporter historyReporter,
	videoID string,
	stream *extraction.ExtractedStream,
	tracking *extraction.PlaybackTrackingData,
	playlistID string,
	itag int,
	startPosSec float64,
	nowFn func() time.Time,
	dispatchFn func(func()),
) *playbackSession {
	if nowFn == nil {
		nowFn = time.Now
	}
	if startPosSec < 0 {
		startPosSec = 0
	}
	if tracking == nil && stream != nil {
		tracking = stream.PlaybackTracking
	}
	t := nowFn()
	return &playbackSession{
		reporter:      reporter,
		videoID:       videoID,
		stream:        stream,
		tracking:      tracking,
		playlistID:    playlistID,
		itag:          itag,
		initialPosSec: startPosSec,
		startedAt:     t,
		lastFlushAt:   t,
		segStartSec:   startPosSec,
		lastPosSec:    startPosSec,
		now:           nowFn,
		dispatch:      dispatchFn,
	}
}

func (s *playbackSession) canReport() bool {
	if s == nil || s.reporter == nil || !s.reporter.IsAuthenticated() {
		return false
	}
	s.trackMu.Lock()
	hasTrack := s.tracking != nil
	s.trackMu.Unlock()
	return hasTrack || s.videoID != ""
}

func (s *playbackSession) ensureTracking(ctx context.Context) *extraction.PlaybackTrackingData {
	s.trackMu.Lock()
	cur := s.tracking
	attempts := s.resolveAttempts
	done := s.resolveDone
	stream := s.stream
	videoID := s.videoID
	playlistID := s.playlistID
	s.trackMu.Unlock()

	needResolve := cur == nil || stream != nil
	if !done && attempts < maxTrackingResolveAttempts && needResolve && s.reporter != nil && videoID != "" {
		s.trackMu.Lock()
		s.resolveAttempts++
		s.trackMu.Unlock()
		resolved, err := s.reporter.ResolvePlaybackTracking(ctx, videoID, playlistID, stream)
		s.trackMu.Lock()
		if err == nil {
			s.resolveDone = true
			if resolved != nil {
				s.tracking = resolved
				cur = resolved
			}
		}
		s.trackMu.Unlock()
	}
	return cur
}

func (s *playbackSession) ensureStartDelivered(ctx context.Context) (*extraction.PlaybackTrackingData, bool) {
	s.trackMu.Lock()
	if s.startDelivered && s.tracking != nil {
		tr := s.tracking
		s.trackMu.Unlock()
		return tr, true
	}
	s.trackMu.Unlock()

	tracking := s.ensureTracking(ctx)
	if tracking == nil {
		return nil, false
	}
	if err := s.reporter.ReportPlaybackStart(ctx, tracking, s.playlistID, s.itag, s.initialPosSec); err != nil {
		return tracking, false
	}
	s.trackMu.Lock()
	s.startDelivered = true
	s.trackMu.Unlock()
	return tracking, true
}

func (s *playbackSession) maybeSendAtr(ctx context.Context, tracking *extraction.PlaybackTrackingData, posSec, realSec float64) {
	ar, ok := s.reporter.(atrReporter)
	if !ok || tracking == nil {
		return
	}
	s.trackMu.Lock()
	sent := s.atrSent
	s.trackMu.Unlock()
	if sent {
		return
	}
	delay := ar.AtrDelaySeconds(tracking)
	if delay <= 0 {
		delay = defaultAtrDelaySeconds
	}
	if posSec-s.initialPosSec < delay && realSec < delay {
		return
	}
	if err := ar.ReportPlaybackAtr(ctx, tracking); err == nil {
		s.trackMu.Lock()
		s.atrSent = true
		s.trackMu.Unlock()
	}
}

func (s *playbackSession) startTask() func() {
	if s == nil || s.finalized || s.startSent {
		return nil
	}
	now := s.now()
	s.startSent = true
	s.segActive = true
	s.startedAt = now
	s.lastFlushAt = now
	s.nextFlushAt = s.nextFlushTime(now, true)
	if !s.canReport() {
		return nil
	}
	return func() {
		ctx, cancel := context.WithTimeout(context.Background(), statsTaskTimeout)
		defer cancel()
		_, _ = s.ensureStartDelivered(ctx)
	}
}

func (s *playbackSession) onTickTask(posSec float64) func() {
	if s == nil || s.finalized {
		return nil
	}
	if posSec < 0 {
		posSec = 0
	}
	s.lastPosSec = posSec
	now := s.now()
	if !s.segActive {
		return nil
	}
	if now.Before(s.nextFlushAt) {
		if !s.atrQueued && s.canReport() {
			if ar, ok := s.reporter.(atrReporter); ok {
				s.trackMu.Lock()
				curTracking := s.tracking
				sent := s.atrSent
				s.trackMu.Unlock()
				if !sent {
					delay := ar.AtrDelaySeconds(curTracking)
					if delay <= 0 {
						delay = defaultAtrDelaySeconds
					}
					real := now.Sub(s.startedAt).Seconds()
					if posSec-s.initialPosSec >= delay || real >= delay {
						s.atrQueued = true
						return func() {
							ctx, cancel := context.WithTimeout(context.Background(), statsTaskTimeout)
							defer cancel()
							tracking, ok := s.ensureStartDelivered(ctx)
							if !ok || tracking == nil {
								return
							}
							s.maybeSendAtr(ctx, tracking, posSec, real)
						}
					}
				}
			}
		}
		return nil
	}
	if posSec-s.segStartSec < 1.0 {
		return nil
	}
	start := s.segStartSec
	real := now.Sub(s.startedAt).Seconds()
	s.segStartSec = posSec
	s.lastFlushAt = now
	s.nextFlushAt = s.nextFlushTime(now, false)
	return s.makeWatchtimeTask(start, posSec, posSec, real, false, "playing")
}

func (s *playbackSession) onPauseTask(posSec float64) func() {
	if s == nil || s.finalized {
		return nil
	}
	if posSec < 0 {
		posSec = 0
	}
	s.lastPosSec = posSec
	if !s.segActive {
		return nil
	}
	now := s.now()
	start := s.segStartSec
	real := now.Sub(s.startedAt).Seconds()
	s.segActive = false
	s.segStartSec = posSec
	s.lastFlushAt = now
	if posSec-start < 1.0 {
		return nil
	}
	return s.makeWatchtimeTask(start, posSec, posSec, real, false, "paused")
}

func (s *playbackSession) onResume(posSec float64) {
	if s == nil || s.finalized {
		return
	}
	if posSec < 0 {
		posSec = 0
	}
	now := s.now()
	s.segStartSec = posSec
	s.lastPosSec = posSec
	s.lastFlushAt = now
	s.segActive = true
	s.nextFlushAt = s.nextFlushTime(now, false)
}

func (s *playbackSession) onSeekTask(oldPosSec, newPosSec float64) func() {
	if s == nil || s.finalized {
		return nil
	}
	if oldPosSec < 0 {
		oldPosSec = 0
	}
	if newPosSec < 0 {
		newPosSec = 0
	}
	var task func()
	if s.segActive && oldPosSec-s.segStartSec >= 1.0 {
		now := s.now()
		real := now.Sub(s.startedAt).Seconds()
		task = s.makeWatchtimeTask(s.segStartSec, oldPosSec, oldPosSec, real, false, "playing")
		s.lastFlushAt = now
	}
	s.segStartSec = newPosSec
	s.lastPosSec = newPosSec
	if s.segActive {
		s.nextFlushAt = s.nextFlushTime(s.now(), false)
	}
	return task
}

func (s *playbackSession) finalizeTask(posSec float64) func() {
	if s == nil || s.finalized {
		return nil
	}
	if posSec < 0 {
		posSec = 0
	}
	if posSec == 0 && s.lastPosSec > 0 {
		posSec = s.lastPosSec
	}
	s.finalized = true
	s.segActive = false
	if !s.startSent {
		return nil
	}
	if posSec-s.segStartSec < 0.5 && posSec <= 0 {
		return nil
	}
	now := s.now()
	start := s.segStartSec
	end := posSec
	if end < start {
		end = start
	}
	real := now.Sub(s.startedAt).Seconds()
	return s.makeWatchtimeTask(start, end, posSec, real, true, "paused")
}

func (s *playbackSession) makeWatchtimeTask(startSec, endSec, curSec, realSec float64, final bool, state string) func() {
	if !s.canReport() {
		return nil
	}
	reporter := s.reporter
	itag := s.itag
	return func() {
		ctx, cancel := context.WithTimeout(context.Background(), statsTaskTimeout)
		defer cancel()
		tracking, ok := s.ensureStartDelivered(ctx)
		if !ok || tracking == nil {
			return
		}
		s.maybeSendAtr(ctx, tracking, endSec, realSec)
		if sr, ok := reporter.(watchtimeStateReporter); ok {
			_ = sr.ReportWatchtimeWithState(ctx, tracking, startSec, endSec, curSec, realSec, itag, final, state)
			return
		}
		_ = reporter.ReportWatchtime(ctx, tracking, startSec, endSec, curSec, realSec, itag, final)
	}
}

func (s *playbackSession) nextFlushTime(now time.Time, initial bool) time.Time {
	interval := 30 * time.Second
	if initial {
		interval = 5 * time.Second
	}
	s.trackMu.Lock()
	tracking := s.tracking
	s.trackMu.Unlock()
	if tracking != nil {
		sched := tracking.ScheduledFlushWalltimeSeconds
		if s.flushIdx < len(sched) {
			sec := sched[s.flushIdx]
			s.flushIdx++
			if sec < 5 {
				sec = 5
			} else if sec > 45 {
				sec = 45
			}
			interval = time.Duration(sec) * time.Second
		} else if tracking.DefaultFlushIntervalSeconds != nil && *tracking.DefaultFlushIntervalSeconds > 0 {
			sec := *tracking.DefaultFlushIntervalSeconds
			if sec < 5 {
				sec = 5
			} else if sec > 60 {
				sec = 60
			}
			interval = time.Duration(sec) * time.Second
		}
	}
	return now.Add(interval)
}

func (s *playbackSession) run(task func()) {
	if task == nil || s == nil {
		return
	}
	if s.dispatch != nil {
		s.dispatch(task)
		return
	}
	s.queueMu.Lock()
	s.pending = append(s.pending, task)
	if s.running {
		s.queueMu.Unlock()
		return
	}
	s.running = true
	idle := make(chan struct{})
	s.idleCh = idle
	s.queueMu.Unlock()
	go func() {
		for {
			s.queueMu.Lock()
			if len(s.pending) == 0 {
				s.running = false
				s.idleCh = nil
				close(idle)
				s.queueMu.Unlock()
				return
			}
			fn := s.pending[0]
			s.pending[0] = nil
			s.pending = s.pending[1:]
			s.queueMu.Unlock()
			fn()
		}
	}()
}

func (s *playbackSession) drain(timeout time.Duration) {
	if s == nil {
		return
	}
	s.queueMu.Lock()
	if !s.running || s.idleCh == nil {
		s.queueMu.Unlock()
		return
	}
	ch := s.idleCh
	s.queueMu.Unlock()
	if timeout <= 0 {
		<-ch
		return
	}
	t := time.NewTimer(timeout)
	defer t.Stop()
	select {
	case <-ch:
	case <-t.C:
	}
}
