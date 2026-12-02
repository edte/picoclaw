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

const XiaoAIControlToolName = "xiaoai_control"

type XiaoAIControlTool struct {
	baseURL string
	client  *http.Client
}

func NewXiaoAIControlTool(baseURL string) *XiaoAIControlTool {
	return &XiaoAIControlTool{
		baseURL: strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		client:  &http.Client{Timeout: 10 * time.Second},
	}
}

func (t *XiaoAIControlTool) Name() string {
	return XiaoAIControlToolName
}

func (t *XiaoAIControlTool) Description() string {
	return "Control Mi Home (Mijia) smart home devices or speaker settings by forwarding a concise Chinese command to the local XiaoAI assistant silently (e.g. '打开客厅灯', '关闭卧室空调', '把空调调到26度', '关闭窗帘', '音量调到30%'). Only use this when the user asks to control smart home devices, scenes, or speaker hardware; do NOT use for normal chatting or Q&A."
}

func (t *XiaoAIControlTool) Parameters() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"command": map[string]any{
				"type":        "string",
				"description": "Concise natural Chinese smart-home command for XiaoAI, e.g. '打开客厅灯' or '关闭卧室空调'",
			},
			"silent": map[string]any{
				"type":        "boolean",
				"description": "Execute silently without XiaoAI speaking (default true)",
			},
		},
		"required": []string{"command"},
	}
}

func (t *XiaoAIControlTool) Execute(ctx context.Context, args map[string]any) *ToolResult {
	command, ok := args["command"].(string)
	command = strings.TrimSpace(command)
	if !ok || command == "" {
		return ErrorResult("Missing or invalid 'command' argument: must be a non-empty string")
	}

	silent := true
	if rawSilent, exists := args["silent"]; exists {
		if b, ok := rawSilent.(bool); ok {
			silent = b
		}
	}

	reqBody, err := json.Marshal(map[string]any{
		"text":   command,
		"silent": silent,
	})
	if err != nil {
		return ErrorResult(fmt.Sprintf("Failed to encode XiaoAI request: %v", err))
	}

	endpoint := t.baseURL + "/api/xiaoai/ask"
	logger.DebugCF("tools", "Calling XiaoAI control bridge", map[string]any{
		"endpoint": endpoint,
		"command":  command,
		"silent":   silent,
	})

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(reqBody))
	if err != nil {
		return ErrorResult(fmt.Sprintf("Failed to build XiaoAI request: %v", err))
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := t.client.Do(req)
	if err != nil {
		logger.ErrorCF("tools", "XiaoAI control bridge request failed", map[string]any{
			"endpoint": endpoint,
			"command":  command,
			"error":    err.Error(),
		})
		return ErrorResult(fmt.Sprintf("Failed to contact XiaoAI bridge: %v", err))
	}
	defer resp.Body.Close()

	bodyBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	logger.DebugCF("tools", "XiaoAI control bridge response", map[string]any{
		"status": resp.StatusCode,
		"body":   string(bodyBytes),
	})

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return ErrorResult(fmt.Sprintf("XiaoAI bridge returned HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(bodyBytes))))
	}

	var parsed struct {
		Success bool   `json:"success"`
		Error   string `json:"error"`
	}
	if err := json.Unmarshal(bodyBytes, &parsed); err == nil && !parsed.Success {
		msg := parsed.Error
		if msg == "" {
			msg = "command failed"
		}
		return ErrorResult(fmt.Sprintf("XiaoAI command failed: %s", msg))
	}

	return NewToolResult(fmt.Sprintf("已通过小爱执行指令：%s", command))
}
