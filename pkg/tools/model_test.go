package tools

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sipeed/picoclaw/pkg/config"
	"github.com/sipeed/picoclaw/pkg/modelstats"
	"github.com/sipeed/picoclaw/pkg/providers/protocoltypes"
)

func TestModelToolDeepSeekAndAll(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/user/balance" {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("Authorization") != "Bearer sk-ds-test" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"is_available":true,"balance_infos":[{"currency":"CNY","total_balance":"12.34","granted_balance":"0.00","topped_up_balance":"12.34"}]}`))
	}))
	defer srv.Close()

	statsPath := filepath.Join(t.TempDir(), "model_stats.json")
	store := modelstats.InitDefault(statsPath)
	defer store.Close()

	store.Record("deepseek-flash", "deepseek", 100*time.Millisecond, &protocoltypes.UsageInfo{
		PromptTokens:          1000,
		CompletionTokens:      100,
		TotalTokens:           1100,
		PromptCacheHitTokens:  750,
		PromptCacheMissTokens: 250,
	}, nil)

	cfg := &config.Config{
		Agents: config.AgentsConfig{
			Defaults: config.AgentDefaults{
				ModelName:      "gpt-6.2-sol",
				ModelFallbacks: []string{"deepseek-flash"},
			},
		},
		ModelList: []*config.ModelConfig{
			{
				ModelName:  "gpt-6.2-sol",
				Model:      "openai/gpt-5.4",
				AuthMethod: "oauth",
			},
			{
				ModelName: "deepseek-flash",
				Model:     "deepseek/deepseek-chat",
				APIBase:   srv.URL + "/v1",
			},
		},
	}
	cfg.ModelList[1].SetAPIKey("sk-ds-test")

	tool := NewModelTool(cfg)

	// Default compact summary
	compactRes := tool.Execute(context.Background(), map[string]any{"target": "deepseek"})
	if compactRes.IsError {
		t.Fatalf("unexpected error: %s", compactRes.ForLLM)
	}
	if !strings.Contains(compactRes.ForLLM, "cache_hit=75.00%") || !strings.Contains(compactRes.ForLLM, "12.34 CNY") {
		t.Fatalf("expected compact summary with hit rate and balance, got:\n%s", compactRes.ForLLM)
	}
	if strings.Contains(compactRes.ForLLM, `"api_base"`) {
		t.Fatalf("compact summary should not contain raw JSON fields:\n%s", compactRes.ForLLM)
	}

	// Verbose full JSON
	res := tool.Execute(context.Background(), map[string]any{"target": "deepseek", "verbose": true})
	if res.IsError {
		t.Fatalf("unexpected error: %s", res.ForLLM)
	}

	var report modelReport
	if err := json.Unmarshal([]byte(res.ForLLM), &report); err != nil {
		t.Fatalf("invalid json: %v\n%s", err, res.ForLLM)
	}
	if len(report.Models) != 1 || report.Models[0].ModelName != "deepseek-flash" {
		t.Fatalf("unexpected matched models: %+v", report.Models)
	}
	if report.Models[0].Stats == nil || report.Models[0].Stats.CacheHitRatePct != 75 {
		t.Fatalf("unexpected stats: %+v", report.Models[0].Stats)
	}
	if report.DeepSeekBalance == nil || !report.DeepSeekBalance.IsAvailable || len(report.DeepSeekBalance.BalanceInfos) != 1 {
		t.Fatalf("unexpected deepseek balance: %+v", report.DeepSeekBalance)
	}

	allCompact := tool.Execute(context.Background(), map[string]any{})
	if allCompact.IsError || !strings.Contains(allCompact.ForLLM, "gpt-6.2-sol") || !strings.Contains(allCompact.ForLLM, "deepseek-flash") {
		t.Fatalf("unexpected compact all output: %s", allCompact.ForLLM)
	}

	allRes := tool.Execute(context.Background(), map[string]any{"verbose": true})
	if allRes.IsError {
		t.Fatalf("unexpected error for all: %s", allRes.ForLLM)
	}
	var allReport modelReport
	if err := json.Unmarshal([]byte(allRes.ForLLM), &allReport); err != nil {
		t.Fatalf("invalid json: %v", err)
	}
	if len(allReport.Models) != 2 {
		t.Fatalf("expected 2 models, got %d", len(allReport.Models))
	}

	missingRes := tool.Execute(context.Background(), map[string]any{"target": "nonexistent-model"})
	if !missingRes.IsError {
		t.Fatalf("expected error for nonexistent target, got: %s", missingRes.ForLLM)
	}
}

func TestSelfEvolveToolCompactAndVerbose(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"deploying": false,
			"picoclaw": {"branch": "alice-settings", "head": "1234567890abcdef", "changed_files": ["a.go"], "has_rollback": true},
			"oxbridge": {"branch": "alice", "head": "fedcba0987654321", "changed_files": [], "has_rollback": true},
			"last_deploy": {"time": "2026-12-13T07:00:00Z", "target": "picoclaw", "status": "success", "commit_sha": "1234567890", "message": "test"},
			"recent_logs": ["noise line 1", "noise line 2"]
		}`))
	}))
	defer srv.Close()

	tool := NewSelfEvolveTool(srv.URL)
	compact := tool.Execute(context.Background(), map[string]any{"action": "status"})
	if compact.IsError {
		t.Fatalf("unexpected error: %s", compact.ForLLM)
	}
	if !strings.Contains(compact.ForLLM, "picoclaw=alice-settings@1234567") || strings.Contains(compact.ForLLM, "noise line 1") {
		t.Fatalf("unexpected compact status output:\n%s", compact.ForLLM)
	}

	verbose := tool.Execute(context.Background(), map[string]any{"action": "status", "verbose": true})
	if verbose.IsError || !strings.Contains(verbose.ForLLM, "noise line 1") {
		t.Fatalf("expected raw json in verbose mode, got:\n%s", verbose.ForLLM)
	}
}
