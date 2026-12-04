package tools

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/sipeed/picoclaw/pkg/isolation"
	"github.com/sipeed/picoclaw/pkg/logger"
)

const (
	ShellToolName = "shell"

	defaultShellTimeout    = 60 * time.Second
	maxShellTimeout        = 10 * time.Minute
	defaultShellBgTimeout  = 2 * time.Hour
	maxShellBgTimeout      = 24 * time.Hour
	maxShellOutputBytes    = 1 << 20
	shellOutputTailBytes   = 6 << 10
	shellBgNotifyTailBytes = 4 << 10
	shellPipeWaitLimit     = 2 * time.Second
)

// ShellTool is the max-style `shell` wire tool for code mode: one command,
// stdout+stderr together, optional background run that wakes the agent
// with the result when it ends. Commands can call built-in tools through
// `picoclaw tool <name> '<json>'` (see ToolBridge).
type ShellTool struct {
	exec    *ExecTool
	timeout time.Duration
	bridge  *ToolBridge
}

var shellJobSeq atomic.Uint64

func NewShellTool(execTool *ExecTool, bridge *ToolBridge) *ShellTool {
	timeout := execTool.timeout
	if timeout <= 0 {
		timeout = defaultShellTimeout
	}
	return &ShellTool{exec: execTool, timeout: min(timeout, maxShellTimeout), bridge: bridge}
}

func (t *ShellTool) Name() string { return ShellToolName }

func (t *ShellTool) Description() string {
	interpreter := "sh -c"
	if runtime.GOOS == "windows" {
		interpreter = "PowerShell"
	}
	return fmt.Sprintf(
		"Runs a command with %s and returns its exit status and combined stdout/stderr. "+
			"%ds by default, timeout_ms at most %d. "+
			"The command gets no input: run nothing interactive. Built-in tools are callable from the command as "+
			"`picoclaw tool <name> '<json args>'` (prints the result; `picoclaw tool` lists them). "+
			"With background true it runs in the background instead and its id, shell-job-N, comes back at once; "+
			"%d hours by default, timeout_ms at most %d; when it ends, its exit status and the end of its output "+
			"come back to you as [shell-job-N 完成] — do not poll.",
		interpreter, int(t.timeout.Seconds()), maxShellTimeout.Milliseconds(),
		int(defaultShellBgTimeout.Hours()), maxShellBgTimeout.Milliseconds(),
	)
}

func (t *ShellTool) Parameters() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"command": map[string]any{"type": "string"},
			"workdir": map[string]any{
				"type":        "string",
				"description": "the workspace by default; relative paths start there",
			},
			"timeout_ms": map[string]any{"type": "integer", "minimum": 1},
			"background": map[string]any{
				"type":        "boolean",
				"description": "run in the background and tell you when it ends; false by default",
			},
		},
		"required": []string{"command"},
	}
}

func (t *ShellTool) Execute(ctx context.Context, args map[string]any) *ToolResult {
	return t.ExecuteAsync(ctx, args, nil)
}

func (t *ShellTool) ExecuteAsync(ctx context.Context, args map[string]any, cb AsyncCallback) *ToolResult {
	command, _ := args["command"].(string)
	if strings.TrimSpace(command) == "" {
		return ErrorResult("shell: command is empty")
	}
	if !t.exec.allowsChannel(ToolChannel(ctx)) {
		return ErrorResult("shell is restricted to internal channels")
	}
	workdir, _ := args["workdir"].(string)
	if strings.TrimSpace(workdir) == "" {
		workdir = ""
	} else if !t.exec.restrictToWorkspace && !filepath.IsAbs(workdir) {
		workdir = filepath.Join(t.exec.workingDir, workdir)
	}
	cwd, err := t.exec.prepareRun(command, workdir)
	if err != nil {
		return ErrorResult(err.Error())
	}
	background, _ := args["background"].(bool)

	if !background {
		timeout := clampTimeout(args["timeout_ms"], t.timeout, maxShellTimeout)
		started := time.Now()
		out, code, err := t.run(ctx, command, cwd, timeout)
		logger.DebugCF("tool", "Shell command finished", map[string]any{
			"command":     command,
			"exit":        code,
			"duration_ms": time.Since(started).Milliseconds(),
		})
		return shellResult(out, code, err, timeout)
	}

	if cb == nil {
		return ErrorResult("shell: background requires a completion handler")
	}
	timeout := clampTimeout(args["timeout_ms"], defaultShellBgTimeout, maxShellBgTimeout)
	jobID := fmt.Sprintf("shell-job-%d", shellJobSeq.Add(1))
	bgCtx := context.WithoutCancel(ctx)
	started := time.Now()
	logger.InfoCF("tool", "Shell background job started", map[string]any{"job": jobID, "command": command})
	go func() {
		out, code, err := t.run(bgCtx, command, cwd, timeout)
		msg := formatShellJobDone(jobID, command, out, code, err, time.Since(started))
		logger.DebugCF("tool", "Shell background job finished", map[string]any{"job": jobID, "result": msg})
		cb(bgCtx, &ToolResult{ForLLM: msg, Silent: true})
	}()
	return AsyncResult(fmt.Sprintf("%s started in the background; you will be told when it ends.", jobID))
}

func (t *ShellTool) run(ctx context.Context, command, cwd string, timeout time.Duration) (string, int, error) {
	cmdCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	env, release := t.bridge.Bind(cmdCtx)
	defer release()

	cmd := newShellCommand(cmdCtx, command, cwd)
	cmd.Env = append(shellBaseEnv(), env...)
	cmd.Cancel = func() error { return terminateProcessTree(cmd) }
	cmd.WaitDelay = shellPipeWaitLimit
	var out shellOutput
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := isolation.Start(cmd); err != nil {
		if cmdCtx.Err() != nil {
			return "", -1, cmdCtx.Err()
		}
		return "", -1, fmt.Errorf("failed to start command: %w", err)
	}

	err := cmd.Wait()
	if err == nil {
		return out.String(), 0, nil
	}
	if cmdCtx.Err() != nil {
		return out.String(), -1, cmdCtx.Err()
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) && exitErr.ExitCode() >= 0 {
		return out.String(), exitErr.ExitCode(), nil
	}
	return out.String(), -1, err
}

// shellBaseEnv puts the picoclaw binary's directory first in PATH so
// `picoclaw tool ...` resolves inside commands.
func shellBaseEnv() []string {
	env := os.Environ()
	exe, err := os.Executable()
	if err != nil {
		return env
	}
	dir := filepath.Dir(exe)
	for i, kv := range env {
		if strings.HasPrefix(kv, "PATH=") {
			env[i] = "PATH=" + dir + string(os.PathListSeparator) + strings.TrimPrefix(kv, "PATH=")
			return env
		}
	}
	return append(env, "PATH="+dir+string(os.PathListSeparator)+"/usr/sbin:/usr/bin:/sbin:/bin")
}

func shellResult(out string, code int, err error, timeout time.Duration) *ToolResult {
	if out == "" {
		out = "(no output)"
	}
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return &ToolResult{
			ForLLM:  fmt.Sprintf("%s\n[stopped: timed out after %s]", out, timeout),
			Silent:  true,
			IsError: true,
		}
	case err != nil:
		return &ToolResult{ForLLM: fmt.Sprintf("%s\n[%v]", out, err), Silent: true, IsError: true}
	}
	return &ToolResult{ForLLM: fmt.Sprintf("%s\n[exit %d]", out, code), Silent: true, IsError: code != 0}
}

func formatShellJobDone(jobID, command, out string, code int, err error, took time.Duration) string {
	status := fmt.Sprintf("exit %d", code)
	if errors.Is(err, context.DeadlineExceeded) {
		status = "stopped: timed out"
	} else if err != nil {
		status = err.Error()
	}
	if len(out) > shellBgNotifyTailBytes {
		start := len(out) - shellBgNotifyTailBytes
		for !utf8.RuneStart(out[start]) {
			start++
		}
		out = "…" + out[start:]
	}
	if out == "" {
		out = "(no output)"
	}
	title, _, _ := strings.Cut(command, "\n")
	return fmt.Sprintf("[%s 完成] %s, took %s\ncommand: %s\noutput tail:\n%s",
		jobID, status, took.Round(time.Second), title, out)
}

// shellOutput keeps the beginning and the actual end of large outputs.
// os/exec serializes writes when Stdout and Stderr share the same writer.
type shellOutput struct {
	head    []byte
	tail    []byte
	omitted int64
}

func (b *shellOutput) Write(p []byte) (int, error) {
	n := len(p)
	keep := min(n, maxShellOutputBytes-shellOutputTailBytes-len(b.head))
	b.head = append(b.head, p[:keep]...)
	p = p[keep:]
	if len(p) >= shellOutputTailBytes {
		b.omitted += int64(len(b.tail) + len(p) - shellOutputTailBytes)
		b.tail = append(b.tail[:0], p[len(p)-shellOutputTailBytes:]...)
	} else {
		discard := max(0, len(b.tail)+len(p)-shellOutputTailBytes)
		b.omitted += int64(discard)
		copy(b.tail, b.tail[discard:])
		b.tail = append(b.tail[:len(b.tail)-discard], p...)
	}
	return n, nil
}

func (b *shellOutput) String() string {
	output := string(b.head) + string(b.tail)
	if b.omitted > 0 {
		output = fmt.Sprintf("%s\n… (%d bytes omitted) …\n%s", b.head, b.omitted, b.tail)
	}
	return strings.ToValidUTF8(output, "�")
}
