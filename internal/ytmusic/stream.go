package ytmusic

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/miukyo/innertubex"
	"github.com/miukyo/innertubex/extraction"
)

// ErrUnsupportedStream is returned when innertubex returns a stream the pure-Go/native audio pipeline cannot decode.
var ErrUnsupportedStream = errors.New("stream format is not supported by pure-Go audio decoder")

const (
	signedInStreamProfile     = "WEB_REMIX"
	signedInFailureLimit      = 3
	signedInPause             = 30 * time.Minute
	freshVisitorDataTimeout   = 4 * time.Second
	fallbackOverrideTimeout   = 12 * time.Second
	probeTimeout              = 6 * time.Second
	probeMaxBodyReadDuration  = 3 * time.Second
	probeAuthBoundaryBytes    = int64(1024 * 1024)
	probeReadBytes            = int64(16 * 1024)
	probeMaxRedirects         = 6
	maxProbeRetries           = 4
	resolvedCacheTTL          = 20 * time.Minute
	resolvedCacheMinRemaining = 10 * time.Minute
	resolvedCacheMaxEntries   = 64
	refusedProfileTTL         = 10 * time.Minute
	defaultHedgeDelay         = 600 * time.Millisecond
	hedgeClientProfile        = "VISIONOS_0_1"
	hedgeClientProfileAlt     = "VISIONOS"
	coalescedResolveTimeout   = 40 * time.Second
	cipherRefreshTimeout      = 5 * time.Second
	StartupChunkTargetBytes   = int64(64 * 1024)
	defaultStartupChunkSize   = int64(512 * 1024)
	minStartupChunkSize       = int64(128 * 1024)
	maxStartupChunkSize       = int64(1024 * 1024)
	startupHeadWaitAfterProbe = 1500 * time.Millisecond
)

// StartupChunk carries an in-progress HTTP response for chunk 0 started in
// parallel with the 1 MiB auth-boundary probe so playback can start immediately
// without paying a second round-trip for the initial audio bytes.
type StartupChunk struct {
	AudioURL    string
	ResolvedURL string
	StatusCode  int
	Header      http.Header
	RedirectCT  string
	RedirectSrc string
	RedirectBR  int
	ChunkSize   int64
	Head        []byte
	Body        io.ReadCloser
	Cancel      context.CancelFunc

	closeOnce sync.Once
}

// Close cancels the underlying request and closes the response body once.
func (sc *StartupChunk) Close() {
	if sc == nil {
		return
	}
	sc.closeOnce.Do(func() {
		if sc.Cancel != nil {
			sc.Cancel()
		}
		if sc.Body != nil {
			_ = sc.Body.Close()
		}
	})
}

type cachedResolvedStream struct {
	stream   *extraction.ExtractedStream
	cachedAt time.Time
}

type resolveFlight struct {
	done            chan struct{}
	stream          *extraction.ExtractedStream
	head            *StartupChunk
	err             error
	waiters         int
	wantHeadWaiters int
	cancel          context.CancelFunc
}

type probeOutcome int

const (
	probeOK probeOutcome = iota
	probeRefused
	probeTransient
)

var fallbackOverrides = []struct{ id, clientName string }{
	{id: "VISIONOS_0_1", clientName: "VISIONOS"},
	{id: "VISIONOS", clientName: "VISIONOS"},
	{id: "ANDROID_VR_1_43_32", clientName: "ANDROID_VR"},
	{id: "ANDROID_VR_NO_AUTH", clientName: "ANDROID_VR"},
	{id: "ANDROID_VR_1_61_48", clientName: "ANDROID_VR"},
	{id: "TVHTML5_DOWNGRADED", clientName: "TVHTML5"},
	{id: "TVHTML5_SAMSUNG", clientName: "TVHTML5"},
}

// UnsupportedStreamError identifies a stream whose container or codec cannot be decoded locally.
type UnsupportedStreamError struct {
	ProfileID  string
	ClientName string
	Codec      string
	Reason     string
}

func (e *UnsupportedStreamError) Error() string {
	reason := strings.TrimSpace(e.Reason)
	if reason == "" {
		reason = "unsupported audio stream"
	}
	if e.ProfileID != "" {
		return fmt.Sprintf("%s: %s (via %s)", ErrUnsupportedStream, reason, e.ProfileID)
	}
	if e.ClientName != "" {
		return fmt.Sprintf("%s: %s (via %s)", ErrUnsupportedStream, reason, e.ClientName)
	}
	return fmt.Sprintf("%s: %s", ErrUnsupportedStream, reason)
}

func (e *UnsupportedStreamError) Unwrap() error { return ErrUnsupportedStream }

func (c *Client) setStreamProbe(enabled bool) {
	c.streamMu.Lock()
	c.probeEnabled = enabled
	c.streamMu.Unlock()
}

func (c *Client) setHedgeDelay(d time.Duration) {
	c.streamMu.Lock()
	c.hedgeDelay = d
	c.streamMu.Unlock()
}

func (c *Client) clearStreamCaches() {
	if c == nil {
		return
	}
	c.streamMu.Lock()
	c.resolvedCache = nil
	c.refusedProfiles = nil
	c.streamMu.Unlock()
}

func cloneExtractedStream(s *extraction.ExtractedStream) *extraction.ExtractedStream {
	if s == nil {
		return nil
	}
	cp := *s
	if s.Headers != nil {
		cp.Headers = maps.Clone(s.Headers)
	}
	if s.ContentLengthBytes != nil {
		v := *s.ContentLengthBytes
		cp.ContentLengthBytes = &v
	}
	return &cp
}

func (c *Client) mergedExclusions(videoID string, caller map[string]bool) map[string]bool {
	now := time.Now()
	c.streamMu.Lock()
	defer c.streamMu.Unlock()
	var merged map[string]bool
	if len(caller) > 0 {
		merged = maps.Clone(caller)
	}
	if byProfile := c.refusedProfiles[videoID]; len(byProfile) > 0 {
		for prof, until := range byProfile {
			if !now.Before(until) {
				delete(byProfile, prof)
				continue
			}
			if merged == nil {
				merged = make(map[string]bool, len(byProfile))
			}
			merged[prof] = true
		}
		if len(byProfile) == 0 {
			delete(c.refusedProfiles, videoID)
		}
	}
	return merged
}

func (c *Client) cachedStream(videoID string, excluded map[string]bool) *extraction.ExtractedStream {
	now := time.Now()
	c.streamMu.Lock()
	defer c.streamMu.Unlock()
	entry, ok := c.resolvedCache[videoID]
	if !ok || entry.stream == nil {
		return nil
	}
	if now.Sub(entry.cachedAt) >= resolvedCacheTTL {
		delete(c.resolvedCache, videoID)
		return nil
	}
	if exp, hasExp := StreamURLExpiry(entry.stream.AudioURL); hasExp && exp.Sub(now) <= resolvedCacheMinRemaining {
		delete(c.resolvedCache, videoID)
		return nil
	}
	if isStreamExcluded(entry.stream, excluded) {
		return nil
	}
	return cloneExtractedStream(entry.stream)
}

func (c *Client) storeCachedStream(videoID string, stream *extraction.ExtractedStream) {
	if c == nil || videoID == "" || stream == nil || stream.SabrBootstrap != nil || strings.TrimSpace(stream.AudioURL) == "" {
		return
	}
	now := time.Now()
	c.streamMu.Lock()
	defer c.streamMu.Unlock()
	if c.resolvedCache == nil {
		c.resolvedCache = make(map[string]cachedResolvedStream, 16)
	}
	if len(c.resolvedCache) >= resolvedCacheMaxEntries {
		var oldestKey string
		var oldestTime time.Time
		for k, v := range c.resolvedCache {
			if now.Sub(v.cachedAt) >= resolvedCacheTTL {
				delete(c.resolvedCache, k)
				continue
			}
			if oldestKey == "" || v.cachedAt.Before(oldestTime) {
				oldestKey = k
				oldestTime = v.cachedAt
			}
		}
		if len(c.resolvedCache) >= resolvedCacheMaxEntries && oldestKey != "" {
			delete(c.resolvedCache, oldestKey)
		}
	}
	cached := cloneExtractedStream(stream)
	cached.PlaybackTracking = nil
	c.resolvedCache[videoID] = cachedResolvedStream{
		stream:   cached,
		cachedAt: now,
	}
}

func isStreamExcluded(stream *extraction.ExtractedStream, excluded map[string]bool) bool {
	if stream == nil || len(excluded) == 0 {
		return false
	}
	if stream.ProfileID != "" && excluded[stream.ProfileID] {
		return true
	}
	if stream.ClientName != "" && excluded[stream.ClientName] {
		return true
	}
	if isSignedInProfile(stream.ProfileID) && excluded[signedInStreamProfile] {
		return true
	}
	return false
}

// ReportStreamRefused evicts any cached URL for videoID, excludes profileID for
// that video temporarily, updates signed-in-first health, and triggers IPv4 trial
// plus cipher landmark refresh on CDN authorization refusals.
func (c *Client) ReportStreamRefused(videoID, profileID string, statusCode int) {
	if c == nil {
		return
	}
	now := time.Now()
	isRefusal := statusCode == http.StatusUnauthorized ||
		statusCode == http.StatusForbidden ||
		statusCode == http.StatusNotFound ||
		statusCode == http.StatusGone
	c.streamMu.Lock()
	if videoID != "" && c.resolvedCache != nil {
		delete(c.resolvedCache, videoID)
	}
	if isRefusal && videoID != "" && profileID != "" {
		if c.refusedProfiles == nil {
			c.refusedProfiles = make(map[string]map[string]time.Time, 8)
		}
		byProfile := c.refusedProfiles[videoID]
		if byProfile == nil {
			byProfile = make(map[string]time.Time, 2)
			c.refusedProfiles[videoID] = byProfile
		}
		until := now.Add(refusedProfileTTL)
		byProfile[profileID] = until
		if isSignedInProfile(profileID) {
			byProfile[signedInStreamProfile] = until
		}
	}
	cipherSvc := c.cipherSvc
	c.streamMu.Unlock()

	if isRefusal && profileID != "" {
		c.ReportStreamPlayable(profileID, false)
	}
	switch statusCode {
	case http.StatusUnauthorized, http.StatusForbidden, http.StatusGone:
		c.NoteMediaForbidden()
		if cipherSvc != nil {
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), cipherRefreshTimeout)
				defer cancel()
				cipherSvc.RefreshAfterStreamRejection(ctx)
			}()
		}
	default:
		if statusCode == 0 || statusCode >= 500 {
			c.CloseIdleConnections()
		}
	}
}

// ResolveAudioStream resolves a playable MP4/AAC-LC audio stream (direct or SABR) without HLS.
// Signed-in accounts first try WEB_REMIX for higher-quality account streams, with automatic
// cooldown after repeated failures. Candidate URLs are probed past the 1 MiB auth boundary when
// probing is enabled, hedged after 600ms against an alternate client, coalesced per videoID,
// and cached briefly until used or refused.
func (c *Client) ResolveAudioStream(ctx context.Context, videoID string, excludedClients map[string]bool) (*extraction.ExtractedStream, error) {
	stream, _, err := c.resolveAudioStream(ctx, videoID, excludedClients, false)
	return stream, err
}

// ResolveAudioStreamForPlayback resolves a playable stream and overlaps the first
// 64 KiB of chunk 0 with the 1 MiB auth-boundary probe when probing is enabled.
func (c *Client) ResolveAudioStreamForPlayback(ctx context.Context, videoID string, excludedClients map[string]bool) (*extraction.ExtractedStream, *StartupChunk, error) {
	return c.resolveAudioStream(ctx, videoID, excludedClients, true)
}

func (c *Client) resolveAudioStream(ctx context.Context, videoID string, excludedClients map[string]bool, wantHead bool) (*extraction.ExtractedStream, *StartupChunk, error) {
	videoID = strings.TrimSpace(videoID)
	if videoID == "" {
		return nil, nil, errors.New("missing video ID")
	}
	if c == nil || c.currentExtractor() == nil {
		return nil, nil, errors.New("YouTube Music stream extractor is unavailable")
	}

	mergedExcluded := c.mergedExclusions(videoID, excludedClients)
	if cached := c.cachedStream(videoID, mergedExcluded); cached != nil {
		return cached, nil, nil
	}

	if len(excludedClients) > 0 {
		return c.resolveAudioStreamUncached(ctx, videoID, excludedClients, mergedExcluded, wantHead)
	}

	// Coalesce concurrent resolves for the same videoID so preload + play share one request.
	c.streamMu.Lock()
	if fl, ok := c.inFlightResolves[videoID]; ok {
		fl.waiters++
		if wantHead {
			fl.wantHeadWaiters++
		}
		c.streamMu.Unlock()
		return c.awaitResolveFlight(ctx, videoID, fl, wantHead)
	}
	if c.inFlightResolves == nil {
		c.inFlightResolves = make(map[string]*resolveFlight, 4)
	}
	flightCtx, flightCancel := context.WithTimeout(context.Background(), coalescedResolveTimeout)
	fl := &resolveFlight{
		done:    make(chan struct{}),
		waiters: 1,
		cancel:  flightCancel,
	}
	if wantHead {
		fl.wantHeadWaiters = 1
	}
	c.inFlightResolves[videoID] = fl
	c.streamMu.Unlock()

	go func() {
		defer flightCancel()
		stream, head, err := c.resolveAudioStreamUncached(flightCtx, videoID, nil, mergedExcluded, wantHead)
		c.streamMu.Lock()
		fl.stream = stream
		fl.err = err
		if err == nil && head != nil && fl.wantHeadWaiters > 0 {
			fl.head = head
			head = nil
		}
		if c.inFlightResolves[videoID] == fl {
			delete(c.inFlightResolves, videoID)
		}
		close(fl.done)
		c.streamMu.Unlock()
		if head != nil {
			head.Close()
		}
	}()

	return c.awaitResolveFlight(ctx, videoID, fl, wantHead)
}

func (c *Client) awaitResolveFlight(ctx context.Context, videoID string, fl *resolveFlight, wantHead bool) (*extraction.ExtractedStream, *StartupChunk, error) {
	select {
	case <-fl.done:
		c.streamMu.Lock()
		if fl.err != nil {
			err := fl.err
			c.streamMu.Unlock()
			return nil, nil, err
		}
		var head *StartupChunk
		if wantHead && fl.head != nil {
			head = fl.head
			fl.head = nil
		}
		stream := cloneExtractedStream(fl.stream)
		c.streamMu.Unlock()
		return stream, head, nil
	case <-ctx.Done():
		c.streamMu.Lock()
		fl.waiters--
		if wantHead {
			fl.wantHeadWaiters--
			if fl.wantHeadWaiters <= 0 && fl.head != nil {
				fl.head.Close()
				fl.head = nil
			}
		}
		if fl.waiters <= 0 && c.inFlightResolves[videoID] == fl {
			delete(c.inFlightResolves, videoID)
			fl.cancel()
		}
		c.streamMu.Unlock()
		return nil, nil, ctx.Err()
	}
}

func isAgeRestrictedError(err error) bool {
	var resolveErr *extraction.StreamResolveError
	return errors.As(err, &resolveErr) && resolveErr.Reason == extraction.ReasonAgeRestricted
}

func (c *Client) resolveAudioStreamUncached(ctx context.Context, videoID string, callerExcluded, excludedClients map[string]bool, wantHead bool) (*extraction.ExtractedStream, *StartupChunk, error) {
	ext := c.currentExtractor()
	if ext == nil {
		return nil, nil, errors.New("YouTube Music stream extractor is unavailable")
	}
	hints := extraction.DefaultContentHints()
	hints.AllowHLS = false
	hints.WantVideo = false

	// Ensure visitorData is populated before extraction so VISIONOS_0_1 is eligible.
	if c.it != nil && strings.TrimSpace(c.it.VisitorData()) == "" {
		vdCtx, vdCancel := context.WithTimeout(ctx, freshVisitorDataTimeout)
		_, _ = c.it.FetchFreshVisitorData(vdCtx)
		vdCancel()
		if ctx.Err() != nil {
			return nil, nil, ctx.Err()
		}
	}

	signedOut := !c.hasSessionCookie()
	trySignedIn := !signedOut && c.shouldTrySignedInFirst(excludedClients)
	c.streamMu.Lock()
	hedgeDelay := c.hedgeDelay
	c.streamMu.Unlock()

	hedgeProfile := ""
	if hedgeDelay > 0 {
		if trySignedIn {
			if !isOverrideExcluded(excludedClients, hedgeClientProfile, "VISIONOS") {
				hedgeProfile = hedgeClientProfile
			}
		} else {
			if !isOverrideExcluded(excludedClients, hedgeClientProfileAlt, "VISIONOS") {
				hedgeProfile = hedgeClientProfileAlt
			}
		}
	}

	stream, head, err := c.resolvePrimaryWithHedge(ctx, ext, videoID, hints, excludedClients, trySignedIn, hedgeProfile, hedgeDelay, wantHead)
	if err == nil && stream != nil {
		c.storeCachedStream(videoID, stream)
		return cloneExtractedStream(stream), head, nil
	}
	head.Close()
	if ctx.Err() != nil {
		return nil, nil, ctx.Err()
	}
	if c.it != nil && shouldRecoverResolveError(err) {
		recStream, recHead, recErr := c.recoverAudioStream(ctx, videoID, hints, callerExcluded, excludedClients, err, wantHead)
		if recErr == nil && recStream != nil {
			c.storeCachedStream(videoID, recStream)
			return cloneExtractedStream(recStream), recHead, nil
		}
		recHead.Close()
		if ctx.Err() != nil {
			return nil, nil, ctx.Err()
		}
	}
	return nil, nil, err
}

type hedgeResult struct {
	stream  *extraction.ExtractedStream
	head    *StartupChunk
	err     error
	isHedge bool
}

func (c *Client) resolvePrimaryWithHedge(
	ctx context.Context,
	ext *extraction.InnerTubeExtractor,
	videoID string,
	hints extraction.ContentHints,
	excludedClients map[string]bool,
	trySignedIn bool,
	hedgeProfile string,
	hedgeDelay time.Duration,
	wantHead bool,
) (*extraction.ExtractedStream, *StartupChunk, error) {
	runPrimary := func(pCtx context.Context) (*extraction.ExtractedStream, *StartupChunk, error) {
		localExcl := maps.Clone(excludedClients)
		if trySignedIn {
			if c.isAutoScopeEnabled() && c.IsAuthenticated() {
				c.EnsureSessionScope(pCtx)
				if pCtx.Err() != nil {
					return nil, nil, pCtx.Err()
				}
			}
			signedHints := hints
			signedHints.PlaybackClientOverrideID = signedInStreamProfile
			stream, head, err := c.extractAndProbe(pCtx, ext, videoID, signedHints, localExcl, wantHead)
			if err == nil {
				return stream, head, nil
			}
			head.Close()
			if pCtx.Err() != nil {
				return nil, nil, pCtx.Err()
			}
			if !errors.Is(err, innertubex.ErrSessionChanged) {
				profile := signedInStreamProfile
				var unsupported *UnsupportedStreamError
				if errors.As(err, &unsupported) && unsupported.ProfileID != "" {
					profile = unsupported.ProfileID
				}
				c.ReportStreamPlayable(profile, false)
			}
		}

		// Prefer direct streams before SABR regardless of sign-in status: without a PO token,
		// WEB_REMIX_SABR can stall around ~60-80s with attestation-required status.
		stream, head, err := c.extractAutoProbed(pCtx, ext, videoID, hints, localExcl, true, wantHead)
		if errors.Is(err, innertubex.ErrSessionChanged) && pCtx.Err() == nil {
			head.Close()
			curExt := c.currentExtractor()
			stream, head, err = c.extractAutoProbed(pCtx, curExt, videoID, hints, localExcl, true, wantHead)
		}
		return stream, head, err
	}

	if hedgeProfile == "" || hedgeDelay <= 0 {
		return runPrimary(ctx)
	}

	primaryCtx, cancelPrimary := context.WithCancel(ctx)
	hedgeCtx, cancelHedge := context.WithCancel(ctx)
	defer cancelPrimary()
	defer cancelHedge()

	resCh := make(chan hedgeResult, 2)
	var winMu sync.Mutex
	raceEnded := false
	deliver := func(r hedgeResult) {
		winMu.Lock()
		if raceEnded {
			winMu.Unlock()
			r.head.Close()
			return
		}
		resCh <- r
		winMu.Unlock()
	}
	defer func() {
		winMu.Lock()
		raceEnded = true
		for {
			select {
			case r := <-resCh:
				r.head.Close()
			default:
				winMu.Unlock()
				return
			}
		}
	}()

	go func() {
		s, head, err := runPrimary(primaryCtx)
		deliver(hedgeResult{stream: s, head: head, err: err, isHedge: false})
	}()

	hedgeStarted := false
	startHedge := func() {
		if hedgeStarted {
			return
		}
		hedgeStarted = true
		go func() {
			ovHints := hints
			ovHints.AllowSabr = false
			ovHints.PlaybackClientOverrideID = hedgeProfile
			s, head, err := c.extractAndProbe(hedgeCtx, ext, videoID, ovHints, maps.Clone(excludedClients), wantHead)
			deliver(hedgeResult{stream: s, head: head, err: err, isHedge: true})
		}()
	}

	timer := time.NewTimer(hedgeDelay)
	defer timer.Stop()

	var (
		primaryErr  error
		primaryDone bool
		hedgeDone   bool
	)
	for {
		select {
		case <-ctx.Done():
			return nil, nil, ctx.Err()
		case <-timer.C:
			if !primaryDone {
				startHedge()
			}
		case res := <-resCh:
			if res.err == nil && res.stream != nil {
				cancelPrimary()
				cancelHedge()
				return res.stream, res.head, nil
			}
			res.head.Close()
			if !res.isHedge {
				primaryDone = true
				primaryErr = res.err
				if isAgeRestrictedError(primaryErr) {
					cancelHedge()
					return nil, nil, primaryErr
				}
				if !hedgeStarted {
					if !timer.Stop() {
						select {
						case <-timer.C:
						default:
						}
					}
					startHedge()
				}
			} else {
				hedgeDone = true
			}
			if primaryDone && hedgeDone {
				return nil, nil, primaryErr
			}
		}
	}
}

func (c *Client) extractAndProbe(
	ctx context.Context,
	ext *extraction.InnerTubeExtractor,
	videoID string,
	hints extraction.ContentHints,
	excluded map[string]bool,
	wantHead bool,
) (*extraction.ExtractedStream, *StartupChunk, error) {
	maxAttempts := 1
	if hints.PlaybackClientOverrideID == "" {
		maxAttempts = maxProbeRetries
	}
	localExcl := maps.Clone(excluded)
	ipv4TrialDone := false
	var lastErr error
	for attempt := 0; attempt < maxAttempts; {
		stream, err := extractValidated(ctx, ext, videoID, hints, localExcl)
		if err != nil {
			var unsupported *UnsupportedStreamError
			if hints.PlaybackClientOverrideID == "" && errors.As(err, &unsupported) && unsupported.ProfileID != "" && !localExcl[unsupported.ProfileID] {
				if localExcl == nil {
					localExcl = make(map[string]bool, 2)
				}
				localExcl[unsupported.ProfileID] = true
				lastErr = err
				attempt++
				continue
			}
			return nil, nil, err
		}
		outcome, statusCode, head, pErr := c.probeStreamWithHead(ctx, stream, wantHead)
		if outcome == probeOK {
			return stream, head, nil
		}
		head.Close()
		if ctx.Err() != nil {
			return nil, nil, ctx.Err()
		}
		// BitChord-style IPv4 trial: on the first HTTP 403, re-mint a fresh URL
		// with the same client over IPv4 before excluding it.
		if outcome == probeRefused && statusCode == http.StatusForbidden && !ipv4TrialDone && c.noteMediaForbiddenChanged() && ctx.Err() == nil {
			ipv4TrialDone = true
			c.CloseIdleConnections()
			lastErr = pErr
			continue
		}
		if outcome == probeRefused {
			c.ReportStreamRefused(videoID, stream.ProfileID, statusCode)
		}
		if stream.ProfileID != "" {
			if localExcl == nil {
				localExcl = make(map[string]bool, 2)
			}
			localExcl[stream.ProfileID] = true
		}
		lastErr = pErr
		if lastErr == nil {
			lastErr = fmt.Errorf("stream probe failed with HTTP %d", statusCode)
		}
		attempt++
	}
	return nil, nil, lastErr
}

func (c *Client) probeStream(ctx context.Context, stream *extraction.ExtractedStream) (probeOutcome, int, error) {
	outcome, statusCode, head, err := c.probeStreamWithHead(ctx, stream, false)
	head.Close()
	return outcome, statusCode, err
}

func (c *Client) probeStreamWithHead(ctx context.Context, stream *extraction.ExtractedStream, wantHead bool) (probeOutcome, int, *StartupChunk, error) {
	c.streamMu.Lock()
	enabled := c.probeEnabled
	c.streamMu.Unlock()
	if !enabled || stream == nil || stream.SabrBootstrap != nil {
		return probeOK, 0, nil, nil
	}
	if !wantHead {
		outcome, statusCode, err := c.probeStreamOnce(ctx, stream)
		return outcome, statusCode, nil, err
	}

	headCtx, cancelHead := context.WithCancel(ctx)
	headCh := make(chan *StartupChunk, 1)
	go func() {
		headCh <- c.prefetchStartupChunk(headCtx, stream)
	}()

	outcome, statusCode, pErr := c.probeStreamOnce(ctx, stream)
	if outcome != probeOK {
		cancelHead()
		go func() { (<-headCh).Close() }()
		return outcome, statusCode, nil, pErr
	}

	waitTimer := time.NewTimer(startupHeadWaitAfterProbe)
	defer waitTimer.Stop()
	select {
	case sc := <-headCh:
		cancelHead()
		return probeOK, statusCode, sc, nil
	case <-waitTimer.C:
		cancelHead()
		go func() { (<-headCh).Close() }()
		return probeOK, statusCode, nil, nil
	case <-ctx.Done():
		cancelHead()
		go func() { (<-headCh).Close() }()
		return probeOK, statusCode, nil, nil
	}
}

func startupChunkSizeFor(stream *extraction.ExtractedStream) int64 {
	chunkSize := defaultStartupChunkSize
	if stream != nil && stream.RangeChunkSizeBytes > 0 {
		chunkSize = stream.RangeChunkSizeBytes
		if chunkSize < minStartupChunkSize {
			chunkSize = minStartupChunkSize
		}
		if chunkSize > maxStartupChunkSize {
			chunkSize = maxStartupChunkSize
		}
	}
	if stream != nil {
		if hostCap := RangeChunkBytesFor(stream.AudioURL); hostCap > 0 && chunkSize > hostCap {
			chunkSize = hostCap
		}
	}
	return chunkSize
}

func parseHeaderContentRangeStart(hdr string) (int64, bool) {
	hdr = strings.TrimSpace(hdr)
	if !strings.HasPrefix(strings.ToLower(hdr), "bytes ") {
		return 0, false
	}
	rangePart, _, _ := strings.Cut(hdr[6:], "/")
	startStr, _, ok := strings.Cut(strings.TrimSpace(rangePart), "-")
	if !ok || startStr == "" || startStr == "*" {
		return 0, false
	}
	n, err := strconv.ParseInt(strings.TrimSpace(startStr), 10, 64)
	if err != nil || n < 0 {
		return 0, false
	}
	return n, true
}

func parseHeaderContentRangeTotal(hdr string) (int64, bool) {
	hdr = strings.TrimSpace(hdr)
	if !strings.HasPrefix(strings.ToLower(hdr), "bytes ") {
		return 0, false
	}
	_, totalStr, ok := strings.Cut(hdr, "/")
	if !ok || totalStr == "*" || totalStr == "" {
		return 0, false
	}
	n, err := strconv.ParseInt(strings.TrimSpace(totalStr), 10, 64)
	if err != nil || n <= 0 {
		return 0, false
	}
	return n, true
}

func (c *Client) prefetchStartupChunk(ctx context.Context, stream *extraction.ExtractedStream) *StartupChunk {
	if stream == nil || stream.SabrBootstrap != nil {
		return nil
	}
	rawURL := strings.TrimSpace(stream.AudioURL)
	if rawURL == "" {
		return nil
	}
	var total int64
	if stream.ContentLengthBytes != nil && *stream.ContentLengthBytes > 0 {
		total = *stream.ContentLengthBytes
	} else {
		total = ContentLengthFromURL(rawURL)
	}
	chunkSize := startupChunkSizeFor(stream)
	end := chunkSize - 1
	if total > 0 && total-1 < end {
		end = total - 1
	}

	reqCtx, reqCancel := context.WithCancel(context.Background())
	stopWatch := context.AfterFunc(ctx, reqCancel)
	var timedOut atomic.Bool
	timer := time.AfterFunc(probeTimeout, func() {
		timedOut.Store(true)
		reqCancel()
	})
	fail := func(body io.ReadCloser) *StartupChunk {
		timer.Stop()
		stopWatch()
		if body != nil {
			_ = body.Close()
		}
		reqCancel()
		return nil
	}

	hc := &http.Client{}
	if c.streamHC != nil {
		cp := *c.streamHC
		hc = &cp
	}
	hc.CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}
	headers := MediaHeadersFor(stream)
	cur := rawURL
	var (
		resp     *http.Response
		redirCT  string
		redirSrc string
		redirBR  int
	)
	for range probeMaxRedirects {
		if !IsAllowedMediaURL(cur) {
			return fail(nil)
		}
		req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, cur, nil)
		if err != nil {
			return fail(nil)
		}
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		req.Header.Set("Range", fmt.Sprintf("bytes=0-%d", end))
		resp, err = hc.Do(req)
		if err != nil {
			return fail(nil)
		}
		if resp.StatusCode < 300 || resp.StatusCode >= 400 {
			break
		}
		if ct := strings.TrimSpace(resp.Header.Get("Content-Type")); ct != "" {
			redirCT = ct
		}
		if src := strings.TrimSpace(resp.Header.Get("X-Source")); src != "" {
			redirSrc = src
		}
		if raw := strings.TrimSpace(resp.Header.Get("X-Bitrate")); raw != "" {
			if v, pErr := strconv.Atoi(raw); pErr == nil && v > 0 {
				redirBR = v
			}
		}
		loc := resp.Header.Get("Location")
		_ = resp.Body.Close()
		resp = nil
		if loc == "" {
			return fail(nil)
		}
		base, err := url.Parse(cur)
		if err != nil {
			return fail(nil)
		}
		rel, err := url.Parse(loc)
		if err != nil {
			return fail(nil)
		}
		cur = base.ResolveReference(rel).String()
	}
	if resp == nil {
		return fail(nil)
	}

	if resp.StatusCode == http.StatusOK {
		timer.Stop()
		if timedOut.Load() || !stopWatch() {
			_ = resp.Body.Close()
			reqCancel()
			return nil
		}
		return &StartupChunk{
			AudioURL:    stream.AudioURL,
			ResolvedURL: cur,
			StatusCode:  http.StatusOK,
			Header:      resp.Header.Clone(),
			RedirectCT:  redirCT,
			RedirectSrc: redirSrc,
			RedirectBR:  redirBR,
			ChunkSize:   chunkSize,
			Body:        resp.Body,
			Cancel:      reqCancel,
		}
	}
	if resp.StatusCode != http.StatusPartialContent {
		return fail(resp.Body)
	}
	ct := strings.ToLower(strings.TrimSpace(resp.Header.Get("Content-Type")))
	if ct != "" && !strings.HasPrefix(ct, "audio/") {
		return fail(resp.Body)
	}
	if crStart, ok := parseHeaderContentRangeStart(resp.Header.Get("Content-Range")); ok && crStart != 0 {
		return fail(resp.Body)
	}
	if crTotal, ok := parseHeaderContentRangeTotal(resp.Header.Get("Content-Range")); ok && crTotal > 0 {
		total = crTotal
	}
	wantHead := StartupChunkTargetBytes
	if total > 0 && total < wantHead {
		wantHead = total
	}
	head := make([]byte, wantHead)
	n, rErr := io.ReadFull(resp.Body, head)
	if rErr != nil {
		shortComplete := (rErr == io.EOF || rErr == io.ErrUnexpectedEOF) && total > 0 && int64(n) == total && n > 0
		if !shortComplete {
			return fail(resp.Body)
		}
	}
	timer.Stop()
	if timedOut.Load() || !stopWatch() {
		_ = resp.Body.Close()
		reqCancel()
		return nil
	}
	return &StartupChunk{
		AudioURL:    stream.AudioURL,
		ResolvedURL: cur,
		StatusCode:  http.StatusPartialContent,
		Header:      resp.Header.Clone(),
		RedirectCT:  redirCT,
		RedirectSrc: redirSrc,
		RedirectBR:  redirBR,
		ChunkSize:   chunkSize,
		Head:        head[:n],
		Body:        resp.Body,
		Cancel:      reqCancel,
	}
}

func (c *Client) probeStreamOnce(ctx context.Context, stream *extraction.ExtractedStream) (probeOutcome, int, error) {
	rawURL := strings.TrimSpace(stream.AudioURL)
	if rawURL == "" {
		return probeRefused, 0, errors.New("empty audio URL")
	}
	var total int64
	if stream.ContentLengthBytes != nil && *stream.ContentLengthBytes > 0 {
		total = *stream.ContentLengthBytes
	} else {
		total = ContentLengthFromURL(rawURL)
	}
	start := int64(0)
	if total > probeAuthBoundaryBytes+probeReadBytes {
		start = probeAuthBoundaryBytes
	}
	span := RangeChunkBytesFor(rawURL)
	if span <= 0 {
		span = mediaRangeBytes
	}
	if stream.RangeChunkSizeBytes >= 128*1024 && stream.RangeChunkSizeBytes < span {
		span = stream.RangeChunkSizeBytes
	}
	end := start + span - 1
	if total > 0 && end >= total {
		end = total - 1
	}

	probeCtx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()

	hc := &http.Client{}
	if c.streamHC != nil {
		cp := *c.streamHC
		hc = &cp
	}
	hc.CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}
	headers := MediaHeadersFor(stream)
	cur := rawURL
	var resp *http.Response
	for range probeMaxRedirects {
		if !IsAllowedMediaURL(cur) {
			return probeRefused, 0, errors.New("disallowed media URL")
		}
		req, err := http.NewRequestWithContext(probeCtx, http.MethodGet, cur, nil)
		if err != nil {
			return probeTransient, 0, err
		}
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", start, end))
		resp, err = hc.Do(req)
		if err != nil {
			if ctx.Err() != nil {
				return probeTransient, 0, ctx.Err()
			}
			return probeTransient, 0, err
		}
		if resp.StatusCode < 300 || resp.StatusCode >= 400 {
			break
		}
		loc := resp.Header.Get("Location")
		_ = resp.Body.Close()
		resp = nil
		if loc == "" {
			return probeTransient, 0, errors.New("redirect missing Location")
		}
		base, err := url.Parse(cur)
		if err != nil {
			return probeTransient, 0, err
		}
		rel, err := url.Parse(loc)
		if err != nil {
			return probeTransient, 0, err
		}
		cur = base.ResolveReference(rel).String()
	}
	if resp == nil {
		return probeTransient, 0, errors.New("too many media redirects")
	}
	defer resp.Body.Close()

	status := resp.StatusCode
	switch status {
	case http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound, http.StatusGone:
		return probeRefused, status, fmt.Errorf("media probe HTTP %d", status)
	case http.StatusOK, http.StatusPartialContent:
	default:
		return probeTransient, status, fmt.Errorf("media probe HTTP %d", status)
	}
	ct := strings.ToLower(strings.TrimSpace(resp.Header.Get("Content-Type")))
	if ct != "" && !strings.HasPrefix(ct, "audio/") {
		return probeRefused, status, fmt.Errorf("media probe non-audio content-type %q", ct)
	}
	expectedRem := int64(0)
	if total > 0 && start < total {
		expectedRem = total - start
	}
	var buf [probeReadBytes]byte
	readStart := time.Now()
	n, rErr := io.ReadFull(resp.Body, buf[:])
	readElapsed := time.Since(readStart)
	if rErr == nil {
		if readElapsed > probeMaxBodyReadDuration {
			return probeTransient, status, fmt.Errorf("media probe body too slow (%s)", readElapsed.Round(time.Millisecond))
		}
		return probeOK, status, nil
	}
	if (rErr == io.EOF || rErr == io.ErrUnexpectedEOF) && expectedRem > 0 && int64(n) >= expectedRem && n > 0 {
		return probeOK, status, nil
	}
	if n == 0 && (rErr == io.EOF || rErr == io.ErrUnexpectedEOF) {
		return probeRefused, status, errors.New("media probe empty body")
	}
	return probeTransient, status, rErr
}

func extractValidated(
	ctx context.Context,
	ext *extraction.InnerTubeExtractor,
	videoID string,
	hints extraction.ContentHints,
	excluded map[string]bool,
) (*extraction.ExtractedStream, error) {
	stream, err := ext.Extract(ctx, videoID, hints, excluded, extraction.AudioQualityMP4, "")
	if err != nil {
		return nil, err
	}
	if err := validateAudioStream(stream, videoID); err != nil {
		return nil, err
	}
	return stream, nil
}

func (c *Client) extractAutoProbed(
	ctx context.Context,
	ext *extraction.InnerTubeExtractor,
	videoID string,
	hints extraction.ContentHints,
	excluded map[string]bool,
	avoidSabrFirst bool,
	wantHead bool,
) (*extraction.ExtractedStream, *StartupChunk, error) {
	if avoidSabrFirst {
		directHints := hints
		directHints.AllowSabr = false
		firstExcluded := excluded
		if !excluded["WEB_REMIX_SABR"] {
			firstExcluded = maps.Clone(excluded)
			if firstExcluded == nil {
				firstExcluded = make(map[string]bool, 1)
			}
			firstExcluded["WEB_REMIX_SABR"] = true
		}
		stream, head, err := c.extractAndProbe(ctx, ext, videoID, directHints, firstExcluded, wantHead)
		if err == nil {
			return stream, head, nil
		}
		head.Close()
		if ctx.Err() != nil {
			return nil, nil, ctx.Err()
		}
	}
	return c.extractAndProbe(ctx, ext, videoID, hints, excluded, wantHead)
}

func shouldRecoverResolveError(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	var resolveErr *extraction.StreamResolveError
	if errors.As(err, &resolveErr) {
		switch resolveErr.Reason {
		case extraction.ReasonAgeRestricted, extraction.ReasonExplicitUnsupported, extraction.ReasonNoMusicVideo:
			return false
		}
	}
	return true
}

func isUnavailableResolveError(err error) bool {
	var resolveErr *extraction.StreamResolveError
	return errors.As(err, &resolveErr) && resolveErr.Reason == extraction.ReasonUnavailable
}

func isOverrideExcluded(excluded map[string]bool, manifestID, clientName string) bool {
	return excluded[manifestID] || excluded[clientName] || excluded[manifestID+"__nopo"] || excluded[manifestID+"__po"]
}

func (c *Client) tryFallbackOverrides(
	ctx context.Context,
	ext *extraction.InnerTubeExtractor,
	videoID string,
	targetID string,
	hints extraction.ContentHints,
	excluded map[string]bool,
	wantHead bool,
) (*extraction.ExtractedStream, *StartupChunk) {
	for _, ov := range fallbackOverrides {
		if isOverrideExcluded(excluded, ov.id, ov.clientName) {
			continue
		}
		ovHints := hints
		ovHints.PlaybackClientOverrideID = ov.id
		ovCtx, ovCancel := context.WithTimeout(ctx, fallbackOverrideTimeout)
		stream, head, err := c.extractAndProbe(ovCtx, ext, targetID, ovHints, excluded, wantHead)
		ovCancel()
		if ctx.Err() != nil {
			head.Close()
			return nil, nil
		}
		if err == nil && stream != nil {
			if targetID == videoID {
				c.resetExtractor()
			}
			return stream, head
		}
		head.Close()
	}
	return nil, nil
}

func (c *Client) recoverAudioStream(
	ctx context.Context,
	videoID string,
	hints extraction.ContentHints,
	callerExcluded map[string]bool,
	excludedClients map[string]bool,
	origErr error,
	wantHead bool,
) (*extraction.ExtractedStream, *StartupChunk, error) {
	origVD := strings.TrimSpace(c.it.VisitorData())
	iso := c.it.CreateIsolatedSession(false)
	defer iso.Close()
	iso.SetVisitorData("")
	vdCtx, vdCancel := context.WithTimeout(ctx, freshVisitorDataTimeout)
	freshVD, _ := iso.FetchFreshVisitorData(vdCtx)
	vdCancel()
	if ctx.Err() != nil {
		return nil, nil, ctx.Err()
	}
	if isUnavailableResolveError(origErr) && strings.TrimSpace(freshVD) != "" && strings.TrimSpace(freshVD) != origVD {
		c.resetExtractor()
	}

	isoExt := c.newExtractorFor(iso)
	candidates := []string{videoID}
	if isUnavailableResolveError(origErr) {
		repID, repErr := iso.CurrentMusicVideoID(ctx, videoID)
		if ctx.Err() != nil {
			return nil, nil, ctx.Err()
		}
		if repErr == nil && repID != "" && repID != videoID {
			candidates = []string{repID, videoID}
		}
	}

	for _, targetID := range candidates {
		stream, head, err := c.extractAutoProbed(ctx, isoExt, targetID, hints, excludedClients, true, wantHead)
		if err != nil && ctx.Err() != nil {
			head.Close()
			return nil, nil, ctx.Err()
		}
		if err == nil && stream != nil {
			if targetID == videoID {
				c.resetExtractor()
			}
			return stream, head, nil
		}
		head.Close()
		if s, h := c.tryFallbackOverrides(ctx, isoExt, videoID, targetID, hints, excludedClients, wantHead); s != nil {
			return s, h, nil
		}
		if ctx.Err() != nil {
			return nil, nil, ctx.Err()
		}
	}

	// If internal refusal history excluded clients the caller did not exclude,
	// switch to IPv4, drop idle sockets, and retry overrides with caller exclusions only.
	if len(excludedClients) > len(callerExcluded) {
		c.noteMediaForbiddenChanged()
		c.CloseIdleConnections()
		for _, targetID := range candidates {
			if s, h := c.tryFallbackOverrides(ctx, isoExt, videoID, targetID, hints, callerExcluded, wantHead); s != nil {
				return s, h, nil
			}
			if ctx.Err() != nil {
				return nil, nil, ctx.Err()
			}
		}
	}

	// Final fallback: refresh session scope and try authenticated/uploaded routes.
	if c.IsAuthenticated() {
		_, _ = c.RefreshSessionScope(ctx, false)
		if ctx.Err() != nil {
			return nil, nil, ctx.Err()
		}
		authIso := c.it.CreateIsolatedSession(true)
		defer authIso.Close()
		authExt := c.newExtractorFor(authIso)
		uploaded := true
		authAttempts := []struct {
			id       string
			uploaded bool
		}{
			{id: signedInStreamProfile, uploaded: true},
			{id: "TVHTML5_DOWNGRADED", uploaded: false},
			{id: signedInStreamProfile, uploaded: false},
		}
		for _, a := range authAttempts {
			if isOverrideExcluded(callerExcluded, a.id, a.id) {
				continue
			}
			aHints := hints
			aHints.PlaybackClientOverrideID = a.id
			if a.uploaded {
				aHints.IsUploaded = &uploaded
			}
			aCtx, aCancel := context.WithTimeout(ctx, fallbackOverrideTimeout)
			stream, head, err := c.extractAndProbe(aCtx, authExt, videoID, aHints, callerExcluded, wantHead)
			aCancel()
			if ctx.Err() != nil {
				head.Close()
				return nil, nil, ctx.Err()
			}
			if err == nil && stream != nil {
				c.resetExtractor()
				return stream, head, nil
			}
			head.Close()
		}
	}

	return nil, nil, origErr
}

func (c *Client) hasSessionCookie() bool {
	return c != nil && c.it != nil && strings.TrimSpace(c.it.SessionSnapshot().Cookie) != ""
}

func isSignedInProfile(profileID string) bool {
	profileID = strings.TrimSpace(profileID)
	return profileID == signedInStreamProfile || strings.HasPrefix(profileID, signedInStreamProfile+"__")
}

func (c *Client) shouldTrySignedInFirst(excludedClients map[string]bool) bool {
	if c == nil || c.extractor == nil || !c.hasSessionCookie() {
		return false
	}
	c.streamMu.Lock()
	paused := time.Now().Before(c.signedInPausedUntil)
	c.streamMu.Unlock()
	if paused {
		return false
	}
	for profile := range excludedClients {
		if isSignedInProfile(profile) {
			return false
		}
	}
	return true
}

// ReportStreamPlayable records whether a WEB_REMIX stream actually opened and played.
// Repeated failures temporarily pause signed-in-first resolution to avoid paying for it on every track.
func (c *Client) ReportStreamPlayable(profileID string, playable bool) {
	if c == nil || !isSignedInProfile(profileID) {
		return
	}
	c.streamMu.Lock()
	defer c.streamMu.Unlock()
	if playable {
		c.signedInFailures = 0
		return
	}
	c.signedInFailures++
	if c.signedInFailures >= signedInFailureLimit {
		c.signedInFailures = 0
		c.signedInPausedUntil = time.Now().Add(signedInPause)
	}
}

func validateAudioStream(stream *extraction.ExtractedStream, videoID string) error {
	if stream == nil {
		return fmt.Errorf("no stream returned for %s", videoID)
	}
	if reason, codec := unsupportedAudioStreamReason(stream); reason != "" {
		return &UnsupportedStreamError{
			ProfileID:  stream.ProfileID,
			ClientName: stream.ClientName,
			Codec:      codec,
			Reason:     reason,
		}
	}
	if stream.SabrBootstrap == nil && strings.TrimSpace(stream.AudioURL) == "" {
		return fmt.Errorf("empty audio stream URL for %s", videoID)
	}
	return nil
}

func unsupportedAudioStreamReason(stream *extraction.ExtractedStream) (reason, codec string) {
	mime := baseAudioMimeType(stream.MimeType)
	switch mime {
	case "application/x-mpegurl", "application/vnd.apple.mpegurl", "audio/mpegurl":
		return "HLS manifests are not supported", ""
	}
	if mime != "" && mime != "audio/mp4" && mime != "audio/m4a" && mime != "audio/x-m4a" {
		return "container " + mime, ""
	}
	codecs := strings.TrimSpace(stream.Codecs)
	if codecs == "" {
		codecs = codecsFromMime(stream.MimeType)
	}
	if codecs != "" && !audioCodecsSupported(codecs) {
		return "codec " + codecs, codecs
	}
	return "", ""
}

func baseAudioMimeType(mime string) string {
	base, _, _ := strings.Cut(mime, ";")
	return strings.ToLower(strings.TrimSpace(base))
}

func codecsFromMime(mime string) string {
	lower := strings.ToLower(mime)
	idx := strings.Index(lower, "codecs=")
	if idx < 0 {
		return ""
	}
	value := strings.TrimSpace(mime[idx+len("codecs="):])
	if value == "" {
		return ""
	}
	if value[0] == '"' || value[0] == '\'' {
		quote := value[0]
		if end := strings.IndexByte(value[1:], quote); end >= 0 {
			return value[1 : 1+end]
		}
		return strings.Trim(value[1:], `"'`)
	}
	if end := strings.IndexAny(value, "; "); end >= 0 {
		value = value[:end]
	}
	return strings.Trim(value, `"'`)
}

func audioCodecsSupported(codecs string) bool {
	for _, raw := range strings.Split(codecs, ",") {
		codec := strings.ToLower(strings.TrimSpace(raw))
		if codec == "" {
			continue
		}
		if !isAACLCCodec(codec) {
			return false
		}
	}
	return true
}

func isAACLCCodec(codec string) bool {
	rest, ok := strings.CutPrefix(codec, "mp4a.40.")
	if !ok {
		return false
	}
	objectType, err := strconv.Atoi(rest)
	return err == nil && objectType == 2
}

// IsAllowedMediaURL verifies that a media URL or redirect target uses HTTPS on a YouTube/GoogleVideo host.
func IsAllowedMediaURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	host := strings.ToLower(u.Hostname())
	port := u.Port()
	isHost := host == "googlevideo.com" || strings.HasSuffix(host, ".googlevideo.com") ||
		host == "youtube.com" || strings.HasSuffix(host, ".youtube.com")
	return strings.EqualFold(u.Scheme, "https") &&
		(port == "" || port == "443") &&
		u.User == nil &&
		isHost &&
		u.EscapedPath() == "/videoplayback"
}
