package tools

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/sipeed/picoclaw/pkg/config"
)

func newTestCodeModeShell(t *testing.T, dir string) *ShellTool {
	t.Helper()
	tool, err := NewExecTool(dir, false)
	if err != nil {
		t.Fatal(err)
	}
	return NewShellTool(tool, nil)
}

func TestShellTool_ForegroundAndErrors(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses POSIX shell commands")
	}
	ws := t.TempDir()
	sh := newTestCodeModeShell(t, ws)
	if err := os.Mkdir(filepath.Join(ws, "subdir"), 0o700); err != nil {
		t.Fatal(err)
	}

	// Empty command
	res := sh.Execute(context.Background(), map[string]any{"command": "   "})
	if !res.IsError || !strings.Contains(res.ForLLM, "empty") {
		t.Fatalf("expected empty error, got %#v", res)
	}

	// Merged stdout + stderr, workdir respected, exit 0
	res = sh.Execute(context.Background(), map[string]any{
		"command": "pwd && echo out-ok && echo err-ok >&2",
		"workdir": "subdir",
	})
	if res.IsError {
		t.Fatalf("unexpected error: %s", res.ForLLM)
	}
	if !strings.Contains(res.ForLLM, "out-ok") || !strings.Contains(res.ForLLM, "err-ok") ||
		!strings.Contains(res.ForLLM, "/subdir\n") || !strings.Contains(res.ForLLM, "[exit 0]") {
		t.Fatalf("unexpected output: %q", res.ForLLM)
	}

	// Non-zero exit
	res = sh.Execute(context.Background(), map[string]any{"command": "echo oops; exit 7"})
	if !res.IsError || !strings.Contains(res.ForLLM, "[exit 7]") || !strings.Contains(res.ForLLM, "oops") {
		t.Fatalf("expected exit 7 error, got %#v", res)
	}

	// Timeout kills process
	res = sh.Execute(context.Background(), map[string]any{
		"command":    "sleep 5",
		"timeout_ms": 100,
	})
	if !res.IsError || !strings.Contains(res.ForLLM, "timed out") {
		t.Fatalf("expected timeout error, got %#v", res)
	}
}

func TestShellTool_UsesExecChannelAndCommandRules(t *testing.T) {
	ws := t.TempDir()
	cfg := config.DefaultConfig()
	cfg.Tools.Exec.AllowRemote = false
	execTool, err := NewExecToolWithConfig(ws, true, cfg)
	if err != nil {
		t.Fatal(err)
	}
	sh := NewShellTool(execTool, nil)
	remote := WithToolContext(context.Background(), "pico", "chat")
	if res := sh.Execute(remote, map[string]any{"command": "echo hello"}); !res.IsError ||
		!strings.Contains(res.ForLLM, "restricted to internal channels") {
		t.Fatalf("remote channel should be denied, got %#v", res)
	}
	local := WithToolContext(context.Background(), "cli", "direct")
	if res := sh.Execute(local, map[string]any{"command": "cat .security.yml"}); !res.IsError ||
		!strings.Contains(res.ForLLM, "protected secret") {
		t.Fatalf("protected path should be denied, got %#v", res)
	}
	if res := sh.Execute(local, map[string]any{"command": "echo hello", "workdir": ".."}); !res.IsError ||
		!strings.Contains(res.ForLLM, "safety guard") {
		t.Fatalf("workdir outside workspace should be denied, got %#v", res)
	}
}

func TestShellTool_BackgroundAutoWakeup(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses POSIX shell commands")
	}
	t.Setenv(config.EnvHome, t.TempDir())
	sh := newTestCodeModeShell(t, t.TempDir())
	for _, tt := range []struct {
		name    string
		command string
		limit   int
		status  string
		tail    string
	}{
		{"long output", `head -c 1100000 /dev/zero | tr '\000' x; printf '\nbg-done\n'`, 5000, "exit 0", "bg-done\n"},
		{"nonzero exit", "echo failed; exit 7", 5000, "exit 7", "failed\n"},
		{"timeout", "echo partial; sleep 5", 200, "timed out", "partial\n"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			done := make(chan *ToolResult, 1)
			res := sh.ExecuteAsync(ctx, map[string]any{
				"command": tt.command, "background": true, "timeout_ms": tt.limit,
			}, func(_ context.Context, r *ToolResult) { done <- r })
			cancel()

			jobID, _, _ := strings.Cut(res.ForLLM, " ")
			if res.IsError || !res.Async || !strings.HasPrefix(jobID, "shell-job-") {
				t.Fatalf("expected async start result with job ID, got %#v", res)
			}
			select {
			case cbRes := <-done:
				if !strings.HasPrefix(cbRes.ForLLM, "["+jobID+" 完成]") ||
					!strings.Contains(cbRes.ForLLM, tt.status) || !strings.HasSuffix(cbRes.ForLLM, tt.tail) {
					t.Fatalf("unexpected async callback result: %#v", cbRes)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("timed out waiting for background shell callback")
			}
		})
	}
}

func TestCodeModeTimeoutIsCappedBeforeConversion(t *testing.T) {
	if got := clampTimeout(1e20, time.Second, time.Minute); got != time.Minute {
		t.Fatalf("expected one minute for an oversized timeout, got %v", got)
	}
}

func TestToolBridge_CLIAndEnvIsolation(t *testing.T) {
	reg := NewToolRegistry()
	reg.Register(&stubCodeTool{
		name: "exec",
		desc: "Legacy exec",
		exec: func(context.Context, map[string]any) *ToolResult { return NewToolResult("exec") },
	})
	reg.Register(newTestCodeModeShell(t, t.TempDir()))
	reg.Register(NewRunCodeTool(reg, 5*time.Second))
	reg.Register(&stubCodeTool{
		name: "echo_ctx",
		desc: "Echo context and name",
		params: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"name": map[string]any{"type": "string"},
			},
			"required": []string{"name"},
		},
		exec: func(ctx context.Context, args map[string]any) *ToolResult {
			return NewToolResult(ToolChannel(ctx) + "|" + ToolChatID(ctx) + "|" + ToolSessionKey(ctx) + "|" + args["name"].(string))
		},
	})
	reg.Register(&stubCodeTool{
		name:   "fail_tool",
		desc:   "Always fails",
		params: map[string]any{"type": "object", "properties": map[string]any{}},
		exec: func(context.Context, map[string]any) *ToolResult {
			return ErrorResult("boom from tool")
		},
	})

	bridge := NewToolBridge(reg)
	ctx := WithToolContext(context.Background(), "pico", "pico:chat-42")
	ctx = WithToolSessionContext(ctx, "main", "session-42", nil)
	env, release := bridge.Bind(ctx)
	t.Cleanup(release)

	var urlVal, tokVal string
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, ToolBridgeURLEnv+"="); ok {
			urlVal = v
		}
		if v, ok := strings.CutPrefix(kv, ToolBridgeTokenEnv+"="); ok {
			tokVal = v
		}
	}
	if urlVal == "" || tokVal == "" {
		t.Fatalf("Bind() missing bridge env vars: %#v", env)
	}
	t.Setenv(ToolBridgeURLEnv, urlVal)
	t.Setenv(ToolBridgeTokenEnv, tokVal)

	// 1. list shows TS declarations excluding exec/shell/run_code
	var stdout, stderr bytes.Buffer
	code := RunToolCLI([]string{"list"}, strings.NewReader(""), &stdout, &stderr)
	if code != 0 {
		t.Fatalf("list exit = %d, stderr = %q", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "function echo_ctx(") ||
		strings.Contains(stdout.String(), "function shell(") ||
		strings.Contains(stdout.String(), "function run_code(") ||
		strings.Contains(stdout.String(), "function exec(") {
		t.Fatalf("unexpected list output:\n%s", stdout.String())
	}

	// 2. Call with JSON arg preserves context
	stdout.Reset()
	stderr.Reset()
	code = RunToolCLI([]string{"echo_ctx", `{"name":"alice"}`}, strings.NewReader(""), &stdout, &stderr)
	if code != 0 || strings.TrimSpace(stdout.String()) != "pico|pico:chat-42|session-42|alice" {
		t.Fatalf("echo_ctx exit=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
	}

	// 3. Call with stdin "-"
	stdout.Reset()
	stderr.Reset()
	code = RunToolCLI([]string{"echo_ctx", "-"}, strings.NewReader(`{"name":"bob"}`), &stdout, &stderr)
	if code != 0 || strings.TrimSpace(stdout.String()) != "pico|pico:chat-42|session-42|bob" {
		t.Fatalf("echo_ctx stdin exit=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
	}
	for _, args := range [][]string{{"echo-ctx", "Alice Chen"}, {"echo_ctx", "--name", "Alice Chen"}, {"echo_ctx", "--name=Alice Chen"}} {
		stdout.Reset()
		stderr.Reset()
		code = RunToolCLI(args, strings.NewReader(""), &stdout, &stderr)
		if code != 0 || strings.TrimSpace(stdout.String()) != "pico|pico:chat-42|session-42|Alice Chen" {
			t.Fatalf("%v: exit=%d stdout=%q stderr=%q", args, code, stdout.String(), stderr.String())
		}
	}
	stdout.Reset()
	stderr.Reset()
	code = RunToolCLI([]string{"echo_ctx", "--help"}, strings.NewReader(""), &stdout, &stderr)
	if code != 0 || !strings.Contains(stdout.String(), "--name (string, required)") {
		t.Fatalf("tool help exit=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
	}

	// 4. Tool error returns exit 1 on stderr
	stdout.Reset()
	stderr.Reset()
	code = RunToolCLI([]string{"fail_tool"}, strings.NewReader(""), &stdout, &stderr)
	if code != 1 || !strings.Contains(stderr.String(), "boom from tool") || stdout.Len() != 0 {
		t.Fatalf("fail_tool exit=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
	}

	// 5. Hidden wire tools cannot be called from bridge
	for _, hidden := range []string{"shell", "run_code", "exec"} {
		stdout.Reset()
		stderr.Reset()
		code = RunToolCLI([]string{hidden, `{}`}, strings.NewReader(""), &stdout, &stderr)
		if code != 1 || !strings.Contains(stderr.String(), "cannot be called from shell") {
			t.Fatalf("hidden tool %s exit=%d stdout=%q stderr=%q", hidden, code, stdout.String(), stderr.String())
		}
	}

	// An unknown tool and malformed arguments fail without producing stdout.
	for _, tt := range []struct {
		args []string
		code int
	}{
		{[]string{"unknown_tool"}, 1},
		{[]string{"echo_ctx", `[]`}, 2},
		{[]string{"echo_ctx", "--unknown", "value"}, 2},
		{[]string{"echo_ctx", "--name"}, 2},
	} {
		stdout.Reset()
		stderr.Reset()
		code := RunToolCLI(tt.args, strings.NewReader(""), &stdout, &stderr)
		if code != tt.code || stdout.Len() != 0 || stderr.Len() == 0 {
			t.Fatalf("%v: exit=%d stdout=%q stderr=%q", tt.args, code, stdout.String(), stderr.String())
		}
	}

	t.Setenv(ToolBridgeTokenEnv, "invalid")
	stdout.Reset()
	stderr.Reset()
	code = RunToolCLI([]string{"list"}, strings.NewReader(""), &stdout, &stderr)
	if code != 1 || !strings.Contains(stderr.String(), "invalid tool token") {
		t.Fatalf("expected invalid token error on list, exit=%d stderr=%q", code, stderr.String())
	}

	release()
	t.Setenv(ToolBridgeTokenEnv, tokVal)
	stdout.Reset()
	stderr.Reset()
	code = RunToolCLI([]string{"list"}, strings.NewReader(""), &stdout, &stderr)
	if code != 1 || stdout.Len() != 0 {
		t.Fatalf("bridge still reachable after command ended, exit=%d stdout=%q", code, stdout.String())
	}
}
