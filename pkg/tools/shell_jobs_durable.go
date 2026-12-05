package tools

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/sipeed/picoclaw/pkg/bus"
	"github.com/sipeed/picoclaw/pkg/config"
	"github.com/sipeed/picoclaw/pkg/fileutil"
	"github.com/sipeed/picoclaw/pkg/isolation"
	"github.com/sipeed/picoclaw/pkg/logger"
	"github.com/sipeed/picoclaw/pkg/session"
	"github.com/sipeed/picoclaw/pkg/utils"
)

var durableJobID = regexp.MustCompile(`^shell-job-[A-Z2-7]+$`)

type jobOriginKey struct{}

func WithShellJobOrigin(ctx context.Context, inbound *bus.InboundContext) context.Context {
	if inbound == nil {
		return ctx
	}
	return context.WithValue(ctx, jobOriginKey{}, *inbound)
}

type durableJob struct {
	shellJobInfo
	Script      string                 `json:"script"`
	Workspace   string                 `json:"workspace"`
	Agent       string                 `json:"agent"`
	SessionKey  string                 `json:"session_key"`
	Scope       *session.SessionScope  `json:"scope,omitempty"`
	Origin      bus.InboundContext     `json:"origin"`
	Token       string                 `json:"token"`
	Isolation   config.IsolationConfig `json:"isolation"`
	FinishedLog string                 `json:"finished_log,omitempty"`
	Unit        string                 `json:"unit,omitempty"`
	AgentRun    string                 `json:"agent_run,omitempty"`
}

// DurableShellJobs owns the gateway endpoint, while each worker owns its own
// status, process, and output. The endpoint address can change on restart.
type DurableShellJobs struct {
	root     string
	worker   string
	registry func(agent, workspace string) *ToolRegistry
	notify   func(context.Context, bus.InboundContext, string, string) error
	active   atomic.Bool
	unitsMu  sync.Mutex
	startMu  sync.Mutex
}

func NewDurableShellJobs(worker string, registry func(agent, workspace string) *ToolRegistry,
	notify func(context.Context, bus.InboundContext, string, string) error,
) *DurableShellJobs {
	return &DurableShellJobs{root: filepath.Join(config.GetHome(), "logs", "alice-jobs"), worker: worker, registry: registry, notify: notify}
}

func (d *DurableShellJobs) Serve(ctx context.Context) error {
	if !durableJobsSupported {
		return nil
	}
	if err := os.MkdirAll(d.root, 0o700); err != nil {
		return err
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	endpoint := filepath.Join(d.root, "bridge")
	if err := writeJobFile(endpoint, []byte("http://"+listener.Addr().String())); err != nil {
		_ = listener.Close()
		return err
	}
	server := &http.Server{Handler: http.HandlerFunc(d.serveBridge), ReadHeaderTimeout: 5 * time.Second,
		BaseContext: func(net.Listener) context.Context { return ctx }}
	d.active.Store(true)
	go func() { _ = server.Serve(listener) }()
	go func() {
		defer d.active.Store(false)
		defer server.Close()
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			d.reconcile(ctx)
			d.superviseUnits(ctx)
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
	return nil
}

func (d *DurableShellJobs) start(ctx context.Context, shell *ShellTool, origin bus.InboundContext,
	command, cwd string, timeout time.Duration,
) *ToolResult {
	id, path, err := d.launch(ctx, shell, origin, command, cwd, timeout, "", "")
	if err != nil {
		return ErrorResult(err.Error())
	}
	return AsyncResult(fmt.Sprintf("%s started. Live log: %s. Use alice jobs for status, tail or stop. Completion is reported automatically.", id, path))
}

func (d *DurableShellJobs) launch(ctx context.Context, shell *ShellTool, origin bus.InboundContext,
	command, cwd string, timeout time.Duration, unit, agentRun string,
) (string, string, error) {
	d.startMu.Lock()
	defer d.startMu.Unlock()
	if agentRun != "" {
		entries, _ := os.ReadDir(d.root)
		for _, entry := range entries {
			if job, err := d.load(entry.Name()); err == nil && job.AgentRun == agentRun && job.Status == "running" {
				return "", "", fmt.Errorf("agent session is already running as %s", job.ID)
			}
		}
	}
	id := "shell-job-" + rand.Text()
	dir := filepath.Join(d.root, id)
	if err := os.Mkdir(dir, 0o700); err != nil {
		return "", "", err
	}
	title, _, _ := strings.Cut(strings.TrimSpace(command), "\n")
	scope := shell.jobScope(ctx)
	job := durableJob{shellJobInfo: shellJobInfo{
		ID: id, Status: "running", Command: utils.Truncate(title, 240), Workdir: cwd,
		LogPath: filepath.Join(dir, "output.log"), StartedAt: time.Now(), TimeoutMS: timeout.Milliseconds(),
	}, Script: command, Workspace: scope.workspace, Agent: scope.agentID, Origin: origin,
		SessionKey: ToolSessionKey(ctx), Scope: ToolSessionScope(ctx), Token: rand.Text(), Isolation: isolation.CurrentConfig(),
		Unit: unit, AgentRun: agentRun}
	if err := job.save(dir); err != nil {
		_ = os.RemoveAll(dir)
		return "", "", err
	}
	cmd := exec.Command(d.worker, "shell-job-worker", dir)
	cmd.Env = shellBaseEnv(shell.bridge.cliBinDir())
	prepareDetachedJob(cmd)
	if err := cmd.Start(); err != nil {
		_ = os.RemoveAll(dir)
		return "", "", fmt.Errorf("starting shell worker: %w", err)
	}
	go func() { _ = cmd.Wait() }()
	return id, job.LogPath, nil
}

func (d *DurableShellJobs) serveBridge(w http.ResponseWriter, r *http.Request) {
	auth := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	id, token, _ := strings.Cut(auth, ".")
	job, err := d.load(id)
	if err != nil || subtokensDiffer(token, job.Token) || job.Status != "running" {
		writeBridgeJSON(w, http.StatusForbidden, bridgeCallResponse{Output: "job tool token is invalid or expired"})
		return
	}
	reg := d.registry(job.Agent, job.Workspace)
	if reg == nil {
		writeBridgeJSON(w, http.StatusServiceUnavailable, bridgeCallResponse{Output: "job's agent is unavailable"})
		return
	}
	ctx := WithToolInboundContext(r.Context(), job.Origin.Channel, job.Origin.ChatID, job.Origin.MessageID, job.Origin.ReplyToMessageID)
	ctx = WithToolSessionContext(ctx, job.Agent, job.SessionKey, job.Scope)
	ctx = WithShellJobOrigin(ctx, &job.Origin)
	bridge := NewToolBridge(reg)
	switch {
	case r.Method == http.MethodPost && r.URL.Path == "/call":
		bridge.handleCall(w, r.WithContext(ctx), nil)
	case r.Method == http.MethodGet && r.URL.Path == "/tools":
		bridge.handleList(w, r)
	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/tools/"):
		r.SetPathValue("name", strings.TrimPrefix(r.URL.Path, "/tools/"))
		bridge.handleDescribe(w, r)
	default:
		http.NotFound(w, r)
	}
}

func subtokensDiffer(got, expected string) bool {
	return expected == "" || subtle.ConstantTimeCompare([]byte(got), []byte(expected)) != 1
}

func (d *DurableShellJobs) load(id string) (durableJob, error) {
	if !durableJobID.MatchString(id) {
		return durableJob{}, os.ErrNotExist
	}
	job, err := loadJob(filepath.Join(d.root, id))
	if err == nil && job.ID != id {
		err = fmt.Errorf("job ID %q does not match its directory", job.ID)
	}
	return job, err
}

func (j durableJob) snapshot() shellJobInfo {
	info := j.shellJobInfo
	end := info.FinishedAt
	if end.IsZero() {
		end = time.Now()
		if stat, err := os.Stat(info.LogPath); err == nil {
			info.LogBytes = stat.Size()
		}
	}
	info.ElapsedMS = end.Sub(info.StartedAt).Milliseconds()
	return info
}

func (d *DurableShellJobs) list(scope shellJobScope) []shellJobInfo {
	entries, _ := os.ReadDir(d.root)
	var infos []shellJobInfo
	for _, entry := range entries {
		if job, err := d.load(entry.Name()); err == nil && job.Agent == scope.agentID && job.Workspace == scope.workspace {
			infos = append(infos, job.snapshot())
		}
	}
	return infos
}

func (d *DurableShellJobs) inspect(ctx context.Context, scope shellJobScope, action, id string) *ToolResult {
	job, err := d.load(id)
	if err != nil || job.Agent != scope.agentID || job.Workspace != scope.workspace {
		return nil
	}
	switch action {
	case "status":
		return shellJobsResult(job.snapshot())
	case "tail":
		out, err := readDurableJobTail(job.LogPath, shellJobTailBytes)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return ErrorResult(err.Error())
		}
		return shellJobsResult(struct {
			shellJobInfo
			Output string `json:"output"`
		}{job.snapshot(), out})
	case "stop":
		if job.Status != "running" {
			return shellJobsResult(job.snapshot())
		}
		if err := writeJobFile(filepath.Join(d.root, id, "stop"), nil); err != nil {
			return ErrorResult(err.Error())
		}
		ticker := time.NewTicker(100 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return ErrorResult("stop requested; confirmation is pending")
			case <-ticker.C:
				job, err = d.load(id)
				if err != nil {
					return ErrorResult(err.Error())
				}
				if job.Status != "running" {
					return shellJobsResult(job.snapshot())
				}
			}
		}
	default:
		return ErrorResult(fmt.Sprintf("shell_jobs: unknown action %q", action))
	}
}

func loadJob(dir string) (job durableJob, err error) {
	data, err := os.ReadFile(filepath.Join(dir, "job.json"))
	if err == nil {
		err = json.Unmarshal(data, &job)
	}
	return job, err
}

func (j *durableJob) save(dir string) error {
	data, err := json.Marshal(j)
	if err != nil {
		return err
	}
	return writeJobFile(filepath.Join(dir, "job.json"), data)
}

func writeJobFile(path string, data []byte) error {
	return fileutil.WriteFileAtomic(path, data, 0o600)
}

func (d *DurableShellJobs) reconcile(ctx context.Context) {
	entries, _ := os.ReadDir(d.root)
	for _, entry := range entries {
		if ctx.Err() != nil {
			return
		}
		job, err := d.load(entry.Name())
		if err != nil {
			continue
		}
		dir := filepath.Join(d.root, job.ID)
		if job.Status == "running" && time.Since(job.StartedAt) > 5*time.Second {
			if lock, err := lockShellJob(dir); err == nil {
				// Read again under the lock in case the worker just wrote its result.
				latest, err := loadJob(dir)
				if err == nil && latest.Status == "running" {
					latest.Status, latest.Error, latest.FinishedAt = "interrupted", "worker stopped before recording a result", time.Now()
					latest.FinishedLog, _ = readDurableJobTail(latest.LogPath, shellBgNotifyTailBytes)
					_ = latest.save(dir)
				}
				_ = lock.Close()
				if err == nil {
					job = latest
				}
			}
		}
		if job.FinishedAt.IsZero() {
			continue
		}
		marker := filepath.Join(dir, "notified")
		_, marked := os.Stat(marker)
		if job.Status != "stopped" && job.Unit == "" && errors.Is(marked, os.ErrNotExist) {
			status := job.Error
			if job.ExitCode != nil {
				status = fmt.Sprintf("exit %d", *job.ExitCode)
			}
			message := fmt.Sprintf("[%s 完成] %s, took %s\ncommand: %s\nlog: %s\noutput tail:\n%s",
				job.ID, status, job.FinishedAt.Sub(job.StartedAt).Round(time.Second), job.Command, job.LogPath, job.FinishedLog)
			notifyCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
			err := d.notify(notifyCtx, job.Origin, job.SessionKey, message)
			cancel()
			if err != nil || writeJobFile(marker, nil) != nil {
				continue
			}
		}
		if time.Since(job.FinishedAt) > shellJobRetention {
			_ = os.RemoveAll(dir)
		}
	}
}

// RunShellJobWorker is used by the internal shell-job-worker entry point.
func RunShellJobWorker(dir string) error {
	lock, err := lockShellJob(dir)
	if err != nil {
		return err
	}
	defer lock.Close()
	job, err := loadJob(dir)
	if err != nil || job.Status != "running" {
		return err
	}
	ctx, cancel := context.WithCancelCause(context.Background())
	defer cancel(nil)
	go func() {
		ticker := time.NewTicker(150 * time.Millisecond)
		defer ticker.Stop()
		for {
			if _, err := os.Stat(filepath.Join(dir, "stop")); err == nil {
				cancel(errShellJobStopped)
				return
			}
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
	file, err := os.OpenFile(job.LogPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	log := &shellJobLog{file: file}
	cfg := config.DefaultConfig()
	cfg.Isolation = job.Isolation
	isolation.Configure(cfg)
	cmdCtx, deadline := context.WithCancel(ctx)
	if job.TimeoutMS > 0 {
		deadline()
		cmdCtx, deadline = context.WithTimeout(ctx, time.Duration(job.TimeoutMS)*time.Millisecond)
	}
	defer deadline()
	cmd := newShellCommand(cmdCtx, job.Script, job.Workdir)
	cmd.Env = append(os.Environ(), ToolBridgeURLEnv+"=file:"+filepath.Join(filepath.Dir(dir), "bridge"),
		ToolBridgeTokenEnv+"="+job.ID+"."+job.Token)
	cmd.Stdout, cmd.Stderr = log, log
	cmd.Cancel = func() error { return terminateProcessTree(cmd) }
	cmd.WaitDelay = shellPipeWaitLimit
	err = isolation.Run(cmd)
	code := -1
	if cmd.ProcessState != nil {
		code = cmd.ProcessState.ExitCode()
	}
	if cause := context.Cause(cmdCtx); cause != nil {
		code, err = -1, cause
	} else if code >= 0 {
		err = nil
	}
	if closeErr := file.Close(); closeErr != nil && err == nil {
		err = closeErr
	}
	state := &shellJob{info: job.shellJobInfo, done: make(chan struct{})}
	job.shellJobInfo = state.finish(code, err)
	job.LogBytes, job.LogRotated = log.size, log.rotated
	job.FinishedLog, _ = log.tail(shellBgNotifyTailBytes)
	if job.FinishedLog == "" {
		job.FinishedLog = "(no output)"
	}
	logger.DebugCF("tool", "Durable shell worker finished", map[string]any{"job": job.ID, "status": job.Status})
	return job.save(dir)
}

func readDurableJobTail(path string, limit int64) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return "", err
	}
	data, err := io.ReadAll(io.NewSectionReader(f, max(0, info.Size()-limit), limit))
	return strings.ToValidUTF8(string(data), "�"), err
}
