package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/sipeed/picoclaw/pkg/auth"
	"github.com/sipeed/picoclaw/pkg/config"
	"github.com/sipeed/picoclaw/pkg/logger"
	"github.com/sipeed/picoclaw/pkg/modelstats"
)

const ModelToolName = "model"

const defaultDeepSeekBalanceBase = "https://api.deepseek.com"

// ModelTool inspects configured models, local usage/cache-hit statistics,
// DeepSeek account balance, and OAuth credential status.
type ModelTool struct {
	cfg    *config.Config
	client *http.Client
}

// NewModelTool creates a ModelTool backed by cfg and modelstats.Default().
func NewModelTool(cfg *config.Config) *ModelTool {
	return &ModelTool{
		cfg:    cfg,
		client: &http.Client{Timeout: 10 * time.Second},
	}
}

func (t *ModelTool) Name() string {
	return ModelToolName
}

func (t *ModelTool) Description() string {
	return "Inspect configured LLM models, local usage and prompt cache hit rate statistics, DeepSeek account balance, and OAuth status. Supports optional target filter ('all', 'deepseek', 'codex', or a model_name such as 'deepseek-flash' or 'gpt-6.2-sol')."
}

func (t *ModelTool) Parameters() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"target": map[string]any{
				"type":        "string",
				"description": "Optional target model or provider filter: 'all' (default), 'deepseek', 'codex', or a configured model_name.",
			},
			"verbose": map[string]any{
				"type":        "boolean",
				"description": "Return full JSON payload instead of concise summary (default false).",
			},
		},
	}
}

type modelReport struct {
	Target          string                `json:"target"`
	DefaultModel    string                `json:"default_model,omitempty"`
	ImageModel      string                `json:"image_model,omitempty"`
	Fallbacks       []string              `json:"fallbacks,omitempty"`
	Models          []modelEntryReport    `json:"models"`
	DeepSeekBalance *deepSeekBalanceState `json:"deepseek_balance,omitempty"`
	CodexOAuth      *codexOAuthState      `json:"codex_oauth,omitempty"`
}

type modelEntryReport struct {
	ModelName     string                 `json:"model_name"`
	Model         string                 `json:"model"`
	Provider      string                 `json:"provider,omitempty"`
	APIBase       string                 `json:"api_base,omitempty"`
	ThinkingLevel string                 `json:"thinking_level,omitempty"`
	IsDefault     bool                   `json:"is_default,omitempty"`
	IsImageModel  bool                   `json:"is_image_model,omitempty"`
	IsFallback    bool                   `json:"is_fallback,omitempty"`
	Stats         *modelstats.ModelStats `json:"stats,omitempty"`
}

type deepSeekBalanceState struct {
	IsAvailable  bool             `json:"is_available"`
	BalanceInfos []map[string]any `json:"balance_infos,omitempty"`
	Error        string           `json:"error,omitempty"`
}

type codexOAuthState struct {
	LoggedIn     bool   `json:"logged_in"`
	AuthMethod   string `json:"auth_method,omitempty"`
	ExpiresAt    string `json:"expires_at,omitempty"`
	Expired      bool   `json:"expired,omitempty"`
	NeedsRefresh bool   `json:"needs_refresh,omitempty"`
	Error        string `json:"error,omitempty"`
}

func (t *ModelTool) Execute(ctx context.Context, args map[string]any) *ToolResult {
	target := "all"
	if raw, ok := args["target"].(string); ok && strings.TrimSpace(raw) != "" {
		target = strings.TrimSpace(raw)
	}

	report := modelReport{
		Target: target,
		Models: []modelEntryReport{},
	}

	var defaultModel, imageModel string
	fallbackSet := make(map[string]bool)
	if t.cfg != nil {
		defaultModel = strings.TrimSpace(t.cfg.Agents.Defaults.GetModelName())
		imageModel = strings.TrimSpace(t.cfg.Agents.Defaults.ImageModel)
		report.DefaultModel = defaultModel
		report.ImageModel = imageModel
		if len(t.cfg.Agents.Defaults.ModelFallbacks) > 0 {
			report.Fallbacks = append([]string(nil), t.cfg.Agents.Defaults.ModelFallbacks...)
			for _, fb := range t.cfg.Agents.Defaults.ModelFallbacks {
				fallbackSet[strings.TrimSpace(fb)] = true
			}
		}
	}

	statsMap := modelstats.Default().Snapshot()
	var deepSeekBase, deepSeekKey string
	matchedDeepSeek := false
	matchedCodex := false

	if t.cfg != nil {
		for _, m := range t.cfg.ModelList {
			if m == nil {
				continue
			}
			if !matchesModelTarget(m, target) {
				continue
			}

			isDS := isDeepSeekModelConfig(m)
			isCodex := isCodexModelConfig(m)
			if isDS {
				matchedDeepSeek = true
				if deepSeekKey == "" {
					if key := strings.TrimSpace(m.APIKey()); key != "" {
						deepSeekBase = m.APIBase
						deepSeekKey = key
					}
				}
			}
			if isCodex {
				matchedCodex = true
			}

			entry := modelEntryReport{
				ModelName:     m.ModelName,
				Model:         m.Model,
				Provider:      m.Provider,
				APIBase:       m.APIBase,
				ThinkingLevel: m.ThinkingLevel,
				IsDefault:     m.ModelName != "" && m.ModelName == defaultModel,
				IsImageModel:  m.ModelName != "" && m.ModelName == imageModel,
				IsFallback:    fallbackSet[m.ModelName],
			}
			if st, ok := findModelStats(statsMap, m.ModelName, m.Model); ok {
				stCopy := st
				entry.Stats = &stCopy
			}
			report.Models = append(report.Models, entry)
		}
	}

	// Include recorded stats for models not currently in ModelList if target == "all"
	// or target directly matches a recorded model name.
	if len(report.Models) == 0 && !strings.EqualFold(target, "all") {
		if st, ok := findModelStats(statsMap, target, ""); ok {
			stCopy := st
			report.Models = append(report.Models, modelEntryReport{
				ModelName: st.ModelName,
				Model:     st.ModelName,
				Provider:  st.Provider,
				Stats:     &stCopy,
			})
		}
	}

	lowerTarget := strings.ToLower(target)
	if matchedDeepSeek || lowerTarget == "deepseek" || lowerTarget == "ds" {
		if deepSeekKey == "" {
			deepSeekBase, deepSeekKey = findDeepSeekCreds(t.cfg)
		}
		if deepSeekKey != "" {
			report.DeepSeekBalance = t.queryDeepSeekBalance(ctx, deepSeekBase, deepSeekKey)
		} else if lowerTarget == "deepseek" || lowerTarget == "ds" {
			report.DeepSeekBalance = &deepSeekBalanceState{
				Error: "DeepSeek API key is not configured",
			}
		}
	}

	if matchedCodex || lowerTarget == "codex" || lowerTarget == "oauth" || lowerTarget == "openai" {
		report.CodexOAuth = readCodexOAuthState()
	}

	if len(report.Models) == 0 && report.DeepSeekBalance == nil && report.CodexOAuth == nil {
		return ErrorResult(fmt.Sprintf("No configured model matched target %q", target))
	}

	verbose, _ := args["verbose"].(bool)
	if verbose {
		out, err := json.MarshalIndent(report, "", "  ")
		if err != nil {
			return ErrorResult(fmt.Sprintf("Failed to encode model report: %v", err))
		}
		return NewToolResult(string(out))
	}
	return NewToolResult(formatCompactModelReport(report))
}

func formatCompactModelReport(r modelReport) string {
	var sb strings.Builder
	isAll := strings.EqualFold(r.Target, "all")
	if isAll && r.DefaultModel != "" {
		sb.WriteString("default=")
		sb.WriteString(r.DefaultModel)
		if len(r.Fallbacks) > 0 {
			sb.WriteString(" fallbacks=")
			sb.WriteString(strings.Join(r.Fallbacks, ","))
		}
		sb.WriteByte('\n')
	}

	for _, m := range r.Models {
		if isAll {
			sb.WriteString("- ")
		}
		sb.WriteString(m.ModelName)
		if m.IsDefault {
			sb.WriteString(" (default)")
		} else if m.IsFallback {
			sb.WriteString(" (fallback)")
		}
		sb.WriteString(": ")
		if m.Stats != nil {
			fmt.Fprintf(&sb, "req=%d fail=%d avg=%dms cache_hit=%.2f%%",
				m.Stats.Requests, m.Stats.Failures, m.Stats.AvgLatencyMs, m.Stats.CacheHitRatePct)
			if !isAll {
				fmt.Fprintf(&sb, " (hit=%d miss=%d)", m.Stats.CacheHitTokens, m.Stats.CacheMissTokens)
			}
			if m.Stats.LastError != "" {
				fmt.Fprintf(&sb, " last_err=%q", m.Stats.LastError)
			}
		} else {
			sb.WriteString("req=0")
		}
		if isAll && r.DeepSeekBalance != nil && isDeepSeekName(m.ModelName, m.Model, m.Provider) {
			sb.WriteByte(' ')
			sb.WriteString(formatBalanceInline(r.DeepSeekBalance))
		}
		if isAll && r.CodexOAuth != nil && isCodexName(m.ModelName, m.Model, m.Provider) {
			sb.WriteByte(' ')
			sb.WriteString(formatOAuthInline(r.CodexOAuth))
		}
		sb.WriteByte('\n')
	}

	if !isAll || len(r.Models) == 0 {
		if r.DeepSeekBalance != nil {
			sb.WriteString("balance: ")
			sb.WriteString(formatBalanceDetail(r.DeepSeekBalance))
			sb.WriteByte('\n')
		}
		if r.CodexOAuth != nil {
			sb.WriteString("oauth: ")
			sb.WriteString(formatOAuthInline(r.CodexOAuth))
			sb.WriteByte('\n')
		}
	}

	return strings.TrimRight(sb.String(), "\n")
}

func isDeepSeekName(modelName, model, provider string) bool {
	s := strings.ToLower(modelName + " " + model + " " + provider)
	return strings.Contains(s, "deepseek")
}

func isCodexName(modelName, model, provider string) bool {
	s := strings.ToLower(modelName + " " + model + " " + provider)
	return strings.Contains(s, "codex") || strings.Contains(s, "openai/") || strings.Contains(s, "gpt-")
}

func formatBalanceInline(b *deepSeekBalanceState) string {
	if b == nil {
		return ""
	}
	if b.Error != "" {
		return "balance_err=" + b.Error
	}
	if len(b.BalanceInfos) > 0 {
		info := b.BalanceInfos[0]
		return fmt.Sprintf("balance=%v %v", info["total_balance"], info["currency"])
	}
	return fmt.Sprintf("available=%t", b.IsAvailable)
}

func formatBalanceDetail(b *deepSeekBalanceState) string {
	if b == nil {
		return ""
	}
	if b.Error != "" {
		return "error: " + b.Error
	}
	if len(b.BalanceInfos) == 0 {
		return fmt.Sprintf("available=%t", b.IsAvailable)
	}
	var parts []string
	for _, info := range b.BalanceInfos {
		parts = append(parts, fmt.Sprintf("%v %v (granted=%v topped_up=%v)",
			info["total_balance"], info["currency"], info["granted_balance"], info["topped_up_balance"]))
	}
	return fmt.Sprintf("%s available=%t", strings.Join(parts, "; "), b.IsAvailable)
}

func formatOAuthInline(o *codexOAuthState) string {
	if o == nil {
		return ""
	}
	if o.Error != "" {
		return "oauth=err(" + o.Error + ")"
	}
	if !o.LoggedIn {
		return "oauth=logged_out"
	}
	if o.Expired {
		return "oauth=expired"
	}
	return "oauth=ok"
}

func (t *ModelTool) queryDeepSeekBalance(ctx context.Context, apiBase, apiKey string) *deepSeekBalanceState {
	endpoint := resolveDeepSeekBalanceEndpoint(apiBase)
	logger.DebugCF("tools", "Calling DeepSeek balance API", map[string]any{
		"endpoint": endpoint,
	})

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return &deepSeekBalanceState{Error: fmt.Sprintf("create request: %v", err)}
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+apiKey)

	resp, err := t.client.Do(req)
	if err != nil {
		logger.ErrorCF("tools", "DeepSeek balance request failed", map[string]any{
			"endpoint": endpoint,
			"error":    err.Error(),
		})
		return &deepSeekBalanceState{Error: fmt.Sprintf("request failed: %v", err)}
	}
	defer resp.Body.Close()

	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	body := strings.TrimSpace(string(raw))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return &deepSeekBalanceState{Error: fmt.Sprintf("HTTP %d: %s", resp.StatusCode, body)}
	}

	var parsed deepSeekBalanceState
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return &deepSeekBalanceState{Error: fmt.Sprintf("decode response: %v", err)}
	}
	return &parsed
}

func resolveDeepSeekBalanceEndpoint(apiBase string) string {
	base := strings.TrimRight(strings.TrimSpace(apiBase), "/")
	if base == "" {
		base = defaultDeepSeekBalanceBase
	}
	base = strings.TrimSuffix(base, "/v1")
	return base + "/user/balance"
}

func matchesModelTarget(m *config.ModelConfig, target string) bool {
	if m == nil {
		return false
	}
	t := strings.ToLower(strings.TrimSpace(target))
	if t == "" || t == "all" {
		return true
	}
	if t == "ds" {
		t = "deepseek"
	}
	if strings.EqualFold(m.ModelName, t) || strings.EqualFold(m.Model, t) {
		return true
	}
	if strings.Contains(strings.ToLower(m.ModelName), t) ||
		strings.Contains(strings.ToLower(m.Model), t) ||
		strings.Contains(strings.ToLower(m.Provider), t) ||
		strings.Contains(strings.ToLower(m.APIBase), t) {
		return true
	}
	if t == "codex" && isCodexModelConfig(m) {
		return true
	}
	return false
}

func isDeepSeekModelConfig(m *config.ModelConfig) bool {
	if m == nil {
		return false
	}
	return strings.Contains(strings.ToLower(m.Model), "deepseek") ||
		strings.Contains(strings.ToLower(m.ModelName), "deepseek") ||
		strings.Contains(strings.ToLower(m.Provider), "deepseek") ||
		strings.Contains(strings.ToLower(m.APIBase), "deepseek.com")
}

func isCodexModelConfig(m *config.ModelConfig) bool {
	if m == nil {
		return false
	}
	return strings.EqualFold(strings.TrimSpace(m.AuthMethod), "oauth") ||
		strings.Contains(strings.ToLower(m.Provider), "codex") ||
		strings.Contains(strings.ToLower(m.Model), "openai/") ||
		strings.Contains(strings.ToLower(m.Model), "codex")
}

func findDeepSeekCreds(cfg *config.Config) (string, string) {
	if cfg == nil {
		return "", ""
	}
	for _, m := range cfg.ModelList {
		if m == nil || !isDeepSeekModelConfig(m) {
			continue
		}
		if key := strings.TrimSpace(m.APIKey()); key != "" {
			return m.APIBase, key
		}
	}
	return "", ""
}

func findModelStats(stats map[string]modelstats.ModelStats, modelName, rawModel string) (modelstats.ModelStats, bool) {
	if st, ok := stats[strings.TrimSpace(modelName)]; ok {
		return st, true
	}
	if rawModel != "" {
		if st, ok := stats[strings.TrimSpace(rawModel)]; ok {
			return st, true
		}
	}
	return modelstats.ModelStats{}, false
}

func readCodexOAuthState() *codexOAuthState {
	cred, err := auth.GetCredential("openai")
	if err != nil {
		return &codexOAuthState{LoggedIn: false, Error: err.Error()}
	}
	if cred == nil || strings.TrimSpace(cred.AccessToken) == "" {
		return &codexOAuthState{LoggedIn: false}
	}
	st := &codexOAuthState{
		LoggedIn:     true,
		AuthMethod:   cred.AuthMethod,
		Expired:      cred.IsExpired(),
		NeedsRefresh: cred.NeedsRefresh(),
	}
	if !cred.ExpiresAt.IsZero() {
		st.ExpiresAt = cred.ExpiresAt.UTC().Format(time.RFC3339)
	}
	return st
}
