package tools

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

type stubCodeTool struct {
	name   string
	desc   string
	params map[string]any
	exec   func(ctx context.Context, args map[string]any) *ToolResult
}

func (s *stubCodeTool) Name() string               { return s.name }
func (s *stubCodeTool) Description() string        { return s.desc }
func (s *stubCodeTool) Parameters() map[string]any { return s.params }
func (s *stubCodeTool) Execute(ctx context.Context, args map[string]any) *ToolResult {
	return s.exec(ctx, args)
}

func TestToolRegistry_WireAllowlistAndTSDeclarations(t *testing.T) {
	reg := NewToolRegistry()
	reg.Register(&stubCodeTool{
		name: "exec",
		desc: "Run shell command",
		params: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"command": map[string]any{"type": "string"},
			},
			"required": []string{"command"},
		},
		exec: func(context.Context, map[string]any) *ToolResult { return NewToolResult("ok") },
	})
	reg.Register(&stubCodeTool{
		name: "mijia",
		desc: "Control Mi Home devices",
		params: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"action": map[string]any{
					"type":        "string",
					"enum":        []string{"list_devices", "get_status"},
					"description": "Operation",
				},
				"did": map[string]any{
					"type":        "string",
					"description": "Device ID",
				},
			},
			"required": []string{"action"},
		},
		exec: func(context.Context, map[string]any) *ToolResult { return NewToolResult(`{"temp":25}`) },
	})
	reg.Register(NewRunCodeTool(reg, 5*time.Second))
	reg.SetWireAllowlist([]string{"exec", RunCodeToolName})

	defs := reg.ToProviderDefs()
	if len(defs) != 2 {
		t.Fatalf("ToProviderDefs() len = %d, want 2 (%#v)", len(defs), defs)
	}
	if defs[0].Function.Name != "exec" || defs[1].Function.Name != RunCodeToolName {
		t.Fatalf("unexpected wire tools: %q, %q", defs[0].Function.Name, defs[1].Function.Name)
	}

	ts := reg.RenderTypeScriptDeclarations("exec", RunCodeToolName)
	if !strings.Contains(ts, "declare namespace tools") {
		t.Fatalf("expected TS namespace header, got:\n%s", ts)
	}
	if strings.Contains(ts, "function exec(") || strings.Contains(ts, "function run_code(") {
		t.Fatalf("excluded wire tools leaked into TS declarations:\n%s", ts)
	}
	wantSig := `function mijia(args: { action: "list_devices" | "get_status"; did?: string }): any;`
	if !strings.Contains(ts, wantSig) {
		t.Fatalf("expected signature %q in:\n%s", wantSig, ts)
	}
}

func TestRunCodeTool_MultiToolAsyncAndJSONParsing(t *testing.T) {
	reg := NewToolRegistry()
	reg.Register(&stubCodeTool{
		name: "mijia",
		desc: "Read room sensors",
		params: map[string]any{
			"type":       "object",
			"properties": map[string]any{"did": map[string]any{"type": "string"}},
		},
		exec: func(_ context.Context, args map[string]any) *ToolResult {
			return NewToolResult(`{"did":"` + args["did"].(string) + `","temp":25.5,"humidity":60}`)
		},
	})
	reg.Register(&stubCodeTool{
		name: "balance",
		desc: "Read balance",
		params: map[string]any{
			"type":       "object",
			"properties": map[string]any{},
		},
		exec: func(_ context.Context, _ map[string]any) *ToolResult {
			return NewToolResult(`{"cny":42.5}`)
		},
	})
	runCode := NewRunCodeTool(reg, 5*time.Second)

	res := runCode.Execute(context.Background(), map[string]any{
		"code": `
const [sensor, bal] = await Promise.all([
  tools.mijia({ did: "820953880" }),
  tools.balance(),
]);
console.log("checked", sensor.did);
return { temp: sensor.temp, cny: bal.cny };
`,
	})
	if res.IsError {
		t.Fatalf("unexpected error: %s", res.ForLLM)
	}
	if !strings.Contains(res.ForLLM, `"temp":25.5`) || !strings.Contains(res.ForLLM, `"cny":42.5`) {
		t.Fatalf("unexpected output: %s", res.ForLLM)
	}
	if !strings.Contains(res.ForLLM, "console:\nchecked 820953880") {
		t.Fatalf("expected console output in result: %s", res.ForLLM)
	}
}

func TestRunCodeTool_ErrorPropagationAndArgValidation(t *testing.T) {
	reg := NewToolRegistry()
	reg.Register(&stubCodeTool{
		name:   "failing",
		desc:   "Always fails",
		params: map[string]any{"type": "object"},
		exec: func(context.Context, map[string]any) *ToolResult {
			return ErrorResult("device offline")
		},
	})
	runCode := NewRunCodeTool(reg, 5*time.Second)

	// Uncaught tool error returns IsError with tool name and reason.
	res := runCode.Execute(context.Background(), map[string]any{
		"code": `return tools.failing({});`,
	})
	if !res.IsError || !strings.Contains(res.ForLLM, "failing: device offline") {
		t.Fatalf("expected failing error, got IsError=%v ForLLM=%q", res.IsError, res.ForLLM)
	}

	// Catchable inside JS try/catch.
	caught := runCode.Execute(context.Background(), map[string]any{
		"code": `try { tools.failing({}); return "ok"; } catch (e) { return { caught: String(e) }; }`,
	})
	if caught.IsError {
		t.Fatalf("expected caught error to succeed, got: %s", caught.ForLLM)
	}
	var parsed map[string]string
	if err := json.Unmarshal([]byte(caught.ForLLM), &parsed); err != nil {
		t.Fatalf("invalid json output %q: %v", caught.ForLLM, err)
	}
	if !strings.Contains(parsed["caught"], "device offline") {
		t.Fatalf("unexpected caught payload: %#v", parsed)
	}

	// Non-object argument triggers clear TypeError.
	badArgs := runCode.Execute(context.Background(), map[string]any{
		"code": `return tools.failing("not-an-object");`,
	})
	if !badArgs.IsError || !strings.Contains(badArgs.ForLLM, "arguments must be a plain object") {
		t.Fatalf("expected TypeError for non-object args, got IsError=%v ForLLM=%q", badArgs.IsError, badArgs.ForLLM)
	}
}

func TestRunCodeTool_TimeoutInterruptsInfiniteLoop(t *testing.T) {
	reg := NewToolRegistry()
	runCode := NewRunCodeTool(reg, 5*time.Second)

	start := time.Now()
	res := runCode.Execute(context.Background(), map[string]any{
		"code":       `while (true) {}`,
		"timeout_ms": 100,
	})
	elapsed := time.Since(start)
	if !res.IsError || !strings.Contains(res.ForLLM, "timed out") {
		t.Fatalf("expected timeout error, got IsError=%v ForLLM=%q", res.IsError, res.ForLLM)
	}
	if elapsed > 2*time.Second {
		t.Fatalf("timeout took too long: %v", elapsed)
	}
}
