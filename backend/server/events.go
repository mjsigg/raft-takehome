package server

import (
	"fmt"
	"net/http"
	"sync"
	"sync/atomic"
	"time"
)

// EventStatus represents the lifecycle state of a server-side staging event.
type EventStatus string

const (
	EventRunning EventStatus = "running"
	EventOK      EventStatus = "ok"
	EventWarn    EventStatus = "warn"
	EventError   EventStatus = "error"
)

// RetryAction carries enough context for the UI to restart a single failed operation.
type RetryAction struct {
	Kind         string   `json:"kind"`
	URL          string   `json:"url,omitempty"`
	Query        string   `json:"query,omitempty"`
	Lat          float64  `json:"lat,omitempty"`
	Lon          float64  `json:"lon,omitempty"`
	RadiusMeters int      `json:"radius_meters,omitempty"`
	Category     string   `json:"category,omitempty"`
	URLs         []string `json:"urls,omitempty"`
}

// EventStage records one step inside a tracked server operation.
type EventStage struct {
	Stage   string      `json:"stage"`
	Status  EventStatus `json:"status"`
	Summary string      `json:"summary"`
	At      time.Time   `json:"at"`
}

// ServerEvent is one observable server operation (shop scan, geocode, social grab, source/X check).
type ServerEvent struct {
	ID         string       `json:"id"`
	GroupID    string       `json:"group_id,omitempty"`
	GroupLabel string       `json:"group_label,omitempty"`
	Kind       string       `json:"kind"`
	Label      string       `json:"label"`
	Status     EventStatus  `json:"status"`
	Detail     string       `json:"detail,omitempty"`
	StartedAt  time.Time    `json:"started_at"`
	UpdatedAt  time.Time    `json:"updated_at"`
	Stages     []EventStage `json:"stages,omitempty"`
	Retry      *RetryAction `json:"retry,omitempty"`
}

func eventGroupFromRequest(r *http.Request) (groupID, groupLabel string) {
	if r == nil {
		return "", ""
	}
	return r.Header.Get("X-Run-Group"), r.Header.Get("X-Run-Label")
}

// eventLog is a bounded, concurrency-safe ring buffer of recent server operations.
type eventLog struct {
	mu     sync.RWMutex
	max    int
	seq    atomic.Uint64
	events []ServerEvent
}

func newEventLog(max int) *eventLog {
	if max <= 0 {
		max = 100
	}
	return &eventLog{max: max, events: make([]ServerEvent, 0, max)}
}

func (l *eventLog) Start(r *http.Request, kind, label, detail string, retry *RetryAction) string {
	now := time.Now().UTC()
	id := fmt.Sprintf("ev-%d-%d", now.Unix(), l.seq.Add(1))
	groupID, groupLabel := eventGroupFromRequest(r)
	ev := ServerEvent{
		ID:         id,
		GroupID:    groupID,
		GroupLabel: groupLabel,
		Kind:       kind,
		Label:      label,
		Status:     EventRunning,
		Detail:     detail,
		StartedAt:  now,
		UpdatedAt:  now,
		Stages:     []EventStage{{Stage: "start", Status: EventRunning, Summary: detail, At: now}},
		Retry:      retry,
	}
	l.mu.Lock()
	l.events = append([]ServerEvent{ev}, l.events...)
	if len(l.events) > l.max {
		l.events = l.events[:l.max]
	}
	l.mu.Unlock()
	return id
}

func (l *eventLog) AddStage(id, stage string, status EventStatus, summary string) {
	now := time.Now().UTC()
	l.mu.Lock()
	defer l.mu.Unlock()
	for i := range l.events {
		if l.events[i].ID == id {
			l.events[i].Stages = append(l.events[i].Stages, EventStage{
				Stage:   stage,
				Status:  status,
				Summary: summary,
				At:      now,
			})
			l.events[i].UpdatedAt = now
			if summary != "" {
				l.events[i].Detail = summary
			}
			return
		}
	}
}

func (l *eventLog) Finish(id string, status EventStatus, detail string) {
	now := time.Now().UTC()
	l.mu.Lock()
	defer l.mu.Unlock()
	for i := range l.events {
		if l.events[i].ID == id {
			l.events[i].Status = status
			l.events[i].Detail = detail
			l.events[i].UpdatedAt = now
			l.events[i].Stages = append(l.events[i].Stages, EventStage{
				Stage:   "done",
				Status:  status,
				Summary: detail,
				At:      now,
			})
			return
		}
	}
}

func (l *eventLog) List() []ServerEvent {
	l.mu.RLock()
	defer l.mu.RUnlock()
	out := make([]ServerEvent, len(l.events))
	for i, ev := range l.events {
		stages := make([]EventStage, len(ev.Stages))
		copy(stages, ev.Stages)
		ev.Stages = stages
		out[i] = ev
	}
	return out
}

func registerEventRoutes(mux *http.ServeMux, log *eventLog) {
	mux.HandleFunc(string(RouteEvents), func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, http.StatusOK, map[string]any{
			"events": log.List(),
		})
	})
}
