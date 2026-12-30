package ytmusic

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/miukyo/innertubex"
	"github.com/miukyo/innertubex/cipher"
	"github.com/miukyo/innertubex/extraction"
	"github.com/miukyo/innertubex/utils"

	"takt/internal/domain"
)

var (
	rawVideoIDRe = regexp.MustCompile(`^[a-zA-Z0-9_-]{11}$`)
	rawEntityRe  = regexp.MustCompile(`^[a-zA-Z0-9_-]+$`)
)

// Client wraps innertubex for browsing, searching, lyrics, and stream extraction.
type Client struct {
	apiHC          *http.Client
	streamHC       *http.Client
	sharedTr       *http.Transport
	addrFamily     *addressFamilyController
	it             *innertubex.InnerTube
	playerCfgStore *cipher.RemotePlayerConfigStore
	cipherSvc      *cipher.Service
	ytCfgParser    *extraction.YtConfigParserImpl
	extractor      *extraction.InnerTubeExtractor

	stsMu         sync.Mutex
	stsInFlight   bool
	stsWait       chan struct{}
	cachedSTS     int
	cachedSTSAt   time.Time
	lastSTSFailAt time.Time

	lastAuthChangedAtMs atomic.Int64

	trackMetaMu sync.Mutex
	atrByCPN    map[string]atrTrackingMeta
	usedCPNs    map[string]time.Time

	streamMu            sync.Mutex
	signedInFailures    int
	signedInPausedUntil time.Time
	probeEnabled        bool
	hedgeDelay          time.Duration
	resolvedCache       map[string]cachedResolvedStream
	refusedProfiles     map[string]map[string]time.Time
	inFlightResolves    map[string]*resolveFlight

	scopeMu              sync.Mutex
	scopeInFlight        bool
	scopeWait            chan struct{}
	lastScopeOK          bool
	lastScopeRefreshAt   time.Time
	scopeSyncedCookie    string
	scopeAttemptedCookie string
	autoScopeEnabled     bool
	onSessionRefreshed   func(cookie, dataSyncID, delegatedSessionID, authUser string)
}

// NewClientWithHTTP creates a YouTube Music client using the supplied HTTP client
// for API requests (useful for custom transports and tests).
func NewClientWithHTTP(hc *http.Client) *Client {
	return newClientWithHTTP(hc)
}

// NewClient creates a new YouTube Music client backed by innertubex.
func NewClient() *Client {
	af := newAddressFamilyController()
	tr := newSharedTransport(af)
	apiHC := &http.Client{Transport: tr, Timeout: 30 * time.Second}
	streamHC := &http.Client{Transport: tr}
	it := innertubex.New(apiHC)
	store := cipher.NewRemotePlayerConfigStore(apiHC, nil)
	cipherSvc := cipher.NewService(apiHC, store)
	cfgParser := extraction.NewYtConfigParser(apiHC, it, store, cipherSvc, nil)
	ext := extraction.NewInnerTubeExtractor(
		cfgParser,
		cipherSvc,
		it,
	)
	return &Client{
		apiHC:            apiHC,
		streamHC:         streamHC,
		sharedTr:         tr,
		addrFamily:       af,
		it:               it,
		playerCfgStore:   store,
		cipherSvc:        cipherSvc,
		ytCfgParser:      cfgParser,
		extractor:        ext,
		probeEnabled:     true,
		hedgeDelay:       defaultHedgeDelay,
		autoScopeEnabled: true,
	}
}

// CloseIdleConnections drops idle pooled sockets so stalled HTTP/2 connections redial cleanly.
func (c *Client) CloseIdleConnections() {
	if c == nil {
		return
	}
	if c.sharedTr != nil {
		c.sharedTr.CloseIdleConnections()
		return
	}
	if c.streamHC != nil {
		if tr, ok := c.streamHC.Transport.(*http.Transport); ok {
			tr.CloseIdleConnections()
		}
	}
}

func (c *Client) noteMediaForbiddenChanged() bool {
	if c == nil || c.addrFamily == nil {
		return false
	}
	if c.addrFamily.noteMediaForbidden(time.Now()) {
		c.CloseIdleConnections()
		return true
	}
	return false
}

// NoteMediaForbidden engages a temporary IPv4 preference for YouTube/GoogleVideo
// hosts after a media HTTP 403 and drops idle sockets so subsequent requests redial.
func (c *Client) NoteMediaForbidden() {
	_ = c.noteMediaForbiddenChanged()
}

// SetSessionRefreshedHandler registers a callback invoked when live session scope
// recovery updates cookies or account routing IDs.
func (c *Client) SetSessionRefreshedHandler(fn func(cookie, dataSyncID, delegatedSessionID, authUser string)) {
	if c == nil {
		return
	}
	c.scopeMu.Lock()
	c.onSessionRefreshed = fn
	c.scopeMu.Unlock()
}

func (c *Client) setAutoScope(enabled bool) {
	c.scopeMu.Lock()
	c.autoScopeEnabled = enabled
	c.scopeMu.Unlock()
}

func (c *Client) isAutoScopeEnabled() bool {
	if c == nil {
		return false
	}
	c.scopeMu.Lock()
	v := c.autoScopeEnabled
	c.scopeMu.Unlock()
	return v
}

func isHTTPAuthStatusError(err error) bool {
	if err == nil {
		return false
	}
	var httpErr *innertubex.HTTPStatusError
	if errors.As(err, &httpErr) {
		return httpErr.StatusCode == http.StatusUnauthorized || httpErr.StatusCode == http.StatusForbidden
	}
	msg := err.Error()
	return strings.Contains(msg, "HTTP 401") || strings.Contains(msg, "HTTP 403")
}

func doWithSessionRetry[T any](ctx context.Context, c *Client, fn func() (T, error)) (T, error) {
	var zero T
	if c == nil {
		return fn()
	}
	if c.isAutoScopeEnabled() && c.IsAuthenticated() {
		c.EnsureSessionScope(ctx)
	}
	sessionRetries := 0
	authRefreshed := false
	for {
		val, err := fn()
		if err == nil || ctx.Err() != nil {
			return val, err
		}
		if errors.Is(err, innertubex.ErrSessionChanged) && sessionRetries < 2 {
			sessionRetries++
			continue
		}
		if !authRefreshed && isHTTPAuthStatusError(err) && c.IsAuthenticated() {
			authRefreshed = true
			if c.refreshSessionScope(ctx) {
				continue
			}
		}
		return zero, err
	}
}

func (c *Client) newExtractorFor(it *innertubex.InnerTube) *extraction.InnerTubeExtractor {
	cfgParser := c.ytCfgParser
	if cfgParser == nil {
		cfgParser = extraction.NewYtConfigParser(c.apiHC, it, c.playerCfgStore, c.cipherSvc, nil)
	}
	return extraction.NewInnerTubeExtractor(
		cfgParser,
		c.cipherSvc,
		it,
	)
}

func (c *Client) currentExtractor() *extraction.InnerTubeExtractor {
	if c == nil {
		return nil
	}
	c.streamMu.Lock()
	ext := c.extractor
	c.streamMu.Unlock()
	return ext
}

func (c *Client) resetExtractor() {
	if c == nil || c.it == nil {
		return
	}
	c.streamMu.Lock()
	c.extractor = c.newExtractorFor(c.it)
	c.streamMu.Unlock()
}

// Prewarm primes player bootstrap configs, cipher state, session scope, and
// visitorData concurrently in the background.
func (c *Client) Prewarm(ctx context.Context) {
	if c == nil {
		return
	}
	var wg sync.WaitGroup
	if ext := c.currentExtractor(); ext != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = ext.Prewarm(ctx)
		}()
	}
	if c.isAutoScopeEnabled() && c.IsAuthenticated() {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = c.EnsureSessionScope(ctx)
		}()
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = c.resolveSignatureTimestamp(ctx, "dQw4w9WgXcQ", false)
		}()
	}
	if c.it != nil && strings.TrimSpace(c.it.VisitorData()) == "" {
		wg.Add(1)
		go func() {
			defer wg.Done()
			vdCtx, vdCancel := context.WithTimeout(ctx, freshVisitorDataTimeout)
			_, _ = c.it.FetchFreshVisitorData(vdCtx)
			vdCancel()
		}()
	}
	wg.Wait()
}

// Close releases InnerTube and cipher resources.
func (c *Client) Close() {
	if c == nil {
		return
	}
	if c.cipherSvc != nil {
		c.cipherSvc.Dispose()
	}
	if c.it != nil {
		c.it.Close()
	}
}

// StreamHTTPClient returns the HTTP client used for streaming audio without a global timeout.
func (c *Client) StreamHTTPClient() *http.Client {
	if c == nil {
		return &http.Client{}
	}
	return c.streamHC
}

// InputTarget describes what a pasted URL or raw YouTube Music ID resolves to.
type InputTarget struct {
	IsVideo bool
	VideoID string
	Route   domain.Route
}

// ParseInputURL parses a YouTube / YouTube Music URL or raw ID into a playable video or navigable route.
func ParseInputURL(raw string) (InputTarget, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return InputTarget{}, false
	}
	if parsed, ok := utils.ParseYouTubeURL(s); ok {
		switch parsed.Kind {
		case utils.KindVideo:
			return InputTarget{IsVideo: true, VideoID: parsed.ID}, true
		case utils.KindAlbum:
			if strings.HasPrefix(parsed.ID, "OLAK5uy_") {
				return InputTarget{Route: domain.Route{Kind: domain.RoutePlaylist, ID: parsed.ID, Title: "Album"}}, true
			}
			return InputTarget{Route: domain.Route{Kind: domain.RouteAlbum, ID: parsed.ID, Title: "Album"}}, true
		case utils.KindPlaylist:
			return InputTarget{Route: domain.Route{Kind: domain.RoutePlaylist, ID: parsed.ID, Title: "Playlist"}}, true
		case utils.KindArtist:
			return InputTarget{Route: domain.Route{Kind: domain.RouteArtist, ID: parsed.ID, Title: "Artist"}}, true
		}
	}
	if !rawEntityRe.MatchString(s) {
		return InputTarget{}, false
	}
	switch {
	case strings.HasPrefix(s, "MPREb_") || strings.HasPrefix(s, "MPRE"):
		return InputTarget{Route: domain.Route{Kind: domain.RouteAlbum, ID: s, Title: "Album"}}, true
	case strings.HasPrefix(s, "UC") && len(s) >= 16:
		return InputTarget{Route: domain.Route{Kind: domain.RouteArtist, ID: s, Title: "Artist"}}, true
	case strings.HasPrefix(s, "PL") || strings.HasPrefix(s, "VL") || strings.HasPrefix(s, "OLAK5uy_") || strings.HasPrefix(s, "RDCLAK"):
		return InputTarget{Route: domain.Route{Kind: domain.RoutePlaylist, ID: strings.TrimPrefix(s, "VL"), Title: "Playlist"}}, true
	case strings.HasPrefix(s, "MPSP"):
		return InputTarget{Route: domain.Route{Kind: domain.RoutePodcast, ID: s, Title: "Podcast"}}, true
	case rawVideoIDRe.MatchString(s):
		return InputTarget{IsVideo: true, VideoID: s}, true
	default:
		return InputTarget{}, false
	}
}
