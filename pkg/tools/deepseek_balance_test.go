package tools

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestResolveDeepSeekBalanceEndpoint(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"", "https://api.deepseek.com/user/balance"},
		{"https://api.deepseek.com", "https://api.deepseek.com/user/balance"},
		{"https://api.deepseek.com/v1", "https://api.deepseek.com/user/balance"},
		{"https://api.deepseek.com/v1/", "https://api.deepseek.com/user/balance"},
	}
	for _, tc := range cases {
		if got := resolveDeepSeekBalanceEndpoint(tc.in); got != tc.want {
			t.Fatalf("resolveDeepSeekBalanceEndpoint(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestDeepSeekBalanceTool_Execute(t *testing.T) {
	var gotPath, gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"is_available":true,"balance_infos":[{"currency":"CNY","total_balance":"47.09","granted_balance":"0.00","topped_up_balance":"47.09"}]}`))
	}))
	defer srv.Close()

	tool := NewDeepSeekBalanceTool(srv.URL+"/v1", "sk-test-key")
	res := tool.Execute(context.Background(), nil)
	if res.IsError {
		t.Fatalf("unexpected error: %s", res.ForLLM)
	}
	if gotPath != "/user/balance" {
		t.Fatalf("path = %q, want /user/balance", gotPath)
	}
	if gotAuth != "Bearer sk-test-key" {
		t.Fatalf("auth = %q, want Bearer sk-test-key", gotAuth)
	}
	if !strings.Contains(res.ForLLM, `"total_balance":"47.09"`) {
		t.Fatalf("unexpected result: %s", res.ForLLM)
	}
}

func TestDeepSeekBalanceTool_ErrorAndEmptyKey(t *testing.T) {
	emptyTool := NewDeepSeekBalanceTool("", "")
	if res := emptyTool.Execute(context.Background(), nil); !res.IsError {
		t.Fatalf("expected error for empty API key")
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":{"message":"invalid key"}}`))
	}))
	defer srv.Close()

	tool := NewDeepSeekBalanceTool(srv.URL, "sk-bad")
	res := tool.Execute(context.Background(), nil)
	if !res.IsError || !strings.Contains(res.ForLLM, "HTTP 401") {
		t.Fatalf("expected HTTP 401 error, got IsError=%v ForLLM=%q", res.IsError, res.ForLLM)
	}
}
