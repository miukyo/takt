package discord

import (
	"encoding/json"
	"io"
	"net"
	"strings"
	"sync"
	"testing"
	"time"
)

type pipeConn struct {
	net.Conn
}

func TestDiscordIPCSetClearAndClose(t *testing.T) {
	if DefaultAppID != "1585599375986401323" {
		t.Fatalf("DefaultAppID = %q, want 1585599375986401323", DefaultAppID)
	}

	clientSide, serverSide := net.Pipe()
	var mu sync.Mutex
	var frames []map[string]any
	serverDone := make(chan struct{})

	go func() {
		defer close(serverDone)
		defer serverSide.Close()
		op, body, err := readFrame(serverSide)
		if err != nil || op != opHandshake {
			return
		}
		var hs map[string]any
		_ = json.Unmarshal(body, &hs)
		mu.Lock()
		frames = append(frames, map[string]any{"op": op, "body": hs})
		mu.Unlock()
		_ = writeFrame(serverSide, opFrame, map[string]any{"cmd": "DISPATCH", "evt": "READY"})

		for {
			op, body, err := readFrame(serverSide)
			if err != nil {
				return
			}
			var msg map[string]any
			_ = json.Unmarshal(body, &msg)
			mu.Lock()
			frames = append(frames, map[string]any{"op": op, "body": msg})
			mu.Unlock()
			if op == opClose {
				return
			}
			if op == opFrame {
				_ = writeFrame(serverSide, opFrame, map[string]any{"cmd": "SET_ACTIVITY", "evt": nil, "data": map[string]any{}})
			}
		}
	}()

	var statusMu sync.Mutex
	var statuses []Status
	now := time.Unix(1_700_000_000, 0)
	cl := newClientWithOptions(
		Config{Enabled: true, ActivityType: 2, StatusDisplayType: 2, ShowListenButton: true},
		func() (io.ReadWriteCloser, error) { return pipeConn{clientSide}, nil },
		func() time.Time { return now },
		50*time.Millisecond,
	)
	cl.SetOnStatus(func(s Status) {
		statusMu.Lock()
		statuses = append(statuses, s)
		statusMu.Unlock()
	})

	longArt := "https://example.com/" + strings.Repeat("a", 260)
	cl.UpdatePlayback(PlaybackState{
		TrackID:    "vid123",
		Title:      "X",
		Artist:     "Y",
		Album:      "Album",
		ArtworkURL: longArt,
		Position:   10 * time.Second,
		Duration:   180 * time.Second,
		Playing:    true,
	})

	waitFrames := func(want int) {
		t.Helper()
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			mu.Lock()
			n := len(frames)
			mu.Unlock()
			if n >= want {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for %d frames", want)
	}

	waitFrames(2)
	mu.Lock()
	hs := frames[0]["body"].(map[string]any)
	setMsg := frames[1]["body"].(map[string]any)
	mu.Unlock()
	if hs["client_id"] != "1585599375986401323" {
		t.Fatalf("handshake client_id = %v, want 1585599375986401323", hs["client_id"])
	}
	args := setMsg["args"].(map[string]any)
	act := args["activity"].(map[string]any)
	if len(act["details"].(string)) < 2 || len(act["state"].(string)) < 2 {
		t.Fatalf("expected >= 2-char fields, got %+v", act)
	}
	if assets, ok := act["assets"].(map[string]any); ok {
		if _, hasImg := assets["large_image"]; hasImg {
			t.Fatalf("expected >256-byte ArtworkURL omitted from assets: %+v", assets)
		}
	}
	btns := act["buttons"].([]any)
	if label := btns[0].(map[string]any)["label"].(string); len([]rune(label)) > 32 {
		t.Fatalf("button label exceeds 32 runes: %q", label)
	}

	// Pausing with ShowWhenPaused=false clears activity.
	cl.UpdatePlayback(PlaybackState{TrackID: "vid123", Title: "X", Playing: false})
	waitFrames(3)
	mu.Lock()
	clearArgs := frames[2]["body"].(map[string]any)["args"].(map[string]any)
	mu.Unlock()
	if clearArgs["activity"] != nil {
		t.Fatalf("expected cleared nil activity on pause, got %+v", clearArgs["activity"])
	}

	cl.Close()
	<-serverDone

	statusMu.Lock()
	sawConnected := false
	for _, s := range statuses {
		if s.Connected {
			sawConnected = true
			break
		}
	}
	statusMu.Unlock()
	if !sawConnected {
		t.Fatalf("expected SetOnStatus to receive Connected=true, got %+v", statuses)
	}
}

func TestDiscordIPCRetriesWithoutStatusDisplayType(t *testing.T) {
	clientSide, serverSide := net.Pipe()
	var mu sync.Mutex
	var activities []map[string]any
	serverDone := make(chan struct{})

	go func() {
		defer close(serverDone)
		defer serverSide.Close()
		op, _, err := readFrame(serverSide)
		if err != nil || op != opHandshake {
			return
		}
		_ = writeFrame(serverSide, opFrame, map[string]any{"cmd": "DISPATCH", "evt": "READY"})

		for {
			op, body, err := readFrame(serverSide)
			if err != nil {
				return
			}
			if op == opClose {
				return
			}
			if op == opFrame {
				var msg map[string]any
				_ = json.Unmarshal(body, &msg)
				args := msg["args"].(map[string]any)
				act, _ := args["activity"].(map[string]any)
				mu.Lock()
				activities = append(activities, act)
				mu.Unlock()
				if act != nil {
					if _, hasSDT := act["status_display_type"]; hasSDT {
						_ = writeFrame(serverSide, opFrame, map[string]any{
							"cmd": "SET_ACTIVITY",
							"evt": "ERROR",
							"data": map[string]any{
								"code":    4000,
								"message": "Invalid field: status_display_type",
							},
						})
						continue
					}
				}
				_ = writeFrame(serverSide, opFrame, map[string]any{"cmd": "SET_ACTIVITY", "evt": nil, "data": map[string]any{}})
			}
		}
	}()

	cl := newClientWithOptions(
		Config{Enabled: true, ActivityType: 2, StatusDisplayType: 2},
		func() (io.ReadWriteCloser, error) { return pipeConn{clientSide}, nil },
		time.Now,
		50*time.Millisecond,
	)
	cl.UpdatePlayback(PlaybackState{
		TrackID: "v1",
		Title:   "Track Title",
		Artist:  "Artist Name",
		Playing: true,
	})

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		n := len(activities)
		mu.Unlock()
		if n >= 2 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	cl.Close()
	<-serverDone

	mu.Lock()
	defer mu.Unlock()
	if len(activities) < 2 {
		t.Fatalf("expected retry without status_display_type, got %d updates", len(activities))
	}
	if _, has := activities[0]["status_display_type"]; !has {
		t.Fatalf("expected first attempt to include status_display_type: %+v", activities[0])
	}
	if _, has := activities[1]["status_display_type"]; has {
		t.Fatalf("expected retry to omit status_display_type: %+v", activities[1])
	}
}
