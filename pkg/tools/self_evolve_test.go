package tools

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSelfEvolveTool_StatusDeployAndRollback(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/status":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"deploying":false,"swap_active":true}`))
		case r.Method == http.MethodPost && r.URL.Path == "/deploy":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["target"] == "picoclaw" && body["message"] == "bad" {
				w.WriteHeader(http.StatusUnprocessableEntity)
				_, _ = w.Write([]byte(`{"status":"failed","detail":"go test failed"}`))
				return
			}
			w.WriteHeader(http.StatusAccepted)
			_, _ = w.Write([]byte(`{"status":"scheduled_swap","target":"` + body["target"].(string) + `"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/rollback":
			w.WriteHeader(http.StatusAccepted)
			_, _ = w.Write([]byte(`{"status":"scheduled_swap","detail":"rollback scheduled"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	tool := NewSelfEvolveTool(srv.URL)

	res := tool.Execute(context.Background(), map[string]any{"action": "status"})
	if res.IsError || !strings.Contains(res.ForLLM, "deploying=false") {
		t.Fatalf("status failed: %+v", res)
	}
	resVerbose := tool.Execute(context.Background(), map[string]any{"action": "status", "verbose": true})
	if resVerbose.IsError || !strings.Contains(resVerbose.ForLLM, `"swap_active":true`) {
		t.Fatalf("verbose status failed: %+v", resVerbose)
	}

	res = tool.Execute(context.Background(), map[string]any{
		"action":  "deploy",
		"target":  "oxbridge",
		"message": "improve splitter",
	})
	if res.IsError || !strings.Contains(res.ForLLM, "scheduled_swap: target=oxbridge") {
		t.Fatalf("deploy oxbridge failed: %+v", res)
	}

	res = tool.Execute(context.Background(), map[string]any{
		"action":  "deploy",
		"target":  "picoclaw",
		"message": "bad",
	})
	if !res.IsError || !strings.Contains(res.ForLLM, "go test failed") {
		t.Fatalf("expected error on 422 deploy failure, got: %+v", res)
	}

	res = tool.Execute(context.Background(), map[string]any{
		"action": "rollback",
		"target": "picoclaw",
	})
	if res.IsError || !strings.Contains(res.ForLLM, "rollback scheduled") {
		t.Fatalf("rollback failed: %+v", res)
	}

	res = tool.Execute(context.Background(), map[string]any{"action": "deploy"})
	if !res.IsError {
		t.Fatalf("expected validation error when target missing")
	}
}
