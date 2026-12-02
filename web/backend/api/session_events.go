package api

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	sessionEventsPollInterval      = time.Second
	sessionEventsKeepaliveInterval = 25 * time.Second
)

type sessionEventPayload struct {
	LatestSessionID      string   `json:"latest_session_id,omitempty"`
	LatestVoiceSessionID string   `json:"latest_voice_session_id,omitempty"`
	LatestVoiceUpdated   string   `json:"latest_voice_updated,omitempty"`
	ActiveSessionIDs     []string `json:"active_session_ids,omitempty"`
	Timestamp            int64    `json:"timestamp"`
}

type sessionEventNotifier struct {
	mu      sync.Mutex
	waiters map[chan struct{}]struct{}
}

func newSessionEventNotifier() *sessionEventNotifier {
	return &sessionEventNotifier{
		waiters: make(map[chan struct{}]struct{}),
	}
}

func (n *sessionEventNotifier) subscribe() (chan struct{}, func()) {
	ch := make(chan struct{}, 1)
	n.mu.Lock()
	n.waiters[ch] = struct{}{}
	n.mu.Unlock()
	return ch, func() {
		n.mu.Lock()
		delete(n.waiters, ch)
		n.mu.Unlock()
	}
}

func (n *sessionEventNotifier) notify() {
	n.mu.Lock()
	defer n.mu.Unlock()
	for ch := range n.waiters {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

func (h *Handler) notifySessionEvents() {
	if h.sessionEvents != nil {
		h.sessionEvents.notify()
	}
}

func (h *Handler) sessionDirectoryFingerprint(dir string) string {
	hasher := sha256.New()

	if entries, err := os.ReadDir(dir); err == nil {
		names := make([]string, 0, len(entries))
		for _, entry := range entries {
			if entry.IsDir() {
				continue
			}
			name := entry.Name()
			if strings.HasSuffix(name, ".jsonl") || strings.HasSuffix(name, ".json") {
				names = append(names, name)
			}
		}
		sort.Strings(names)
		for _, name := range names {
			info, err := os.Stat(filepath.Join(dir, name))
			if err != nil {
				continue
			}
			fmt.Fprintf(hasher, "%s:%d:%d\n", name, info.Size(), info.ModTime().UnixNano())
		}
	}

	for _, extra := range []string{
		h.sessionUIMetaPath(),
		filepath.Join(filepath.Dir(h.configPath), "voice-history.json"),
	} {
		if info, err := os.Stat(extra); err == nil {
			fmt.Fprintf(hasher, "%s:%d:%d\n", filepath.Base(extra), info.Size(), info.ModTime().UnixNano())
		}
	}

	return hex.EncodeToString(hasher.Sum(nil))
}

func (h *Handler) buildSessionEventPayload() sessionEventPayload {
	payload := sessionEventPayload{
		Timestamp: time.Now().UnixMilli(),
	}
	items, err := h.listAllSessionItems()
	if err != nil || len(items) == 0 {
		return payload
	}

	// Find latest overall and latest live voice session by Updated descending.
	var latestOverall, latestVoice *sessionListItem
	for i := range items {
		item := &items[i]
		if item.Active {
			payload.ActiveSessionIDs = append(payload.ActiveSessionIDs, item.ID)
		}
		if latestOverall == nil || sessionUpdatedAfter(item.Updated, latestOverall.Updated) {
			latestOverall = item
		}
		if !item.Archived && item.Source == "voice" {
			if latestVoice == nil || sessionUpdatedAfter(item.Updated, latestVoice.Updated) {
				latestVoice = item
			}
		}
	}
	if latestOverall != nil {
		payload.LatestSessionID = latestOverall.ID
	}
	if latestVoice != nil {
		payload.LatestVoiceSessionID = latestVoice.ID
		payload.LatestVoiceUpdated = latestVoice.Updated
	}
	return payload
}

// handleSessionEvents streams live session list change notifications via SSE.
//
//	GET /api/sessions/events
func (h *Handler) handleSessionEvents(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}

	dir, err := h.sessionsDir()
	if err != nil {
		http.Error(w, "failed to resolve sessions directory", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	sendEvent := func(eventName string, payload sessionEventPayload) bool {
		data, err := json.Marshal(payload)
		if err != nil {
			return false
		}
		if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", eventName, data); err != nil {
			return false
		}
		flusher.Flush()
		return true
	}

	lastFingerprint := h.sessionDirectoryFingerprint(dir)
	if !sendEvent("sessions_snapshot", h.buildSessionEventPayload()) {
		return
	}

	var wakeCh chan struct{}
	if h.sessionEvents != nil {
		var unsubscribe func()
		wakeCh, unsubscribe = h.sessionEvents.subscribe()
		defer unsubscribe()
	}

	pollTicker := time.NewTicker(sessionEventsPollInterval)
	defer pollTicker.Stop()

	keepaliveTicker := time.NewTicker(sessionEventsKeepaliveInterval)
	defer keepaliveTicker.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case <-wakeCh:
			lastFingerprint = h.sessionDirectoryFingerprint(dir)
			if !sendEvent("sessions_changed", h.buildSessionEventPayload()) {
				return
			}
		case <-pollTicker.C:
			current := h.sessionDirectoryFingerprint(dir)
			if current == lastFingerprint {
				continue
			}
			lastFingerprint = current
			if !sendEvent("sessions_changed", h.buildSessionEventPayload()) {
				return
			}
		case <-keepaliveTicker.C:
			if _, err := fmt.Fprint(w, ": keepalive\n\n"); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}
