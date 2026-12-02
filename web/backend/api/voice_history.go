package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

const archivedVoiceSessionPrefix = "voice-archive-"

func (h *Handler) readVoiceArchive() (map[string]sessionFile, error) {
	data, err := os.ReadFile(filepath.Join(filepath.Dir(h.configPath), "voice-history.json"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var sessions map[string]sessionFile
	if err := json.Unmarshal(data, &sessions); err != nil {
		return nil, err
	}
	return sessions, nil
}

func (h *Handler) handleGetArchivedVoiceSession(w http.ResponseWriter, sessionID string) {
	sessions, err := h.readVoiceArchive()
	if err != nil {
		http.Error(w, "failed to read voice history", http.StatusInternalServerError)
		return
	}
	date := strings.TrimPrefix(sessionID, archivedVoiceSessionPrefix)
	sess, ok := sessions[date]
	if !ok || isEmptySession(sess) {
		http.Error(w, "session not found", http.StatusNotFound)
		return
	}
	writeSessionDetail(w, sessionID, sess, defaultToolFeedbackMaxArgsLength())
}
