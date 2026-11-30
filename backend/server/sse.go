package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"time"
)

type EventType string

const (
	EventConnected     EventType = "connected"
	EventLiveUpdate    EventType = "live_update"
	EventTriageUpdated EventType = "triage_updated"
)

// SSEEvent is pushed to all connected browser clients over GET /api/stream.
type SSEEvent struct {
	Type      EventType `json:"type"`
	Payload   any       `json:"payload"`
	Timestamp time.Time `json:"timestamp"`
}

// Broker manages active SSE client channels safely across goroutines.
type Broker struct {
	mu        sync.RWMutex
	clients   map[chan SSEEvent]struct{}
	keepalive time.Duration
}

func NewBroker(keepalive time.Duration) *Broker {
	return &Broker{
		keepalive: keepalive,
		clients:   make(map[chan SSEEvent]struct{}),
	}
}

func (b *Broker) Publish(eventType EventType, payload any) {
	evt := SSEEvent{
		Type:      eventType,
		Payload:   payload,
		Timestamp: time.Now().UTC(),
	}
	b.mu.RLock()
	defer b.mu.RUnlock()
	for ch := range b.clients {
		select {
		case ch <- evt:
		default:
			// Drop slow client events instead of blocking publishers.
		}
	}
}

func (b *Broker) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}

	// The stream is open-ended, so the server-wide write timeout must not cut it off.
	_ = http.NewResponseController(w).SetWriteDeadline(time.Time{})
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")

	ch := make(chan SSEEvent, 16)
	b.mu.Lock()
	b.clients[ch] = struct{}{}
	b.mu.Unlock()

	defer func() {
		b.mu.Lock()
		delete(b.clients, ch)
		b.mu.Unlock()
		close(ch)
	}()

	fmt.Fprintf(w, "event: %s\ndata: {\"status\":\"connected\"}\n\n", EventConnected)
	flusher.Flush()

	keepAlive := time.NewTicker(b.keepalive)
	defer keepAlive.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case <-keepAlive.C:
			fmt.Fprintf(w, ": ping\n\n")
			flusher.Flush()
		case evt := <-ch:
			data, err := json.Marshal(evt)
			if err != nil {
				continue
			}
			fmt.Fprintf(w, "event: %s\ndata: %s\n\n", evt.Type, string(data))
			flusher.Flush()
		}
	}
}
