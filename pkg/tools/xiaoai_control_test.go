package tools

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestXiaoAIControlTool_ExecuteSuccessAndValidation(t *testing.T) {
	var gotText string
	var gotSilent bool

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/api/xiaoai/ask" {
			http.Error(w, "bad path", http.StatusNotFound)
			return
		}
		var body struct {
			Text   string `json:"text"`
			Silent bool   `json:"silent"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		gotText = body.Text
		gotSilent = body.Silent
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"success":true,"text":"打开客厅灯","silent":true}`))
	}))
	defer srv.Close()

	tool := NewXiaoAIControlTool(srv.URL)

	// Missing command -> error
	errRes := tool.Execute(context.Background(), map[string]any{"command": "   "})
	if !errRes.IsError {
		t.Fatalf("expected error for blank command, got %+v", errRes)
	}

	// Normal command -> silent defaults true
	okRes := tool.Execute(context.Background(), map[string]any{"command": "打开客厅灯"})
	if okRes.IsError {
		t.Fatalf("unexpected error: %+v", okRes)
	}
	if gotText != "打开客厅灯" || !gotSilent {
		t.Fatalf("bridge received text=%q silent=%v, want 打开客厅灯 / true", gotText, gotSilent)
	}
	if !strings.Contains(okRes.ForLLM, "打开客厅灯") {
		t.Fatalf("unexpected result text: %q", okRes.ForLLM)
	}
}

func TestXiaoAIControlTool_HandlesBridgeFailure(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"success":false,"error":"Speaker not initialized"}`, http.StatusServiceUnavailable)
	}))
	defer srv.Close()

	tool := NewXiaoAIControlTool(srv.URL)
	res := tool.Execute(context.Background(), map[string]any{"command": "关灯"})
	if !res.IsError {
		t.Fatalf("expected error on 503 response, got %+v", res)
	}
}
