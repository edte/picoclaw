package tools

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sipeed/picoclaw/pkg/memory"
	"github.com/sipeed/picoclaw/pkg/providers"
)

func writeTestJSONLSession(t *testing.T, dir, stem, key, scopeJSON string, msgs []providers.Message) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir sessions: %v", err)
	}
	var sb strings.Builder
	for _, m := range msgs {
		b, err := json.Marshal(m)
		if err != nil {
			t.Fatalf("marshal msg: %v", err)
		}
		sb.Write(b)
		sb.WriteByte('\n')
	}
	if err := os.WriteFile(filepath.Join(dir, stem+".jsonl"), []byte(sb.String()), 0o644); err != nil {
		t.Fatalf("write jsonl: %v", err)
	}
	meta := map[string]any{
		"key":        key,
		"created_at": time.Now().Add(-time.Hour),
		"updated_at": time.Now(),
	}
	if scopeJSON != "" {
		meta["scope"] = json.RawMessage(scopeJSON)
	}
	mb, _ := json.Marshal(meta)
	if err := os.WriteFile(filepath.Join(dir, stem+".meta.json"), mb, 0o644); err != nil {
		t.Fatalf("write meta: %v", err)
	}
}

func TestHistoryTool_SearchAcrossChannelsAndToolsToggle(t *testing.T) {
	ws := t.TempDir()
	sessionsDir := filepath.Join(ws, "sessions")

	t1 := time.Date(2026, 12, 3, 20, 15, 0, 0, time.Local)
	t2 := time.Date(2026, 12, 3, 21, 30, 0, 0, time.Local)

	writeTestJSONLSession(t, sessionsDir, "sk_voice_1", "agent:main:pico:voice-abc",
		`{"channel":"pico","dimensions":[{"kind":"chat","id":"voice-abc"}]}`,
		[]providers.Message{
			{Role: "user", Content: "今天室温多少度\n[语音规则]\n旧规则", CreatedAt: &t1},
			{Role: "assistant", ToolCalls: []providers.ToolCall{{ID: "c1", Name: "mijia", Function: &providers.FunctionCall{Name: "mijia", Arguments: `{"did":"100000001"}`}}}, CreatedAt: &t1},
			{Role: "tool", ToolCallID: "c1", Content: `{"temperature":24,"relative-humidity":52}`, CreatedAt: &t1},
			{Role: "assistant", Content: "现在室温24度，湿度52%呢。", CreatedAt: &t1},
		},
	)

	writeTestJSONLSession(t, sessionsDir, "sk_web_1", "agent:main:pico:web-123",
		`{"channel":"pico","dimensions":[{"kind":"chat","id":"web-123"}]}`,
		[]providers.Message{
			{Role: "user", Content: "帮我记住明天去科兴加班", CreatedAt: &t2},
			{Role: "assistant", Content: "好哒主人，爱丽丝记住明天去科兴加班啦。", CreatedAt: &t2},
		},
	)

	if err := memory.RecordWakeEvent(sessionsDir, "cron", "qq", "owner", "雨天提醒", "今天可能下雨，出门记得带伞哦"); err != nil {
		t.Fatalf("RecordWakeEvent: %v", err)
	}

	tool := NewHistoryTool(ws)

	// 1. Cross-channel keyword search (voice hit + legacy voice rule stripped).
	res := tool.Execute(context.Background(), map[string]any{"query": "室温 24度"})
	if res.IsError {
		t.Fatalf("unexpected error: %s", res.ForLLM)
	}
	if !strings.Contains(res.ForLLM, "[voice]") || !strings.Contains(res.ForLLM, "24度") {
		t.Fatalf("expected voice match, got:\n%s", res.ForLLM)
	}
	if strings.Contains(res.ForLLM, "[语音规则]") {
		t.Fatalf("legacy voice rule suffix should be stripped:\n%s", res.ForLLM)
	}
	if strings.Contains(res.ForLLM, "relative-humidity") {
		t.Fatalf("tool output should be excluded when include_tools=false:\n%s", res.ForLLM)
	}

	// 2. Search tool outputs when include_tools=true.
	resTools := tool.Execute(context.Background(), map[string]any{
		"query":         "relative-humidity",
		"include_tools": true,
	})
	if resTools.IsError || !strings.Contains(resTools.ForLLM, "relative-humidity") {
		t.Fatalf("expected tool result hit, got: err=%v out=%s", resTools.IsError, resTools.ForLLM)
	}

	// 3. Filter wake events.
	resWake := tool.Execute(context.Background(), map[string]any{
		"channel": "wake",
		"query":   "带伞",
	})
	if resWake.IsError || !strings.Contains(resWake.ForLLM, "[wake]") || !strings.Contains(resWake.ForLLM, "带伞") {
		t.Fatalf("expected wake event hit, got: err=%v out=%s", resWake.IsError, resWake.ForLLM)
	}

	// 4. Read around a specific hit line.
	resAround := tool.Execute(context.Background(), map[string]any{
		"around_session": "sk_voice_1",
		"around_line":    4,
		"radius":         3,
	})
	if resAround.IsError || !strings.Contains(resAround.ForLLM, "> #4") || !strings.Contains(resAround.ForLLM, "今天室温多少度") {
		t.Fatalf("unexpected around output:\n%s", resAround.ForLLM)
	}

	// 5. Reject path traversal in around_session.
	resBad := tool.Execute(context.Background(), map[string]any{
		"around_session": "../../etc/passwd",
		"around_line":    1,
	})
	if !resBad.IsError {
		t.Fatalf("expected error for missing/traversal session, got: %s", resBad.ForLLM)
	}
}

func TestHelpTool_Manuals(t *testing.T) {
	tool := NewHelpTool("/opt/picoclaw/state/workspace")

	listRes := tool.Execute(context.Background(), map[string]any{"topic": "list"})
	if listRes.IsError || !strings.Contains(listRes.ForLLM, "self_ops") || !strings.Contains(listRes.ForLLM, "mijia") {
		t.Fatalf("unexpected list output: %s", listRes.ForLLM)
	}

	opsRes := tool.Execute(context.Background(), map[string]any{"topic": "self_ops"})
	if opsRes.IsError ||
		!strings.Contains(opsRes.ForLLM, "runtime_settings.json") ||
		!strings.Contains(opsRes.ForLLM, "https://github.com/edte/picoclaw.git") ||
		!strings.Contains(opsRes.ForLLM, "/opt/src/picoclaw") ||
		!strings.Contains(opsRes.ForLLM, "/opt/src/open-xiaoai-bridge") {
		t.Fatalf("unexpected self_ops manual: %s", opsRes.ForLLM)
	}

	unknownRes := tool.Execute(context.Background(), map[string]any{"topic": "nonexistent"})
	if !unknownRes.IsError {
		t.Fatalf("expected error for unknown topic")
	}

	ws := t.TempDir()
	archDir := filepath.Join(ws, "docs")
	if err := os.MkdirAll(archDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(archDir, "router-context.md"), []byte("# Router Arch\nport 18790"), 0o644); err != nil {
		t.Fatal(err)
	}
	archTool := NewHelpTool(ws)
	archRes := archTool.Execute(context.Background(), map[string]any{"topic": "arch"})
	if archRes.IsError || !strings.Contains(archRes.ForLLM, "port 18790") {
		t.Fatalf("unexpected arch manual: %s", archRes.ForLLM)
	}
}

func TestHistoryTool_FiltersBySender(t *testing.T) {
	ctx := context.Background()
	workspace := t.TempDir()
	store, err := memory.NewJSONLStore(filepath.Join(workspace, "sessions"))
	if err != nil {
		t.Fatal(err)
	}
	for _, msg := range []providers.Message{
		{Role: "user", Content: "first person", Chat: &providers.ChatMessage{Sender: "Tester", SenderID: "qq-contact"}},
		{Role: "user", Content: "older message"},
		{Role: "assistant", Content: "assistant reply"},
	} {
		if err := store.AddFullMessage(ctx, "chat", msg); err != nil {
			t.Fatal(err)
		}
	}
	history := NewHistoryTool(workspace)
	for who, want := range map[string]string{
		"tesT": "Tester: first person", "qq-contact": "Tester: first person",
		"assistant": "assistant reply", "unknown": "没有找到匹配的历史记录",
	} {
		t.Run(who, func(t *testing.T) {
			result := history.Execute(ctx, map[string]any{"who": who})
			if result.IsError || !strings.Contains(result.ForLLM, want) ||
				strings.Contains(result.ForLLM, "older message") {
				t.Fatalf("sender filter = %q, want %q without the older message", result.ForLLM, want)
			}
		})
	}
}

func TestHistoryToolFindsAttachmentWithoutCaption(t *testing.T) {
	workspace := t.TempDir()
	writeTestJSONLSession(t, filepath.Join(workspace, "sessions"), "chat", "chat", "",
		[]providers.Message{{
			Role:        "user",
			Attachments: []providers.Attachment{{Type: "file", Filename: "project-report.pdf"}},
		}})
	result := NewHistoryTool(workspace).Execute(context.Background(), map[string]any{"query": "project-report"})
	if result.IsError || !strings.Contains(result.ForLLM, "project-report.pdf") {
		t.Fatalf("attachment missing from history search: %s", result.ForLLM)
	}
}
