package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/dop251/goja"
	"github.com/sipeed/picoclaw/pkg/logger"
)

const (
	RunCodeToolName        = "run_code"
	defaultRunCodeTimeout  = 30 * time.Second
	maxRunCodeTimeout      = 120 * time.Second
	maxRunCodeConsoleBytes = 64 * 1024
)

// RunCodeTool executes JavaScript in-process via goja and exposes all
// registered tools in the agent's ToolRegistry as `tools.<name>(args)`.
type RunCodeTool struct {
	registry  *ToolRegistry
	timeout   time.Duration
	workspace string
	shell     *ShellTool
}

func (t *RunCodeTool) WithShellRuntime(shell *ShellTool) *RunCodeTool {
	t.workspace, t.shell = shell.exec.workingDir, shell
	return t
}

func NewRunCodeTool(registry *ToolRegistry, timeout time.Duration) *RunCodeTool {
	if timeout <= 0 {
		timeout = defaultRunCodeTimeout
	}
	if timeout > maxRunCodeTimeout {
		timeout = maxRunCodeTimeout
	}
	return &RunCodeTool{
		registry: registry,
		timeout:  timeout,
	}
}

func (t *RunCodeTool) Name() string {
	return RunCodeToolName
}

func (t *RunCodeTool) Description() string {
	return fmt.Sprintf(
		"Runs JavaScript in-process to call built-in tools as tools.<name>(args) "+
			"(see declare namespace tools in the system prompt). "+
			"code is the body of an async function: return the final result, and use console.log for extra output. "+
			"Each tools.<name>(args) call returns a parsed JS object/array when the tool outputs JSON, otherwise a string, "+
			"and throws on error. Default timeout %ds (max %ds). "+
			"Use runtime='node' for workspace fs, require, parallel await tools calls, for await (const row of tools.events(args)), or alice.page() for browser automation.",
		int(t.timeout.Seconds()),
		int(maxRunCodeTimeout.Seconds()),
	)
}

func (t *RunCodeTool) Parameters() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"code": map[string]any{
				"type":        "string",
				"description": "JavaScript async function body. Call built-in tools via tools.<name>(args) and return the result.",
			},
			"timeout_ms": map[string]any{
				"type":        "integer",
				"description": "Optional timeout in milliseconds (default 30000, max 120000).",
				"minimum":     1,
			},
			"runtime": map[string]any{
				"type": "string", "enum": []string{"goja", "node"},
				"description": "Default goja for quick synchronous tools and computation. node enables fs, require, async tools, events and the browser.",
			},
		},
		"required": []string{"code"},
	}
}

func (t *RunCodeTool) Execute(ctx context.Context, args map[string]any) *ToolResult {
	code, _ := args["code"].(string)
	if strings.TrimSpace(code) == "" {
		return ErrorResult("code is required")
	}

	timeout := clampTimeout(args["timeout_ms"], t.timeout, maxRunCodeTimeout)

	execCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if args["runtime"] == "node" {
		return t.executeNode(execCtx, code)
	}

	channel := ToolChannel(ctx)
	chatID := ToolChatID(ctx)

	vm := goja.New()
	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-execCtx.Done():
			vm.Interrupt("execution timed out or canceled")
		case <-done:
		}
	}()

	var consoleBuf strings.Builder
	consoleTruncated := false
	writeConsole := func(level string, call goja.FunctionCall) goja.Value {
		if consoleTruncated {
			return goja.Undefined()
		}
		parts := make([]string, 0, len(call.Arguments))
		for _, arg := range call.Arguments {
			parts = append(parts, formatJSValue(arg))
		}
		line := strings.Join(parts, " ") + "\n"
		if level != "log" {
			line = "[" + level + "] " + line
		}
		if consoleBuf.Len()+len(line) > maxRunCodeConsoleBytes {
			remaining := maxRunCodeConsoleBytes - consoleBuf.Len()
			if remaining > 0 {
				consoleBuf.WriteString(line[:remaining])
			}
			consoleBuf.WriteString("\n...[console truncated]\n")
			consoleTruncated = true
		} else {
			consoleBuf.WriteString(line)
		}
		return goja.Undefined()
	}

	consoleObj := vm.NewObject()
	for _, lvl := range []string{"log", "info", "warn", "error", "debug"} {
		level := lvl
		_ = consoleObj.Set(level, func(call goja.FunctionCall) goja.Value {
			return writeConsole(level, call)
		})
	}
	_ = vm.Set("console", consoleObj)

	var collectedMedia []string
	var collectedForUser []string

	toolsObj := vm.NewObject()
	if t.registry != nil {
		for _, sub := range t.registry.ListCallableTools() {
			toolName := sub.Name()
			if isCodeModeHidden(toolName) {
				continue
			}
			name := toolName
			_ = toolsObj.Set(name, func(call goja.FunctionCall) goja.Value {
				if execCtx.Err() != nil {
					panic(vm.NewGoError(execCtx.Err()))
				}
				callArgs, err := extractJSArgs(call.Arguments)
				if err != nil {
					panic(vm.NewTypeError("tools.%s: %s", name, err.Error()))
				}
				res := t.registry.ExecuteWithContext(execCtx, name, callArgs, channel, chatID, nil)
				if res == nil {
					return goja.Null()
				}
				if len(res.Media) > 0 {
					collectedMedia = append(collectedMedia, res.Media...)
				}
				if !res.Silent && strings.TrimSpace(res.ForUser) != "" {
					collectedForUser = append(collectedForUser, res.ForUser)
				}
				if res.IsError {
					msg := strings.TrimSpace(res.ForLLM)
					if msg == "" && res.Err != nil {
						msg = res.Err.Error()
					}
					if msg == "" {
						msg = "tool failed"
					}
					panic(vm.NewGoError(fmt.Errorf("%s: %s", name, msg)))
				}
				return decodeToolOutputToJS(vm, res.ContentForLLM())
			})
		}
	}

	// Freeze tools object so user code cannot accidentally overwrite bindings.
	if objGlobal := vm.Get("Object"); objGlobal != nil {
		if freezeFn, ok := goja.AssertFunction(objGlobal.ToObject(vm).Get("freeze")); ok {
			_, _ = freezeFn(objGlobal, toolsObj)
		}
	}

	wrapped := "(async function(tools, console) {\n" + code + "\n})"
	logger.DebugCF("tools", "Executing run_code", map[string]any{
		"code":       code,
		"timeout_ms": timeout.Milliseconds(),
	})

	fnVal, err := vm.RunString(wrapped)
	if err != nil {
		return formatRunCodeError(err, consoleBuf.String())
	}
	fn, ok := goja.AssertFunction(fnVal)
	if !ok {
		return ErrorResult("run_code internal error: failed to compile async function")
	}

	rawRet, err := fn(goja.Undefined(), toolsObj, consoleObj)
	if err != nil {
		return formatRunCodeError(err, consoleBuf.String())
	}

	finalVal := rawRet
	if rawRet != nil && !goja.IsUndefined(rawRet) && !goja.IsNull(rawRet) {
		if p, ok := rawRet.Export().(*goja.Promise); ok {
			switch p.State() {
			case goja.PromiseStateFulfilled:
				finalVal = p.Result()
			case goja.PromiseStateRejected:
				return formatRunCodeRejection(p.Result(), consoleBuf.String())
			default:
				return ErrorResult("run_code error: async promise did not settle (external async timers/callbacks are not supported)")
			}
		}
	}

	out := formatRunCodeOutput(finalVal, consoleBuf.String())
	res := NewToolResult(out)
	if len(collectedMedia) > 0 {
		res.Media = collectedMedia
	}
	if len(collectedForUser) > 0 {
		res.ForUser = strings.Join(collectedForUser, "\n")
	}
	return res
}

func extractJSArgs(arguments []goja.Value) (map[string]any, error) {
	if len(arguments) == 0 || goja.IsUndefined(arguments[0]) || goja.IsNull(arguments[0]) {
		return map[string]any{}, nil
	}
	exported := arguments[0].Export()
	m, ok := exported.(map[string]any)
	if !ok {
		return nil, errors.New("arguments must be a plain object")
	}
	return m, nil
}

func decodeToolOutputToJS(vm *goja.Runtime, content string) goja.Value {
	trimmed := strings.TrimSpace(content)
	if len(trimmed) > 0 && (trimmed[0] == '{' || trimmed[0] == '[') {
		var parsed any
		if err := json.Unmarshal([]byte(trimmed), &parsed); err == nil {
			return vm.ToValue(parsed)
		}
	}
	return vm.ToValue(content)
}

func formatJSValue(v goja.Value) string {
	if v == nil || goja.IsUndefined(v) {
		return "undefined"
	}
	if goja.IsNull(v) {
		return "null"
	}
	exported := v.Export()
	if s, ok := exported.(string); ok {
		return s
	}
	if b, err := json.Marshal(exported); err == nil {
		return string(b)
	}
	return v.String()
}

func formatRunCodeOutput(val goja.Value, consoleText string) string {
	hasVal := val != nil && !goja.IsUndefined(val)
	hasConsole := strings.TrimSpace(consoleText) != ""

	if !hasVal && !hasConsole {
		return "run_code finished with no return value"
	}
	if !hasVal {
		return "console:\n" + strings.TrimRight(consoleText, "\n")
	}
	valText := formatJSValue(val)
	if !hasConsole {
		return valText
	}
	return valText + "\n\nconsole:\n" + strings.TrimRight(consoleText, "\n")
}

func formatRunCodeError(err error, consoleText string) *ToolResult {
	var interrupted *goja.InterruptedError
	if errors.As(err, &interrupted) {
		return withConsoleErr("run_code error: execution timed out or canceled", consoleText)
	}
	var jsErr *goja.Exception
	if errors.As(err, &jsErr) {
		return withConsoleErr("run_code error: "+jsErr.String(), consoleText)
	}
	return withConsoleErr("run_code error: "+err.Error(), consoleText)
}

func formatRunCodeRejection(reason goja.Value, consoleText string) *ToolResult {
	msg := "unknown rejection"
	if reason != nil && !goja.IsUndefined(reason) {
		msg = reason.String()
	}
	return withConsoleErr("run_code error: "+msg, consoleText)
}

func withConsoleErr(msg, consoleText string) *ToolResult {
	if strings.TrimSpace(consoleText) != "" {
		msg += "\n\nconsole:\n" + strings.TrimRight(consoleText, "\n")
	}
	return ErrorResult(msg)
}
