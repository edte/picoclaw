package tools

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/sipeed/picoclaw/pkg/bus"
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
// `alice <name> ...` (see ToolBridge).
type ShellTool struct {
	exec    *ExecTool
	timeout time.Duration
	bridge  *ToolBridge
	durable *DurableShellJobs
}

func (t *ShellTool) SetDurableJobs(jobs *DurableShellJobs) { t.durable = jobs }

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
			"`alice <tool> --argument value` (prints the result; `alice <tool> --help` shows its arguments). "+
			"With background true it returns a job ID and live log path at once. "+
			"Default %d hours, timeout_ms at most %d. Use alice jobs to list jobs and alice jobs --help for status, logs, and stop. "+
			"The exit status and output tail are returned automatically as [shell-job-N 完成].",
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
		var out shellOutput
		var mu sync.Mutex
		var media []string
		code, err := t.runCommand(ctx, command, cwd, timeout, &out, func(res *ToolResult) {
			mu.Lock()
			media = append(media, res.Media...)
			mu.Unlock()
		})
		logger.DebugCF("tool", "Shell command finished", map[string]any{
			"command":     command,
			"exit":        code,
			"duration_ms": time.Since(started).Milliseconds(),
		})
		res := shellResult(out.String(), code, err, timeout)
		mu.Lock()
		res.Media = append(res.Media, media...)
		mu.Unlock()
		return res
	}

	timeout := clampTimeout(args["timeout_ms"], defaultShellBgTimeout, maxShellBgTimeout)
	if origin, ok := ctx.Value(jobOriginKey{}).(bus.InboundContext); ok && t.durable != nil && t.durable.active.Load() &&
		origin.Channel != "" && ToolSessionKey(ctx) != "" {
		return t.durable.start(ctx, t, origin, command, cwd, timeout)
	}
	if cb == nil {
		return ErrorResult("shell: background requires a completion handler")
	}
	return t.startJob(ctx, command, cwd, timeout, cb)
}

func (t *ShellTool) run(ctx context.Context, command, cwd string, timeout time.Duration, output io.Writer) (int, error) {
	return t.runCommand(ctx, command, cwd, timeout, output, nil)
}

func (t *ShellTool) runCommand(ctx context.Context, command, cwd string, timeout time.Duration, output io.Writer,
	observe func(*ToolResult),
) (int, error) {
	cmdCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	env, release := t.bridge.bind(cmdCtx, observe)
	defer release()
	var cliDir string
	if len(env) > 0 {
		cliDir = t.bridge.cliBinDir()
	}

	cmd := newShellCommand(cmdCtx, command, cwd)
	cmd.Env = append(shellBaseEnv(cliDir), env...)
	cmd.Cancel = func() error { return terminateProcessTree(cmd) }
	cmd.WaitDelay = shellPipeWaitLimit
	cmd.Stdout = output
	cmd.Stderr = output
	if err := isolation.Start(cmd); err != nil {
		if cause := context.Cause(cmdCtx); cause != nil {
			return -1, cause
		}
		return -1, fmt.Errorf("failed to start command: %w", err)
	}

	err := cmd.Wait()
	if err == nil {
		return 0, nil
	}
	if cause := context.Cause(cmdCtx); cause != nil {
		return -1, cause
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) && exitErr.ExitCode() >= 0 {
		return exitErr.ExitCode(), nil
	}
	return -1, err
}

// shellBaseEnv makes the tool CLI and the gateway binary available in PATH.
func shellBaseEnv(cliDir string) []string {
	env := os.Environ()
	exe, err := os.Executable()
	if err != nil {
		return env
	}
	path := filepath.Dir(exe)
	separator := string(os.PathListSeparator)
	if cliDir != "" {
		path = cliDir + separator + path
		env = append(env, aliceBinaryEnv+"="+exe)
	}
	for i, kv := range env {
		key, value, _ := strings.Cut(kv, "=")
		if key == "PATH" || (runtime.GOOS == "windows" && strings.EqualFold(key, "PATH")) {
			env[i] = key + "=" + path + separator + value
			return env
		}
	}
	if runtime.GOOS != "windows" {
		path += separator + "/usr/sbin:/usr/bin:/sbin:/bin"
	}
	return append(env, "PATH="+path)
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
