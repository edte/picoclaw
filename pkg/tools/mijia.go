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

const MijiaToolName = "mijia"

type MijiaTool struct {
	baseURL string
	client  *http.Client
}

func NewMijiaTool(baseURL string) *MijiaTool {
	return &MijiaTool{
		baseURL: strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		client:  &http.Client{Timeout: 15 * time.Second},
	}
}

func (t *MijiaTool) Name() string {
	return MijiaToolName
}

func (t *MijiaTool) Description() string {
	return "Query and control Mi Home (Mijia) smart home devices directly via Mi Home cloud (silently, without waking XiaoAI). Use action='list_devices' first to discover all devices (temperature/humidity sensors, lights, air conditioners, curtains, plugs) and manual scenes; action='get_status' to read live sensor values (e.g. room temperature, humidity, power state) and see writable properties; action='set_property' or 'run_action' to control a device; action='run_scene' to run a Mi Home scene."
}

func (t *MijiaTool) Parameters() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"action": map[string]any{
				"type":        "string",
				"enum":        []string{"list_devices", "get_status", "set_property", "run_action", "run_scene"},
				"description": "Operation to perform on Mi Home",
			},
			"device_name": map[string]any{
				"type":        "string",
				"description": "Device name (exact or partial, e.g. '卧室温度计', '客厅灯'). Used by get_status/set_property/run_action.",
			},
			"did": map[string]any{
				"type":        "string",
				"description": "Device ID from list_devices (optional, preferred when multiple devices share similar names).",
			},
			"prop_name": map[string]any{
				"type":        "string",
				"description": "Property name to set (from get_status writable_properties, e.g. 'on', 'target-temperature', 'brightness').",
			},
			"action_name": map[string]any{
				"type":        "string",
				"description": "Action name to run (from get_status actions).",
			},
			"value": map[string]any{
				"description": "Property value to set (bool, number, or string) or action parameter list.",
			},
			"scene": map[string]any{
				"type":        "string",
				"description": "Manual scene name or scene_id for action='run_scene'.",
			},
		},
		"required": []string{"action"},
	}
}

func (t *MijiaTool) Execute(ctx context.Context, args map[string]any) *ToolResult {
	action, _ := args["action"].(string)
	action = strings.TrimSpace(action)

	switch action {
	case "list_devices":
		return t.doRequest(ctx, http.MethodGet, "/api/mijia/devices", nil)

	case "get_status":
		payload := map[string]any{}
		if v, ok := args["did"].(string); ok && strings.TrimSpace(v) != "" {
			payload["did"] = strings.TrimSpace(v)
		}
		if v, ok := args["device_name"].(string); ok && strings.TrimSpace(v) != "" {
			payload["device_name"] = strings.TrimSpace(v)
		}
		if len(payload) == 0 {
			return ErrorResult("get_status requires 'device_name' or 'did'")
		}
		return t.doRequest(ctx, http.MethodPost, "/api/mijia/device/status", payload)

	case "set_property":
		propName, _ := args["prop_name"].(string)
		propName = strings.TrimSpace(propName)
		if propName == "" {
			return ErrorResult("set_property requires 'prop_name'")
		}
		payload := map[string]any{
			"prop_name": propName,
			"value":     args["value"],
		}
		if v, ok := args["did"].(string); ok && strings.TrimSpace(v) != "" {
			payload["did"] = strings.TrimSpace(v)
		}
		if v, ok := args["device_name"].(string); ok && strings.TrimSpace(v) != "" {
			payload["device_name"] = strings.TrimSpace(v)
		}
		if payload["did"] == nil && payload["device_name"] == nil {
			return ErrorResult("set_property requires 'device_name' or 'did'")
		}
		return t.doRequest(ctx, http.MethodPost, "/api/mijia/device/control", payload)

	case "run_action":
		actionName, _ := args["action_name"].(string)
		actionName = strings.TrimSpace(actionName)
		if actionName == "" {
			return ErrorResult("run_action requires 'action_name'")
		}
		payload := map[string]any{
			"action_name": actionName,
		}
		if val, exists := args["value"]; exists && val != nil {
			payload["value"] = val
		}
		if v, ok := args["did"].(string); ok && strings.TrimSpace(v) != "" {
			payload["did"] = strings.TrimSpace(v)
		}
		if v, ok := args["device_name"].(string); ok && strings.TrimSpace(v) != "" {
			payload["device_name"] = strings.TrimSpace(v)
		}
		if payload["did"] == nil && payload["device_name"] == nil {
			return ErrorResult("run_action requires 'device_name' or 'did'")
		}
		return t.doRequest(ctx, http.MethodPost, "/api/mijia/device/control", payload)

	case "run_scene":
		scene, _ := args["scene"].(string)
		scene = strings.TrimSpace(scene)
		if scene == "" {
			return ErrorResult("run_scene requires 'scene'")
		}
		return t.doRequest(ctx, http.MethodPost, "/api/mijia/scene/run", map[string]any{"scene": scene})

	default:
		return ErrorResult(fmt.Sprintf("Unsupported mijia action %q (expected list_devices, get_status, set_property, run_action, run_scene)", action))
	}
}

func (t *MijiaTool) doRequest(ctx context.Context, method, path string, payload any) *ToolResult {
	var bodyReader io.Reader
	if payload != nil {
		encoded, err := json.Marshal(payload)
		if err != nil {
			return ErrorResult(fmt.Sprintf("Failed to encode mijia request: %v", err))
		}
		bodyReader = bytes.NewReader(encoded)
	}

	endpoint := t.baseURL + path
	logger.DebugCF("tools", "Calling Mijia bridge", map[string]any{
		"method":   method,
		"endpoint": endpoint,
		"payload":  payload,
	})

	req, err := http.NewRequestWithContext(ctx, method, endpoint, bodyReader)
	if err != nil {
		return ErrorResult(fmt.Sprintf("Failed to create mijia request: %v", err))
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := t.client.Do(req)
	if err != nil {
		logger.ErrorCF("tools", "Mijia bridge request failed", map[string]any{
			"endpoint": endpoint,
			"error":    err.Error(),
		})
		return ErrorResult(fmt.Sprintf("Failed to contact Mijia bridge: %v", err))
	}
	defer resp.Body.Close()

	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
	logger.DebugCF("tools", "Mijia bridge response", map[string]any{
		"endpoint": endpoint,
		"status":   resp.StatusCode,
		"body":     string(raw),
	})

	var envelope struct {
		Success bool            `json:"success"`
		Data    json.RawMessage `json:"data"`
		Error   string          `json:"error"`
	}
	if err := json.Unmarshal(raw, &envelope); err == nil {
		if !envelope.Success || resp.StatusCode >= 400 {
			msg := envelope.Error
			if msg == "" {
				msg = strings.TrimSpace(string(raw))
			}
			return ErrorResult(fmt.Sprintf("Mijia error: %s", msg))
		}
		return NewToolResult(string(envelope.Data))
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return ErrorResult(fmt.Sprintf("Mijia bridge HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw))))
	}
	return NewToolResult(string(raw))
}
