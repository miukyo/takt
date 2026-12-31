package player

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"math/rand/v2"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/audio"
	_ "github.com/egoist/mygo/audio/aac"
	_ "github.com/egoist/mygo/audio/flac"
	_ "github.com/egoist/mygo/audio/mp4"
	"github.com/egoist/mygo/plugins/backgroundaudio"
	"github.com/miukyo/innertubex/extraction"
	"github.com/miukyo/innertubex/pages"
	"github.com/miukyo/innertubex/sabr"

	"takt/internal/artwork"
	"takt/internal/cache"
	"takt/internal/domain"
	"takt/internal/lossless"
	"takt/internal/ytmusic"
)

const (
	upNextThreshold                 = 3
	upNextRetryCooldown             = 10 * time.Second
	maxLoadRecoveryAttempts         = 3
	loadRetryBaseDelay              = 350 * time.Millisecond
	maxLosslessAttempts             = 3
	maxInitialLosslessAttempts      = 2
	losslessHealthyResetWindow      = 60 * time.Second
	losslessResolveTimeout          = 3500 * time.Millisecond
	losslessStartupHeaderTO         = 3500 * time.Millisecond
	losslessStartupStallTO          = 4500 * time.Millisecond
	ytFallbackHeadStart             = 250 * time.Millisecond
	defaultPreloadDelay             = 3 * time.Second
	defaultPreloadMaxAge            = 15 * time.Minute
	defaultLosslessCacheRetainGrace = 5 * time.Second
	defaultTickInterval             = 250 * time.Millisecond
	defaultStallBufferAfter         = 1500 * time.Millisecond
	defaultStallRecoverAfter        = 10 * time.Second
)

type upNextPage struct {
	Tracks       []domain.Track
	PlaylistID   string
	Continuation *pages.PageContinuation
}

type upNextFetcherFunc func(ctx context.Context, seedVideoID, playlistID string, cont *pages.PageContinuation) (upNextPage, error)

type audioStreamResolver func(ctx context.Context, videoID string, excludedClients map[string]bool) (*extraction.ExtractedStream, error)

type losslessResolver interface {
	Available() bool
	ResolveStream(ctx context.Context, track domain.Track) (*extraction.ExtractedStream, error)
	InvalidateSession()
}

type losslessAttemptResolver interface {
	ResolveStreamAttempt(ctx context.Context, track domain.Track, attempt int) (*extraction.ExtractedStream, error)
}

type losslessSourceResolver interface {
	ResolveStreamWithFailed(ctx context.Context, track domain.Track, attempt int, failedSource string) (*extraction.ExtractedStream, error)
}

type losslessStatusReporter interface {
	SetLastStatus(string)
}

type losslessEnabledChecker interface {
	Enabled() bool
}

type losslessUnavailableMarker interface {
	MarkUnavailable(trackID string)
}

type streamCacheSaver interface {
	EnableSaveOnComplete(func(io.Reader, int64))
}

type streamBufferChecker interface {
	IsFullyBuffered() bool
}

type streamMetaProvider interface {
	ResponseMeta() streamResponseMeta
}

type streamCanceler interface {
	Cancel()
}

// Snapshot is an immutable view of the playback engine state emitted to the UI.
type Snapshot struct {
	Current         *domain.Track
	Playing         bool
	Buffering       bool
	Position        time.Duration
	Duration        time.Duration
	Volume          float64
	Muted           bool
	Shuffle         bool
	Repeat          domain.RepeatMode
	Queue           []domain.Track
	QueueUIDs       []uint64
	QueueIndex      int
	UnshuffledOrder []int
	QueueLoading    bool
	Error           string
	Quality         domain.AudioQuality
	Loudness        LoudnessStatus
	OutputAvailable bool
	OutputDevices   []domain.AudioOutputDevice
	OutputStatus    domain.AudioOutputStatus
}

type cachedYTStreamMeta struct {
	ClientName string
	ProfileID  string
	MimeType   string
	Codecs     string
	Itag       int
	Bitrate    int
	SampleRate int
}

// Engine manages pure-Go audio streaming, queue progression, and OS media controls.
type Engine struct {
	yt  *ytmusic.Client
	art *artwork.Cache

	mu                sync.Mutex
	activePlayer      playbackPlayer
	androidInitOnce   sync.Once
	androidOut        *androidOutputManager
	androidPrefs      domain.AudioOutputPrefs
	activeStream      io.Closer
	activeStreamErr   func() error
	activeStreamMeta  func() streamResponseMeta
	activeTrack       domain.Track
	activeProfile     string
	activeClient      string
	activeQuality     domain.AudioQuality
	activeFromCache   bool
	activeExcluded    map[string]bool
	recoveryAttempt   int
	losslessAttempt   int
	losslessFailed    string
	playbackStartedAt time.Time
	activeCancel      context.CancelFunc
	histReporter      historyReporter
	activeReport      *playbackSession
	releaseNowPl      func()
	offPlayerEnd      func()
	loadGen           uint64
	queueGen          uint64
	upNextEnabled     bool
	upNextFetching    bool
	upNextCancel      context.CancelFunc
	upNextCont        *pages.PageContinuation
	upNextPlaylistID  string
	upNextLastFail    time.Time
	upNextCooldown    time.Duration
	fetchUpNext       upNextFetcherFunc
	resolveStream     audioStreamResolver
	lossless          losslessResolver
	losslessCache     *LosslessAudioCache
	ytCache           *LosslessAudioCache
	ytCacheMeta       map[string]cachedYTStreamMeta
	losslessMode      string
	losslessTracks    map[string]struct{}
	cacheRetainDelay  time.Duration
	cacheGraceUntil   map[string]time.Time
	cacheCleanupTimer *time.Timer
	losslessResolveTO time.Duration
	ytFallbackDelay   time.Duration
	preloadDelay      time.Duration
	preloadMaxAge     time.Duration
	activeSpecYT      *speculativeYT
	preload           *preloadedTrack
	preloadTimer      *time.Timer
	loadRetryDelay    time.Duration
	closed            bool
	ducked            bool
	preDuckVolume     float64

	queue             []domain.Track
	nextQueueUID      uint64
	queueUIDs         []uint64
	unshuffledUIDs    []uint64
	index             int
	restored          bool
	resumePos         time.Duration
	loadingPos        time.Duration
	buffering         bool
	stalledBuffering  bool
	stallBufferAfter  time.Duration
	stallRecoverAfter time.Duration
	lastErr           string
	volume            float64
	muted             bool
	shuffle           bool
	repeat            domain.RepeatMode
	onChange          func(Snapshot)
	onTrackNew        func(domain.Track)
	onPrefs           func(vol float64, shuffle bool, repeat domain.RepeatMode)
	volSaveTimer      *time.Timer
	volSavePending    bool

	stopTick chan struct{}
	wakeTick chan struct{}
	offCmd   func()
	offBg    func()
	sysInit  bool
	npClear  bool

	dsp                *dspController
	globalEQ           domain.EqualizerSettings
	trackEQs           map[string]domain.EqualizerSettings
	loudnessEnabled    bool
	loudnessTargetLUFS float64
	lastDSPFlushAt     time.Time
	dspFlushTimer      *time.Timer
	loudMu             sync.Mutex
	trackLoudness      map[string]trackLoudness
	trackLoudnessOrder []string
}

// NewEngine creates a playback engine seeded with saved volume/shuffle/repeat preferences.
func NewEngine(yt *ytmusic.Client, art *artwork.Cache, prefs domain.LibrarySnapshot) *Engine {
	audio.SetLatency(audio.LatencyPlayback)
	vol := prefs.Volume
	if vol <= 0 && len(prefs.Favorites) == 0 && len(prefs.Recent) == 0 {
		vol = 0.85
	}
	if vol < 0 {
		vol = 0
	} else if vol > 1 {
		vol = 1
	}
	e := &Engine{
		yt:                 yt,
		art:                art,
		index:              -1,
		volume:             vol,
		shuffle:            prefs.Shuffle,
		repeat:             prefs.Repeat,
		upNextCooldown:     upNextRetryCooldown,
		loadRetryDelay:     loadRetryBaseDelay,
		losslessResolveTO:  losslessResolveTimeout,
		ytFallbackDelay:    ytFallbackHeadStart,
		preloadDelay:       defaultPreloadDelay,
		preloadMaxAge:      defaultPreloadMaxAge,
		cacheRetainDelay:   defaultLosslessCacheRetainGrace,
		stallBufferAfter:   defaultStallBufferAfter,
		stallRecoverAfter:  defaultStallRecoverAfter,
		stopTick:           make(chan struct{}),
		wakeTick:           make(chan struct{}, 1),
		globalEQ:           prefs.Equalizer.Normalized(),
		trackEQs:           cloneTrackEQMap(prefs.TrackEqualizers),
		loudnessEnabled:    prefs.LoudnessNormalization,
		loudnessTargetLUFS: domain.NormalizeLoudnessTargetLUFS(prefs.LoudnessTargetLUFS),
		androidPrefs:       prefs.AndroidAudioOutput.Normalized(),
	}
	e.dsp = newDSPController(e.storeTrackLoudness)
	if yt != nil {
		e.fetchUpNext = e.defaultFetchUpNext
		e.histReporter = yt
		e.losslessCache = NewLosslessAudioCache(cache.DefaultDir("lossless-audio"))
		e.ytCache = NewYouTubeAudioCache(cache.DefaultDir("yt-audio"))
	}
	if q := slices.Clone(prefs.Queue); len(q) > 0 {
		idx := prefs.QueueIndex
		if idx < 0 {
			idx = 0
		} else if idx >= len(q) {
			idx = len(q) - 1
		}
		e.queue = q
		e.index = idx
		e.queueUIDs = make([]uint64, len(q))
		for i := range q {
			e.nextQueueUID++
			e.queueUIDs[i] = e.nextQueueUID
		}
		if prefs.Shuffle && domain.IsValidPermutation(prefs.UnshuffledOrder, len(q)) {
			e.unshuffledUIDs = make([]uint64, len(q))
			for i, curIdx := range prefs.UnshuffledOrder {
				e.unshuffledUIDs[i] = e.queueUIDs[curIdx]
			}
		} else {
			e.unshuffledUIDs = slices.Clone(e.queueUIDs)
		}
		pos := time.Duration(max(prefs.PlaybackPositionMs, 0)) * time.Millisecond
		if dur := q[idx].DurationSec; dur > 0 {
			if maxPos := time.Duration(dur) * time.Second; pos > maxPos {
				pos = maxPos
			}
		}
		e.resumePos = pos
		e.restored = true
		if yt != nil {
			e.upNextEnabled = true
		}
	}
	e.syncDSPLocked()
	go e.tickLoop()
	return e
}

func cloneTrackEQMap(in map[string]domain.EqualizerSettings) map[string]domain.EqualizerSettings {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]domain.EqualizerSettings, len(in))
	for k, v := range in {
		if tk := strings.TrimSpace(k); tk != "" {
			out[tk] = v.Normalized()
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func (e *Engine) effectiveEQLocked(trackID string) domain.EqualizerSettings {
	if trackID != "" && e.trackEQs != nil {
		if eq, ok := e.trackEQs[trackID]; ok {
			return eq
		}
	}
	return e.globalEQ
}

func (e *Engine) getTrackLoudness(trackID string) *trackLoudness {
	if trackID == "" {
		return nil
	}
	e.loudMu.Lock()
	m, ok := e.trackLoudness[trackID]
	e.loudMu.Unlock()
	if !ok {
		return nil
	}
	cp := m
	return &cp
}

func (e *Engine) storeTrackLoudness(trackID string, m trackLoudness) {
	if trackID == "" || math.IsNaN(m.measuredLUFS) || math.IsInf(m.measuredLUFS, 0) {
		return
	}
	e.loudMu.Lock()
	if e.trackLoudness == nil {
		e.trackLoudness = make(map[string]trackLoudness)
	}
	if prev, exists := e.trackLoudness[trackID]; exists {
		// Preserve measured true peak once available unless overwritten by a fresh measurement.
		if prev.hasTruePeak && !m.hasTruePeak {
			e.loudMu.Unlock()
			return
		}
		e.trackLoudness[trackID] = m
		e.loudMu.Unlock()
		return
	}
	e.trackLoudness[trackID] = m
	e.trackLoudnessOrder = append(e.trackLoudnessOrder, trackID)
	for len(e.trackLoudnessOrder) > dspMaxTrackLoudnessCache {
		oldest := e.trackLoudnessOrder[0]
		e.trackLoudnessOrder = e.trackLoudnessOrder[1:]
		delete(e.trackLoudness, oldest)
	}
	e.loudMu.Unlock()
}

func (e *Engine) recordStreamLoudness(trackID string, stream *extraction.ExtractedStream) {
	if trackID == "" || stream == nil {
		return
	}
	var raw float64
	switch {
	case stream.LoudnessDB != nil && !math.IsNaN(*stream.LoudnessDB) && !math.IsInf(*stream.LoudnessDB, 0):
		raw = *stream.LoudnessDB
	case stream.PerceptualLoudnessDB != nil && !math.IsNaN(*stream.PerceptualLoudnessDB) && !math.IsInf(*stream.PerceptualLoudnessDB, 0):
		raw = *stream.PerceptualLoudnessDB
	default:
		return
	}
	// YouTube's loudnessDb is relative to -14 LUFS (e.g. +3.0 means -11 LUFS).
	e.storeTrackLoudness(trackID, trackLoudness{measuredLUFS: -14.0 + raw})
	e.mu.Lock()
	if e.activeTrack.ID == trackID {
		e.syncDSPLocked()
	}
	e.mu.Unlock()
}

const (
	dspFlushInterval = 45 * time.Millisecond
	dspFlushLead     = 40 * time.Millisecond // matches audio.LatencyInteractive.ahead()
)

func (e *Engine) activeTrackIDLocked() string {
	if e.activeTrack.ID != "" {
		return e.activeTrack.ID
	}
	if e.index >= 0 && e.index < len(e.queue) {
		return e.queue[e.index].ID
	}
	return ""
}

func (e *Engine) syncDSPLocked() {
	if e.dsp == nil {
		return
	}
	trackID := e.activeTrackIDLocked()
	e.dsp.Update(
		e.effectiveEQLocked(trackID),
		e.loudnessEnabled,
		e.loudnessTargetLUFS,
		trackID,
		e.getTrackLoudness(trackID),
	)
}

func (e *Engine) scheduleDSPFlushLocked() {
	if e.closed || e.buffering || e.activePlayer == nil {
		return
	}
	elapsed := time.Since(e.lastDSPFlushAt)
	if elapsed >= dspFlushInterval {
		if e.dspFlushTimer != nil {
			e.dspFlushTimer.Stop()
			e.dspFlushTimer = nil
		}
		e.flushDSPPlaybackLocked()
		return
	}
	if e.dspFlushTimer != nil {
		return
	}
	wait := dspFlushInterval - elapsed
	e.dspFlushTimer = time.AfterFunc(wait, func() {
		e.mu.Lock()
		e.dspFlushTimer = nil
		if !e.closed {
			e.flushDSPPlaybackLocked()
		}
		e.mu.Unlock()
	})
}

func (e *Engine) flushDSPPlaybackLocked() {
	if e.closed || e.buffering || e.activePlayer == nil || e.dsp.BitPerfectBypass() {
		return
	}
	p := e.activePlayer
	target := p.Position()
	if p.Playing() {
		target += dspFlushLead
	}
	if target < 0 {
		return
	}
	if dur := p.Duration(); dur > 0 && target >= dur-200*time.Millisecond {
		return
	}
	e.lastDSPFlushAt = time.Now()
	p.Seek(target)
}

// SetEqualizer updates the global and per-song equalizer configurations live.
func (e *Engine) SetEqualizer(global domain.EqualizerSettings, perTrack map[string]domain.EqualizerSettings) {
	e.mu.Lock()
	trackID := e.activeTrackIDLocked()
	oldEQ := e.effectiveEQLocked(trackID)
	e.globalEQ = global.Normalized()
	e.trackEQs = cloneTrackEQMap(perTrack)
	newEQ := e.effectiveEQLocked(trackID)
	e.syncDSPLocked()
	if newEQ != oldEQ {
		e.scheduleDSPFlushLocked()
	}
	e.mu.Unlock()
	e.emit()
}

// SetLoudnessNormalization updates loudness normalization state and target LUFS live.
func (e *Engine) SetLoudnessNormalization(enabled bool, targetLUFS float64) {
	norm := domain.NormalizeLoudnessTargetLUFS(targetLUFS)
	e.mu.Lock()
	changed := e.loudnessEnabled != enabled || e.loudnessTargetLUFS != norm
	e.loudnessEnabled = enabled
	e.loudnessTargetLUFS = norm
	e.syncDSPLocked()
	if changed {
		e.scheduleDSPFlushLocked()
	}
	e.mu.Unlock()
	e.emit()
}

// SetCallbacks wires state, track-change, and preference persistence hooks.
func (e *Engine) SetCallbacks(
	onChange func(Snapshot),
	onTrackNew func(domain.Track),
	onPrefs func(vol float64, shuffle bool, repeat domain.RepeatMode),
) {
	e.mu.Lock()
	e.onChange = onChange
	e.onTrackNew = onTrackNew
	e.onPrefs = onPrefs
	snap := e.snapshotLocked()
	e.mu.Unlock()
	if onChange != nil {
		onChange(snap)
	}
}

func (e *Engine) SetLossless(r losslessResolver) {
	e.mu.Lock()
	e.lossless = r
	e.mu.Unlock()
}

// SetLosslessCacheDir configures the persistent lossless audio disk cache directory.
func (e *Engine) SetLosslessCacheDir(dir string) {
	c := NewLosslessAudioCache(dir)
	e.mu.Lock()
	e.losslessCache = c
	e.mu.Unlock()
}

// SetYouTubeCacheDir configures the persistent YouTube audio disk cache directory.
func (e *Engine) SetYouTubeCacheDir(dir string) {
	c := NewYouTubeAudioCache(dir)
	e.mu.Lock()
	e.ytCache = c
	e.ytCacheMeta = nil
	e.mu.Unlock()
}

// PruneAudioCaches retains only the active 2-track queue window (plus grace tracks) and enforces cache limits.
func (e *Engine) PruneAudioCaches() { e.pruneAudioCaches(true) }

func (e *Engine) pruneAudioCaches(full bool) {
	e.mu.Lock()
	lc := e.losslessCache
	yc := e.ytCache
	now := time.Now()
	keep, nextExpiry := e.cacheKeepSetLocked(now)
	e.pruneYTCacheMetaLocked(keep)
	e.armCacheCleanupTimerLocked(now, nextExpiry)
	e.mu.Unlock()
	if lc != nil {
		lc.RetainOnly(keep)
		if full {
			lc.Prune()
		}
	}
	if yc != nil {
		yc.RetainOnly(keep)
		if full {
			yc.Prune()
		}
	}
}

// ClearLosslessCache removes all cached lossless audio files from disk.
func (e *Engine) ClearLosslessCache() {
	e.mu.Lock()
	c := e.losslessCache
	e.mu.Unlock()
	if c != nil {
		c.Clear()
	}
}

// SetLosslessMode sets the lossless playback mode (disable, manual, or enable).
func (e *Engine) SetLosslessMode(mode string) {
	norm := domain.NormalizeLosslessMode(mode)
	e.mu.Lock()
	e.losslessMode = norm
	stalePre := e.syncPreloadLocked()
	e.mu.Unlock()
	discardPreload(stalePre)
}

// SetLosslessTracks replaces the set of track IDs opted into lossless playback in manual mode.
func (e *Engine) SetLosslessTracks(trackIDs []string) {
	set := make(map[string]struct{}, len(trackIDs))
	for _, id := range trackIDs {
		if id = strings.TrimSpace(id); id != "" {
			set[id] = struct{}{}
		}
	}
	if len(set) == 0 {
		set = nil
	}
	e.mu.Lock()
	e.losslessTracks = set
	stalePre := e.syncPreloadLocked()
	e.mu.Unlock()
	discardPreload(stalePre)
}

// SetTrackLossless adds or removes a single track ID from the manual lossless opt-in set.
func (e *Engine) SetTrackLossless(trackID string, enabled bool) {
	trackID = strings.TrimSpace(trackID)
	if trackID == "" {
		return
	}
	e.mu.Lock()
	if enabled {
		if e.losslessTracks == nil {
			e.losslessTracks = make(map[string]struct{})
		}
		e.losslessTracks[trackID] = struct{}{}
	} else {
		delete(e.losslessTracks, trackID)
		if len(e.losslessTracks) == 0 {
			e.losslessTracks = nil
		}
	}
	stalePre := e.syncPreloadLocked()
	e.mu.Unlock()
	discardPreload(stalePre)
}

// ReloadCurrentTrack restarts the active track at its current playhead position.
func (e *Engine) ReloadCurrentTrack() {
	e.mu.Lock()
	if e.closed || e.index < 0 || e.index >= len(e.queue) {
		e.mu.Unlock()
		return
	}
	track := e.queue[e.index]
	pos := e.loadingPos
	if e.activePlayer != nil {
		pos = e.activePlayer.Position()
	} else if e.restored {
		pos = e.resumePos
	}
	e.restored = false
	e.resumePos = 0
	e.lastErr = ""
	e.buffering = e.canResolveAudio()
	gen := e.nextGenLocked()
	e.stopActiveLocked()
	e.loadingPos = pos
	stalePreload := e.syncPreloadLocked()
	snap := e.snapshotLocked()
	cb := e.onChange
	e.mu.Unlock()

	discardPreload(stalePreload)
	if cb != nil {
		cb(snap)
	}
	e.startLoadAt(gen, track, pos, nil, 0)
}

// InitSystemControls connects OS media keys, NowPlaying metadata, and audio interruptions.
func (e *Engine) InitSystemControls() {
	e.mu.Lock()
	if e.sysInit {
		e.mu.Unlock()
		return
	}
	e.sysInit = true
	e.mu.Unlock()

	offCmd := mygo.NowPlaying.OnCommand(func(cmd mygo.MediaCommand, pos time.Duration) {
		switch cmd {
		case mygo.MediaPlay:
			e.Play()
		case mygo.MediaPause:
			e.Pause()
		case mygo.MediaStop:
			e.Pause()
			e.Seek(0)
		case mygo.MediaNext:
			e.Next()
		case mygo.MediaPrevious:
			e.Prev()
		case mygo.MediaSeek:
			e.Seek(pos)
		}
	})

	offBg := backgroundaudio.OnEvent(func(ev backgroundaudio.Event) {
		switch ev.Kind {
		case backgroundaudio.Interrupted,
			backgroundaudio.FocusLost,
			backgroundaudio.FocusLostTransient,
			backgroundaudio.OutputRemoved:
			e.Pause()
		case backgroundaudio.Duck:
			e.mu.Lock()
			if !e.ducked {
				e.ducked = true
				e.preDuckVolume = e.volume
				if e.activePlayer != nil && !e.muted {
					e.activePlayer.SetVolume(e.volume * 0.25)
				}
			}
			e.mu.Unlock()
		case backgroundaudio.FocusGained:
			e.mu.Lock()
			if e.ducked {
				e.ducked = false
				if e.activePlayer != nil && !e.muted {
					e.activePlayer.SetVolume(e.preDuckVolume)
				}
			}
			e.mu.Unlock()
		}
	})

	e.mu.Lock()
	e.offCmd = offCmd
	e.offBg = offBg
	e.mu.Unlock()
}

// Snapshot returns the current playback state.
func (e *Engine) Snapshot() Snapshot {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.snapshotLocked()
}

// PlayTrack plays a single track immediately and optionally populates Up Next with radio recommendations.
func (e *Engine) PlayTrack(track domain.Track, autoRadio bool) {
	if track.ID == "" {
		return
	}
	e.mu.Lock()
	prevID := e.activeTrack.ID
	if prevID == "" && e.index >= 0 && e.index < len(e.queue) {
		prevID = e.queue[e.index].ID
	}
	uid := e.allocQueueUIDLocked()
	e.queue = []domain.Track{track}
	e.queueUIDs = []uint64{uid}
	e.unshuffledUIDs = []uint64{uid}
	e.index = 0
	e.restored = false
	e.resumePos = 0
	e.lastErr = ""
	e.buffering = e.canResolveAudio()
	gen := e.nextGenLocked()
	e.stopActiveLocked()
	runCacheCleanup := e.scheduleCacheCleanupLocked(prevID)
	e.resetUpNextLocked(autoRadio)
	e.maybeFillUpNextLocked()
	snap := e.snapshotLocked()
	cb := e.onChange
	onTrack := e.onTrackNew
	e.mu.Unlock()
	runCacheCleanup()

	if cb != nil {
		cb(snap)
	}
	if onTrack != nil {
		onTrack(track)
	}
	e.startLoad(gen, track)
}

// PlayUpNext plays a single track immediately with shuffle disabled and populates
// the queue via YouTube Music Up Next recommendations.
func (e *Engine) PlayUpNext(track domain.Track) {
	if track.ID == "" {
		return
	}
	e.PlayTracks([]domain.Track{track}, 0, false)
}

// PlayTracks replaces the queue with tracks, optionally shuffling while keeping startIdx first.
func (e *Engine) PlayTracks(tracks []domain.Track, startIdx int, shuffle bool) {
	if len(tracks) == 0 {
		return
	}
	if startIdx < 0 || startIdx >= len(tracks) {
		startIdx = 0
	}
	q := slices.Clone(tracks)
	e.mu.Lock()
	uids := make([]uint64, len(q))
	for i := range q {
		uids[i] = e.allocQueueUIDLocked()
	}
	unshuffled := slices.Clone(uids)
	idx := startIdx
	if shuffle && len(q) > 1 {
		firstTrack := q[startIdx]
		firstUID := uids[startIdx]
		restTracks := make([]domain.Track, 0, len(q)-1)
		restUIDs := make([]uint64, 0, len(q)-1)
		for i, t := range q {
			if i != startIdx {
				restTracks = append(restTracks, t)
				restUIDs = append(restUIDs, uids[i])
			}
		}
		shuffleSlice(restTracks, restUIDs, true)
		q = append([]domain.Track{firstTrack}, restTracks...)
		uids = append([]uint64{firstUID}, restUIDs...)
		idx = 0
	}

	track := q[idx]
	prevID := e.activeTrack.ID
	if prevID == "" && e.index >= 0 && e.index < len(e.queue) {
		prevID = e.queue[e.index].ID
	}
	e.queue = q
	e.queueUIDs = uids
	e.unshuffledUIDs = unshuffled
	e.index = idx
	e.restored = false
	e.resumePos = 0
	e.shuffle = shuffle
	e.lastErr = ""
	e.buffering = e.canResolveAudio()
	gen := e.nextGenLocked()
	e.stopActiveLocked()
	runCacheCleanup := e.scheduleCacheCleanupLocked(prevID)
	e.resetUpNextLocked(true)
	e.maybeFillUpNextLocked()
	snap := e.snapshotLocked()
	cb := e.onChange
	onTrack := e.onTrackNew
	onPrefs := e.onPrefs
	vol, shuf, rep := e.volume, e.shuffle, e.repeat
	e.clearPendingVolumeSaveLocked()
	e.mu.Unlock()
	runCacheCleanup()

	if cb != nil {
		cb(snap)
	}
	if onTrack != nil {
		onTrack(track)
	}
	if onPrefs != nil {
		onPrefs(vol, shuf, rep)
	}
	e.startLoad(gen, track)
}

// JumpToQueueIndex plays the track at idx in the active queue.
func (e *Engine) JumpToQueueIndex(idx int) {
	e.jumpToQueueIndexAt(idx, 0)
}

// PlayFromUpcoming plays the track at idx in the active queue. While Shuffle is on,
// clicking a later upcoming track moves it immediately after the current track so
// skipped songs stay unplayed in Playing Next instead of moving behind QueueIndex.
func (e *Engine) PlayFromUpcoming(idx int) {
	e.mu.Lock()
	if !e.closed && e.shuffle && e.index >= 0 && idx > e.index+1 && idx < len(e.queue) {
		e.ensureQueueUIDsLocked()
		target := e.index + 1
		q := slices.Clone(e.queue)
		uids := slices.Clone(e.queueUIDs)
		clickedTrack := q[idx]
		clickedUID := uids[idx]
		copy(q[target+1:idx+1], q[target:idx])
		copy(uids[target+1:idx+1], uids[target:idx])
		q[target] = clickedTrack
		uids[target] = clickedUID
		e.queue = q
		e.queueUIDs = uids
		idx = target
	}
	e.mu.Unlock()
	e.jumpToQueueIndexAt(idx, 0)
}

func (e *Engine) jumpToQueueIndexAt(idx int, pos time.Duration) {
	e.mu.Lock()
	if e.closed || idx < 0 || idx >= len(e.queue) {
		e.mu.Unlock()
		return
	}
	prevID := e.activeTrack.ID
	if prevID == "" && e.index >= 0 && e.index < len(e.queue) {
		prevID = e.queue[e.index].ID
	}
	e.index = idx
	e.restored = false
	e.resumePos = 0
	track := e.queue[idx]
	e.lastErr = ""
	e.buffering = e.canResolveAudio()
	gen := e.nextGenLocked()
	e.stopActiveLocked()
	runCacheCleanup := e.scheduleCacheCleanupLocked(prevID)
	e.loadingPos = pos
	e.maybeFillUpNextLocked()
	snap := e.snapshotLocked()
	cb := e.onChange
	onTrack := e.onTrackNew
	e.mu.Unlock()
	runCacheCleanup()

	if cb != nil {
		cb(snap)
	}
	if onTrack != nil {
		onTrack(track)
	}
	e.startLoadAt(gen, track, pos, nil, 0)
}

func (e *Engine) playRestored() {
	e.mu.Lock()
	if e.closed || !e.restored || e.index < 0 || e.index >= len(e.queue) {
		e.mu.Unlock()
		return
	}
	idx, pos := e.index, e.resumePos
	e.mu.Unlock()
	e.jumpToQueueIndexAt(idx, pos)
}

// EnqueueNext inserts track immediately after the currently playing item.
func (e *Engine) EnqueueNext(track domain.Track) {
	if track.ID == "" {
		return
	}
	e.mu.Lock()
	if len(e.queue) == 0 || e.index < 0 {
		e.mu.Unlock()
		e.PlayTrack(track, false)
		return
	}
	e.ensureQueueUIDsLocked()
	pos := e.index + 1
	uid := e.allocQueueUIDLocked()
	curUID := e.queueUIDs[e.index]
	e.queue = slices.Insert(slices.Clone(e.queue), pos, track)
	e.queueUIDs = slices.Insert(slices.Clone(e.queueUIDs), pos, uid)
	unshuf := slices.Clone(e.unshuffledUIDs)
	if uIdx := slices.Index(unshuf, curUID); uIdx >= 0 {
		unshuf = slices.Insert(unshuf, uIdx+1, uid)
	} else {
		unshuf = append(unshuf, uid)
	}
	e.unshuffledUIDs = unshuf
	stalePreload := e.syncPreloadLocked()
	runCacheCleanup := e.scheduleCacheCleanupLocked("")
	snap := e.snapshotLocked()
	cb := e.onChange
	e.mu.Unlock()
	discardPreload(stalePreload)
	runCacheCleanup()
	if cb != nil {
		cb(snap)
	}
}

// EnqueueEnd appends track to the end of the queue.
func (e *Engine) EnqueueEnd(track domain.Track) {
	if track.ID == "" {
		return
	}
	e.mu.Lock()
	if len(e.queue) == 0 || e.index < 0 {
		e.mu.Unlock()
		e.PlayTrack(track, false)
		return
	}
	e.ensureQueueUIDsLocked()
	uid := e.allocQueueUIDLocked()
	e.queue = append(slices.Clone(e.queue), track)
	e.queueUIDs = append(slices.Clone(e.queueUIDs), uid)
	e.unshuffledUIDs = append(slices.Clone(e.unshuffledUIDs), uid)
	stalePreload := e.syncPreloadLocked()
	runCacheCleanup := e.scheduleCacheCleanupLocked("")
	snap := e.snapshotLocked()
	cb := e.onChange
	e.mu.Unlock()
	discardPreload(stalePreload)
	runCacheCleanup()
	if cb != nil {
		cb(snap)
	}
}

// RemoveFromQueue removes the queued entry at idx without stopping the active track.
func (e *Engine) RemoveFromQueue(idx int) {
	e.mu.Lock()
	if idx < 0 || idx >= len(e.queue) || idx == e.index {
		e.mu.Unlock()
		return
	}
	e.ensureQueueUIDsLocked()
	removedUID := e.queueUIDs[idx]
	next := slices.Delete(slices.Clone(e.queue), idx, idx+1)
	nextUIDs := slices.Delete(slices.Clone(e.queueUIDs), idx, idx+1)
	if uIdx := slices.Index(e.unshuffledUIDs, removedUID); uIdx >= 0 {
		e.unshuffledUIDs = slices.Delete(slices.Clone(e.unshuffledUIDs), uIdx, uIdx+1)
	}
	if idx < e.index {
		e.index--
	}
	e.queue = next
	e.queueUIDs = nextUIDs
	e.maybeFillUpNextLocked()
	stalePreload := e.syncPreloadLocked()
	runCacheCleanup := e.scheduleCacheCleanupLocked("")
	snap := e.snapshotLocked()
	cb := e.onChange
	e.mu.Unlock()
	discardPreload(stalePreload)
	runCacheCleanup()
	if cb != nil {
		cb(snap)
	}
}

// MoveUpcoming moves the specified 0-based upcoming queue row indices (relative to QueueIndex+1)
// before target index to (up to len(upcoming)), preserving original unshuffled order when Shuffle is on.
func (e *Engine) MoveUpcoming(rows []int, to int) {
	e.mu.Lock()
	base := e.index + 1
	upLen := len(e.queue) - base
	if e.index < 0 || upLen < 2 || len(rows) == 0 {
		e.mu.Unlock()
		return
	}
	e.ensureQueueUIDsLocked()
	seen := make([]bool, upLen)
	validRows := make([]int, 0, len(rows))
	for _, r := range rows {
		if r >= 0 && r < upLen && !seen[r] {
			seen[r] = true
			validRows = append(validRows, r)
		}
	}
	slices.Sort(validRows)
	if len(validRows) == 0 {
		e.mu.Unlock()
		return
	}
	if to < 0 {
		to = 0
	} else if to > upLen {
		to = upLen
	}
	if len(validRows) == 1 && (to == validRows[0] || to == validRows[0]+1) {
		e.mu.Unlock()
		return
	}

	upTracks := e.queue[base:]
	upUIDs := e.queueUIDs[base:]
	movedTracks := make([]domain.Track, len(validRows))
	movedUIDs := make([]uint64, len(validRows))
	for i, r := range validRows {
		movedTracks[i] = upTracks[r]
		movedUIDs[i] = upUIDs[r]
	}
	nextUpTracks := make([]domain.Track, 0, upLen)
	nextUpUIDs := make([]uint64, 0, upLen)
	insertAt := -1
	for i := range upLen {
		if i == to {
			insertAt = len(nextUpUIDs)
		}
		if !seen[i] {
			nextUpTracks = append(nextUpTracks, upTracks[i])
			nextUpUIDs = append(nextUpUIDs, upUIDs[i])
		}
	}
	if insertAt < 0 {
		insertAt = len(nextUpUIDs)
	}
	nextUpTracks = slices.Insert(nextUpTracks, insertAt, movedTracks...)
	nextUpUIDs = slices.Insert(nextUpUIDs, insertAt, movedUIDs...)
	if slices.Equal(nextUpUIDs, upUIDs) {
		e.mu.Unlock()
		return
	}

	q := slices.Clone(e.queue)
	uids := slices.Clone(e.queueUIDs)
	copy(q[base:], nextUpTracks)
	copy(uids[base:], nextUpUIDs)
	e.queue = q
	e.queueUIDs = uids
	if !e.shuffle {
		e.unshuffledUIDs = slices.Clone(uids)
	}
	stalePreload := e.syncPreloadLocked()
	runCacheCleanup := e.scheduleCacheCleanupLocked("")
	snap := e.snapshotLocked()
	cb := e.onChange
	e.mu.Unlock()
	discardPreload(stalePreload)
	runCacheCleanup()
	if cb != nil {
		cb(snap)
	}
}

// ClearUpcoming drops all tracks after the currently playing item.
func (e *Engine) ClearUpcoming() {
	e.mu.Lock()
	if e.index < 0 || e.index+1 >= len(e.queue) {
		e.mu.Unlock()
		return
	}
	e.ensureQueueUIDsLocked()
	drop := make(map[uint64]struct{}, len(e.queueUIDs)-e.index-1)
	for _, uid := range e.queueUIDs[e.index+1:] {
		drop[uid] = struct{}{}
	}
	e.unshuffledUIDs = removeUIDs(e.unshuffledUIDs, drop)
	e.queue = slices.Clone(e.queue[:e.index+1])
	e.queueUIDs = slices.Clone(e.queueUIDs[:e.index+1])
	e.resetUpNextLocked(false)
	stalePreload := e.syncPreloadLocked()
	runCacheCleanup := e.scheduleCacheCleanupLocked("")
	snap := e.snapshotLocked()
	cb := e.onChange
	e.mu.Unlock()
	discardPreload(stalePreload)
	runCacheCleanup()
	if cb != nil {
		cb(snap)
	}
}

// TogglePlayPause toggles playback of the active track, or reloads it if stopped with error.
func (e *Engine) TogglePlayPause() {
	e.mu.Lock()
	p := e.activePlayer
	var cur *domain.Track
	if e.index >= 0 && e.index < len(e.queue) {
		t := e.queue[e.index]
		cur = &t
	}
	idx := e.index
	buf := e.buffering
	restored := e.restored
	e.mu.Unlock()

	if p == nil {
		if cur != nil && !buf && idx >= 0 {
			if restored {
				e.playRestored()
			} else {
				e.JumpToQueueIndex(idx)
			}
		}
		return
	}
	if p.Playing() {
		pos := p.Position().Seconds()
		p.Pause()
		e.mu.Lock()
		e.stalledBuffering = false
		rep := e.activeReport
		task := rep.onPauseTask(pos)
		e.mu.Unlock()
		rep.run(task)
	} else {
		pos := p.Position().Seconds()
		p.Play()
		e.mu.Lock()
		e.stalledBuffering = false
		e.activeReport.onResume(pos)
		e.mu.Unlock()
		e.wakeTickLoop()
	}
	mygo.NowPlaying.Sync()
	e.emit()
}

// Play resumes the active player if loaded, or starts a restored paused queue.
func (e *Engine) Play() {
	e.mu.Lock()
	p := e.activePlayer
	restored := e.restored
	e.mu.Unlock()
	if p == nil {
		if restored {
			e.playRestored()
		}
		return
	}
	if !p.Playing() {
		pos := p.Position().Seconds()
		p.Play()
		e.mu.Lock()
		e.stalledBuffering = false
		e.activeReport.onResume(pos)
		restoreNP := e.npClear
		e.npClear = false
		gen := e.loadGen
		track := e.activeTrack
		e.mu.Unlock()
		e.wakeTickLoop()
		if restoreNP && track.ID != "" {
			go e.updateNowPlaying(context.Background(), gen, track, p.Duration())
		}
		mygo.NowPlaying.Sync()
		e.emit()
	}
}

// Pause pauses the active player if playing.
func (e *Engine) Pause() {
	e.mu.Lock()
	p := e.activePlayer
	e.mu.Unlock()
	if p != nil && p.Playing() {
		pos := p.Position().Seconds()
		p.Pause()
		e.mu.Lock()
		e.stalledBuffering = false
		rep := e.activeReport
		task := rep.onPauseTask(pos)
		e.mu.Unlock()
		e.wakeTickLoop()
		rep.run(task)
		mygo.NowPlaying.Sync()
		e.emit()
	}
}

// Seek moves the active player to d, or updates the saved position of a restored queue.
func (e *Engine) Seek(d time.Duration) {
	if d < 0 {
		d = 0
	}
	e.mu.Lock()
	p := e.activePlayer
	if p == nil {
		if e.restored && e.index >= 0 && e.index < len(e.queue) {
			if dur := e.queue[e.index].DurationSec; dur > 0 {
				if maxPos := time.Duration(dur) * time.Second; d > maxPos {
					d = maxPos
				}
			}
			e.resumePos = d
			snap := e.snapshotLocked()
			cb := e.onChange
			e.mu.Unlock()
			if cb != nil {
				cb(snap)
			}
			return
		}
		e.mu.Unlock()
		return
	}
	e.mu.Unlock()
	oldPos := p.Position().Seconds()
	if dur := p.Duration(); dur > 0 && d > dur {
		d = dur
	}
	p.Seek(d)
	e.mu.Lock()
	e.stalledBuffering = false
	rep := e.activeReport
	task := rep.onSeekTask(oldPos, d.Seconds())
	e.mu.Unlock()
	rep.run(task)
	mygo.NowPlaying.Sync()
	e.emit()
}

// Next advances to the next track according to shuffle/repeat rules.
func (e *Engine) Next() {
	idx, ok := e.pickNextIndex(false)
	if !ok {
		return
	}
	e.JumpToQueueIndex(idx)
}

// Prev restarts the current track if past 3 seconds, otherwise steps backward.
func (e *Engine) Prev() {
	e.mu.Lock()
	p := e.activePlayer
	curIdx := e.index
	n := len(e.queue)
	rep := e.repeat
	e.mu.Unlock()

	if n == 0 || curIdx < 0 {
		return
	}
	if p != nil && p.Position() > 3*time.Second {
		oldPos := p.Position().Seconds()
		p.Seek(0)
		e.mu.Lock()
		rep := e.activeReport
		task := rep.onSeekTask(oldPos, 0)
		e.mu.Unlock()
		rep.run(task)
		mygo.NowPlaying.Sync()
		e.emit()
		return
	}
	prev := curIdx - 1
	if prev < 0 {
		if rep == domain.RepeatAll {
			prev = n - 1
		} else {
			prev = 0
		}
	}
	e.JumpToQueueIndex(prev)
}

// SetVolume updates output gain in [0, 1] immediately and debounces persistence.
func (e *Engine) SetVolume(v float64) {
	if v < 0 {
		v = 0
	} else if v > 1 {
		v = 1
	}
	e.mu.Lock()
	e.volume = v
	e.muted = v == 0
	if e.activePlayer != nil {
		e.activePlayer.SetVolume(v)
	}
	snap := e.snapshotLocked()
	cb := e.onChange
	if e.onPrefs != nil && !e.closed {
		e.volSavePending = true
		if e.volSaveTimer != nil {
			e.volSaveTimer.Reset(350 * time.Millisecond)
		} else {
			e.volSaveTimer = time.AfterFunc(350*time.Millisecond, e.flushVolumePrefs)
		}
	}
	e.mu.Unlock()

	if cb != nil {
		cb(snap)
	}
}

func (e *Engine) clearPendingVolumeSaveLocked() {
	e.volSavePending = false
	if e.volSaveTimer != nil {
		e.volSaveTimer.Stop()
		e.volSaveTimer = nil
	}
}

func (e *Engine) flushVolumePrefs() {
	e.mu.Lock()
	if !e.volSavePending || e.onPrefs == nil {
		e.clearPendingVolumeSaveLocked()
		e.mu.Unlock()
		return
	}
	vol, shuf, rep := e.volume, e.shuffle, e.repeat
	onPrefs := e.onPrefs
	e.clearPendingVolumeSaveLocked()
	e.mu.Unlock()
	onPrefs(vol, shuf, rep)
}

// ToggleMute toggles audio muting without losing the stored volume level.
func (e *Engine) ToggleMute() {
	e.mu.Lock()
	e.muted = !e.muted
	eff := e.volume
	if e.muted {
		eff = 0
	}
	if e.activePlayer != nil {
		e.activePlayer.SetVolume(eff)
	}
	snap := e.snapshotLocked()
	cb := e.onChange
	e.mu.Unlock()
	if cb != nil {
		cb(snap)
	}
}

// ToggleShuffle flips shuffle mode and reorders only upcoming tracks without dropping unplayed items.
func (e *Engine) ToggleShuffle() {
	e.mu.Lock()
	e.ensureQueueUIDsLocked()
	e.shuffle = !e.shuffle
	if e.index >= 0 && e.index+1 < len(e.queue) {
		q := slices.Clone(e.queue)
		uids := slices.Clone(e.queueUIDs)
		if e.shuffle {
			shuffleSlice(q[e.index+1:], uids[e.index+1:], true)
		} else {
			rank := make(map[uint64]int, len(e.unshuffledUIDs))
			for i, uid := range e.unshuffledUIDs {
				rank[uid] = i
			}
			type entry struct {
				track domain.Track
				uid   uint64
				rank  int
			}
			rem := make([]entry, len(q)-e.index-1)
			fallback := len(e.unshuffledUIDs)
			for i := range rem {
				uid := uids[e.index+1+i]
				r, ok := rank[uid]
				if !ok {
					r = fallback
				}
				rem[i] = entry{
					track: q[e.index+1+i],
					uid:   uid,
					rank:  r,
				}
			}
			slices.SortStableFunc(rem, func(a, b entry) int {
				if a.rank < b.rank {
					return -1
				}
				if a.rank > b.rank {
					return 1
				}
				return 0
			})
			for i, it := range rem {
				q[e.index+1+i] = it.track
				uids[e.index+1+i] = it.uid
			}
		}
		e.queue = q
		e.queueUIDs = uids
	}
	if e.shuffle {
		e.cancelUpNextFetchLocked()
	} else {
		e.maybeFillUpNextLocked()
	}
	stalePreload := e.syncPreloadLocked()
	runCacheCleanup := e.scheduleCacheCleanupLocked("")
	snap := e.snapshotLocked()
	cb := e.onChange
	onPrefs := e.onPrefs
	vol, shuf, rep := e.volume, e.shuffle, e.repeat
	e.clearPendingVolumeSaveLocked()
	e.mu.Unlock()
	discardPreload(stalePreload)
	runCacheCleanup()

	if cb != nil {
		cb(snap)
	}
	if onPrefs != nil {
		onPrefs(vol, shuf, rep)
	}
}

// CycleRepeat cycles RepeatOff -> RepeatAll -> RepeatOne -> RepeatOff.
func (e *Engine) CycleRepeat() {
	e.mu.Lock()
	switch e.repeat {
	case domain.RepeatOff:
		e.repeat = domain.RepeatAll
	case domain.RepeatAll:
		e.repeat = domain.RepeatOne
	default:
		e.repeat = domain.RepeatOff
	}
	if e.repeat != domain.RepeatOff {
		e.cancelUpNextFetchLocked()
	} else {
		e.maybeFillUpNextLocked()
	}
	stalePreload := e.syncPreloadLocked()
	runCacheCleanup := e.scheduleCacheCleanupLocked("")
	snap := e.snapshotLocked()
	cb := e.onChange
	onPrefs := e.onPrefs
	vol, shuf, rep := e.volume, e.shuffle, e.repeat
	e.clearPendingVolumeSaveLocked()
	e.mu.Unlock()
	discardPreload(stalePreload)
	runCacheCleanup()

	if cb != nil {
		cb(snap)
	}
	if onPrefs != nil {
		onPrefs(vol, shuf, rep)
	}
}

// StopForAppClose pauses playback, cancels any in-flight track load, and clears
// system media controls/notifications when the Android app task is swiped away.
// Unlike Close, the engine stays usable if the cached process is reopened.
func (e *Engine) StopForAppClose() {
	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return
	}
	e.loadGen++
	cancel := e.activeCancel
	e.activeCancel = nil
	e.buffering = false
	e.stalledBuffering = false
	e.npClear = true
	p := e.activePlayer
	rep := e.activeReport
	e.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if p != nil && p.Playing() {
		pos := p.Position().Seconds()
		p.Pause()
		e.mu.Lock()
		task := rep.onPauseTask(pos)
		e.mu.Unlock()
		rep.run(task)
	}
	mygo.NowPlaying.Clear()
	e.emit()
}

// Close stops audio playback, releases system hooks, and halts the ticker goroutine.
func (e *Engine) Close() {
	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return
	}
	e.closed = true
	e.loadGen++
	closingRep := e.stopActiveLocked()
	stalePreload := e.clearPreloadLocked()
	if e.cacheCleanupTimer != nil {
		e.cacheCleanupTimer.Stop()
		e.cacheCleanupTimer = nil
	}
	if e.dspFlushTimer != nil {
		e.dspFlushTimer.Stop()
		e.dspFlushTimer = nil
	}
	e.cacheGraceUntil = nil
	e.resetUpNextLocked(false)
	offCmd, offBg := e.offCmd, e.offBg
	e.offCmd, e.offBg = nil, nil
	androidOut := e.androidOut
	e.androidOut = nil
	var flushPrefs func(float64, bool, domain.RepeatMode)
	var flushVol float64
	var flushShuf bool
	var flushRep domain.RepeatMode
	if e.volSavePending && e.onPrefs != nil {
		flushPrefs = e.onPrefs
		flushVol, flushShuf, flushRep = e.volume, e.shuffle, e.repeat
	}
	e.clearPendingVolumeSaveLocked()
	close(e.stopTick)
	e.mu.Unlock()

	discardPreload(stalePreload)
	closingRep.drain(1500 * time.Millisecond)
	if flushPrefs != nil {
		flushPrefs(flushVol, flushShuf, flushRep)
	}
	if offCmd != nil {
		offCmd()
	}
	if offBg != nil {
		offBg()
	}
	androidOut.Close()
	mygo.NowPlaying.Clear()
}

// InitAndroidAudio lazily initializes the native Android audio output manager.
// Safe to call multiple times and from concurrent goroutines.
func (e *Engine) InitAndroidAudio() {
	if e == nil {
		return
	}
	e.mu.Lock()
	if e.closed || e.androidOut != nil {
		e.mu.Unlock()
		return
	}
	e.mu.Unlock()
	e.androidInitOnce.Do(func() {
		e.mu.Lock()
		if e.closed || e.androidOut != nil {
			e.mu.Unlock()
			return
		}
		e.mu.Unlock()
		out := newAndroidOutputManager(e.emit, e.StopForAppClose)
		if out == nil {
			return
		}
		e.mu.Lock()
		if e.closed || e.androidOut != nil {
			e.mu.Unlock()
			out.Close()
			return
		}
		e.androidOut = out
		prefs := e.androidPrefs
		e.mu.Unlock()
		out.SetPreferences(prefs)
		e.emit()
	})
}

// AudioOutputAvailable reports whether the native Android audio backend is active.
func (e *Engine) AudioOutputAvailable() bool {
	e.mu.Lock()
	avail := e.androidOut != nil
	e.mu.Unlock()
	return avail
}

// SetAudioOutputPrefs updates native Android audio routing, bit-perfect, and precision settings.
func (e *Engine) SetAudioOutputPrefs(prefs domain.AudioOutputPrefs) {
	norm := prefs.Normalized()
	e.mu.Lock()
	e.androidPrefs = norm
	out := e.androidOut
	e.mu.Unlock()
	if out == nil {
		return
	}
	out.SetPreferences(norm)
	e.emit()
}

func (e *Engine) openPlaybackPlayer(r io.ReadSeeker, isLossless bool) (playbackPlayer, streamProbe, error) {
	d, probe, err := openAudioDecoderWithProbeAndDSP(r, e.dsp)
	if err != nil {
		return nil, probe, err
	}
	e.InitAndroidAudio()
	e.mu.Lock()
	out := e.androidOut
	e.mu.Unlock()
	if out != nil {
		ap, aerr := out.OpenPlayer(d, probe, isLossless, e.dsp)
		if aerr == nil {
			return ap, probe, nil
		}
		// Fall back seamlessly to MyGo's built-in audio output if native stream opening fails.
	}
	return wrapMyGoPlayer(audio.NewPlayer(d)), probe, nil
}

func (e *Engine) pickNextIndex(fromEnd bool) (int, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	n := len(e.queue)
	if n == 0 || e.index < 0 {
		return 0, false
	}
	if fromEnd && e.repeat == domain.RepeatOne {
		return e.index, true
	}
	if e.index+1 < n {
		return e.index + 1, true
	}
	if e.repeat == domain.RepeatAll {
		if e.shuffle && n > 1 {
			lastID := e.queue[e.index].ID
			e.ensureQueueUIDsLocked()
			q := slices.Clone(e.queue)
			uids := slices.Clone(e.queueUIDs)
			shuffleSlice(q, uids, false)
			if q[0].ID == lastID {
				var candidates []int
				for j := 1; j < n; j++ {
					if q[j].ID != lastID {
						candidates = append(candidates, j)
					}
				}
				var swapIdx int
				if len(candidates) > 0 {
					swapIdx = candidates[rand.IntN(len(candidates))]
				} else {
					swapIdx = 1 + rand.IntN(n-1)
				}
				q[0], q[swapIdx] = q[swapIdx], q[0]
				uids[0], uids[swapIdx] = uids[swapIdx], uids[0]
			}
			e.queue = q
			e.queueUIDs = uids
		}
		return 0, true
	}
	return 0, false
}

func (e *Engine) allocQueueUIDLocked() uint64 {
	e.nextQueueUID++
	return e.nextQueueUID
}

func (e *Engine) ensureQueueUIDsLocked() {
	if len(e.queueUIDs) == len(e.queue) {
		return
	}
	uids := make([]uint64, len(e.queue))
	for i := range e.queue {
		uids[i] = e.allocQueueUIDLocked()
	}
	e.queueUIDs = uids
	e.unshuffledUIDs = slices.Clone(uids)
}

func (e *Engine) unshuffledOrderLocked() []int {
	n := len(e.queue)
	if !e.shuffle || n == 0 {
		return nil
	}
	e.ensureQueueUIDsLocked()
	posByUID := make(map[uint64]int, n)
	for i, uid := range e.queueUIDs {
		posByUID[uid] = i
	}
	order := make([]int, 0, n)
	seen := make([]bool, n)
	for _, uid := range e.unshuffledUIDs {
		if pos, ok := posByUID[uid]; ok && !seen[pos] {
			seen[pos] = true
			order = append(order, pos)
		}
	}
	for i := range n {
		if !seen[i] {
			order = append(order, i)
		}
	}
	return order
}

func shuffleSlice(tracks []domain.Track, uids []uint64, avoidIdentity bool) {
	n := len(tracks)
	if n < 2 {
		return
	}
	var orig []uint64
	if avoidIdentity {
		orig = slices.Clone(uids)
	}
	rand.Shuffle(n, func(i, j int) {
		tracks[i], tracks[j] = tracks[j], tracks[i]
		uids[i], uids[j] = uids[j], uids[i]
	})
	if avoidIdentity && slices.Equal(uids, orig) {
		j := 1 + rand.IntN(n-1)
		tracks[0], tracks[j] = tracks[j], tracks[0]
		uids[0], uids[j] = uids[j], uids[0]
	}
}

func removeUIDs(list []uint64, drop map[uint64]struct{}) []uint64 {
	if len(drop) == 0 {
		return list
	}
	out := make([]uint64, 0, len(list))
	for _, uid := range list {
		if _, remove := drop[uid]; !remove {
			out = append(out, uid)
		}
	}
	return out
}

func (e *Engine) nextGenLocked() uint64 {
	e.loadGen++
	return e.loadGen
}

func (e *Engine) stopActiveLocked() *playbackSession {
	if e.dspFlushTimer != nil {
		e.dspFlushTimer.Stop()
		e.dspFlushTimer = nil
	}
	var finalizedRep *playbackSession
	if e.activeReport != nil {
		pos := 0.0
		if e.activePlayer != nil {
			pos = e.activePlayer.Position().Seconds()
		}
		rep := e.activeReport
		e.activeReport = nil
		finalizedRep = rep
		if task := rep.finalizeTask(pos); task != nil {
			rep.run(task)
		}
	}
	if e.offPlayerEnd != nil {
		e.offPlayerEnd()
		e.offPlayerEnd = nil
	}
	if e.releaseNowPl != nil {
		e.releaseNowPl()
		e.releaseNowPl = nil
	}
	if e.activeCancel != nil {
		e.activeCancel()
		e.activeCancel = nil
	}
	if sc, ok := e.activeStream.(streamCanceler); ok {
		sc.Cancel()
	}
	if e.activePlayer != nil {
		if ap, ok := e.activePlayer.(*androidPlayer); ok {
			e.androidOut.ClearActive(ap)
		}
		e.activePlayer.Close()
		e.activePlayer = nil
	}
	if e.activeSpecYT != nil {
		e.activeSpecYT.stop()
		e.activeSpecYT = nil
	}
	if e.activeStream != nil {
		_ = e.activeStream.Close()
		e.activeStream = nil
	}
	e.activeStreamErr = nil
	e.activeStreamMeta = nil
	e.activeTrack = domain.Track{}
	e.activeProfile = ""
	e.activeClient = ""
	e.activeQuality = domain.AudioQuality{}
	e.activeFromCache = false
	e.activeExcluded = nil
	e.recoveryAttempt = 0
	e.losslessAttempt = 0
	e.losslessFailed = ""
	e.playbackStartedAt = time.Time{}
	e.loadingPos = 0
	e.stalledBuffering = false
	return finalizedRep
}

func (e *Engine) startLoad(gen uint64, track domain.Track) {
	e.startLoadAt(gen, track, 0, nil, 0)
}

func (e *Engine) startLoadAt(gen uint64, track domain.Track, resumePos time.Duration, excluded map[string]bool, attempt int) {
	e.startLoadAtWithLossless(gen, track, resumePos, excluded, attempt, 0, "")
}

func (e *Engine) startLoadAtWithLossless(
	gen uint64,
	track domain.Track,
	resumePos time.Duration,
	excluded map[string]bool,
	attempt int,
	losslessAttempt int,
	failedSource string,
) {
	e.startLoadAtWithLosslessAndSpec(gen, track, resumePos, excluded, attempt, losslessAttempt, failedSource, nil, false)
}

type speculativeYT struct {
	ctx       context.Context
	cancel    context.CancelFunc
	trigOnce  sync.Once
	triggerCh chan struct{}
	done      chan struct{}
	stream    *extraction.ExtractedStream
	err       error
}

func (s *speculativeYT) trigger() {
	if s == nil {
		return
	}
	s.trigOnce.Do(func() { close(s.triggerCh) })
}

func (s *speculativeYT) stop() {
	if s == nil {
		return
	}
	s.cancel()
}

func (s *speculativeYT) wait(ctx context.Context) (*extraction.ExtractedStream, error) {
	s.trigger()
	select {
	case <-s.done:
		return s.stream, s.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (e *Engine) startSpeculativeYTLocked(trackID string, excluded map[string]bool) *speculativeYT {
	ytExcluded := maps.Clone(excluded)
	if ytExcluded == nil {
		ytExcluded = make(map[string]bool, 1)
	}
	ytExcluded[lossless.ProfileID] = true
	delay := e.ytFallbackDelay

	ctx, cancel := context.WithCancel(context.Background())
	spec := &speculativeYT{
		ctx:       ctx,
		cancel:    cancel,
		triggerCh: make(chan struct{}),
		done:      make(chan struct{}),
	}
	go func() {
		defer close(spec.done)
		if delay > 0 {
			timer := time.NewTimer(delay)
			select {
			case <-timer.C:
			case <-spec.triggerCh:
				timer.Stop()
			case <-ctx.Done():
				timer.Stop()
				spec.err = ctx.Err()
				return
			}
		}
		if ctx.Err() != nil {
			spec.err = ctx.Err()
			return
		}
		spec.stream, spec.err = e.resolveYouTubeOnly(ctx, trackID, ytExcluded)
	}()
	return spec
}

type preloadedTrack struct {
	trackID   string
	cancel    context.CancelFunc
	done      chan struct{}
	mu        sync.Mutex
	closed    bool
	stream    *extraction.ExtractedStream
	reader    io.ReadSeeker
	closer    io.Closer
	errFn     func() error
	metaFn    func() streamResponseMeta
	createdAt time.Time
	err       error
}

func (p *preloadedTrack) discard() {
	if p == nil {
		return
	}
	p.cancel()
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return
	}
	p.closed = true
	c := p.closer
	p.closer = nil
	p.reader = nil
	p.mu.Unlock()
	if c != nil {
		_ = c.Close()
	}
}

func discardPreload(p *preloadedTrack) {
	if p != nil {
		p.discard()
	}
}

func (e *Engine) clearPreloadLocked() *preloadedTrack {
	if e.preloadTimer != nil {
		e.preloadTimer.Stop()
		e.preloadTimer = nil
	}
	p := e.preload
	e.preload = nil
	return p
}

func (e *Engine) peekNextTrackLocked() (domain.Track, bool) {
	if e.repeat == domain.RepeatOne || len(e.queue) == 0 || e.index < 0 {
		return domain.Track{}, false
	}
	if e.index+1 < len(e.queue) {
		return e.queue[e.index+1], true
	}
	if e.repeat == domain.RepeatAll && !e.shuffle && len(e.queue) > 1 {
		return e.queue[0], true
	}
	return domain.Track{}, false
}

func (e *Engine) takePreloadLocked(trackID string) (hit, stale *preloadedTrack) {
	if e.preloadTimer != nil {
		e.preloadTimer.Stop()
		e.preloadTimer = nil
	}
	if e.preload == nil {
		return nil, nil
	}
	p := e.preload
	e.preload = nil
	if p.trackID == trackID {
		return p, nil
	}
	return nil, p
}

func (e *Engine) schedulePreloadLocked(gen uint64) *preloadedTrack {
	if e.preloadTimer != nil {
		e.preloadTimer.Stop()
		e.preloadTimer = nil
	}
	nextTrack, ok := e.peekNextTrackLocked()
	if !ok || !e.canResolveAudio() || e.closed || strings.TrimSpace(nextTrack.ID) == "" {
		return e.clearPreloadLocked()
	}
	if e.preload != nil && e.preload.trackID == nextTrack.ID {
		return nil
	}
	stale := e.clearPreloadLocked()
	if e.hasDiskCacheForTrackLocked(nextTrack) {
		return stale
	}
	e.schedulePreloadTimerLocked(gen, nextTrack)
	return stale
}

func (e *Engine) syncPreloadLocked() *preloadedTrack {
	if e.closed {
		return e.clearPreloadLocked()
	}
	if e.activePlayer == nil {
		return nil
	}
	return e.schedulePreloadLocked(e.loadGen)
}

func (e *Engine) schedulePreloadTimerLocked(gen uint64, nextTrack domain.Track) {
	delay := e.preloadDelay
	if delay <= 0 {
		go e.beginPreload(gen, nextTrack)
		return
	}
	e.preloadTimer = time.AfterFunc(delay, func() {
		e.beginPreload(gen, nextTrack)
	})
}

func (e *Engine) beginPreload(gen uint64, track domain.Track) {
	e.mu.Lock()
	if e.closed || gen != e.loadGen || !e.canResolveAudio() {
		e.mu.Unlock()
		return
	}
	nextTrack, ok := e.peekNextTrackLocked()
	if !ok || nextTrack.ID != track.ID {
		e.mu.Unlock()
		return
	}
	if e.preload != nil && e.preload.trackID == track.ID {
		e.mu.Unlock()
		return
	}
	if e.hasDiskCacheForTrackLocked(track) {
		e.mu.Unlock()
		return
	}
	if e.preloadDelay > 0 {
		deferPreload := e.buffering || e.stalledBuffering
		if !deferPreload && !e.playbackStartedAt.IsZero() && time.Since(e.playbackStartedAt) < 10*time.Second {
			if checker, ok := e.activeStream.(streamBufferChecker); ok && !checker.IsFullyBuffered() {
				deferPreload = true
			}
		}
		if deferPreload {
			if e.preloadTimer != nil {
				e.preloadTimer.Stop()
			}
			e.preloadTimer = time.AfterFunc(1*time.Second, func() {
				e.beginPreload(gen, track)
			})
			e.mu.Unlock()
			return
		}
	}
	stale := e.preload
	saveCache := e.losslessCache
	saveYTCache := e.ytCache
	ctx, cancel := context.WithCancel(context.Background())
	pre := &preloadedTrack{
		trackID: track.ID,
		cancel:  cancel,
		done:    make(chan struct{}),
	}
	e.preload = pre
	e.mu.Unlock()
	discardPreload(stale)

	defer close(pre.done)
	stream, startupHead, err := e.resolveAudioForPlayback(ctx, track, map[string]bool{}, 0, "", nil)
	if err != nil {
		startupHead.Close()
		pre.mu.Lock()
		pre.err = err
		pre.mu.Unlock()
		return
	}
	reader, closer, errFn, metaFn, err := e.openStreamReaderWithHead(ctx, stream, false, startupHead)
	if err != nil {
		pre.mu.Lock()
		pre.err = err
		pre.mu.Unlock()
		return
	}
	e.attachAudioCacheSaver(closer, stream, track.ID, true, saveCache, saveYTCache)
	pre.mu.Lock()
	if pre.closed || ctx.Err() != nil {
		pre.err = context.Canceled
		pre.mu.Unlock()
		_ = closer.Close()
		return
	}
	pre.stream = stream
	pre.reader = reader
	pre.closer = closer
	pre.errFn = errFn
	pre.metaFn = metaFn
	pre.createdAt = time.Now()
	pre.mu.Unlock()
}

func (e *Engine) openStreamReaderWithHead(
	ctx context.Context,
	stream *extraction.ExtractedStream,
	useStartupTimeouts bool,
	startupHead *ytmusic.StartupChunk,
) (io.ReadSeeker, io.Closer, func() error, func() streamResponseMeta, error) {
	if stream.SabrBootstrap != nil {
		startupHead.Close()
		sabrSrc := sabr.NewAudioStream(e.streamHTTPClient(), *stream.SabrBootstrap).Reader(ctx)
		var expected int64
		if stream.ContentLengthBytes != nil && *stream.ContentLengthBytes > 0 {
			expected = *stream.ContentLengthBytes
		}
		sb := NewStreamBuffer(ctx, sabrSrc, expected)
		return sb, sb, sb.Err, nil, nil
	}
	opts := rangeReaderOptions{
		allowURL:      ytmusic.IsAllowedMediaURL,
		allowRedirect: ytmusic.IsAllowedMediaURL,
		bufferWhole:   true,
		startupChunk:  startupHead,
	}
	if stream.ProfileID == lossless.ProfileID {
		opts.allowURL = lossless.IsAllowedMediaURL
		opts.allowRedirect = lossless.IsAllowedRedirectURL
		if useStartupTimeouts {
			opts.startupHeaderTO = losslessStartupHeaderTO
			opts.startupStallTO = losslessStartupStallTO
		}
	} else {
		videoID := stream.VideoID
		profileID := stream.ProfileID
		opts.expectedItag = stream.Itag
		var refreshMu sync.Mutex
		curProfile := profileID
		localExcluded := map[string]bool{}
		opts.onTerminalErr = func(err error) {
			refreshMu.Lock()
			p := curProfile
			refreshMu.Unlock()
			e.reportStreamFailure(videoID, p, err)
		}
		if e.yt != nil {
			opts.onTransportStall = e.yt.CloseIdleConnections
		}
		if videoID != "" {
			opts.refreshStream = func(rCtx context.Context, cause error) (*extraction.ExtractedStream, error) {
				refreshMu.Lock()
				prevProfile := curProfile
				if prevProfile != "" {
					e.reportStreamFailure(videoID, prevProfile, cause)
					localExcluded[prevProfile] = true
				}
				excludedCopy := maps.Clone(localExcluded)
				refreshMu.Unlock()

				resCtx, cancel := context.WithTimeout(rCtx, 12*time.Second)
				defer cancel()
				next, err := e.resolveYouTubeOnly(resCtx, videoID, excludedCopy)
				if err != nil {
					return nil, err
				}
				if next == nil || strings.TrimSpace(next.AudioURL) == "" {
					return nil, errors.New("player: empty refreshed stream")
				}
				refreshMu.Lock()
				curProfile = next.ProfileID
				refreshMu.Unlock()
				e.mu.Lock()
				if !e.closed && e.activeTrack.ID == videoID && e.activeProfile == prevProfile {
					e.activeProfile = next.ProfileID
					e.activeClient = next.ClientName
				}
				e.mu.Unlock()
				return next, nil
			}
		}
	}
	rr, err := newRangeReaderWithOptions(ctx, e.streamHTTPClient(), stream, opts)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	return rr, rr, rr.Err, rr.ResponseMeta, nil
}

func (e *Engine) cacheKeepSetLocked(now time.Time) (map[string]struct{}, time.Time) {
	keep := make(map[string]struct{}, 4)
	if e.index >= 0 && e.index < len(e.queue) {
		if id := strings.TrimSpace(e.queue[e.index].ID); id != "" {
			keep[id] = struct{}{}
		}
	}
	if nextTrack, ok := e.peekNextTrackLocked(); ok {
		if id := strings.TrimSpace(nextTrack.ID); id != "" {
			keep[id] = struct{}{}
		}
	}
	var nextExpiry time.Time
	for id, deadline := range e.cacheGraceUntil {
		if !deadline.After(now) {
			delete(e.cacheGraceUntil, id)
			continue
		}
		keep[id] = struct{}{}
		if nextExpiry.IsZero() || deadline.Before(nextExpiry) {
			nextExpiry = deadline
		}
	}
	return keep, nextExpiry
}

func cachedYTStreamMetaFrom(stream *extraction.ExtractedStream) cachedYTStreamMeta {
	if stream == nil {
		return cachedYTStreamMeta{}
	}
	var bitrate, sampleRate int
	if stream.Bitrate != nil && *stream.Bitrate > 0 {
		bitrate = *stream.Bitrate
	}
	if stream.SampleRate != nil && *stream.SampleRate > 0 {
		sampleRate = *stream.SampleRate
	}
	return cachedYTStreamMeta{
		ClientName: stream.ClientName,
		ProfileID:  stream.ProfileID,
		MimeType:   stream.MimeType,
		Codecs:     stream.Codecs,
		Itag:       stream.Itag,
		Bitrate:    bitrate,
		SampleRate: sampleRate,
	}
}

func (e *Engine) rememberYTCacheMeta(trackID string, meta cachedYTStreamMeta) {
	trackID = strings.TrimSpace(trackID)
	if trackID == "" {
		return
	}
	e.mu.Lock()
	if e.ytCacheMeta == nil {
		e.ytCacheMeta = make(map[string]cachedYTStreamMeta)
	}
	e.ytCacheMeta[trackID] = meta
	e.mu.Unlock()
}

func (e *Engine) deleteYTCacheMeta(trackID string) {
	trackID = strings.TrimSpace(trackID)
	if trackID == "" {
		return
	}
	e.mu.Lock()
	delete(e.ytCacheMeta, trackID)
	e.mu.Unlock()
}

func (e *Engine) pruneYTCacheMetaLocked(keep map[string]struct{}) {
	for id := range e.ytCacheMeta {
		if _, ok := keep[id]; !ok {
			delete(e.ytCacheMeta, id)
		}
	}
}

func (e *Engine) buildCachedYTStream(trackID string) *extraction.ExtractedStream {
	e.mu.Lock()
	meta := e.ytCacheMeta[strings.TrimSpace(trackID)]
	e.mu.Unlock()
	clientName := meta.ClientName
	if clientName == "" {
		clientName = "YouTube Music"
	}
	mimeType := meta.MimeType
	if mimeType == "" {
		mimeType = "audio/mp4"
	}
	codecs := meta.Codecs
	if codecs == "" {
		codecs = "mp4a.40.2"
	}
	s := &extraction.ExtractedStream{
		VideoID:    trackID,
		ClientName: clientName,
		ProfileID:  meta.ProfileID,
		MimeType:   mimeType,
		Codecs:     codecs,
		Itag:       meta.Itag,
	}
	if meta.Bitrate > 0 {
		br := meta.Bitrate
		s.Bitrate = &br
	}
	if meta.SampleRate > 0 {
		sr := meta.SampleRate
		s.SampleRate = &sr
	}
	return s
}

func (e *Engine) hasDiskCacheForTrackLocked(track domain.Track) bool {
	if e.shouldUseLosslessForTrackLocked(track) {
		return e.canUseLosslessCacheLocked(track) && e.losslessCache.Has(track.ID)
	}
	return e.ytCache != nil && e.ytCache.Has(track.ID)
}

func (e *Engine) canUseYouTubeCacheLocked(track domain.Track, excluded map[string]bool) bool {
	return e.ytCache != nil && (!e.canResolveLosslessLocked(track) || excluded[lossless.ProfileID])
}

func (e *Engine) attachAudioCacheSaver(
	closer io.Closer,
	stream *extraction.ExtractedStream,
	trackID string,
	isLossless bool,
	losslessCache, ytCache *LosslessAudioCache,
) {
	if closer == nil || stream == nil || trackID == "" {
		return
	}
	saver, ok := closer.(streamCacheSaver)
	if !ok {
		return
	}
	if stream.ProfileID == lossless.ProfileID {
		if !isLossless || losslessCache == nil {
			return
		}
		lc := losslessCache
		tid := trackID
		saver.EnableSaveOnComplete(func(r io.Reader, size int64) {
			if !e.isTrackAllowedInAudioCache(tid) {
				return
			}
			_ = lc.PutFromReader(tid, r, size)
			e.pruneAudioCaches(false)
		})
		return
	}
	if ytCache == nil {
		return
	}
	yc := ytCache
	tid := trackID
	meta := cachedYTStreamMetaFrom(stream)
	saver.EnableSaveOnComplete(func(r io.Reader, size int64) {
		if !e.isTrackAllowedInAudioCache(tid) {
			return
		}
		if err := yc.PutFromReader(tid, r, size); err == nil {
			e.rememberYTCacheMeta(tid, meta)
		}
		e.pruneAudioCaches(false)
	})
}

func (e *Engine) isTrackAllowedInAudioCache(trackID string) bool {
	trackID = strings.TrimSpace(trackID)
	if trackID == "" {
		return false
	}
	e.mu.Lock()
	keep, _ := e.cacheKeepSetLocked(time.Now())
	e.mu.Unlock()
	_, ok := keep[trackID]
	return ok
}

func (e *Engine) armCacheCleanupTimerLocked(now, nextExpiry time.Time) {
	if e.cacheCleanupTimer != nil {
		e.cacheCleanupTimer.Stop()
		e.cacheCleanupTimer = nil
	}
	if nextExpiry.IsZero() || e.closed {
		return
	}
	delay := nextExpiry.Sub(now)
	if delay < time.Millisecond {
		delay = time.Millisecond
	}
	e.cacheCleanupTimer = time.AfterFunc(delay, func() { e.pruneAudioCaches(false) })
}

func (e *Engine) scheduleCacheCleanupLocked(prevTrackID string) func() {
	now := time.Now()
	prevTrackID = strings.TrimSpace(prevTrackID)
	if prevTrackID != "" && e.cacheRetainDelay > 0 {
		curID := ""
		if e.index >= 0 && e.index < len(e.queue) {
			curID = strings.TrimSpace(e.queue[e.index].ID)
		}
		if prevTrackID != curID {
			if e.cacheGraceUntil == nil {
				e.cacheGraceUntil = make(map[string]time.Time)
			}
			e.cacheGraceUntil[prevTrackID] = now.Add(e.cacheRetainDelay)
		}
	}
	lc := e.losslessCache
	yc := e.ytCache
	keep, nextExpiry := e.cacheKeepSetLocked(now)
	e.pruneYTCacheMetaLocked(keep)
	e.armCacheCleanupTimerLocked(now, nextExpiry)
	return func() {
		if lc != nil {
			lc.RetainOnly(keep)
		}
		if yc != nil {
			yc.RetainOnly(keep)
		}
	}
}

func (e *Engine) canUseLosslessCacheLocked(track domain.Track) bool {
	if e.losslessCache == nil || !e.shouldUseLosslessForTrackLocked(track) {
		return false
	}
	if ec, ok := e.lossless.(losslessEnabledChecker); ok {
		return ec.Enabled()
	}
	return e.lossless.Available()
}

func (e *Engine) startLoadAtWithLosslessAndSpec(
	gen uint64,
	track domain.Track,
	resumePos time.Duration,
	excluded map[string]bool,
	attempt int,
	losslessAttempt int,
	failedSource string,
	specYT *speculativeYT,
	midStream bool,
) {
	if excluded == nil {
		excluded = make(map[string]bool)
	}
	if !e.canResolveAudio() {
		if specYT != nil {
			specYT.stop()
		}
		e.mu.Lock()
		if gen == e.loadGen {
			e.buffering = false
		}
		e.mu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	var preHit, preStale *preloadedTrack
	var localCache *LosslessAudioCache
	var localYTCache *LosslessAudioCache
	allowPreload := resumePos == 0 && losslessAttempt == 0 && len(excluded) == 0 && specYT == nil

	e.mu.Lock()
	if e.closed || gen != e.loadGen {
		e.mu.Unlock()
		cancel()
		if specYT != nil {
			specYT.stop()
		}
		return
	}
	e.activeCancel = cancel
	e.activeTrack = track
	e.activeExcluded = maps.Clone(excluded)
	e.recoveryAttempt = attempt
	e.losslessAttempt = losslessAttempt
	e.losslessFailed = failedSource
	e.loadingPos = resumePos
	if allowPreload {
		preHit, preStale = e.takePreloadLocked(track.ID)
	}
	if !excluded[lossless.ProfileID] && e.canUseLosslessCacheLocked(track) {
		localCache = e.losslessCache
	}
	if e.canUseYouTubeCacheLocked(track, excluded) {
		localYTCache = e.ytCache
	}
	saveCache := e.losslessCache
	saveYTCache := e.ytCache
	maxAge := e.preloadMaxAge
	if specYT == nil && preHit == nil && losslessAttempt == 0 && !excluded[lossless.ProfileID] &&
		e.canResolveLosslessLocked(track) && e.canResolveYouTube() && (localCache == nil || !localCache.Has(track.ID)) {
		specYT = e.startSpeculativeYTLocked(track.ID, excluded)
	}
	e.activeSpecYT = specYT
	e.syncDSPLocked()
	e.mu.Unlock()
	discardPreload(preStale)

	go func() {
		var (
			stream       *extraction.ExtractedStream
			reader       io.ReadSeeker
			closer       io.Closer
			streamErrFn  func() error
			streamMetaFn func() streamResponseMeta
			fromCache    bool
			err          error
		)

		if preHit != nil {
			select {
			case <-preHit.done:
			case <-ctx.Done():
				preHit.discard()
				return
			}
			preHit.mu.Lock()
			pStream, pReader, pCloser := preHit.stream, preHit.reader, preHit.closer
			pErrFn, pMetaFn := preHit.errFn, preHit.metaFn
			pCreated, pErr := preHit.createdAt, preHit.err
			preHit.mu.Unlock()

			isBuffered := false
			if bc, ok := pCloser.(streamBufferChecker); ok {
				isBuffered = bc.IsFullyBuffered()
			}
			fresh := isBuffered || maxAge <= 0 || time.Since(pCreated) < maxAge
			losslessOK := pStream == nil || pStream.ProfileID != lossless.ProfileID || e.canResolveLossless(track)
			if pErr == nil && pStream != nil && pReader != nil && pCloser != nil && fresh && losslessOK {
				stream, reader, closer, streamErrFn, streamMetaFn = pStream, pReader, pCloser, pErrFn, pMetaFn
			} else {
				preHit.discard()
			}
		}

		if reader == nil && losslessAttempt == 0 && !excluded[lossless.ProfileID] && localCache != nil {
			if f, ok := localCache.Open(track.ID); ok {
				stream = &extraction.ExtractedStream{
					VideoID:    track.ID,
					ClientName: lossless.ClientName,
					ProfileID:  lossless.ProfileID,
				}
				reader = f
				closer = f
				fromCache = true
			}
		}

		if reader == nil && localYTCache != nil {
			if f, ok := localYTCache.Open(track.ID); ok {
				stream = e.buildCachedYTStream(track.ID)
				reader = f
				closer = f
				fromCache = true
			}
		}

		if reader == nil {
			var startupHead *ytmusic.StartupChunk
			stream, startupHead, err = e.resolveAudioForPlayback(ctx, track, excluded, losslessAttempt, failedSource, specYT)
			if err != nil {
				startupHead.Close()
				if ctx.Err() != nil {
					return
				}
				profile, client := unsupportedStreamIdentity(err)
				retryable := loadResolveErrorRetryable(err)
				if !retryable || !e.scheduleLoadRetry(gen, track, resumePos, excluded, attempt, profile, client) {
					e.failLoad(gen, "Could not resolve audio: "+err.Error())
				}
				return
			}

			reader, closer, streamErrFn, streamMetaFn, err = e.openStreamReaderWithHead(ctx, stream, stream.ProfileID == lossless.ProfileID && resumePos == 0, startupHead)
			if err != nil {
				if ctx.Err() != nil {
					return
				}
				if stream.ProfileID == lossless.ProfileID {
					src := mediaErrorSource(err)
					if src == "" {
						src = failedSource
					}
					if e.retryOrFallbackLosslessMode(gen, track, resumePos, excluded, losslessAttempt, src, err, midStream, specYT) {
						return
					}
					e.failLoad(gen, "Could not start stream: "+err.Error())
					return
				}
				e.reportStreamFailure(track.ID, stream.ProfileID, err)
				if !e.scheduleLoadRetry(gen, track, resumePos, excluded, attempt, stream.ProfileID, stream.ClientName) {
					e.failLoad(gen, "Could not start stream: "+err.Error())
				}
				return
			}
		}

		// Attach closer early so skipping while OpenStream reads moov cancels immediately.
		e.mu.Lock()
		if e.closed || gen != e.loadGen {
			e.mu.Unlock()
			_ = closer.Close()
			return
		}
		e.activeStream = closer
		e.activeStreamErr = streamErrFn
		e.activeStreamMeta = streamMetaFn
		e.activeProfile = stream.ProfileID
		e.activeClient = stream.ClientName
		e.activeExcluded = maps.Clone(excluded)
		e.mu.Unlock()

		e.recordStreamLoudness(track.ID, stream)

		p, probe, err := e.openPlaybackPlayer(reader, stream.ProfileID == lossless.ProfileID)
		if err != nil {
			_ = closer.Close()
			if ctx.Err() != nil {
				return
			}
			if stream.ProfileID == lossless.ProfileID && !fromCache {
				var src string
				if mp, ok := reader.(streamMetaProvider); ok {
					src = mp.ResponseMeta().Source
				}
				if src == "" {
					src = mediaErrorSource(err)
				}
				if src == "" {
					src = failedSource
				}
				if e.retryOrFallbackLosslessMode(gen, track, resumePos, excluded, losslessAttempt, src, err, midStream, specYT) {
					return
				}
				e.failLoad(gen, "Could not decode audio: "+err.Error())
				return
			}
			if !fromCache {
				e.reportStreamFailure(track.ID, stream.ProfileID, err)
			}
			retryProfile, retryClient := stream.ProfileID, stream.ClientName
			if fromCache {
				if stream.ProfileID == lossless.ProfileID {
					if localCache != nil {
						localCache.Delete(track.ID)
					}
				} else {
					if localYTCache != nil {
						localYTCache.Delete(track.ID)
					}
					e.deleteYTCacheMeta(track.ID)
					retryProfile, retryClient = "", ""
				}
			}
			if !e.scheduleLoadRetry(gen, track, resumePos, excluded, attempt, retryProfile, retryClient) {
				e.failLoad(gen, "Could not decode audio: "+err.Error())
			}
			return
		}
		if !fromCache {
			e.reportStreamPlayable(stream, true)
		}

		var totalBytes int64
		if stream.ContentLengthBytes != nil && *stream.ContentLengthBytes > 0 {
			totalBytes = *stream.ContentLengthBytes
		} else if sizer, ok := reader.(streamSizer); ok {
			totalBytes = sizer.Size()
		}
		var respMeta streamResponseMeta
		if mp, ok := reader.(streamMetaProvider); ok {
			respMeta = mp.ResponseMeta()
		}

		if resumePos > 0 {
			target := resumePos
			if d := p.Duration(); d > 2*time.Second && target >= d-time.Second {
				target = d - time.Second
			}
			p.Seek(target)
		}

		e.mu.Lock()
		if e.closed || gen != e.loadGen {
			e.mu.Unlock()
			if ap, ok := p.(*androidPlayer); ok {
				e.androidOut.ClearActive(ap)
			}
			p.Close()
			_ = closer.Close()
			return
		}
		if e.activeSpecYT != nil {
			e.activeSpecYT.stop()
			e.activeSpecYT = nil
		}
		effVol := e.volume
		if e.muted {
			effVol = 0
		}
		p.SetPrimary(true)
		p.SetVolume(effVol)
		e.activePlayer = p
		e.playbackStartedAt = time.Now()
		e.loadingPos = 0
		e.buffering = false
		e.lastErr = ""
		e.releaseNowPl = mygo.NowPlaying.Control(p)
		e.offPlayerEnd = p.OnEnd(func() {
			e.handleTrackEnded(gen)
		})
		dur := p.Duration()
		if dur <= 0 && track.DurationSec > 0 {
			dur = time.Duration(track.DurationSec) * time.Second
		}
		q := buildAudioQuality(stream, probe, respMeta, totalBytes, dur)
		e.activeQuality = q
		e.activeFromCache = fromCache
		var rep *playbackSession
		var startTask func()
		if e.histReporter != nil {
			rep = newPlaybackSession(e.histReporter, track.ID, stream, stream.PlaybackTracking, e.upNextPlaylistID, stream.Itag, resumePos.Seconds(), nil, nil)
			e.activeReport = rep
			startTask = rep.startTask()
		}
		stalePre := e.schedulePreloadLocked(gen)
		e.mu.Unlock()
		discardPreload(stalePre)

		if !fromCache {
			e.attachAudioCacheSaver(closer, stream, track.ID, q.Lossless, saveCache, saveYTCache)
		}

		if stream.ProfileID == lossless.ProfileID {
			if spec := q.SpecSummary(); spec != "" {
				if fromCache {
					e.setLosslessStatus("Playing " + spec + " (cached)")
				} else {
					e.setLosslessStatus("Playing " + spec + " via Monochrome")
				}
			} else if fromCache {
				e.setLosslessStatus("Playing lossless (cached)")
			} else {
				e.setLosslessStatus("Playing via Monochrome")
			}
		}

		p.Play()
		e.wakeTickLoop()
		rep.run(startTask)
		e.updateNowPlaying(ctx, gen, track, dur)
		mygo.NowPlaying.Sync()
		e.emit()
	}()
}

func (e *Engine) canResolveYouTube() bool {
	return e.yt != nil || e.resolveStream != nil
}

func (e *Engine) canResolveAudio() bool {
	return e.canResolveYouTube() || (e.lossless != nil && e.lossless.Available())
}

func (e *Engine) resolveAudio(ctx context.Context, track domain.Track, excluded map[string]bool) (*extraction.ExtractedStream, error) {
	return e.resolveAudioWithLossless(ctx, track, excluded, 0, "")
}

func (e *Engine) resolveYouTubeOnly(ctx context.Context, videoID string, excluded map[string]bool) (*extraction.ExtractedStream, error) {
	stream, head, err := e.resolveYouTube(ctx, videoID, excluded, false)
	head.Close()
	return stream, err
}

func (e *Engine) resolveYouTube(ctx context.Context, videoID string, excluded map[string]bool, wantHead bool) (*extraction.ExtractedStream, *ytmusic.StartupChunk, error) {
	var (
		stream *extraction.ExtractedStream
		head   *ytmusic.StartupChunk
		err    error
	)
	if e.resolveStream != nil {
		stream, err = e.resolveStream(ctx, videoID, excluded)
	} else if e.yt == nil {
		return nil, nil, errors.New("player: no YouTube Music client")
	} else if wantHead {
		stream, head, err = e.yt.ResolveAudioStreamForPlayback(ctx, videoID, excluded)
	} else {
		stream, err = e.yt.ResolveAudioStream(ctx, videoID, excluded)
	}
	if err == nil && stream != nil {
		e.recordStreamLoudness(videoID, stream)
	}
	return stream, head, err
}

func (e *Engine) resolveAudioWithLossless(
	ctx context.Context,
	track domain.Track,
	excluded map[string]bool,
	losslessAttempt int,
	failedSource string,
) (*extraction.ExtractedStream, error) {
	return e.resolveAudioWithLosslessAndSpec(ctx, track, excluded, losslessAttempt, failedSource, nil)
}

func (e *Engine) resolveAudioWithLosslessAndSpec(
	ctx context.Context,
	track domain.Track,
	excluded map[string]bool,
	losslessAttempt int,
	failedSource string,
	specYT *speculativeYT,
) (*extraction.ExtractedStream, error) {
	stream, head, err := e.resolveAudioInternal(ctx, track, excluded, losslessAttempt, failedSource, specYT, false)
	head.Close()
	return stream, err
}

func (e *Engine) resolveAudioForPlayback(
	ctx context.Context,
	track domain.Track,
	excluded map[string]bool,
	losslessAttempt int,
	failedSource string,
	specYT *speculativeYT,
) (*extraction.ExtractedStream, *ytmusic.StartupChunk, error) {
	return e.resolveAudioInternal(ctx, track, excluded, losslessAttempt, failedSource, specYT, true)
}

func (e *Engine) resolveAudioInternal(
	ctx context.Context,
	track domain.Track,
	excluded map[string]bool,
	losslessAttempt int,
	failedSource string,
	specYT *speculativeYT,
	wantHead bool,
) (*extraction.ExtractedStream, *ytmusic.StartupChunk, error) {
	if e.lossless != nil && !excluded[lossless.ProfileID] && e.canResolveLossless(track) {
		e.mu.Lock()
		rTimeout := e.losslessResolveTO
		e.mu.Unlock()
		lCtx := ctx
		var cancelL context.CancelFunc
		if rTimeout > 0 {
			lCtx, cancelL = context.WithTimeout(ctx, rTimeout)
		}
		var (
			stream *extraction.ExtractedStream
			err    error
		)
		if sr, ok := e.lossless.(losslessSourceResolver); ok {
			stream, err = sr.ResolveStreamWithFailed(lCtx, track, losslessAttempt, failedSource)
		} else if ar, ok := e.lossless.(losslessAttemptResolver); ok {
			stream, err = ar.ResolveStreamAttempt(lCtx, track, losslessAttempt)
		} else if losslessAttempt == 0 {
			stream, err = e.lossless.ResolveStream(lCtx, track)
		} else {
			excluded[lossless.ProfileID] = true
			stream = nil
			err = lossless.ErrNoMatch
		}
		if cancelL != nil {
			cancelL()
		}
		if err == nil && stream != nil {
			return stream, nil, nil
		}
		if ctx.Err() != nil {
			return nil, nil, ctx.Err()
		}
		excluded[lossless.ProfileID] = true
	}
	if specYT != nil {
		stream, err := specYT.wait(ctx)
		return stream, nil, err
	}
	return e.resolveYouTube(ctx, track.ID, excluded, wantHead)
}

func (e *Engine) setLosslessStatus(msg string) {
	e.mu.Lock()
	r := e.lossless
	e.mu.Unlock()
	if sr, ok := r.(losslessStatusReporter); ok {
		sr.SetLastStatus(msg)
	}
}

func (e *Engine) retryOrFallbackLossless(
	gen uint64,
	track domain.Track,
	resumePos time.Duration,
	excluded map[string]bool,
	losslessAttempt int,
	failedSource string,
	cause error,
) bool {
	return e.retryOrFallbackLosslessMode(gen, track, resumePos, excluded, losslessAttempt, failedSource, cause, true, nil)
}

func (e *Engine) retryOrFallbackLosslessMode(
	gen uint64,
	track domain.Track,
	resumePos time.Duration,
	excluded map[string]bool,
	losslessAttempt int,
	failedSource string,
	cause error,
	midStream bool,
	specYT *speculativeYT,
) bool {
	nextExcluded := maps.Clone(excluded)
	if nextExcluded == nil {
		nextExcluded = make(map[string]bool, 2)
	}
	if isUnauthorizedMediaError(cause) {
		e.invalidateLossless()
		e.setLosslessStatus("Monochrome session expired — using YouTube Music")
		if !e.canResolveYouTube() {
			if specYT != nil {
				specYT.stop()
			}
			return false
		}
		if specYT != nil {
			specYT.trigger()
		}
		nextExcluded[lossless.ProfileID] = true
		return e.scheduleLosslessReload(gen, track, resumePos, nextExcluded, 0, 0, "", 0, specYT, midStream)
	}
	maxAttempts := maxInitialLosslessAttempts
	if midStream {
		maxAttempts = maxLosslessAttempts
	}
	if isNotFoundMediaError(cause) {
		e.markLosslessUnavailable(track.ID)
	} else if losslessAttempt+1 < maxAttempts {
		nextAttempt := losslessAttempt + 1
		e.setLosslessStatus(fmt.Sprintf("Reconnecting Monochrome source (%d/%d)…", nextAttempt, maxAttempts-1))
		var delay time.Duration
		if midStream && e.loadRetryDelay > 0 {
			delay = e.loadRetryDelay * time.Duration(nextAttempt)
		}
		return e.scheduleLosslessReload(gen, track, resumePos, nextExcluded, 0, nextAttempt, failedSource, delay, specYT, midStream)
	}
	e.setLosslessStatus(fmt.Sprintf("Monochrome stream unavailable (%v) — using YouTube Music", cause))
	if !e.canResolveYouTube() {
		if specYT != nil {
			specYT.stop()
		}
		return false
	}
	if specYT != nil {
		specYT.trigger()
	}
	nextExcluded[lossless.ProfileID] = true
	return e.scheduleLosslessReload(gen, track, resumePos, nextExcluded, 0, 0, "", 0, specYT, midStream)
}

func (e *Engine) markLosslessUnavailable(trackID string) {
	e.mu.Lock()
	r := e.lossless
	e.mu.Unlock()
	if um, ok := r.(losslessUnavailableMarker); ok {
		um.MarkUnavailable(trackID)
	}
}

func (e *Engine) scheduleLosslessReload(
	gen uint64,
	track domain.Track,
	resumePos time.Duration,
	excluded map[string]bool,
	attempt int,
	losslessAttempt int,
	failedSource string,
	delay time.Duration,
	specYT *speculativeYT,
	midStream bool,
) bool {
	if !e.canResolveAudio() || strings.TrimSpace(track.ID) == "" {
		if specYT != nil {
			specYT.stop()
		}
		return false
	}
	e.mu.Lock()
	if e.closed || gen != e.loadGen {
		e.mu.Unlock()
		if specYT != nil {
			specYT.stop()
		}
		return false
	}
	newGen := e.nextGenLocked()
	if specYT != nil && e.activeSpecYT == specYT {
		e.activeSpecYT = nil
	}
	e.stopActiveLocked()
	e.loadingPos = resumePos
	e.buffering = true
	e.lastErr = ""
	snap := e.snapshotLocked()
	cb := e.onChange
	e.mu.Unlock()
	if cb != nil {
		cb(snap)
	}
	if delay > 0 {
		go func() {
			timer := time.NewTimer(delay)
			defer timer.Stop()
			select {
			case <-timer.C:
				e.startLoadAtWithLosslessAndSpec(newGen, track, resumePos, excluded, attempt, losslessAttempt, failedSource, specYT, midStream)
			case <-e.stopTick:
				if specYT != nil {
					specYT.stop()
				}
			}
		}()
	} else {
		e.startLoadAtWithLosslessAndSpec(newGen, track, resumePos, excluded, attempt, losslessAttempt, failedSource, specYT, midStream)
	}
	return true
}

func (e *Engine) shouldUseLosslessForTrackLocked(track domain.Track) bool {
	if e.lossless == nil || track.IsEpisode || strings.TrimSpace(track.ID) == "" || strings.TrimSpace(track.Title) == "" {
		return false
	}
	switch e.losslessMode {
	case domain.LosslessModeDisable:
		return false
	case domain.LosslessModeManual:
		_, ok := e.losslessTracks[track.ID]
		return ok
	default:
		// Unset "" defaults to auto so standalone Engine callers/tests work; Store always sets an explicit mode.
		return true
	}
}

func (e *Engine) canResolveLosslessLocked(track domain.Track) bool {
	return e.shouldUseLosslessForTrackLocked(track) && e.lossless.Available()
}

func (e *Engine) canResolveLossless(track domain.Track) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.canResolveLosslessLocked(track)
}

func (e *Engine) invalidateLossless() {
	e.mu.Lock()
	r := e.lossless
	e.mu.Unlock()
	if r != nil {
		r.InvalidateSession()
	}
}

func isUnauthorizedMediaError(err error) bool {
	var statusErr *HTTPStatusError
	return errors.As(err, &statusErr) && statusErr.StatusCode == http.StatusUnauthorized
}

func isNotFoundMediaError(err error) bool {
	var statusErr *HTTPStatusError
	return errors.As(err, &statusErr) && statusErr.StatusCode == http.StatusNotFound
}

func (e *Engine) streamHTTPClient() *http.Client {
	if e.yt != nil {
		return e.yt.StreamHTTPClient()
	}
	return http.DefaultClient
}

func (e *Engine) reportStreamPlayable(stream *extraction.ExtractedStream, playable bool) {
	if e.yt == nil || stream == nil {
		return
	}
	e.yt.ReportStreamPlayable(stream.ProfileID, playable)
}

func (e *Engine) reportStreamFailure(trackID, profile string, cause error) {
	if e.yt == nil || profile == lossless.ProfileID {
		return
	}
	statusCode := 0
	var httpErr *HTTPStatusError
	if errors.As(cause, &httpErr) {
		statusCode = httpErr.StatusCode
	}
	e.yt.ReportStreamRefused(trackID, profile, statusCode)
}

func isRefusalStreamError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, ytmusic.ErrUnsupportedStream) {
		return true
	}
	var httpErr *HTTPStatusError
	if errors.As(err, &httpErr) {
		switch httpErr.StatusCode {
		case http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound, http.StatusGone:
			return true
		}
	}
	return false
}

func unsupportedStreamIdentity(err error) (profile, client string) {
	var unsupported *ytmusic.UnsupportedStreamError
	if errors.As(err, &unsupported) {
		return unsupported.ProfileID, unsupported.ClientName
	}
	return "", ""
}

func loadResolveErrorRetryable(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) {
		return false
	}
	if errors.Is(err, ytmusic.ErrUnsupportedStream) {
		return true
	}
	var resolveErr *extraction.StreamResolveError
	if errors.As(err, &resolveErr) {
		switch resolveErr.Reason {
		case extraction.ReasonAgeRestricted, extraction.ReasonUnavailable,
			extraction.ReasonNoMusicVideo, extraction.ReasonExplicitUnsupported:
			return false
		}
	}
	return true
}

func (e *Engine) scheduleLoadRetry(
	gen uint64,
	track domain.Track,
	resumePos time.Duration,
	excluded map[string]bool,
	attempt int,
	profile string,
	client string,
) bool {
	if attempt >= maxLoadRecoveryAttempts || !e.canResolveAudio() || strings.TrimSpace(track.ID) == "" {
		return false
	}
	nextExcluded := maps.Clone(excluded)
	if nextExcluded == nil {
		nextExcluded = make(map[string]bool, 2)
	}
	if profile != "" {
		nextExcluded[profile] = true
	}
	if attempt >= 1 && client != "" {
		nextExcluded[client] = true
	}
	nextAttempt := attempt + 1
	var delay time.Duration
	if e.loadRetryDelay > 0 {
		delay = e.loadRetryDelay * time.Duration(nextAttempt)
	}

	e.mu.Lock()
	if e.closed || gen != e.loadGen {
		e.mu.Unlock()
		return false
	}
	newGen := e.nextGenLocked()
	e.stopActiveLocked()
	e.loadingPos = resumePos
	e.buffering = true
	e.lastErr = ""
	snap := e.snapshotLocked()
	cb := e.onChange
	e.mu.Unlock()
	if cb != nil {
		cb(snap)
	}
	if delay > 0 {
		go func() {
			timer := time.NewTimer(delay)
			defer timer.Stop()
			select {
			case <-timer.C:
				e.startLoadAt(newGen, track, resumePos, nextExcluded, nextAttempt)
			case <-e.stopTick:
			}
		}()
	} else {
		e.startLoadAt(newGen, track, resumePos, nextExcluded, nextAttempt)
	}
	return true
}

func (e *Engine) updateNowPlaying(ctx context.Context, gen uint64, track domain.Track, dur time.Duration) {
	e.mu.Lock()
	e.npClear = false
	e.mu.Unlock()
	artists := make([]string, 0, len(track.Artists))
	for _, a := range track.Artists {
		if a.Name != "" {
			artists = append(artists, a.Name)
		}
	}
	album := ""
	if track.Album != nil {
		album = track.Album.Name
	}
	info := mygo.NowPlayingInfo{
		Title:    track.Title,
		Artists:  artists,
		Album:    album,
		Duration: dur,
		State:    mygo.PlaybackPlaying,
		Commands: mygo.MediaPlay | mygo.MediaPause | mygo.MediaNext | mygo.MediaPrevious | mygo.MediaSeek,
	}
	mygo.NowPlaying.Set(info)

	if track.Thumbnail != "" && e.art != nil {
		artBytes := e.art.FetchNowPlayingBytes(ctx, track.Thumbnail)
		e.mu.Lock()
		stillCurrent := !e.closed && gen == e.loadGen
		e.mu.Unlock()
		if stillCurrent && len(artBytes) > 0 {
			info.Artwork = artBytes
			mygo.NowPlaying.Set(info)
		}
	}
}

func (e *Engine) failLoad(gen uint64, msg string) {
	e.mu.Lock()
	if e.closed || gen != e.loadGen {
		e.mu.Unlock()
		return
	}
	e.stopActiveLocked()
	e.buffering = false
	e.lastErr = msg
	snap := e.snapshotLocked()
	cb := e.onChange
	e.mu.Unlock()
	if cb != nil {
		cb(snap)
	}
}

func (e *Engine) handleTrackEnded(gen uint64) {
	e.mu.Lock()
	if e.closed || gen != e.loadGen {
		e.mu.Unlock()
		return
	}
	p := e.activePlayer
	streamErrFn := e.activeStreamErr
	streamMetaFn := e.activeStreamMeta
	track := e.activeTrack
	profile := e.activeProfile
	fromCache := e.activeFromCache
	excluded := maps.Clone(e.activeExcluded)
	attempt := e.recoveryAttempt
	lAttempt := e.losslessAttempt
	startedAt := e.playbackStartedAt
	e.mu.Unlock()

	var decErr error
	var pos, dur time.Duration
	if p != nil {
		decErr = p.Err()
		pos = p.Position()
		dur = p.Duration()
	}
	var streamErr error
	if streamErrFn != nil {
		streamErr = streamErrFn()
	}
	err := decErr
	if err == nil {
		err = streamErr
	}
	margin := 3 * time.Second
	if dur <= 0 && track.DurationSec > 0 {
		dur = time.Duration(track.DurationSec) * time.Second
		margin = 8 * time.Second
	}
	premature := dur > 15*time.Second && pos < dur-margin

	if err != nil || premature {
		if e.recoverStreamError(gen, track, pos, profile, fromCache, excluded, attempt, lAttempt, startedAt, streamMetaFn, err, io.ErrUnexpectedEOF) {
			return
		}
		e.mu.Lock()
		current := !e.closed && gen == e.loadGen
		e.mu.Unlock()
		if !current {
			return
		}
	}

	if err != nil || premature {
		msg := "stream ended unexpectedly"
		if err != nil {
			msg = err.Error()
		}
		e.mu.Lock()
		if e.closed || gen != e.loadGen {
			e.mu.Unlock()
			return
		}
		e.restored = true
		e.resumePos = pos
		e.lastErr = "Playback interrupted: " + msg
		rep := e.activeReport
		e.activeReport = nil
		task := rep.finalizeTask(pos.Seconds())
		snap := e.snapshotLocked()
		cb := e.onChange
		e.mu.Unlock()
		rep.run(task)
		mygo.NowPlaying.Sync()
		if cb != nil {
			cb(snap)
		}
		return
	}

	if nextIdx, ok := e.pickNextIndex(true); ok {
		e.JumpToQueueIndex(nextIdx)
		return
	}
	e.mu.Lock()
	rep := e.activeReport
	e.activeReport = nil
	task := rep.finalizeTask(pos.Seconds())
	e.mu.Unlock()
	rep.run(task)
	e.emit()
}

func (e *Engine) recoverStreamError(
	gen uint64,
	track domain.Track,
	pos time.Duration,
	profile string,
	fromCache bool,
	excluded map[string]bool,
	attempt, lAttempt int,
	startedAt time.Time,
	streamMetaFn func() streamResponseMeta,
	err error,
	fallbackCause error,
) bool {
	if !fromCache && profile != lossless.ProfileID {
		e.reportStreamFailure(track.ID, profile, err)
	}
	if !startedAt.IsZero() && time.Since(startedAt) >= losslessHealthyResetWindow {
		attempt = 0
		lAttempt = 0
	}
	retryProfile, retryClient := profile, ""
	if fromCache {
		e.mu.Lock()
		lc := e.losslessCache
		yc := e.ytCache
		e.mu.Unlock()
		if profile == lossless.ProfileID {
			if lc != nil {
				lc.Delete(track.ID)
			}
		} else {
			if yc != nil {
				yc.Delete(track.ID)
			}
			e.deleteYTCacheMeta(track.ID)
			retryProfile, retryClient = "", ""
		}
	} else if profile != lossless.ProfileID && !isRefusalStreamError(err) && attempt == 0 {
		retryProfile, retryClient = "", ""
	}
	if profile == lossless.ProfileID {
		failedSource := mediaErrorSource(err)
		if failedSource == "" && streamMetaFn != nil {
			failedSource = streamMetaFn().Source
		}
		cause := err
		if cause == nil {
			cause = fallbackCause
		}
		return e.retryOrFallbackLossless(gen, track, pos, excluded, lAttempt, failedSource, cause)
	}
	return e.scheduleLoadRetry(gen, track, pos, excluded, attempt, retryProfile, retryClient)
}

func (e *Engine) handlePlaybackStall(gen uint64, pos time.Duration) {
	e.mu.Lock()
	if e.closed || gen != e.loadGen || e.buffering || e.activePlayer == nil || !e.activePlayer.Playing() {
		e.mu.Unlock()
		return
	}
	if e.activePlayer.Position() != pos {
		e.stalledBuffering = false
		e.mu.Unlock()
		e.emit()
		return
	}
	streamErrFn := e.activeStreamErr
	streamMetaFn := e.activeStreamMeta
	track := e.activeTrack
	profile := e.activeProfile
	fromCache := e.activeFromCache
	excluded := maps.Clone(e.activeExcluded)
	attempt := e.recoveryAttempt
	lAttempt := e.losslessAttempt
	startedAt := e.playbackStartedAt
	e.mu.Unlock()

	cause := error(ErrStreamStalled)
	if streamErrFn != nil {
		if err := streamErrFn(); err != nil {
			cause = err
		}
	}
	if e.recoverStreamError(gen, track, pos, profile, fromCache, excluded, attempt, lAttempt, startedAt, streamMetaFn, cause, cause) {
		return
	}

	e.mu.Lock()
	if e.closed || gen != e.loadGen {
		e.mu.Unlock()
		return
	}
	e.stopActiveLocked()
	e.buffering = false
	e.stalledBuffering = false
	e.restored = true
	e.resumePos = pos
	e.lastErr = "Playback interrupted: " + cause.Error()
	snap := e.snapshotLocked()
	cb := e.onChange
	e.mu.Unlock()
	mygo.NowPlaying.Sync()
	if cb != nil {
		cb(snap)
	}
}

func (e *Engine) defaultFetchUpNext(ctx context.Context, seedVideoID, playlistID string, cont *pages.PageContinuation) (upNextPage, error) {
	var page ytmusic.WatchQueuePage
	var err error
	if cont != nil {
		page, err = e.yt.MoreWatchQueue(ctx, *cont, playlistID)
	} else {
		page, err = e.yt.UpNextQueue(ctx, seedVideoID)
	}
	if err != nil {
		return upNextPage{}, err
	}
	return upNextPage{
		Tracks:       page.Tracks,
		PlaylistID:   page.PlaylistID,
		Continuation: page.Continuation,
	}, nil
}

func (e *Engine) cancelUpNextFetchLocked() {
	if e.upNextCancel != nil {
		e.upNextCancel()
		e.upNextCancel = nil
	}
	e.queueGen++
	e.upNextFetching = false
}

func (e *Engine) resetUpNextLocked(enabled bool) {
	e.cancelUpNextFetchLocked()
	e.upNextCont = nil
	e.upNextPlaylistID = ""
	e.upNextLastFail = time.Time{}
	e.upNextEnabled = enabled
}

func (e *Engine) maybeFillUpNextLocked() {
	if e.closed || e.repeat != domain.RepeatOff || e.shuffle || !e.upNextEnabled || e.upNextFetching || e.fetchUpNext == nil || e.index < 0 || len(e.queue) == 0 {
		return
	}
	remaining := len(e.queue) - 1 - e.index
	if remaining > upNextThreshold {
		return
	}
	if !e.upNextLastFail.IsZero() && time.Since(e.upNextLastFail) < e.upNextCooldown {
		return
	}
	seedID := e.queue[len(e.queue)-1].ID
	if seedID == "" {
		return
	}
	qGen := e.queueGen
	cont := e.upNextCont
	playlistID := e.upNextPlaylistID
	fetch := e.fetchUpNext
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	e.upNextCancel = cancel
	e.upNextFetching = true
	go e.runUpNextFill(ctx, cancel, fetch, qGen, seedID, playlistID, cont)
}

func filterUniqueTracks(existing, incoming []domain.Track) []domain.Track {
	seen := make(map[string]struct{}, len(existing)+len(incoming))
	for _, t := range existing {
		if t.ID != "" {
			seen[t.ID] = struct{}{}
		}
	}
	var added []domain.Track
	for _, t := range incoming {
		if t.ID == "" {
			continue
		}
		if _, dup := seen[t.ID]; dup {
			continue
		}
		seen[t.ID] = struct{}{}
		added = append(added, t)
	}
	return added
}

func (e *Engine) runUpNextFill(
	ctx context.Context,
	cancel context.CancelFunc,
	fetch upNextFetcherFunc,
	qGen uint64,
	seedID, playlistID string,
	cont *pages.PageContinuation,
) {
	defer cancel()
	page, err := fetch(ctx, seedID, playlistID, cont)

	var added []domain.Track
	var tailID string
	needReseed := false

	e.mu.Lock()
	if e.closed || qGen != e.queueGen {
		e.mu.Unlock()
		return
	}
	if e.repeat != domain.RepeatOff || e.shuffle {
		e.upNextFetching = false
		e.upNextCancel = nil
		snap := e.snapshotLocked()
		cb := e.onChange
		e.mu.Unlock()
		if cb != nil {
			cb(snap)
		}
		return
	}
	if err == nil {
		added = filterUniqueTracks(e.queue, page.Tracks)
	}
	if cont != nil && ctx.Err() == nil && (err != nil || len(added) == 0) && len(e.queue) > 0 {
		tailID = e.queue[len(e.queue)-1].ID
		needReseed = tailID != ""
	}
	e.mu.Unlock()

	if needReseed {
		reseedPage, reseedErr := fetch(ctx, tailID, "", nil)
		if reseedErr == nil {
			page = reseedPage
			err = nil
		} else if err == nil {
			page = reseedPage
			err = reseedErr
		}
	}

	e.mu.Lock()
	if e.closed || qGen != e.queueGen {
		e.mu.Unlock()
		return
	}
	e.upNextFetching = false
	e.upNextCancel = nil
	if e.repeat != domain.RepeatOff || e.shuffle {
		snap := e.snapshotLocked()
		cb := e.onChange
		e.mu.Unlock()
		if cb != nil {
			cb(snap)
		}
		return
	}
	if err != nil {
		e.upNextLastFail = time.Now()
		snap := e.snapshotLocked()
		cb := e.onChange
		e.mu.Unlock()
		if cb != nil {
			cb(snap)
		}
		return
	}
	added = filterUniqueTracks(e.queue, page.Tracks)
	e.upNextCont = page.Continuation
	e.upNextPlaylistID = page.PlaylistID
	if len(added) > 0 {
		e.ensureQueueUIDsLocked()
		addedUIDs := make([]uint64, len(added))
		for i := range added {
			addedUIDs[i] = e.allocQueueUIDLocked()
		}
		e.unshuffledUIDs = append(slices.Clone(e.unshuffledUIDs), addedUIDs...)
		batch := slices.Clone(added)
		batchUIDs := slices.Clone(addedUIDs)
		e.queue = append(slices.Clone(e.queue), batch...)
		e.queueUIDs = append(slices.Clone(e.queueUIDs), batchUIDs...)
		e.upNextLastFail = time.Time{}
	} else {
		e.upNextLastFail = time.Now()
	}
	stalePreload := e.syncPreloadLocked()
	runCacheCleanup := e.scheduleCacheCleanupLocked("")
	snap := e.snapshotLocked()
	cb := e.onChange
	e.mu.Unlock()
	discardPreload(stalePreload)
	runCacheCleanup()
	if cb != nil {
		cb(snap)
	}
}

type tickState struct {
	wasPlaying   bool
	player       playbackPlayer
	lastPos      time.Duration
	stallSince   time.Time
	recovered    bool
	recoveredGen uint64
}

func (e *Engine) wakeTickLoop() {
	select {
	case e.wakeTick <- struct{}{}:
	default:
	}
}

func (e *Engine) tickLoop() {
	var st tickState
	var ticker *time.Ticker
	var tickC <-chan time.Time
	defer func() {
		if ticker != nil {
			ticker.Stop()
		}
	}()
	for {
		e.mu.Lock()
		active := !e.closed && e.activePlayer != nil && e.activePlayer.Playing() && !e.buffering
		needFlush := st.wasPlaying || e.stalledBuffering
		e.mu.Unlock()
		if active {
			if ticker == nil {
				ticker = time.NewTicker(defaultTickInterval)
				tickC = ticker.C
			}
		} else {
			if needFlush {
				e.tickOnce(time.Now(), &st)
			}
			if ticker != nil {
				ticker.Stop()
				ticker = nil
				tickC = nil
			}
		}
		select {
		case <-e.stopTick:
			return
		case <-e.wakeTick:
		case now := <-tickC:
			e.tickOnce(now, &st)
		}
	}
}

func (e *Engine) tickOnce(now time.Time, st *tickState) {
	e.mu.Lock()
	p := e.activePlayer
	gen := e.loadGen
	loading := e.buffering
	rawPlaying := p != nil && p.Playing()
	if p == nil || !rawPlaying || loading {
		st.player = p
		st.lastPos = 0
		st.stallSince = time.Time{}
		st.recovered = false
		clearedStall := e.stalledBuffering
		e.stalledBuffering = false
		needEmit := st.wasPlaying || clearedStall
		st.wasPlaying = false
		e.mu.Unlock()
		if needEmit {
			mygo.NowPlaying.Sync()
			e.emit()
		}
		return
	}

	pos := p.Position()
	dur := p.Duration()
	if p != st.player || st.stallSince.IsZero() || pos != st.lastPos {
		st.player = p
		st.lastPos = pos
		st.stallSince = now
		st.recovered = false
		e.stalledBuffering = false
	} else if !(dur > 0 && pos >= dur-250*time.Millisecond) {
		stalledFor := now.Sub(st.stallSince)
		if e.stallRecoverAfter > 0 && stalledFor >= e.stallRecoverAfter && !(st.recovered && st.recoveredGen == gen) {
			e.stalledBuffering = true
			st.recovered = true
			st.recoveredGen = gen
			st.wasPlaying = false
			e.mu.Unlock()
			go e.handlePlaybackStall(gen, pos)
			return
		}
		if e.stallBufferAfter > 0 && stalledFor >= e.stallBufferAfter {
			e.stalledBuffering = true
		}
	}

	var rep *playbackSession
	var tickTask func()
	if !e.stalledBuffering {
		rep = e.activeReport
		tickTask = rep.onTickTask(pos.Seconds())
	}
	st.wasPlaying = true
	e.mu.Unlock()
	rep.run(tickTask)
	e.emit()
}

func (e *Engine) emit() {
	e.mu.Lock()
	snap := e.snapshotLocked()
	cb := e.onChange
	e.mu.Unlock()
	if cb != nil {
		cb(snap)
	}
}

func (e *Engine) snapshotLocked() Snapshot {
	e.ensureQueueUIDsLocked()
	snap := Snapshot{
		Buffering:       e.buffering || e.stalledBuffering,
		Volume:          e.volume,
		Muted:           e.muted,
		Shuffle:         e.shuffle,
		Repeat:          e.repeat,
		Queue:           slices.Clone(e.queue),
		QueueUIDs:       slices.Clone(e.queueUIDs),
		QueueIndex:      e.index,
		UnshuffledOrder: e.unshuffledOrderLocked(),
		QueueLoading:    e.upNextFetching,
		Error:           e.lastErr,
		Quality:         e.activeQuality,
		Loudness:        e.dsp.Status(),
	}
	if e.androidOut != nil {
		snap.OutputAvailable, snap.OutputDevices, snap.OutputStatus = e.androidOut.Snapshot()
	}
	if e.index >= 0 && e.index < len(e.queue) {
		t := e.queue[e.index]
		snap.Current = &t
		if t.DurationSec > 0 {
			snap.Duration = time.Duration(t.DurationSec) * time.Second
		}
	}
	if e.activePlayer != nil {
		snap.Playing = e.activePlayer.Playing() && !e.stalledBuffering
		snap.Position = e.activePlayer.Position()
		if d := e.activePlayer.Duration(); d > 0 {
			snap.Duration = d
		}
	} else if e.restored {
		snap.Position = e.resumePos
	} else if e.loadingPos > 0 {
		snap.Position = e.loadingPos
	}
	return snap
}
