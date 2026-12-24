package discord

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// DefaultAppID is the Discord application ID for Takt Rich Presence.
const DefaultAppID = "1585599375986401323"

// Config controls Discord Desktop IPC Rich Presence behavior.
type Config struct {
	Enabled           bool
	AppID             string
	ActivityType      int // 2=Listening, 0=Playing, 3=Watching
	StatusDisplayType int // 2=Details, 1=State, 0=Name
	ShowWhenPaused    bool
	ShowListenButton  bool
}

// PlaybackState summarizes the active track for Discord Rich Presence.
type PlaybackState struct {
	TrackID    string
	Title      string
	Artist     string
	Album      string
	ArtworkURL string
	Position   time.Duration
	Duration   time.Duration
	Playing    bool
}

// Status reports live Discord IPC connection health.
type Status struct {
	Connected bool
	LastError string
}

// Client manages a persistent background connection to the local Discord Desktop IPC pipe.
type Client struct {
	dialFn            func() (io.ReadWriteCloser, error)
	nowFn             func() time.Time
	reconnectInterval time.Duration

	mu       sync.Mutex
	cfg      Config
	playback PlaybackState
	hasPlay  bool
	// conn is owned exclusively by loop() except for Close()'s 500ms shutdown fallback.
	conn              io.ReadWriteCloser
	connApp           string
	omitStatusDisplay bool
	lastSent          sentKey
	connected         bool
	lastErr           string
	onStatus          func(Status)
	closed            bool

	wake chan struct{}
	done chan struct{}
}

type sentKey struct {
	valid   bool
	cleared bool
	trackID string
	title   string
	artist  string
	playing bool
	appID   string
	typ     int
	disp    int
	btn     bool
	start   int64
	end     int64
}

// NewClient creates and starts a Discord Desktop IPC Rich Presence client.
func NewClient(cfg Config) *Client {
	return newClientWithOptions(cfg, dialSystemIPC, time.Now, 15*time.Second)
}

func newClientWithOptions(
	cfg Config,
	dialFn func() (io.ReadWriteCloser, error),
	nowFn func() time.Time,
	reconnectInterval time.Duration,
) *Client {
	c := &Client{
		dialFn:            dialFn,
		nowFn:             nowFn,
		reconnectInterval: reconnectInterval,
		cfg:               normalizeConfig(cfg),
		wake:              make(chan struct{}, 1),
		done:              make(chan struct{}),
	}
	go c.loop()
	return c
}

func normalizeConfig(cfg Config) Config {
	cfg.AppID = strings.TrimSpace(cfg.AppID)
	if cfg.AppID == "" {
		cfg.AppID = DefaultAppID
	}
	if cfg.ActivityType != 0 && cfg.ActivityType != 2 && cfg.ActivityType != 3 {
		cfg.ActivityType = 2
	}
	if cfg.StatusDisplayType < 0 || cfg.StatusDisplayType > 2 {
		cfg.StatusDisplayType = 2
	}
	return cfg
}

// SetOnStatus registers a callback invoked whenever Connected or LastError changes.
func (c *Client) SetOnStatus(fn func(Status)) {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.onStatus = fn
	st := Status{Connected: c.connected, LastError: c.lastErr}
	c.mu.Unlock()
	if fn != nil {
		fn(st)
	}
}

func (c *Client) setStatus(connected bool, lastErr string) {
	c.mu.Lock()
	changed := c.connected != connected || c.lastErr != lastErr
	c.connected = connected
	c.lastErr = lastErr
	fn := c.onStatus
	st := Status{Connected: connected, LastError: lastErr}
	c.mu.Unlock()
	if changed && fn != nil {
		fn(st)
	}
}

// UpdateConfig applies new Discord RPC settings and wakes the IPC worker.
func (c *Client) UpdateConfig(cfg Config) {
	if c == nil {
		return
	}
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	c.cfg = normalizeConfig(cfg)
	c.mu.Unlock()
	c.signal()
}

// UpdatePlayback updates the active playback state sent to Discord when enabled.
func (c *Client) UpdatePlayback(st PlaybackState) {
	if c == nil {
		return
	}
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	c.playback = st
	c.hasPlay = st.TrackID != "" || st.Title != ""
	c.mu.Unlock()
	c.signal()
}

// Clear clears any active Rich Presence activity.
func (c *Client) Clear() {
	if c == nil {
		return
	}
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	c.playback = PlaybackState{}
	c.hasPlay = false
	c.mu.Unlock()
	c.signal()
}

// Status returns the current IPC connection state and last error.
func (c *Client) Status() Status {
	if c == nil {
		return Status{}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return Status{Connected: c.connected, LastError: c.lastErr}
}

// Close stops the IPC worker, clearing any active presence cleanly on exit.
func (c *Client) Close() {
	if c == nil {
		return
	}
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	c.closed = true
	c.hasPlay = false
	c.mu.Unlock()
	c.signal()

	select {
	case <-c.done:
	case <-time.After(500 * time.Millisecond):
		// Fallback only if loop() is blocked in an IPC read/write.
		c.mu.Lock()
		conn := c.conn
		c.conn = nil
		c.mu.Unlock()
		if conn != nil {
			_ = conn.Close()
		}
		<-c.done
	}
}

func (c *Client) signal() {
	select {
	case c.wake <- struct{}{}:
	default:
	}
}

func (c *Client) loop() {
	defer close(c.done)
	retryTimer := time.NewTimer(time.Hour)
	retryTimer.Stop()
	defer retryTimer.Stop()

	var (
		conn              io.ReadWriteCloser
		connApp           string
		omitStatusDisplay bool
		lastSent          sentKey
	)

	closeConn := func(sendClear bool) {
		if conn == nil {
			return
		}
		if sendClear && lastSent.valid && !lastSent.cleared {
			_ = writeFrame(conn, opFrame, clearActivityPayload())
		}
		_ = writeFrame(conn, opClose, map[string]any{})
		_ = conn.Close()
		conn = nil
		connApp = ""
		omitStatusDisplay = false
		lastSent = sentKey{}
		c.mu.Lock()
		c.conn = nil
		c.connApp = ""
		c.omitStatusDisplay = false
		c.lastSent = sentKey{}
		c.mu.Unlock()
	}

	for {
		c.mu.Lock()
		closed := c.closed
		cfg := c.cfg
		st := c.playback
		hasPlay := c.hasPlay
		c.mu.Unlock()

		if closed {
			closeConn(true)
			c.setStatus(false, "")
			return
		}

		shouldShow := cfg.Enabled && hasPlay && (st.Playing || cfg.ShowWhenPaused)

		if !cfg.Enabled || (conn != nil && connApp != cfg.AppID) {
			if conn != nil {
				closeConn(true)
			}
			if !cfg.Enabled {
				c.setStatus(false, "")
				c.wait(retryTimer, false)
				continue
			}
			c.setStatus(false, "")
		}

		if conn == nil {
			newConn, err := c.connect(cfg.AppID)
			if err != nil {
				c.setStatus(false, err.Error())
				c.wait(retryTimer, true)
				continue
			}
			c.mu.Lock()
			if c.closed {
				c.mu.Unlock()
				_ = writeFrame(newConn, opClose, map[string]any{})
				_ = newConn.Close()
				c.setStatus(false, "")
				return
			}
			conn = newConn
			connApp = cfg.AppID
			omitStatusDisplay = false
			lastSent = sentKey{}
			c.conn = newConn
			c.connApp = cfg.AppID
			c.omitStatusDisplay = false
			c.lastSent = sentKey{}
			c.mu.Unlock()
			c.setStatus(true, "")
		}

		if !shouldShow && !lastSent.valid {
			c.wait(retryTimer, false)
			continue
		}

		key, payload, hasStatusDisplay := c.buildUpdate(cfg, st, shouldShow, omitStatusDisplay)
		if lastSent.valid && keysClose(lastSent, key) {
			c.wait(retryTimer, false)
			continue
		}

		respBody, err := sendCommand(conn, payload)
		if err != nil {
			closeConn(false)
			c.setStatus(false, err.Error())
			c.wait(retryTimer, true)
			continue
		}

		if errMsg := parseDiscordError(respBody); errMsg != "" {
			if hasStatusDisplay {
				omitStatusDisplay = true
				c.mu.Lock()
				c.omitStatusDisplay = true
				c.mu.Unlock()
				key, payload, _ = c.buildUpdate(cfg, st, shouldShow, true)
				respBody, err = sendCommand(conn, payload)
				if err != nil {
					closeConn(false)
					c.setStatus(false, err.Error())
					c.wait(retryTimer, true)
					continue
				}
				errMsg = parseDiscordError(respBody)
			}
			if errMsg != "" {
				lastSent = key
				c.mu.Lock()
				c.lastSent = key
				c.mu.Unlock()
				c.setStatus(true, errMsg)
				c.wait(retryTimer, false)
				continue
			}
		}

		lastSent = key
		c.mu.Lock()
		c.lastSent = key
		c.mu.Unlock()
		c.setStatus(true, "")
		c.wait(retryTimer, false)
	}
}

func (c *Client) wait(t *time.Timer, withRetry bool) {
	if withRetry {
		if !t.Stop() {
			select {
			case <-t.C:
			default:
			}
		}
		t.Reset(c.reconnectInterval)
		select {
		case <-c.wake:
		case <-t.C:
		}
		return
	}
	<-c.wake
}

func (c *Client) connect(appID string) (io.ReadWriteCloser, error) {
	conn, err := c.dialFn()
	if err != nil {
		return nil, err
	}
	if err := writeFrame(conn, opHandshake, map[string]any{
		"v":         1,
		"client_id": appID,
	}); err != nil {
		_ = conn.Close()
		return nil, err
	}
	// Read READY frame synchronously so handshake errors surface cleanly.
	// On Windows synchronous named pipes, never spawn a concurrent reader goroutine.
	for {
		op, body, err := readFrame(conn)
		if err != nil {
			_ = conn.Close()
			return nil, err
		}
		if op == opPing {
			_ = writeFrame(conn, opPong, json.RawMessage(body))
			continue
		}
		if op == opClose {
			_ = conn.Close()
			return nil, fmt.Errorf("discord ipc: closed during handshake")
		}
		if op == opFrame {
			if errMsg := parseDiscordError(body); errMsg != "" {
				_ = conn.Close()
				return nil, fmt.Errorf("discord ipc: %s", errMsg)
			}
			return conn, nil
		}
		if op == opPong {
			return conn, nil
		}
		_ = conn.Close()
		return nil, fmt.Errorf("discord ipc: unexpected handshake opcode %d", op)
	}
}

func sendCommand(conn io.ReadWriteCloser, payload map[string]any) ([]byte, error) {
	if err := writeFrame(conn, opFrame, payload); err != nil {
		return nil, err
	}
	for {
		op, body, err := readFrame(conn)
		if err != nil {
			return nil, err
		}
		switch op {
		case opPing:
			if wErr := writeFrame(conn, opPong, json.RawMessage(body)); wErr != nil {
				return nil, wErr
			}
		case opClose:
			return nil, fmt.Errorf("discord ipc: connection closed by Discord")
		case opFrame:
			return body, nil
		}
	}
}

func parseDiscordError(body []byte) string {
	if len(body) == 0 {
		return ""
	}
	var resp struct {
		Evt  string `json:"evt"`
		Data struct {
			Message string `json:"message"`
		} `json:"data"`
	}
	if json.Unmarshal(body, &resp) != nil {
		return ""
	}
	if resp.Evt != "ERROR" {
		return ""
	}
	if msg := strings.TrimSpace(resp.Data.Message); msg != "" {
		return msg
	}
	return "Discord rejected activity update"
}

func (c *Client) buildUpdate(cfg Config, st PlaybackState, show, omitStatusDisplay bool) (sentKey, map[string]any, bool) {
	if !show {
		return sentKey{valid: true, cleared: true, appID: cfg.AppID}, clearActivityPayload(), false
	}
	key := sentKey{
		valid:   true,
		trackID: st.TrackID,
		title:   st.Title,
		artist:  st.Artist,
		playing: st.Playing,
		appID:   cfg.AppID,
		typ:     cfg.ActivityType,
		disp:    cfg.StatusDisplayType,
		btn:     cfg.ShowListenButton,
	}
	activity := map[string]any{
		"type": cfg.ActivityType,
	}
	hasStatusDisplay := false
	if !omitStatusDisplay {
		activity["status_display_type"] = cfg.StatusDisplayType
		hasStatusDisplay = true
	}
	if d := clampDiscordField(st.Title, 128); d != "" {
		activity["details"] = d
	}
	if a := clampDiscordField(st.Artist, 128); a != "" {
		activity["state"] = a
	}
	assets := map[string]any{}
	if strings.HasPrefix(st.ArtworkURL, "https://") && len(st.ArtworkURL) <= 256 {
		assets["large_image"] = st.ArtworkURL
	}
	if alb := clampDiscordField(st.Album, 128); alb != "" {
		assets["large_text"] = alb
	}
	if len(assets) > 0 {
		activity["assets"] = assets
	}
	if st.Playing && st.Duration > 0 {
		now := c.nowFn()
		start := now.Add(-max(st.Position, 0)).Unix()
		end := start + int64(st.Duration.Seconds())
		if end > start {
			key.start = start
			key.end = end
			activity["timestamps"] = map[string]int64{
				"start": start,
				"end":   end,
			}
		}
	}
	if cfg.ShowListenButton && st.TrackID != "" {
		activity["buttons"] = []map[string]string{
			{
				"label": clampRunes("Listen on YT Music", 32),
				"url":   "https://music.youtube.com/watch?v=" + st.TrackID,
			},
		}
	}
	return key, map[string]any{
		"cmd":   "SET_ACTIVITY",
		"nonce": randomNonce(),
		"args": map[string]any{
			"pid":      os.Getpid(),
			"activity": activity,
		},
	}, hasStatusDisplay
}

func clearActivityPayload() map[string]any {
	return map[string]any{
		"cmd":   "SET_ACTIVITY",
		"nonce": randomNonce(),
		"args": map[string]any{
			"pid":      os.Getpid(),
			"activity": nil,
		},
	}
}

func keysClose(a, b sentKey) bool {
	if a.cleared != b.cleared || a.trackID != b.trackID || a.title != b.title ||
		a.artist != b.artist || a.playing != b.playing || a.appID != b.appID ||
		a.typ != b.typ || a.disp != b.disp || a.btn != b.btn {
		return false
	}
	if !a.playing {
		return true
	}
	diffStart := a.start - b.start
	if diffStart < 0 {
		diffStart = -diffStart
	}
	diffEnd := a.end - b.end
	if diffEnd < 0 {
		diffEnd = -diffEnd
	}
	return diffStart <= 3 && diffEnd <= 3
}

func clampDiscordField(s string, maxRunes int) string {
	t := strings.TrimSpace(s)
	if t == "" {
		return ""
	}
	if utf8.RuneCountInString(t) < 2 {
		t += " "
	}
	return clampRunes(t, maxRunes)
}

func clampRunes(s string, maxRunes int) string {
	if utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	r := []rune(s)
	return string(r[:maxRunes])
}

func randomNonce() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}
