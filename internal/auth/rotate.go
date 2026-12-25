package auth

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/miukyo/innertubex/models"
)

const (
	// RotationEndpoint is YouTube's account endpoint that issues fresh *PSIDTS cookies.
	RotationEndpoint = "https://accounts.youtube.com/RotateCookies"
	// RotationOrigin is the Origin/Referer expected by the rotation endpoint.
	RotationOrigin = "https://accounts.youtube.com"

	rotationPayload = `[000,"-0000000000000000000"]`

	// RotationMinInterval is the minimum delay between normal rotation requests.
	RotationMinInterval = time.Minute
	// RotationForceMinInterval is the minimum delay for forced rotation retries.
	RotationForceMinInterval = 10 * time.Second
	// RotationDefaultInterval is used when Google does not declare a rotation cadence.
	RotationDefaultInterval  = 10 * time.Minute
	rotationMaxBackoff       = 6 * time.Hour
	rotationRejectBeforeWait = 3
	rotationMaxBackoffExp    = 16
	rotationMaxResponseBytes = 64 * 1024
	rotationDefaultTimeout   = 10 * time.Second
)

var (
	rotationIntervalRe = regexp.MustCompile(`"identity\.hfcr"\s*,\s*(\d+)`)
	rotatedCookieKeys  = []string{"__Secure-1PSIDTS", "__Secure-3PSIDTS"}

	rotationRequestCookieKeys = []string{
		"SID",
		"HSID",
		"SSID",
		"APISID",
		"SAPISID",
		"LSID",
		"OSID",
		"__Secure-1PSID",
		"__Secure-3PSID",
		"__Secure-1PAPISID",
		"__Secure-3PAPISID",
		"__Secure-1PSIDTS",
		"__Secure-3PSIDTS",
		"SIDCC",
		"__Secure-1PSIDCC",
		"__Secure-3PSIDCC",
	}
)

// RotationState is the non-secret bookkeeping persisted between app launches so
// throttling and backoff survive restarts.
type RotationState struct {
	LastRotatedAtMs       int64 `json:"lastRotatedAtMs"`
	RotationIntervalMs    int64 `json:"rotationIntervalMs"`
	ConsecutiveRejections int   `json:"consecutiveRejections"`
}

// CookieRotatorOptions configures a CookieRotator.
type CookieRotatorOptions struct {
	HTTPClient *http.Client
	Endpoint   string
	Origin     string
	UserAgent  string
	StatePath  string
	Now        func() time.Time
}

// CookieRotationResult describes the outcome of one rotation attempt.
type CookieRotationResult struct {
	CookieHeader string
	Changed      map[string]string
	Interval     time.Duration
	StatusCode   int
	Rejected     bool
	NetworkError bool
	Throttled    bool
	Skipped      bool
}

// CookieRotator renews Google's rotating YouTube session cookies
// (__Secure-1PSIDTS / __Secure-3PSIDTS) before they go stale.
type CookieRotator struct {
	mu     sync.Mutex
	hc     *http.Client
	now    func() time.Time
	loaded bool

	endpoint  string
	origin    string
	userAgent string
	statePath string

	lastRotatedAt         time.Time
	rotationInterval      time.Duration
	consecutiveRejections int
}

// NewCookieRotator creates a rotator with YouTube account defaults.
func NewCookieRotator(opts CookieRotatorOptions) *CookieRotator {
	endpoint := strings.TrimSpace(opts.Endpoint)
	if endpoint == "" {
		endpoint = RotationEndpoint
	}
	origin := strings.TrimSpace(opts.Origin)
	if origin == "" {
		origin = RotationOrigin
	}
	ua := strings.TrimSpace(opts.UserAgent)
	if ua == "" {
		ua = models.ClientWebRemix.UserAgent
	}
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	hc := cloneRotationHTTPClient(opts.HTTPClient)
	return &CookieRotator{
		hc:               hc,
		now:              now,
		endpoint:         endpoint,
		origin:           origin,
		userAgent:        ua,
		statePath:        strings.TrimSpace(opts.StatePath),
		rotationInterval: RotationDefaultInterval,
	}
}

func cloneRotationHTTPClient(base *http.Client) *http.Client {
	var tr http.RoundTripper
	if base != nil {
		tr = base.Transport
	}
	return &http.Client{
		Transport: tr,
		Jar:       nil,
		Timeout:   rotationDefaultTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

// SetStatePath sets the file used to persist rotation timing state.
func (r *CookieRotator) SetStatePath(path string) {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.statePath = strings.TrimSpace(path)
	r.loaded = false
	r.lastRotatedAt = time.Time{}
	r.rotationInterval = RotationDefaultInterval
	r.consecutiveRejections = 0
	r.mu.Unlock()
}

// Interval returns the currently known rotation cadence.
func (r *CookieRotator) Interval() time.Duration {
	if r == nil {
		return RotationDefaultInterval
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.loadStateLocked()
	return r.rotationInterval
}

// Rotate renews rotating cookies in cookieHeader. When force is true, normal
// cadence throttling is bypassed, but prerequisites and rejection backoff remain.
func (r *CookieRotator) Rotate(ctx context.Context, cookieHeader string, force bool) (CookieRotationResult, error) {
	result := CookieRotationResult{CookieHeader: cookieHeader}
	if r == nil {
		result.Skipped = true
		return result, nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.rotateLocked(ctx, cookieHeader, force)
}

func (r *CookieRotator) rotateLocked(ctx context.Context, cookieHeader string, force bool) (CookieRotationResult, error) {
	result := CookieRotationResult{CookieHeader: cookieHeader}
	cookies := ParseCookieHeader(cookieHeader)
	if !HasRotationPrerequisites(cookies) {
		result.Skipped = true
		return result, nil
	}
	r.loadStateLocked()
	now := r.now()
	retryInterval := r.retryIntervalLocked(force)
	if shouldThrottleRotation(force, r.lastRotatedAt, now, retryInterval) {
		result.Throttled = true
		return result, nil
	}

	requestCookies := BuildRotationCookieHeader(cookies)
	if strings.TrimSpace(requestCookies) == "" {
		result.Skipped = true
		return result, nil
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, r.endpoint, strings.NewReader(rotationPayload))
	if err != nil {
		return result, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", r.origin)
	req.Header.Set("Referer", r.origin)
	req.Header.Set("Cookie", requestCookies)
	if r.userAgent != "" {
		req.Header.Set("User-Agent", r.userAgent)
	}

	resp, err := r.hc.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return result, ctx.Err()
		}
		r.lastRotatedAt = r.now()
		r.consecutiveRejections++
		r.persistStateLocked()
		result.NetworkError = true
		return result, nil
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, rotationMaxResponseBytes))
	result.StatusCode = resp.StatusCode
	r.lastRotatedAt = r.now()

	if resp.StatusCode != http.StatusOK {
		r.consecutiveRejections++
		r.persistStateLocked()
		result.Rejected = true
		return result, nil
	}

	r.consecutiveRejections = 0
	r.rotationInterval = parseRotationInterval(body)
	r.persistStateLocked()
	result.Interval = r.rotationInterval

	rotated := CollectRotatedCookies(resp.Header.Values("Set-Cookie"), r.now())
	changed := changedRotatedCookies(cookies, rotated)
	if len(changed) == 0 {
		return result, nil
	}
	result.Changed = changed
	result.CookieHeader = MergeCookieHeader(cookieHeader, changed)
	return result, nil
}

func (r *CookieRotator) retryIntervalLocked(force bool) time.Duration {
	if !force && r.consecutiveRejections == 0 {
		if r.rotationInterval < RotationMinInterval {
			return RotationMinInterval
		}
		return r.rotationInterval
	}
	return nextRotationBackoff(r.consecutiveRejections)
}

func nextRotationBackoff(rejections int) time.Duration {
	if rejections < rotationRejectBeforeWait {
		return RotationMinInterval
	}
	exponent := rejections - rotationRejectBeforeWait + 1
	if exponent > rotationMaxBackoffExp {
		exponent = rotationMaxBackoffExp
	}
	backoff := RotationMinInterval
	for i := 0; i < exponent; i++ {
		if backoff > rotationMaxBackoff/2 {
			return rotationMaxBackoff
		}
		backoff *= 2
	}
	if backoff > rotationMaxBackoff {
		return rotationMaxBackoff
	}
	return backoff
}

func shouldThrottleRotation(force bool, last, now time.Time, minInterval time.Duration) bool {
	if last.IsZero() || now.Before(last) {
		return false
	}
	effective := minInterval
	if force && minInterval <= RotationMinInterval && effective > RotationForceMinInterval {
		effective = RotationForceMinInterval
	}
	return now.Sub(last) < effective
}

func (r *CookieRotator) loadStateLocked() {
	if r.loaded {
		return
	}
	r.loaded = true
	r.rotationInterval = RotationDefaultInterval
	if r.statePath == "" {
		return
	}
	raw, err := os.ReadFile(r.statePath)
	if err != nil {
		return
	}
	var st RotationState
	if json.Unmarshal(raw, &st) != nil {
		return
	}
	if st.LastRotatedAtMs > 0 {
		r.lastRotatedAt = time.UnixMilli(st.LastRotatedAtMs)
	}
	if st.RotationIntervalMs > 0 {
		r.rotationInterval = time.Duration(st.RotationIntervalMs) * time.Millisecond
	}
	if st.ConsecutiveRejections > 0 {
		r.consecutiveRejections = st.ConsecutiveRejections
	}
}

func (r *CookieRotator) persistStateLocked() {
	if r.statePath == "" {
		return
	}
	st := RotationState{
		RotationIntervalMs:    r.rotationInterval.Milliseconds(),
		ConsecutiveRejections: r.consecutiveRejections,
	}
	if !r.lastRotatedAt.IsZero() {
		st.LastRotatedAtMs = r.lastRotatedAt.UnixMilli()
	}
	raw, err := json.Marshal(st)
	if err != nil {
		return
	}
	_ = writeAtomicSecure(r.statePath, raw)
}

// ParseCookieHeader parses a Cookie header into a name->value map.
func ParseCookieHeader(cookieHeader string) map[string]string {
	out := make(map[string]string)
	for _, rawPart := range strings.Split(cookieHeader, ";") {
		part := strings.TrimSpace(rawPart)
		if part == "" {
			continue
		}
		name, value, ok := strings.Cut(part, "=")
		if !ok {
			continue
		}
		name = strings.TrimSpace(name)
		value = strings.TrimSpace(value)
		if name == "" || value == "" {
			continue
		}
		if !isValidCookieToken(name, true) || !isValidCookieToken(value, false) {
			continue
		}
		out[name] = value
	}
	return out
}

// HasRotationPrerequisites reports whether the cookie set contains a primary
// YouTube session cookie and a SAPISID-family binding cookie.
func HasRotationPrerequisites(cookies map[string]string) bool {
	hasPrimary := strings.TrimSpace(cookies["__Secure-1PSID"]) != "" ||
		strings.TrimSpace(cookies["__Secure-3PSID"]) != ""
	hasBinding := strings.TrimSpace(cookies["SAPISID"]) != "" ||
		strings.TrimSpace(cookies["APISID"]) != ""
	return hasPrimary && hasBinding
}

// BuildRotationCookieHeader builds the filtered Cookie header sent to the
// rotation endpoint in the order Google expects.
func BuildRotationCookieHeader(cookies map[string]string) string {
	parts := make([]string, 0, len(rotationRequestCookieKeys))
	for _, key := range rotationRequestCookieKeys {
		value := strings.TrimSpace(cookies[key])
		if value == "" {
			continue
		}
		if !isValidCookieToken(key, true) || !isValidCookieToken(value, false) {
			continue
		}
		parts = append(parts, key+"="+value)
	}
	return strings.Join(parts, "; ")
}

// CollectRotatedCookies extracts only the rotating *PSIDTS values from
// Set-Cookie headers, ignoring deletion instructions and unrelated cookies.
func CollectRotatedCookies(setCookieHeaders []string, now time.Time) map[string]string {
	rotated := make(map[string]string)
	for _, header := range setCookieHeaders {
		first, attrs, _ := strings.Cut(header, ";")
		name, value, ok := strings.Cut(first, "=")
		if !ok {
			continue
		}
		name = strings.TrimSpace(name)
		if !slices.Contains(rotatedCookieKeys, name) {
			continue
		}
		value = strings.TrimSpace(strings.Trim(strings.TrimSpace(value), `"`))
		if value == "" {
			continue
		}
		lowerValue := strings.ToLower(value)
		if lowerValue == "expired" || lowerValue == "deleted" {
			continue
		}
		if isCookieDeletion(attrs, now) {
			continue
		}
		if !isValidCookieToken(name, true) || !isValidCookieToken(value, false) {
			continue
		}
		rotated[name] = value
	}
	return rotated
}

func isCookieDeletion(attrs string, now time.Time) bool {
	for _, rawAttr := range strings.Split(attrs, ";") {
		attr := strings.TrimSpace(rawAttr)
		lower := strings.ToLower(attr)
		if lower == "" {
			continue
		}
		if strings.HasPrefix(lower, "max-age=") {
			raw := strings.TrimSpace(attr[len("max-age="):])
			if n, err := strconv.Atoi(raw); err == nil && n <= 0 {
				return true
			}
		}
		if strings.HasPrefix(lower, "expires=") {
			raw := strings.TrimSpace(attr[len("expires="):])
			if t, err := http.ParseTime(raw); err == nil && !t.After(now) {
				return true
			}
		}
	}
	return false
}

// MergeCookieHeader replaces updated cookie values while preserving the order
// and unrelated cookies of the original header.
func MergeCookieHeader(cookieHeader string, updates map[string]string) string {
	if len(updates) == 0 {
		return cookieHeader
	}
	parts := make([]string, 0)
	seen := make(map[string]bool)
	for _, rawPart := range strings.Split(cookieHeader, ";") {
		part := strings.TrimSpace(rawPart)
		if part == "" {
			continue
		}
		name, _, ok := strings.Cut(part, "=")
		if !ok {
			continue
		}
		name = strings.TrimSpace(name)
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		if value, updated := updates[name]; updated {
			parts = append(parts, name+"="+value)
		} else {
			parts = append(parts, part)
		}
	}
	missing := make([]string, 0, len(updates))
	for name := range updates {
		if !seen[name] {
			missing = append(missing, name)
		}
	}
	slices.Sort(missing)
	for _, name := range missing {
		value := strings.TrimSpace(updates[name])
		if value == "" || !isValidCookieToken(name, true) || !isValidCookieToken(value, false) {
			continue
		}
		parts = append(parts, name+"="+value)
	}
	return strings.Join(parts, "; ")
}

func changedRotatedCookies(current, rotated map[string]string) map[string]string {
	changed := make(map[string]string)
	for name, value := range rotated {
		if current[name] != value {
			changed[name] = value
		}
	}
	return changed
}

func parseRotationInterval(body []byte) time.Duration {
	match := rotationIntervalRe.FindSubmatch(body)
	if len(match) == 2 {
		if seconds, err := strconv.ParseInt(string(match[1]), 10, 64); err == nil && seconds > 0 {
			return time.Duration(seconds) * time.Second
		}
	}
	return RotationDefaultInterval
}
