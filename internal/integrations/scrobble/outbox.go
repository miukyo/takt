package scrobble

import (
	"encoding/json"
	"os"
	"sync"
	"time"

	"takt/internal/auth"
)

const (
	outboxMaxItems    = 200
	outboxMaxAttempts = 10
)

var outboxBackoff = []time.Duration{
	30 * time.Second,
	1 * time.Minute,
	5 * time.Minute,
	15 * time.Minute,
}

// OutboxItem is a durable queued scrobble pending delivery.
type OutboxItem struct {
	Service   string    `json:"service"` // "lastfm" or "listenbrainz"
	Track     TrackMeta `json:"track"`
	Timestamp int64     `json:"timestamp"`
	Attempts  int       `json:"attempts"`
	NextTryAt int64     `json:"nextTryAt"`
}

// Outbox persists pending scrobbles atomically on disk with retry backoff.
type Outbox struct {
	mu    sync.Mutex
	path  string
	items []OutboxItem
}

// NewOutbox loads or initializes a durable scrobble outbox at path.
func NewOutbox(path string) *Outbox {
	o := &Outbox{path: path}
	o.load()
	return o
}

func (o *Outbox) load() {
	if o.path == "" {
		return
	}
	raw, err := os.ReadFile(o.path)
	if err != nil {
		return
	}
	var items []OutboxItem
	if json.Unmarshal(raw, &items) == nil {
		if len(items) > outboxMaxItems {
			items = items[len(items)-outboxMaxItems:]
		}
		o.items = items
	}
}

func (o *Outbox) saveLocked() {
	if o.path == "" {
		return
	}
	raw, err := json.Marshal(o.items)
	if err != nil {
		return
	}
	_ = auth.WriteAtomicSecure(o.path, raw)
}

// Enqueue appends item (dropping oldest past outboxMaxItems) and persists.
func (o *Outbox) Enqueue(it OutboxItem) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.items = append(o.items, it)
	if len(o.items) > outboxMaxItems {
		o.items = o.items[len(o.items)-outboxMaxItems:]
	}
	o.saveLocked()
}

// Pending returns the number of queued scrobbles.
func (o *Outbox) Pending() int {
	o.mu.Lock()
	defer o.mu.Unlock()
	return len(o.items)
}

// Due returns items ready for delivery at now.
func (o *Outbox) Due(now time.Time) []OutboxItem {
	o.mu.Lock()
	defer o.mu.Unlock()
	unix := now.Unix()
	out := make([]OutboxItem, 0, len(o.items))
	for _, it := range o.items {
		if it.NextTryAt <= unix {
			out = append(out, it)
		}
	}
	return out
}

// Replace updates the outbox contents atomically after a flush pass.
func (o *Outbox) Replace(items []OutboxItem) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.items = items
	o.saveLocked()
}

func nextBackoff(attempts int) time.Duration {
	if attempts <= 0 {
		return outboxBackoff[0]
	}
	idx := min(attempts-1, len(outboxBackoff)-1)
	return outboxBackoff[idx]
}
