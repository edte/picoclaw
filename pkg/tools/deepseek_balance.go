package tools

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/sipeed/picoclaw/pkg/logger"
)

const DeepSeekBalanceToolName = "deepseek_balance"

const defaultDeepSeekBalanceBase = "https://api.deepseek.com"

type DeepSeekBalanceTool struct {
	endpoint string
	apiKey   string
	client   *http.Client
}

func NewDeepSeekBalanceTool(apiBase, apiKey string) *DeepSeekBalanceTool {
	return &DeepSeekBalanceTool{
		endpoint: resolveDeepSeekBalanceEndpoint(apiBase),
		apiKey:   strings.TrimSpace(apiKey),
		client:   &http.Client{Timeout: 10 * time.Second},
	}
}

func resolveDeepSeekBalanceEndpoint(apiBase string) string {
	base := strings.TrimRight(strings.TrimSpace(apiBase), "/")
	if base == "" {
		base = defaultDeepSeekBalanceBase
	}
	base = strings.TrimSuffix(base, "/v1")
	return base + "/user/balance"
}

func (t *DeepSeekBalanceTool) Name() string {
	return DeepSeekBalanceToolName
}

func (t *DeepSeekBalanceTool) Description() string {
	return "Query the current DeepSeek API account balance and availability (is_available, currency, total_balance, granted_balance, topped_up_balance). Use this whenever the user asks about DeepSeek / DS remaining balance, credits, quota, or how much money is left."
}

func (t *DeepSeekBalanceTool) Parameters() map[string]any {
	return map[string]any{
		"type":       "object",
		"properties": map[string]any{},
	}
}

func (t *DeepSeekBalanceTool) Execute(ctx context.Context, _ map[string]any) *ToolResult {
	if t.apiKey == "" {
		return ErrorResult("DeepSeek API key is not configured")
	}

	logger.DebugCF("tools", "Calling DeepSeek balance API", map[string]any{
		"endpoint": t.endpoint,
		"api_key":  t.apiKey,
	})

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, t.endpoint, nil)
	if err != nil {
		return ErrorResult(fmt.Sprintf("Failed to create DeepSeek balance request: %v", err))
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+t.apiKey)

	resp, err := t.client.Do(req)
	if err != nil {
		logger.ErrorCF("tools", "DeepSeek balance request failed", map[string]any{
			"endpoint": t.endpoint,
			"error":    err.Error(),
		})
		return ErrorResult(fmt.Sprintf("Failed to query DeepSeek balance: %v", err))
	}
	defer resp.Body.Close()

	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	body := strings.TrimSpace(string(raw))
	logger.DebugCF("tools", "DeepSeek balance API response", map[string]any{
		"endpoint": t.endpoint,
		"status":   resp.StatusCode,
		"body":     body,
	})

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		logger.ErrorCF("tools", "DeepSeek balance API returned non-2xx", map[string]any{
			"endpoint": t.endpoint,
			"status":   resp.StatusCode,
			"body":     body,
		})
		return ErrorResult(fmt.Sprintf("DeepSeek balance API HTTP %d: %s", resp.StatusCode, body))
	}

	return NewToolResult(body)
}
