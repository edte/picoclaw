package agent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sipeed/picoclaw/pkg/config"
	"github.com/sipeed/picoclaw/pkg/providers"
	"github.com/sipeed/picoclaw/pkg/routing"
	"github.com/sipeed/picoclaw/pkg/tools"
)

func TestBuildMessagesFromPrompt_PrefixStableAcrossMemoryAndVoiceChanges(t *testing.T) {
	t.Setenv("PICOCLAW_BUILTIN_SKILLS", t.TempDir())
	ws := setupWorkspace(t, map[string]string{
		"SOUL.md":          "你是爱丽丝。",
		"AGENT.md":         "查米家必调工具。",
		"memory/MEMORY.md": "主人喜欢喝乌龙茶。",
		"VOICE.md":         "请35字以内纯文字回复。",
	})
	defer os.RemoveAll(ws)

	cb := NewContextBuilder(ws)
	history := []providers.Message{
		{Role: "user", Content: "你好"},
		{Role: "assistant", Content: "我在呢，主人！"},
	}

	msgsWeb := cb.BuildMessagesFromPrompt(PromptBuildRequest{
		History:        history,
		Channel:        "pico",
		ChatID:         "pico:web-1",
		CurrentMessage: "帮我查室温",
	})

	// Update MEMORY.md and switch to a voice session.
	if err := os.WriteFile(filepath.Join(ws, "memory", "MEMORY.md"), []byte("主人喜欢喝乌龙茶和拿铁。"), 0o600); err != nil {
		t.Fatalf("update MEMORY.md: %v", err)
	}
	msgsVoice := cb.BuildMessagesFromPrompt(PromptBuildRequest{
		History:        history,
		Channel:        "pico",
		ChatID:         "pico:voice-1",
		CurrentMessage: "现在室温多少",
	})

	// System message (prefix) must remain byte-for-byte identical despite MEMORY.md edit and channel change!
	if msgsWeb[0].Content != msgsVoice[0].Content {
		t.Fatalf("static system prompt drifted across volatile changes!\nweb:\n%s\nvoice:\n%s", msgsWeb[0].Content, msgsVoice[0].Content)
	}
	if strings.Contains(msgsWeb[0].Content, "Current Time") ||
		strings.Contains(msgsWeb[0].Content, "乌龙茶") ||
		strings.Contains(msgsWeb[0].Content, "请35字以内") {
		t.Fatalf("volatile content leaked into static system prompt:\n%s", msgsWeb[0].Content)
	}

	// Trailing volatile block (right before user message) carries updated memory and voice rules.
	webVolatile := msgsWeb[len(msgsWeb)-2].Content
	voiceVolatile := msgsVoice[len(msgsVoice)-2].Content
	if !strings.Contains(webVolatile, "主人喜欢喝乌龙茶。") || strings.Contains(webVolatile, "请35字以内") {
		t.Fatalf("unexpected web volatile block:\n%s", webVolatile)
	}
	if !strings.Contains(voiceVolatile, "主人喜欢喝乌龙茶和拿铁。") || !strings.Contains(voiceVolatile, "请35字以内") {
		t.Fatalf("unexpected voice volatile block:\n%s", voiceVolatile)
	}
	// Final user message remains untouched.
	if msgsVoice[len(msgsVoice)-1].Content != "现在室温多少" {
		t.Fatalf("final user message modified: %q", msgsVoice[len(msgsVoice)-1].Content)
	}
}

func TestMemoryStore_CapAndSelfTidyWarning(t *testing.T) {
	ws := t.TempDir()
	ms := NewMemoryStore(ws)

	// ~85% of a 100-token budget -> should warn without truncating.
	warnText := strings.Repeat("记录一条长期偏好。", 9) // 81 CJK runes ~= 81 tokens
	if err := ms.WriteLongTerm(warnText); err != nil {
		t.Fatalf("WriteLongTerm: %v", err)
	}
	ctxWarn := ms.GetMemoryContextWithBudget(100)
	if !strings.Contains(ctxWarn, "记忆容量提醒") {
		t.Fatalf("expected 80%% warning note, got:\n%s", ctxWarn)
	}
	if !strings.Contains(ctxWarn, warnText) {
		t.Fatalf("expected full memory content below 100%% cap")
	}

	// Over 100% of a 50-token budget -> should truncate cleanly and warn.
	var lines []string
	for i := 0; i < 20; i++ {
		lines = append(lines, "- 主人喜欢记录第很多条测试记忆内容")
	}
	if err := ms.WriteLongTerm(strings.Join(lines, "\n")); err != nil {
		t.Fatalf("WriteLongTerm over cap: %v", err)
	}
	ctxOver := ms.GetMemoryContextWithBudget(50)
	if !strings.Contains(ctxOver, "记忆容量超限") {
		t.Fatalf("expected over-cap truncation note, got:\n%s", ctxOver)
	}
}

func TestStripCompletedTurnToolHistory(t *testing.T) {
	history := []providers.Message{
		{Role: "user", Content: "查室温"},
		{Role: "assistant", ToolCalls: []providers.ToolCall{{ID: "c1", Name: "mijia"}}},
		{Role: "tool", ToolCallID: "c1", Content: strings.Repeat("x", 5000)},
		{Role: "assistant", Content: "室温25度"},
		// Incomplete/in-progress turn at tail should keep its tool transcript!
		{Role: "user", Content: "开灯"},
		{Role: "assistant", ToolCalls: []providers.ToolCall{{ID: "c2", Name: "mijia"}}},
		{Role: "tool", ToolCallID: "c2", Content: `{"ok":true}`},
	}

	stripped := stripCompletedTurnToolHistory(history)
	if len(stripped) != 5 {
		t.Fatalf("len(stripped) = %d, want 5: %+v", len(stripped), stripped)
	}
	assertRoles(t, stripped, "user", "assistant", "user", "assistant", "tool")
	if stripped[1].Content != "室温25度" || stripped[4].ToolCallID != "c2" {
		t.Fatalf("unexpected stripped messages: %+v", stripped)
	}
}

func TestTruncateToolOutputForLLM_HeadTailAndSpill(t *testing.T) {
	short := "hello world"
	if got := truncateToolOutputForLLM("mijia", "c1", short); got != short {
		t.Fatalf("short output should not truncate, got %q", got)
	}

	headMarker := "HEAD_START_"
	tailMarker := "_TAIL_END"
	big := headMarker + strings.Repeat("中文日志测试1234567890", 2000) + tailMarker
	got := truncateToolOutputForLLM("mijia", "call_99", big)
	if len(got) >= len(big) {
		t.Fatalf("expected truncated length < %d, got %d", len(big), len(got))
	}
	if !strings.HasPrefix(got, headMarker) || !strings.HasSuffix(got, tailMarker) {
		t.Fatalf("head/tail markers lost in truncated output")
	}
	if !strings.Contains(got, "完整内容已保存至 ") {
		t.Fatalf("missing spill file path in truncation notice:\n%s", got)
	}
}

func TestSelectCandidatesForTurn_StickyAndVoicePreference(t *testing.T) {
	primaryCandidates := []providers.FallbackCandidate{{Provider: "openai", Model: "gpt-6.2-sol"}}
	lightCandidates := []providers.FallbackCandidate{{Provider: "deepseek", Model: "deepseek-flash"}}

	ag := &AgentInstance{
		ID:              "main",
		Model:           "gpt-6.2-sol",
		Candidates:      primaryCandidates,
		LightCandidates: lightCandidates,
		Router: routing.New(routing.RouterConfig{
			LightModel: "deepseek-flash",
			Threshold:  0.35,
		}),
	}
	al := &AgentLoop{cfg: &config.Config{}}

	// 1. Voice short/medium query stays on light model even with prior primary history.
	priorPrimary := []providers.Message{
		{Role: "user", Content: "帮我写段代码"},
		{Role: "assistant", Content: "好的", ModelName: "gpt-6.2-sol"},
	}
	_, model, usedLight := al.selectCandidatesForTurn(ag, "pico", "pico:voice-1", "今天室温多少度", nil, priorPrimary)
	if !usedLight || model != "deepseek-flash" {
		t.Fatalf("voice turn got model=%q usedLight=%v, want deepseek-flash", model, usedLight)
	}

	// 2. Web follow-up short message stays sticky on primary once session used primary.
	_, model, usedLight = al.selectCandidatesForTurn(ag, "pico", "pico:web-1", "谢谢", nil, priorPrimary)
	if usedLight || model != "gpt-6.2-sol" {
		t.Fatalf("web sticky turn got model=%q usedLight=%v, want gpt-6.2-sol", model, usedLight)
	}

	// 3. Brand-new short web chat can still route to light model.
	_, model, usedLight = al.selectCandidatesForTurn(ag, "pico", "pico:web-new", "你好", nil, nil)
	if !usedLight || model != "deepseek-flash" {
		t.Fatalf("new short web chat got model=%q usedLight=%v, want deepseek-flash", model, usedLight)
	}

	// 4. Voice turn with image escalates to primary model.
	_, model, usedLight = al.selectCandidatesForTurn(ag, "pico", "pico:voice-1", "这是什么", []string{"media://img1"}, nil)
	if usedLight || model != "gpt-6.2-sol" {
		t.Fatalf("voice media turn got model=%q usedLight=%v, want gpt-6.2-sol", model, usedLight)
	}
}

func TestBuildPromptCacheKey_PerSessionAndBounded(t *testing.T) {
	k1 := buildPromptCacheKey("main", "voice-abc")
	k2 := buildPromptCacheKey("main", "voice-def")
	if k1 == k2 {
		t.Fatalf("different sessions must not collide: %q", k1)
	}
	longKey := buildPromptCacheKey("main", "sk_v1_"+strings.Repeat("a", 80))
	if len(longKey) > 64 {
		t.Fatalf("prompt_cache_key length = %d, want <= 64 (%q)", len(longKey), longKey)
	}
}

func TestContextBuilder_CodeModePromptIsStaticAndIncludesTSDeclarations(t *testing.T) {
	ws := t.TempDir()
	reg := tools.NewToolRegistry()
	reg.Register(tools.NewHelpTool(ws))
	reg.Register(tools.NewRunCodeTool(reg, 0))
	reg.SetWireAllowlist([]string{"exec", tools.RunCodeToolName})

	cb := NewContextBuilder(ws).WithCodeModeTools(reg)
	m1 := cb.BuildMessages(nil, "", "你好", nil, "pico", "pico:web-1", "u1", "User")
	m2 := cb.BuildMessages(nil, "", "现在几点了", nil, "pico", "pico:voice-1", "u1", "User")
	if len(m1) == 0 || len(m2) == 0 {
		t.Fatal("BuildMessages returned empty slice")
	}
	if m1[0].Content != m2[0].Content {
		t.Fatalf("code mode static system prompt changed across channels/turns")
	}
	if !strings.Contains(m1[0].Content, "declare namespace tools") || !strings.Contains(m1[0].Content, "function help(") {
		t.Fatalf("expected TS tool declarations in system prompt, got:\n%s", m1[0].Content)
	}
	if defs := reg.ToProviderDefs(); len(defs) != 1 || defs[0].Function.Name != tools.RunCodeToolName {
		t.Fatalf("expected wire allowlist to expose only run_code (exec not registered), got %#v", defs)
	}
}
