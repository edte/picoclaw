package tools

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/sipeed/picoclaw/pkg/bus"
)

type AgentJobTool struct{ shell *ShellTool }

func NewAgentJobTool(shell *ShellTool) *AgentJobTool { return &AgentJobTool{shell: shell} }
func (t *AgentJobTool) Name() string                 { return "agent_job" }
func (t *AgentJobTool) Description() string {
	return "Run a named background agent with its own conversation. The same name and workdir resume that conversation. Follow or stop its job with alice jobs."
}
func (t *AgentJobTool) Parameters() map[string]any {
	return map[string]any{"type": "object", "required": []string{"name", "task"}, "properties": map[string]any{
		"name":       map[string]any{"type": "string", "description": "Session name, for example review-api."},
		"task":       map[string]any{"type": "string", "description": "Self-contained instructions for the agent."},
		"workdir":    map[string]any{"type": "string", "description": "Project directory. Defaults to the workspace."},
		"model":      map[string]any{"type": "string", "description": "Optional configured model name."},
		"timeout_ms": map[string]any{"type": "integer", "minimum": 1, "description": "Defaults to 6 hours, up to 24 hours."},
	}}
}

func (t *AgentJobTool) Execute(ctx context.Context, args map[string]any) *ToolResult {
	origin, chat := ctx.Value(jobOriginKey{}).(bus.InboundContext)
	d := t.shell.durable
	if !chat || d == nil || !d.active.Load() || !t.shell.exec.allowsChannel(ToolChannel(ctx)) {
		return ErrorResult("background agents require an active chat job service")
	}
	name, task := stringArg(args, "name"), stringArg(args, "task")
	if !jobNamePattern.MatchString(name) || strings.TrimSpace(task) == "" || len(task) > 64<<10 {
		return ErrorResult("provide a short session name and a nonempty task up to 64 KiB")
	}
	workdir := stringArg(args, "workdir")
	if workdir != "" && !filepath.IsAbs(workdir) {
		workdir = filepath.Join(t.shell.exec.workingDir, workdir)
	}
	cwd, err := t.shell.exec.prepareRun("", workdir)
	if err != nil {
		return ErrorResult(err.Error())
	}
	if info, err := os.Stat(cwd); err != nil || !info.IsDir() {
		return ErrorResult("workdir must be an existing project directory")
	}
	self, err := os.Executable()
	if err != nil {
		return ErrorResult(err.Error())
	}
	agent := ToolAgentID(ctx)
	key := sha256.Sum256([]byte(agent + "\x00" + ToolSessionKey(ctx) + "\x00" + cwd + "\x00" + name))
	sessionName := fmt.Sprintf("agent:%s:job-%s-%x", agent, name, key[:12])
	command := fmt.Sprintf("# agent %s\nPICOCLAW_AGENTS_DEFAULTS_WORKSPACE=%s exec %s --no-color agent --debug --session %s --message %s",
		name, quoteJobArg(cwd), quoteJobArg(self), quoteJobArg(sessionName), quoteJobArg(task))
	if model := stringArg(args, "model"); model != "" {
		command += " --model " + quoteJobArg(model)
	}
	timeout := clampTimeout(args["timeout_ms"], 6*time.Hour, maxShellBgTimeout)
	id, path, err := d.launch(ctx, t.shell, origin, command, cwd, timeout, "", sessionName)
	if err != nil {
		return ErrorResult(err.Error())
	}
	return shellJobsResult(map[string]string{"job_id": id, "name": name, "log_path": path})
}

func quoteJobArg(value string) string { return "'" + strings.ReplaceAll(value, "'", "'\"'\"'") + "'" }
