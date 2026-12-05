package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/sipeed/picoclaw/pkg/config"
	"github.com/sipeed/picoclaw/pkg/logger"
	"github.com/sipeed/picoclaw/pkg/utils"
)

const (
	ShellJobsToolName = "shell_jobs"
	shellJobRetention = 24 * time.Hour
	shellJobTailBytes = 16 << 10
)

var errShellJobStopped = errors.New("shell job stopped by request")

// The registry belongs to the gateway process so jobs remain manageable after
// a config reload. Each agent can only access jobs it started in its workspace.
var backgroundShellJobs = struct {
	sync.Mutex
	entries map[string]*shellJob
}{entries: make(map[string]*shellJob)}

type shellJobScope struct {
	agentID   string
	workspace string
}

type shellJob struct {
	scope  shellJobScope
	log    *shellJobLog
	cancel context.CancelCauseFunc
	done   chan struct{}

	mu   sync.Mutex
	info shellJobInfo
}

type shellJobInfo struct {
	ID         string    `json:"job_id"`
	Status     string    `json:"status"`
	Command    string    `json:"command"`
	Workdir    string    `json:"workdir"`
	LogPath    string    `json:"log_path"`
	LogBytes   int64     `json:"log_bytes"`
	LogRotated bool      `json:"log_rotated,omitempty"`
	StartedAt  time.Time `json:"started_at"`
	FinishedAt time.Time `json:"finished_at,omitzero"`
	ElapsedMS  int64     `json:"elapsed_ms"`
	TimeoutMS  int64     `json:"timeout_ms"`
	ExitCode   *int      `json:"exit_code,omitempty"`
	Error      string    `json:"error,omitempty"`
}

func (t *ShellTool) jobScope(ctx context.Context) shellJobScope {
	return shellJobScope{agentID: ToolAgentID(ctx), workspace: t.exec.workingDir}
}

func (t *ShellTool) startJob(ctx context.Context, command, cwd string, timeout time.Duration, cb AsyncCallback) *ToolResult {
	logDir := filepath.Join(config.GetHome(), "logs", "shell-jobs")
	if err := os.MkdirAll(logDir, 0o700); err != nil {
		return ErrorResult(fmt.Sprintf("shell: create job log directory: %v", err))
	}
	pruneShellJobs(logDir, time.Now())
	file, err := os.CreateTemp(logDir, "shell-job-*.log")
	if err != nil {
		return ErrorResult(fmt.Sprintf("shell: create job log: %v", err))
	}
	jobID := strings.TrimSuffix(filepath.Base(file.Name()), ".log")
	bgCtx, cancel := context.WithCancelCause(context.WithoutCancel(ctx))
	title, _, _ := strings.Cut(strings.TrimSpace(command), "\n")
	title = utils.Truncate(title, 240)
	job := &shellJob{
		scope:  t.jobScope(ctx),
		log:    &shellJobLog{file: file},
		cancel: cancel,
		done:   make(chan struct{}),
		info: shellJobInfo{
			ID: jobID, Status: "running", Command: title, Workdir: cwd,
			LogPath: file.Name(), StartedAt: time.Now(), TimeoutMS: timeout.Milliseconds(),
		},
	}
	backgroundShellJobs.Lock()
	backgroundShellJobs.entries[jobID] = job
	backgroundShellJobs.Unlock()
	logger.InfoCF("tool", "Shell background job started", map[string]any{
		"job": jobID, "command": command, "log_path": file.Name(),
	})
	go func() {
		defer cancel(nil)
		code, runErr := t.run(bgCtx, command, cwd, timeout, job.log)
		if closeErr := file.Close(); closeErr != nil && code == 0 && runErr == nil {
			code, runErr = -1, fmt.Errorf("close job log: %w", closeErr)
		}
		info := job.finish(code, runErr)
		if info.Status == "stopped" {
			logger.InfoCF("tool", "Shell background job stopped", map[string]any{"job": jobID})
			return
		}
		out, readErr := job.log.tail(shellBgNotifyTailBytes)
		if readErr != nil {
			out = fmt.Sprintf("(could not read job log: %v)", readErr)
		}
		if out == "" {
			out = "(no output)"
		}
		status := info.Error
		if info.ExitCode != nil {
			status = fmt.Sprintf("exit %d", *info.ExitCode)
		}
		msg := fmt.Sprintf("[%s 完成] %s, took %s\ncommand: %s\nlog: %s\noutput tail:\n%s",
			jobID, status, info.FinishedAt.Sub(info.StartedAt).Round(time.Second), title, file.Name(), out)
		if info.Status == "succeeded" {
			logger.DebugCF("tool", "Shell background job finished", map[string]any{"job": jobID, "result": msg})
		} else {
			logger.ErrorCF("tool", "Shell background job failed", map[string]any{"job": jobID, "result": msg})
		}
		cb(bgCtx, SilentResult(msg))
	}()
	return AsyncResult(fmt.Sprintf("%s started in the background. Live log at %s.\n"+
		"Use alice jobs %[1]s for status, alice jobs tail %[1]s for output, or alice jobs stop %[1]s to stop. "+
		"Completion is reported automatically.",
		jobID, file.Name()))
}

func (j *shellJob) finish(code int, err error) shellJobInfo {
	j.mu.Lock()
	defer j.mu.Unlock()

	j.info.FinishedAt = time.Now()
	if code >= 0 {
		j.info.ExitCode = &code
	}
	if err != nil {
		j.info.Error = err.Error()
	}
	switch {
	case errors.Is(err, errShellJobStopped):
		j.info.Status = "stopped"
	case errors.Is(err, context.DeadlineExceeded):
		j.info.Status = "timed_out"
		j.info.Error = "stopped: timed out"
	case err != nil || code != 0:
		j.info.Status = "failed"
	default:
		j.info.Status = "succeeded"
	}
	close(j.done)
	return j.info
}

func (j *shellJob) snapshot() shellJobInfo {
	j.mu.Lock()
	info := j.info
	j.mu.Unlock()
	end := info.FinishedAt
	if end.IsZero() {
		end = time.Now()
	}
	info.ElapsedMS = end.Sub(info.StartedAt).Milliseconds()
	j.log.mu.Lock()
	info.LogBytes, info.LogRotated = j.log.size, j.log.rotated
	j.log.mu.Unlock()
	return info
}

func (j *shellJob) stop(ctx context.Context) {
	j.mu.Lock()
	if j.info.Status == "running" {
		j.info.Status = "stopping"
		j.cancel(errShellJobStopped)
	}
	j.mu.Unlock()
	select {
	case <-j.done:
	case <-ctx.Done():
	}
}

func pruneShellJobs(logDir string, now time.Time) {
	cutoff := now.Add(-shellJobRetention)
	backgroundShellJobs.Lock()
	defer backgroundShellJobs.Unlock()
	for id, job := range backgroundShellJobs.entries {
		job.mu.Lock()
		finished := job.info.FinishedAt
		job.mu.Unlock()
		if !finished.IsZero() && finished.Before(cutoff) {
			delete(backgroundShellJobs.entries, id)
		}
	}
	entries, err := os.ReadDir(logDir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		id, hasSuffix := strings.CutSuffix(entry.Name(), ".log")
		if entry.IsDir() || !hasSuffix || !strings.HasPrefix(id, "shell-job-") || backgroundShellJobs.entries[id] != nil {
			continue
		}
		if info, err := entry.Info(); err == nil && info.ModTime().Before(cutoff) {
			_ = os.Remove(filepath.Join(logDir, entry.Name()))
		}
	}
}

// ShellJobsTool inspects and stops jobs launched by the code-mode shell.
type ShellJobsTool struct{ shell *ShellTool }

func NewShellJobsTool(shell *ShellTool) *ShellJobsTool { return &ShellJobsTool{shell: shell} }

func (t *ShellJobsTool) Name() string { return ShellJobsToolName }

func (t *ShellJobsTool) Description() string {
	return "Manage background shell jobs. list shows recent jobs, status shows elapsed time and exit status, " +
		"tail reads the last 16 KiB of live output, and stop terminates the job and its child processes. " +
		"Successful stop is confirmed in the result. From shell, see alice jobs --help."
}

func (t *ShellJobsTool) Parameters() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"action": map[string]any{"type": "string", "enum": []string{"list", "status", "tail", "stop"}},
			"job_id": map[string]any{"type": "string", "description": "The shell-job-N ID. Required for status, tail, and stop."},
		},
		"required": []string{"action"},
	}
}

func (t *ShellJobsTool) Execute(ctx context.Context, args map[string]any) *ToolResult {
	if !t.shell.exec.allowsChannel(ToolChannel(ctx)) {
		return ErrorResult("shell_jobs is restricted to internal channels")
	}
	action, _ := args["action"].(string)
	scope := t.shell.jobScope(ctx)
	if action == "list" {
		infos := listShellJobs(scope)
		if t.shell.durable != nil {
			infos = append(infos, t.shell.durable.list(scope)...)
			slices.SortFunc(infos, func(a, b shellJobInfo) int { return b.StartedAt.Compare(a.StartedAt) })
		}
		return shellJobsResult(infos)
	}
	jobID, _ := args["job_id"].(string)
	if strings.TrimSpace(jobID) == "" {
		return ErrorResult("shell_jobs: job_id is required")
	}
	if t.shell.durable != nil {
		if result := t.shell.durable.inspect(ctx, scope, action, jobID); result != nil {
			return result
		}
	}
	backgroundShellJobs.Lock()
	job := backgroundShellJobs.entries[jobID]
	backgroundShellJobs.Unlock()
	if job == nil || job.scope != scope {
		return ErrorResult(fmt.Sprintf("shell_jobs: job %q not found", jobID))
	}
	switch action {
	case "status":
		return shellJobsResult(job.snapshot())
	case "tail":
		out, err := job.log.tail(shellJobTailBytes)
		if err != nil {
			return ErrorResult(fmt.Sprintf("shell_jobs: read log: %v", err))
		}
		return shellJobsResult(struct {
			shellJobInfo
			Output string `json:"output"`
		}{job.snapshot(), out})
	case "stop":
		job.stop(ctx)
		return shellJobsResult(job.snapshot())
	default:
		return ErrorResult(fmt.Sprintf("shell_jobs: unknown action %q", action))
	}
}

func listShellJobs(scope shellJobScope) []shellJobInfo {
	backgroundShellJobs.Lock()
	var jobs []*shellJob
	for _, job := range backgroundShellJobs.entries {
		if job.scope == scope {
			jobs = append(jobs, job)
		}
	}
	backgroundShellJobs.Unlock()
	infos := make([]shellJobInfo, 0, len(jobs))
	for _, job := range jobs {
		infos = append(infos, job.snapshot())
	}
	slices.SortFunc(infos, func(a, b shellJobInfo) int { return b.StartedAt.Compare(a.StartedAt) })
	return infos
}

func shellJobsResult(value any) *ToolResult {
	data, err := json.Marshal(value)
	if err != nil {
		return ErrorResult(fmt.Sprintf("shell_jobs: encode result: %v", err))
	}
	return SilentResult(string(data))
}
