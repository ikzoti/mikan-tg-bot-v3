package addon

import (
	"sync"
	"time"
)

const maxDiagEntries = 40

// EventLogEntry records a recent v3 inbox event or bot.notice delivery for the Diagnostics tab.
type EventLogEntry struct {
	ID     int64  `json:"id"`
	Kind   string `json:"kind"`   // "bot.notice" | "event" | "gap"
	Type   string `json:"type"`
	Status string `json:"status"` // "delivered" | "error" | "gap"
	At     int64  `json:"at"`
	Error  string `json:"error,omitempty"`
}

// EventDiagView is the JSON snapshot returned by GET /diagnostics.
type EventDiagView struct {
	Delivered int64           `json:"delivered"`
	Failed    int64           `json:"failed"`
	LastAt    int64           `json:"last_at,omitempty"`
	Recent    []EventLogEntry `json:"recent"`
}

// EventDiag is a bounded thread-safe ring buffer of recent v3 inbox deliveries.
type EventDiag struct {
	mu        sync.Mutex
	delivered int64
	failed    int64
	lastAt    int64
	recent    []EventLogEntry
}

func NewEventDiag() *EventDiag {
	return &EventDiag{recent: make([]EventLogEntry, 0, maxDiagEntries)}
}

func (d *EventDiag) Record(id int64, kind, typ string, err error) {
	if d == nil {
		return
	}
	now := time.Now().Unix()
	entry := EventLogEntry{
		ID:     id,
		Kind:   kind,
		Type:   typ,
		Status: "delivered",
		At:     now,
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.lastAt = now
	if err != nil {
		entry.Status = "error"
		entry.Error = err.Error()
		d.failed++
	} else if kind == "gap" {
		entry.Status = "gap"
	} else {
		d.delivered++
	}
	d.recent = append([]EventLogEntry{entry}, d.recent...)
	if len(d.recent) > maxDiagEntries {
		d.recent = d.recent[:maxDiagEntries]
	}
}

func (d *EventDiag) Snapshot() EventDiagView {
	if d == nil {
		return EventDiagView{Recent: []EventLogEntry{}}
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	out := make([]EventLogEntry, len(d.recent))
	copy(out, d.recent)
	return EventDiagView{
		Delivered: d.delivered,
		Failed:    d.failed,
		LastAt:    d.lastAt,
		Recent:    out,
	}
}
