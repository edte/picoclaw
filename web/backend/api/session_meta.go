package api

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

const sessionUIMetaFilename = "session-meta.json"

type sessionUIMeta struct {
	CustomTitle string `json:"custom_title,omitempty"`
	Pinned      bool   `json:"pinned,omitempty"`
}

type sessionUIMetaFile struct {
	Sessions map[string]sessionUIMeta `json:"sessions"`
}

type sessionUpdateRequest struct {
	Title  *string `json:"title,omitempty"`
	Pinned *bool   `json:"pinned,omitempty"`
}

func (h *Handler) sessionUIMetaPath() string {
	return filepath.Join(filepath.Dir(h.configPath), sessionUIMetaFilename)
}

func (h *Handler) readSessionUIMeta() (map[string]sessionUIMeta, error) {
	h.sessionMetaMu.Lock()
	defer h.sessionMetaMu.Unlock()
	return h.readSessionUIMetaLocked()
}

func (h *Handler) readSessionUIMetaLocked() (map[string]sessionUIMeta, error) {
	data, err := os.ReadFile(h.sessionUIMetaPath())
	if errors.Is(err, os.ErrNotExist) {
		return map[string]sessionUIMeta{}, nil
	}
	if err != nil {
		return nil, err
	}

	var stored sessionUIMetaFile
	if err := json.Unmarshal(data, &stored); err != nil {
		return nil, err
	}
	if stored.Sessions == nil {
		stored.Sessions = map[string]sessionUIMeta{}
	}
	return stored.Sessions, nil
}

func (h *Handler) writeSessionUIMetaLocked(sessions map[string]sessionUIMeta) error {
	path := h.sessionUIMetaPath()
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}

	payload, err := json.MarshalIndent(sessionUIMetaFile{Sessions: sessions}, "", "  ")
	if err != nil {
		return err
	}

	temp := filepath.Join(dir, ".session-meta-"+rand.Text())
	f, err := os.OpenFile(temp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	defer os.Remove(temp)
	defer f.Close()

	if _, err := f.Write(payload); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(temp, path)
}

func (h *Handler) updateSessionUIMeta(sessionID string, title *string, pinned *bool) (sessionUIMeta, error) {
	h.sessionMetaMu.Lock()
	defer h.sessionMetaMu.Unlock()

	all, err := h.readSessionUIMetaLocked()
	if err != nil {
		return sessionUIMeta{}, err
	}

	meta := all[sessionID]
	if title != nil {
		meta.CustomTitle = truncateRunes(strings.TrimSpace(*title), maxSessionTitleRunes)
	}
	if pinned != nil {
		meta.Pinned = *pinned
	}

	if meta.CustomTitle == "" && !meta.Pinned {
		delete(all, sessionID)
	} else {
		all[sessionID] = meta
	}

	if err := h.writeSessionUIMetaLocked(all); err != nil {
		return sessionUIMeta{}, err
	}
	return meta, nil
}

func (h *Handler) deleteSessionUIMeta(sessionID string) {
	h.sessionMetaMu.Lock()
	defer h.sessionMetaMu.Unlock()

	all, err := h.readSessionUIMetaLocked()
	if err != nil {
		return
	}
	if _, exists := all[sessionID]; !exists {
		return
	}
	delete(all, sessionID)
	_ = h.writeSessionUIMetaLocked(all)
}

// handleUpdateSession updates session UI metadata (custom title and pinned state).
//
//	PATCH /api/sessions/{id}
func (h *Handler) handleUpdateSession(w http.ResponseWriter, r *http.Request) {
	sessionID := strings.TrimSpace(r.PathValue("id"))
	if sessionID == "" {
		http.Error(w, "missing session id", http.StatusBadRequest)
		return
	}

	body, err := io.ReadAll(io.LimitReader(r.Body, 16*1024))
	if err != nil {
		http.Error(w, "failed to read request body", http.StatusBadRequest)
		return
	}
	var req sessionUpdateRequest
	if err := json.Unmarshal(body, &req); err != nil {
		http.Error(w, "invalid JSON payload", http.StatusBadRequest)
		return
	}
	if req.Title == nil && req.Pinned == nil {
		http.Error(w, "expected title or pinned field", http.StatusBadRequest)
		return
	}

	item, exists, err := h.loadSessionSummaryItem(sessionID)
	if err != nil {
		http.Error(w, "failed to load session", http.StatusInternalServerError)
		return
	}
	if !exists {
		http.Error(w, "session not found", http.StatusNotFound)
		return
	}

	meta, err := h.updateSessionUIMeta(sessionID, req.Title, req.Pinned)
	if err != nil {
		http.Error(w, "failed to save session metadata", http.StatusInternalServerError)
		return
	}

	applySessionUIMeta(&item, meta)
	h.notifySessionEvents()

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(item)
}
