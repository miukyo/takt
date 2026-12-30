package ytmusic

import (
	"context"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/http2"
)

const ipv4TrialDuration = 15 * time.Minute

// addressFamilyController tracks whether YouTube/GoogleVideo hosts should dial
// IPv4 first after a media HTTP 403 on dual-stack mobile networks (modeled on
// BitChord's YouTubeAddressFamily). If IPv4 dialing fails, it clears the pin and
// falls back immediately to the default network dialer.
type addressFamilyController struct {
	mu              sync.Mutex
	preferIPv4Until time.Time
	baseDialer      *net.Dialer
}

func newAddressFamilyController() *addressFamilyController {
	return &addressFamilyController{
		baseDialer: &net.Dialer{
			Timeout:   10 * time.Second,
			KeepAlive: 30 * time.Second,
		},
	}
}

func isYouTubeOrMediaHost(host string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	if h == "" {
		return false
	}
	if stripHost, _, err := net.SplitHostPort(h); err == nil {
		h = stripHost
	}
	h = strings.TrimSuffix(h, ".")
	for _, suffix := range []string{
		"youtube.com",
		"googlevideo.com",
		"ytimg.com",
		"googleusercontent.com",
	} {
		if h == suffix || strings.HasSuffix(h, "."+suffix) {
			return true
		}
	}
	return false
}

// noteMediaForbidden activates a temporary IPv4 preference window for YouTube
// and GoogleVideo hosts. It returns true when transitioning from default to IPv4.
func (a *addressFamilyController) noteMediaForbidden(now time.Time) bool {
	if a == nil {
		return false
	}
	a.mu.Lock()
	wasActive := now.Before(a.preferIPv4Until)
	a.preferIPv4Until = now.Add(ipv4TrialDuration)
	a.mu.Unlock()
	return !wasActive
}

func (a *addressFamilyController) shouldPreferIPv4(addr string, now time.Time) bool {
	if a == nil || !isYouTubeOrMediaHost(addr) {
		return false
	}
	a.mu.Lock()
	prefer := now.Before(a.preferIPv4Until)
	a.mu.Unlock()
	return prefer
}

func (a *addressFamilyController) clearIPv4Preference() {
	if a == nil {
		return
	}
	a.mu.Lock()
	a.preferIPv4Until = time.Time{}
	a.mu.Unlock()
}

func (a *addressFamilyController) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	if a.shouldPreferIPv4(addr, time.Now()) && (network == "tcp" || network == "tcp4" || network == "tcp6") {
		conn, err := a.baseDialer.DialContext(ctx, "tcp4", addr)
		if err == nil {
			return conn, nil
		}
		if ctx.Err() != nil {
			return nil, err
		}
		a.clearIPv4Preference()
	}
	return a.baseDialer.DialContext(ctx, network, addr)
}

func newSharedTransport(af *addressFamilyController) *http.Transport {
	tr := &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           af.DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          64,
		MaxIdleConnsPerHost:   16,
		MaxConnsPerHost:       24,
		IdleConnTimeout:       30 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 20 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
	}
	if h2, err := http2.ConfigureTransports(tr); err == nil {
		h2.ReadIdleTimeout = 10 * time.Second
		h2.PingTimeout = 5 * time.Second
		h2.StrictMaxConcurrentStreams = true
	}
	return tr
}
