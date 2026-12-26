package ytmusic

import (
	"context"
	"net/http"
	"regexp"
	"strings"
	"sync"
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
	it             *innertubex.InnerTube
	playerCfgStore *cipher.RemotePlayerConfigStore
	cipherSvc      *cipher.Service
	extractor      *extraction.InnerTubeExtractor

	streamMu            sync.Mutex
	signedInFailures    int
	signedInPausedUntil time.Time
}

// NewClientWithHTTP creates a YouTube Music client using the supplied HTTP client
// for API requests (useful for custom transports and tests).
func NewClientWithHTTP(hc *http.Client) *Client {
	return newClientWithHTTP(hc)
}

// NewClient creates a new YouTube Music client backed by innertubex.
func NewClient() *Client {
	apiHC := &http.Client{Timeout: 30 * time.Second}
	var tr *http.Transport
	if dt, ok := http.DefaultTransport.(*http.Transport); ok {
		tr = dt.Clone()
	} else {
		tr = &http.Transport{}
	}
	tr.ResponseHeaderTimeout = 20 * time.Second
	tr.TLSHandshakeTimeout = 10 * time.Second
	tr.IdleConnTimeout = 90 * time.Second
	streamHC := &http.Client{Transport: tr}
	it := innertubex.New(apiHC)
	store := cipher.NewRemotePlayerConfigStore(apiHC, nil)
	cipherSvc := cipher.NewService(apiHC, store)
	ext := extraction.NewInnerTubeExtractor(
		extraction.NewYtConfigParser(apiHC, it, store, cipherSvc, nil),
		cipherSvc,
		it,
	)
	return &Client{
		apiHC:          apiHC,
		streamHC:       streamHC,
		it:             it,
		playerCfgStore: store,
		cipherSvc:      cipherSvc,
		extractor:      ext,
	}
}

func (c *Client) newExtractorFor(it *innertubex.InnerTube) *extraction.InnerTubeExtractor {
	return extraction.NewInnerTubeExtractor(
		extraction.NewYtConfigParser(c.apiHC, it, c.playerCfgStore, c.cipherSvc, nil),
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

// Prewarm primes player bootstrap configs and cipher state in the background.
func (c *Client) Prewarm(ctx context.Context) {
	ext := c.currentExtractor()
	if ext == nil {
		return
	}
	_ = ext.Prewarm(ctx)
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
