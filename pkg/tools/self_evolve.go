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
			"verbose": map[string]any{
				"type":        "boolean",
				"description": "Return full raw JSON instead of concise summary (default false).",
			},
		},
		"required": []string{"action"},
	}
}

func (t *SelfEvolveTool) Execute(ctx context.Context, args map[string]any) *ToolResult {
	action, _ := args["action"].(string)
	action = strings.ToLower(strings.TrimSpace(action))
	verbose, _ := args["verbose"].(bool)

	switch action {
	case "status":
		return t.callDaemon(ctx, http.MethodGet, "/status", nil, action, verbose)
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
		}, action, verbose)
	case "rollback":
		target, _ := args["target"].(string)
		target = strings.ToLower(strings.TrimSpace(target))
		if target != "picoclaw" && target != "oxbridge" {
			return ErrorResult("rollback requires target='picoclaw' or target='oxbridge'")
		}
		return t.callDaemon(ctx, http.MethodPost, "/rollback", map[string]any{
			"target": target,
		}, action, verbose)
	default:
		return ErrorResult(fmt.Sprintf("unsupported self_evolve action %q (want status, deploy, or rollback)", action))
	}
}

func (t *SelfEvolveTool) callDaemon(ctx context.Context, method, path string, payload map[string]any, action string, verbose bool) *ToolResult {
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
	if verbose {
		return NewToolResult(bodyText)
	}
	return NewToolResult(formatSelfEvolveSummary(action, respBytes, bodyText))
}

func formatSelfEvolveSummary(action string, raw []byte, fallback string) string {
	if action == "status" {
		var st struct {
			Deploying bool `json:"deploying"`
			Picoclaw  struct {
				Branch       string   `json:"branch"`
				Head         string   `json:"head"`
				ChangedFiles []string `json:"changed_files"`
				HasRollback  bool     `json:"has_rollback"`
			} `json:"picoclaw"`
			Oxbridge struct {
				Branch       string   `json:"branch"`
				Head         string   `json:"head"`
				ChangedFiles []string `json:"changed_files"`
				HasRollback  bool     `json:"has_rollback"`
			} `json:"oxbridge"`
			LastDeploy *struct {
				Time      string `json:"time"`
				Target    string `json:"target"`
				Status    string `json:"status"`
				Message   string `json:"message"`
				CommitSHA string `json:"commit_sha"`
				Detail    string `json:"detail"`
			} `json:"last_deploy"`
		}
		if err := json.Unmarshal(raw, &st); err != nil {
			return fallback
		}
		var sb strings.Builder
		fmt.Fprintf(&sb, "deploying=%t", st.Deploying)
		if st.Picoclaw.Branch != "" || st.Picoclaw.Head != "" {
			fmt.Fprintf(&sb, " picoclaw=%s@%s(changed=%d,rollback=%t)",
				st.Picoclaw.Branch, shortSHA(st.Picoclaw.Head), len(st.Picoclaw.ChangedFiles), st.Picoclaw.HasRollback)
		}
		if st.Oxbridge.Branch != "" || st.Oxbridge.Head != "" {
			fmt.Fprintf(&sb, " oxbridge=%s@%s(changed=%d,rollback=%t)",
				st.Oxbridge.Branch, shortSHA(st.Oxbridge.Head), len(st.Oxbridge.ChangedFiles), st.Oxbridge.HasRollback)
		}
		if st.LastDeploy != nil {
			fmt.Fprintf(&sb, "\nlast_deploy: %s target=%s time=%s", st.LastDeploy.Status, st.LastDeploy.Target, st.LastDeploy.Time)
			if st.LastDeploy.CommitSHA != "" {
				sb.WriteString(" commit=" + shortSHA(st.LastDeploy.CommitSHA))
			}
			if st.LastDeploy.Message != "" {
				sb.WriteString(" msg=" + st.LastDeploy.Message)
			}
			if st.LastDeploy.Detail != "" {
				sb.WriteString(" detail=" + st.LastDeploy.Detail)
			}
		}
		return sb.String()
	}

	var rec struct {
		Status     string `json:"status"`
		Target     string `json:"target"`
		CommitSHA  string `json:"commit_sha"`
		DurationMs int64  `json:"duration_ms"`
		Message    string `json:"message"`
		Detail     string `json:"detail"`
	}
	if err := json.Unmarshal(raw, &rec); err != nil || rec.Status == "" {
		return fallback
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "%s: target=%s", rec.Status, rec.Target)
	if rec.CommitSHA != "" {
		sb.WriteString(" commit=" + shortSHA(rec.CommitSHA))
	}
	if rec.DurationMs > 0 {
		fmt.Fprintf(&sb, " duration=%dms", rec.DurationMs)
	}
	if rec.Message != "" {
		sb.WriteString(" msg=" + rec.Message)
	}
	if rec.Detail != "" {
		sb.WriteString(" detail=" + rec.Detail)
	}
	return sb.String()
}

func shortSHA(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > 7 {
		return s[:7]
	}
	return s
}
