package scrobble

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

var (
	topicSuffixRe = regexp.MustCompile(`(?i)\s*-\s*topic$`)
	featSplitRe   = regexp.MustCompile(`(?i)\s+(?:feat\.?|ft\.?|featuring)\s+.*$`)
)

// PrimaryArtistOnly normalizes artist strings for Last.fm and ListenBrainz scrobbling.
func PrimaryArtistOnly(artist string) string {
	s := strings.TrimSpace(artist)
	if s == "" {
		return ""
	}
	s = topicSuffixRe.ReplaceAllString(s, "")
	s = featSplitRe.ReplaceAllString(s, "")
	if idx := strings.IndexAny(s, ",;&"); idx > 0 {
		s = s[:idx]
	}
	return strings.TrimSpace(s)
}

// Manager tracks active play duration, submits now-playing pings, queues scrobbles
// in a durable outbox, and flushes pending items with retry backoff.
type Manager struct {
	mu             sync.Mutex
	lastfm         *LastFMClient
	listenbrainz   *ListenBrainzClient
	lastfmEnabled  bool
	lbEnabled      bool
	outbox         *Outbox
	nowFn          func() time.Time
	asyncDispatch  func(func())

	curTrack       TrackMeta
	startedUnix    int64
	lastPosSec     float64
	playedSec      float64
	wasPlaying     bool
	nowPlayingSent bool
	scrobbled      bool
	flushing       bool
}

// DefaultOutboxPath returns os.UserConfigDir()/takt/scrobble_outbox.json.
func DefaultOutboxPath() string {
	dir, err := os.UserConfigDir()
	if err != nil || dir == "" {
		dir = "."
	}
	return filepath.Join(dir, "takt", "scrobble_outbox.json")
}

// NewManager constructs a scrobble Manager backed by outboxPath.
func NewManager(outboxPath string) *Manager {
	return &Manager{
		outbox: NewOutbox(outboxPath),
		nowFn:  time.Now,
		asyncDispatch: func(fn func()) {
			go fn()
		},
	}
}

// Configure updates Last.fm and ListenBrainz clients and triggers a background outbox flush.
func (m *Manager) Configure(lastfmEnabled bool, lfm *LastFMClient, lbEnabled bool, lb *ListenBrainzClient) {
	if m == nil {
		return
	}
	m.mu.Lock()
	m.lastfmEnabled = lastfmEnabled && lfm != nil && strings.TrimSpace(lfm.SessionKey) != "" && strings.TrimSpace(lfm.APIKey) != "" && strings.TrimSpace(lfm.APISecret) != ""
	m.lastfm = lfm
	m.lbEnabled = lbEnabled && lb != nil && strings.TrimSpace(lb.Token) != ""
	m.listenbrainz = lb
	dispatch := m.asyncDispatch
	m.mu.Unlock()
	if dispatch != nil && (m.lastfmEnabled || m.lbEnabled) {
		dispatch(func() { _ = m.Flush(context.Background()) })
	}
}

// Pending returns the number of queued scrobbles awaiting delivery.
func (m *Manager) Pending() int {
	if m == nil || m.outbox == nil {
		return 0
	}
	return m.outbox.Pending()
}

// UpdatePlayback advances play-time accumulation and triggers now-playing / scrobble events.
func (m *Manager) UpdatePlayback(tr TrackMeta, posSec, durSec float64, playing bool) {
	if m == nil || strings.TrimSpace(tr.Title) == "" || strings.TrimSpace(tr.Artist) == "" {
		return
	}
	if tr.DurationSec <= 0 && durSec > 0 {
		tr.DurationSec = int(durSec + 0.5)
	}
	m.mu.Lock()
	now := m.nowFn()
	sameTrack := m.curTrack.TrackID == tr.TrackID && m.curTrack.Title == tr.Title && m.curTrack.Artist == tr.Artist
	if !sameTrack {
		m.curTrack = tr
		m.startedUnix = now.Unix()
		m.lastPosSec = posSec
		m.playedSec = 0
		m.wasPlaying = playing
		m.nowPlayingSent = false
		m.scrobbled = false
	} else {
		if m.wasPlaying && playing {
			delta := posSec - m.lastPosSec
			if delta > 0 && delta < 5.0 {
				m.playedSec += delta
			}
		}
		m.lastPosSec = posSec
		m.wasPlaying = playing
	}

	var sendNP bool
	if playing && !m.nowPlayingSent && (m.lastfmEnabled || m.lbEnabled) {
		m.nowPlayingSent = true
		sendNP = true
	}

	effectiveDur := durSec
	if effectiveDur <= 0 && tr.DurationSec > 0 {
		effectiveDur = float64(tr.DurationSec)
	}
	threshold := min(effectiveDur*0.5, 180.0)
	var shouldScrobble bool
	if effectiveDur >= 30.0 && m.playedSec >= threshold && !m.scrobbled && (m.lastfmEnabled || m.lbEnabled) {
		m.scrobbled = true
		shouldScrobble = true
	}

	lfmOn, lfm := m.lastfmEnabled, m.lastfm
	lbOn, lb := m.lbEnabled, m.listenbrainz
	ts := m.startedUnix
	dispatch := m.asyncDispatch
	m.mu.Unlock()

	if sendNP && dispatch != nil {
		dispatch(func() {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			if lfmOn && lfm != nil {
				_ = lfm.UpdateNowPlaying(ctx, tr)
			}
			if lbOn && lb != nil {
				_ = lb.SubmitPlayingNow(ctx, tr)
			}
		})
	}
	if shouldScrobble {
		if lfmOn {
			m.outbox.Enqueue(OutboxItem{Service: "lastfm", Track: tr, Timestamp: ts})
		}
		if lbOn {
			m.outbox.Enqueue(OutboxItem{Service: "listenbrainz", Track: tr, Timestamp: ts})
		}
		if dispatch != nil {
			dispatch(func() {
				ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
				defer cancel()
				_ = m.Flush(ctx)
			})
		}
	}
}

// Flush attempts to deliver all due outbox items, dropping permanent errors and backing off transient failures.
func (m *Manager) Flush(ctx context.Context) int {
	if m == nil || m.outbox == nil {
		return 0
	}
	m.mu.Lock()
	if m.flushing {
		m.mu.Unlock()
		return 0
	}
	m.flushing = true
	lfmOn, lfm := m.lastfmEnabled, m.lastfm
	lbOn, lb := m.lbEnabled, m.listenbrainz
	now := m.nowFn()
	m.mu.Unlock()

	defer func() {
		m.mu.Lock()
		m.flushing = false
		m.mu.Unlock()
	}()

	m.outbox.mu.Lock()
	snapshot := make([]OutboxItem, len(m.outbox.items))
	copy(snapshot, m.outbox.items)
	m.outbox.mu.Unlock()

	if len(snapshot) == 0 {
		return 0
	}
	sent := 0
	remaining := make([]OutboxItem, 0, len(snapshot))
	for _, it := range snapshot {
		if it.NextTryAt > now.Unix() {
			remaining = append(remaining, it)
			continue
		}
		var err error
		switch it.Service {
		case "lastfm":
			if !lfmOn || lfm == nil {
				remaining = append(remaining, it)
				continue
			}
			err = lfm.Scrobble(ctx, it.Track, it.Timestamp)
		case "listenbrainz":
			if !lbOn || lb == nil {
				remaining = append(remaining, it)
				continue
			}
			err = lb.SubmitScrobble(ctx, it.Track, it.Timestamp)
		default:
			continue
		}
		if err == nil {
			sent++
			continue
		}
		if isPermanent(err) {
			continue
		}
		it.Attempts++
		if it.Attempts >= outboxMaxAttempts {
			continue
		}
		it.NextTryAt = now.Add(nextBackoff(it.Attempts)).Unix()
		remaining = append(remaining, it)
	}
	m.outbox.Replace(remaining)
	return sent
}
