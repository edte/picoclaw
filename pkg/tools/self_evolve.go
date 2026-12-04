package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/sipeed/picoclaw/pkg/logger"
)

const SelfEvolveToolName = "self_evolve"

// SelfEvolveTool talks to the local root-owned alice-evolve daemon (127.0.0.1:9099)
// so Alice can safely test, build, atomically swap, healthcheck, and auto-rollback
// code changes in /opt/src/picoclaw and /opt/src/open-xiaoai-bridge without root shell access.
type SelfEvolveTool struct {
	baseURL string
	client  *http.Client
}

func NewSelfEvolveTool(baseURL string) *SelfEvolveTool {
	return &SelfEvolveTool{
		baseURL: strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		client:  &http.Client{Timeout: 5 * time.Minute},
	}
}

func (t *SelfEvolveTool) Name() string {
	return SelfEvolveToolName
}

func (t *SelfEvolveTool) Description() string {
	return "Inspect self-evolution status or trigger a gated build/test/deploy/rollback for /opt/src/picoclaw (Go) or /opt/src/open-xiaoai-bridge (Python) via the local alice-evolve daemon. Always runs security checks, secret scan, unit tests, backup, 15s healthcheck, and automatic rollback on failure."
}

func (t *SelfEvolveTool) Parameters() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"action": map[string]any{
				"type":        "string",
				"enum":        []string{"status", "deploy", "rollback"},
				"description": "status: inspect repos, Go/swap state, and last deploy result; deploy: run security gate, tests, build, and auto-verified swap; rollback: restore previous known-good version.",
			},
			"target": map[string]any{
				"type":        "string",
				"enum":        []string{"picoclaw", "oxbridge"},
				"description": "Required for deploy and rollback.",
			},
			"message": map[string]any{
				"type":        "string",
				"description": "Short commit summary describing the code change (used for deploy).",
			},
		},
		"required": []string{"action"},
	}
}

func (t *SelfEvolveTool) Execute(ctx context.Context, args map[string]any) *ToolResult {
	action, _ := args["action"].(string)
	action = strings.ToLower(strings.TrimSpace(action))

	switch action {
	case "status":
		return t.callDaemon(ctx, http.MethodGet, "/status", nil)
	case "deploy":
		target, _ := args["target"].(string)
		target = strings.ToLower(strings.TrimSpace(target))
		if target != "picoclaw" && target != "oxbridge" {
			return ErrorResult("deploy requires target='picoclaw' or target='oxbridge'")
		}
		message, _ := args["message"].(string)
		return t.callDaemon(ctx, http.MethodPost, "/deploy", map[string]any{
			"target":  target,
			"message": strings.TrimSpace(message),
		})
	case "rollback":
		target, _ := args["target"].(string)
		target = strings.ToLower(strings.TrimSpace(target))
		if target != "picoclaw" && target != "oxbridge" {
			return ErrorResult("rollback requires target='picoclaw' or target='oxbridge'")
		}
		return t.callDaemon(ctx, http.MethodPost, "/rollback", map[string]any{
			"target": target,
		})
	default:
		return ErrorResult(fmt.Sprintf("unsupported self_evolve action %q (want status, deploy, or rollback)", action))
	}
}

func (t *SelfEvolveTool) callDaemon(ctx context.Context, method, path string, payload map[string]any) *ToolResult {
	endpoint := t.baseURL + path
	var bodyReader io.Reader
	if payload != nil {
		raw, err := json.Marshal(payload)
		if err != nil {
			return ErrorResult(fmt.Sprintf("failed to encode request: %v", err))
		}
		bodyReader = bytes.NewReader(raw)
	}

	req, err := http.NewRequestWithContext(ctx, method, endpoint, bodyReader)
	if err != nil {
		return ErrorResult(fmt.Sprintf("failed to build request: %v", err))
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	logger.DebugCF("tools", "Calling alice-evolve daemon", map[string]any{
		"method":   method,
		"endpoint": endpoint,
		"payload":  payload,
	})

	resp, err := t.client.Do(req)
	if err != nil {
		logger.ErrorCF("tools", "alice-evolve daemon request failed", map[string]any{
			"endpoint": endpoint,
			"error":    err.Error(),
		})
		return ErrorResult(fmt.Sprintf("Failed to contact alice-evolve daemon (%s): %v", endpoint, err))
	}
	defer resp.Body.Close()

	respBytes, err := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	if err != nil {
		return ErrorResult(fmt.Sprintf("Failed to read alice-evolve response: %v", err))
	}
	bodyText := strings.TrimSpace(string(respBytes))

	if resp.StatusCode >= 400 {
		return ErrorResult(fmt.Sprintf("alice-evolve returned HTTP %d: %s", resp.StatusCode, bodyText))
	}
	return NewToolResult(bodyText)
}
