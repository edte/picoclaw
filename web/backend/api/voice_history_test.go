package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/sipeed/picoclaw/pkg/config"
	"github.com/sipeed/picoclaw/pkg/providers"
)

func TestArchivedVoiceHistoryAppearsInChatSessions(t *testing.T) {
	dir := t.TempDir()
	configPath := filepath.Join(dir, "config.json")
	cfg := config.DefaultConfig()
	cfg.Agents.Defaults.Workspace = filepath.Join(dir, "workspace")
	if err := config.SaveConfig(configPath, cfg); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 1, 21, 0, 0, 0, time.FixedZone("CST", 8*60*60))
	archive := map[string]sessionFile{
		"2026-12-01": {
			Created: now,
			Updated: now,
			Messages: []providers.Message{
				{Role: "user", Content: "说个笑话", CreatedAt: &now},
				{Role: "assistant", Content: "这是一个旧回答。", CreatedAt: &now},
			},
		},
	}
	data, err := json.Marshal(archive)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "voice-history.json"), data, 0600); err != nil {
		t.Fatal(err)
	}

	mux := http.NewServeMux()
	NewHandler(configPath).RegisterRoutes(mux)
	request := func(method, path string) *httptest.ResponseRecorder {
		t.Helper()
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(method, path, nil))
		return rec
	}

	rec := request(http.MethodGet, "/api/sessions")
	var list []sessionListItem
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil || len(list) != 1 {
		t.Fatalf("list = %v, error = %v", list, err)
	}
	item := list[0]
	if !item.Archived || item.Title != "2026-12-01" || item.ID != "voice-archive-2026-12-01" || item.MessageCount != 2 {
		t.Fatalf("archive list item = %+v", item)
	}
	path := "/api/sessions/" + item.ID
	rec = request(http.MethodGet, path)
	var detail struct {
		Messages []sessionChatMessage `json:"messages"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &detail); err != nil ||
		len(detail.Messages) != 2 || detail.Messages[1].Content != "这是一个旧回答。" {
		t.Fatalf("detail = %+v, error = %v", detail, err)
	}
	if got := request(http.MethodDelete, path).Code; got != http.StatusMethodNotAllowed {
		t.Fatalf("deleting archive returned %d", got)
	}
	if got := request(http.MethodGet, "/api/sessions/voice-archive-2026-11-30").Code; got != http.StatusNotFound {
		t.Fatalf("missing archive returned %d", got)
	}
}
