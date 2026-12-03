package api

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func setupSessionTestHandler(t *testing.T) (*Handler, *http.ServeMux, string) {
	t.Helper()

	dir := t.TempDir()
	workspace := filepath.Join(dir, "workspace")
	sessionsDir := filepath.Join(workspace, "sessions")
	if err := os.MkdirAll(sessionsDir, 0o755); err != nil {
		t.Fatalf("mkdir sessions: %v", err)
	}

	configPath := filepath.Join(dir, "config.json")
	cfg := map[string]any{
		"version": 3,
		"agents": map[string]any{
			"defaults": map[string]any{
				"workspace": workspace,
			},
		},
	}
	cfgBytes, _ := json.Marshal(cfg)
	if err := os.WriteFile(configPath, cfgBytes, 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}

	h := NewHandler(configPath)
	mux := http.NewServeMux()
	h.registerSessionRoutes(mux)
	return h, mux, sessionsDir
}

func writeTestLegacySession(t *testing.T, sessionsDir, sessionID, userText, replyText string, updated time.Time) {
	t.Helper()

	key := legacyPicoSessionPrefix + sessionID
	payload := map[string]any{
		"key":     key,
		"created": updated.Add(-time.Minute).Format(time.RFC3339),
		"updated": updated.Format(time.RFC3339),
		"messages": []map[string]any{
			{"role": "user", "content": userText},
			{"role": "assistant", "content": replyText},
		},
	}
	data, _ := json.Marshal(payload)
	path := filepath.Join(sessionsDir, sanitizeSessionKey(key)+".json")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatalf("write session: %v", err)
	}
}

func TestSessionManage_ListFilterRenamePinAndCleanVoicePrompt(t *testing.T) {
	_, mux, sessionsDir := setupSessionTestHandler(t)
	now := time.Now().UTC().Truncate(time.Second)

	writeTestLegacySession(
		t,
		sessionsDir,
		"voice-abc",
		"今天天气怎么样\n注意：请用适合朗读的纯文字直接回答，不要使用 Markdown。",
		"今天多云转晴。",
		now.Add(-5*time.Second),
	)
	writeTestLegacySession(
		t,
		sessionsDir,
		"web-123",
		"帮我写个脚本",
		"好的。",
		now.Add(-2*time.Minute),
	)

	// 1. List all: verify source detection, cleaned title, and active flag.
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/sessions", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/sessions status = %d, body = %s", rec.Code, rec.Body.String())
	}

	var items []sessionListItem
	if err := json.Unmarshal(rec.Body.Bytes(), &items); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(items) != 2 {
		t.Fatalf("len(items) = %d, want 2", len(items))
	}
	if items[0].ID != "voice-abc" || items[0].Source != "voice" || !items[0].Active {
		t.Fatalf("unexpected voice item: %+v", items[0])
	}
	if items[0].Title != "今天天气怎么样" {
		t.Fatalf("voice title = %q, want stripped voice prompt", items[0].Title)
	}
	if items[1].ID != "web-123" || items[1].Source != "web" || items[1].Active {
		t.Fatalf("unexpected web item: %+v", items[1])
	}

	// 2. Rename & pin the older web session -> should sort first.
	patchBody := `{"title":"我的脚本助手","pinned":true}`
	patchRec := httptest.NewRecorder()
	mux.ServeHTTP(patchRec, httptest.NewRequest(http.MethodPatch, "/api/sessions/web-123", strings.NewReader(patchBody)))
	if patchRec.Code != http.StatusOK {
		t.Fatalf("PATCH status = %d, body = %s", patchRec.Code, patchRec.Body.String())
	}

	rec2 := httptest.NewRecorder()
	mux.ServeHTTP(rec2, httptest.NewRequest(http.MethodGet, "/api/sessions", nil))
	items = nil
	_ = json.Unmarshal(rec2.Body.Bytes(), &items)
	if len(items) != 2 || items[0].ID != "web-123" || !items[0].Pinned || items[0].Title != "我的脚本助手" {
		t.Fatalf("pinned session not sorted first or renamed: %+v", items)
	}

	// 3. Search & source filter.
	recVoice := httptest.NewRecorder()
	mux.ServeHTTP(recVoice, httptest.NewRequest(http.MethodGet, "/api/sessions?source=voice&q=天气", nil))
	items = nil
	_ = json.Unmarshal(recVoice.Body.Bytes(), &items)
	if len(items) != 1 || items[0].ID != "voice-abc" {
		t.Fatalf("voice search unexpected: %+v", items)
	}

	// 4. Missing session returns 404 on PATCH.
	rec404 := httptest.NewRecorder()
	mux.ServeHTTP(rec404, httptest.NewRequest(http.MethodPatch, "/api/sessions/nonexistent", strings.NewReader(`{"pinned":true}`)))
	if rec404.Code != http.StatusNotFound {
		t.Fatalf("PATCH missing session = %d, want 404", rec404.Code)
	}
}

func TestSessionEvents_EmitsSnapshotAndChangeOnUpdate(t *testing.T) {
	h, mux, sessionsDir := setupSessionTestHandler(t)
	now := time.Now().UTC().Truncate(time.Second)
	writeTestLegacySession(t, sessionsDir, "voice-live", "你好爱丽丝", "我在。", now)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	req := httptest.NewRequest(http.MethodGet, "/api/sessions/events", nil).WithContext(ctx)
	pr, pw := newPipeResponseWriter()

	done := make(chan struct{})
	go func() {
		defer close(done)
		mux.ServeHTTP(pw, req)
	}()

	reader := bufio.NewReader(pr)
	readEvent := func() (string, string) {
		t.Helper()
		var eventName, dataLine string
		for {
			line, err := reader.ReadString('\n')
			if err != nil {
				t.Fatalf("read SSE line: %v", err)
			}
			line = strings.TrimRight(line, "\r\n")
			if strings.HasPrefix(line, "event: ") {
				eventName = strings.TrimPrefix(line, "event: ")
			} else if strings.HasPrefix(line, "data: ") {
				dataLine = strings.TrimPrefix(line, "data: ")
			} else if line == "" && eventName != "" {
				return eventName, dataLine
			}
		}
	}

	ev, data := readEvent()
	if ev != "sessions_snapshot" || !strings.Contains(data, "voice-live") {
		t.Fatalf("initial event = %q data = %s", ev, data)
	}

	h.notifySessionEvents()

	ev2, data2 := readEvent()
	if ev2 != "sessions_changed" || !strings.Contains(data2, "voice-live") {
		t.Fatalf("change event = %q data = %s", ev2, data2)
	}

	cancel()
	<-done
}

func TestReadJSONLSession_PreservesSkippedMessages(t *testing.T) {
	h, _, sessionsDir := setupSessionTestHandler(t)

	const key = "sk_v1_summarized_session"
	metaJSON := `{"key":"sk_v1_summarized_session","summary":"old summary","skip":2,"count":4,"created_at":"2026-12-03T01:00:00+08:00","updated_at":"2026-12-03T02:00:00+08:00"}`
	jsonl := strings.Join([]string{
		`{"role":"user","content":"first question"}`,
		`{"role":"assistant","content":"first answer"}`,
		`{"role":"user","content":"second question"}`,
		`{"role":"assistant","content":"second answer"}`,
	}, "\n") + "\n"

	if err := os.WriteFile(filepath.Join(sessionsDir, key+".meta.json"), []byte(metaJSON), 0o600); err != nil {
		t.Fatalf("write meta: %v", err)
	}
	if err := os.WriteFile(filepath.Join(sessionsDir, key+".jsonl"), []byte(jsonl), 0o600); err != nil {
		t.Fatalf("write jsonl: %v", err)
	}

	sess, err := h.readJSONLSession(sessionsDir, key)
	if err != nil {
		t.Fatalf("readJSONLSession: %v", err)
	}
	if len(sess.Messages) != 4 {
		t.Fatalf("messages count = %d, want all 4 preserved despite skip=2", len(sess.Messages))
	}
	if sess.Messages[0].Content != "first question" || sess.Messages[3].Content != "second answer" {
		t.Fatalf("unexpected messages: %+v", sess.Messages)
	}
}

type pipeResponseWriter struct {
	header http.Header
	w      *os.File
}

func newPipeResponseWriter() (*os.File, *pipeResponseWriter) {
	r, w, err := os.Pipe()
	if err != nil {
		panic(err)
	}
	return r, &pipeResponseWriter{header: make(http.Header), w: w}
}

func (p *pipeResponseWriter) Header() http.Header         { return p.header }
func (p *pipeResponseWriter) WriteHeader(int)             {}
func (p *pipeResponseWriter) Write(b []byte) (int, error) { return p.w.Write(b) }
func (p *pipeResponseWriter) Flush()                      {}
