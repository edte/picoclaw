package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type DeployRequest struct {
	Target  string `json:"target"`  // "picoclaw" or "oxbridge"
	Message string `json:"message"` // concise summary of change
}

type DeployRecord struct {
	Time         string   `json:"time"`
	Target       string   `json:"target"`
	Status       string   `json:"status"` // scheduled_swap, success, rolled_back, failed, manual_rollback
	Message      string   `json:"message"`
	ChangedFiles []string `json:"changed_files,omitempty"`
	CommitSHA    string   `json:"commit_sha,omitempty"`
	DurationMs   int64    `json:"duration_ms,omitempty"`
	Detail       string   `json:"detail,omitempty"`
}

type RepoStatus struct {
	Dir          string   `json:"dir"`
	Branch       string   `json:"branch"`
	Head         string   `json:"head"`
	ChangedFiles []string `json:"changed_files"`
	HasRollback  bool     `json:"has_rollback"`
}

type StatusResponse struct {
	Deploying  bool          `json:"deploying"`
	GoVersion  string        `json:"go_version"`
	SwapActive bool          `json:"swap_active"`
	Picoclaw   RepoStatus    `json:"picoclaw"`
	Oxbridge   RepoStatus    `json:"oxbridge"`
	LastDeploy *DeployRecord `json:"last_deploy,omitempty"`
	RecentLogs []string      `json:"recent_logs,omitempty"`
}

type Evolver struct {
	PicoclawSrcDir          string
	OxbridgeSrcDir          string
	ChrootDir               string
	PicoclawBin             string
	PicoclawStagedBin       string
	PicoclawRollbackBin     string
	OxbridgeAppCoreDir      string
	OxbridgeRollbackCoreDir string
	PicoclawHealthURL       string
	OxbridgeHealthURL       string
	LogFile                 string
	AgentLogFile            string
	OxbridgeLogFile         string
	WakeEventsFile          string
	BackupScript            string
	GitBin                  string

	SwapDelay     time.Duration
	HealthTimeout time.Duration
	StabilityHold time.Duration

	// Overridable hooks for clean behavioral unit tests.
	runCmdFn     func(ctx context.Context, name string, args ...string) (string, error)
	healthCheckFn func(url string) error

	mu         sync.Mutex
	deploying  atomic.Bool
	lastDeploy *DeployRecord
}

func NewDefaultEvolver() *Evolver {
	return &Evolver{
		PicoclawSrcDir:          "/opt/src/picoclaw",
		OxbridgeSrcDir:          "/opt/src/open-xiaoai-bridge",
		ChrootDir:               "/opt/open-xiaoai-bridge",
		PicoclawBin:             "/opt/picoclaw/picoclaw",
		PicoclawStagedBin:       "/opt/picoclaw/picoclaw.evolve.new",
		PicoclawRollbackBin:     "/opt/picoclaw/rollback/last-good-picoclaw",
		OxbridgeAppCoreDir:      "/opt/open-xiaoai-bridge/app/core",
		OxbridgeRollbackCoreDir: "/opt/picoclaw/rollback/last-good-oxbridge-core",
		PicoclawHealthURL:       "http://127.0.0.1:18790/health",
		OxbridgeHealthURL:       "http://127.0.0.1:9092/api/status",
		LogFile:                 "/opt/picoclaw/evolve.log",
		AgentLogFile:            "/opt/picoclaw/agent.log",
		OxbridgeLogFile:         "/tmp/oxbridge.log",
		WakeEventsFile:          "/opt/picoclaw/state/workspace/sessions/wake_events.jsonl",
		BackupScript:            "/data/alice-backup/backup.sh",
		GitBin:                  "/opt/bin/git",
		SwapDelay:               3 * time.Second,
		HealthTimeout:           15 * time.Second,
		StabilityHold:           5 * time.Second,
	}
}

func (e *Evolver) execCmd(ctx context.Context, name string, args ...string) (string, error) {
	if e.runCmdFn != nil {
		return e.runCmdFn(ctx, name, args...)
	}
	cmd := exec.CommandContext(ctx, name, args...)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	err := cmd.Run()
	return strings.TrimRight(out.String(), "\r\n"), err
}

func (e *Evolver) checkHealthOnce(url string) error {
	if e.healthCheckFn != nil {
		return e.healthCheckFn(url)
	}
	client := &http.Client{Timeout: 2 * time.Second}
	resp, err := client.Get(url)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("HTTP %d from %s", resp.StatusCode, url)
	}
	return nil
}

func (e *Evolver) waitHealthy(url string) error {
	deadline := time.Now().Add(e.HealthTimeout)
	var lastErr error
	for time.Now().Before(deadline) {
		if err := e.checkHealthOnce(url); err == nil {
			// Verify process stays alive across stability window (catches crash-loops).
			time.Sleep(e.StabilityHold)
			if err2 := e.checkHealthOnce(url); err2 == nil {
				return nil
			} else {
				lastErr = fmt.Errorf("failed stability re-check: %w", err2)
			}
		} else {
			lastErr = err
		}
		time.Sleep(1 * time.Second)
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("timed out waiting for %s", url)
	}
	return lastErr
}

func (e *Evolver) repoStatus(ctx context.Context, dir, rollbackPath string) RepoStatus {
	st := RepoStatus{Dir: dir}
	if _, err := os.Stat(rollbackPath); err == nil {
		st.HasRollback = true
	}
	if branch, err := e.execCmd(ctx, e.GitBin, "-c", "safe.directory=*", "-C", dir, "rev-parse", "--abbrev-ref", "HEAD"); err == nil {
		st.Branch = strings.TrimSpace(branch)
	}
	if head, err := e.execCmd(ctx, e.GitBin, "-c", "safe.directory=*", "-C", dir, "log", "-n", "1", "--oneline"); err == nil {
		st.Head = strings.TrimSpace(head)
	}
	if files, err := e.gitChangedFiles(ctx, dir); err == nil {
		st.ChangedFiles = files
	}
	return st
}

func (e *Evolver) Status(ctx context.Context) StatusResponse {
	e.mu.Lock()
	var lastCopy *DeployRecord
	if e.lastDeploy != nil {
		cp := *e.lastDeploy
		lastCopy = &cp
	}
	e.mu.Unlock()

	goVer, _ := e.execCmd(ctx, "/usr/sbin/chroot", e.ChrootDir, "/usr/local/go/bin/go", "version")
	swapRaw, _ := os.ReadFile("/proc/swaps")
	swapActive := strings.Contains(string(swapRaw), "/opt/swapfile") || len(strings.Split(strings.TrimSpace(string(swapRaw)), "\n")) > 1

	return StatusResponse{
		Deploying:  e.deploying.Load(),
		GoVersion:  goVer,
		SwapActive: swapActive,
		Picoclaw:   e.repoStatus(ctx, e.PicoclawSrcDir, e.PicoclawRollbackBin),
		Oxbridge:   e.repoStatus(ctx, e.OxbridgeSrcDir, e.OxbridgeRollbackCoreDir),
		LastDeploy: lastCopy,
		RecentLogs: tailLines(e.LogFile, 15),
	}
}

func (e *Evolver) gitChangedFiles(ctx context.Context, repoDir string) ([]string, error) {
	out, err := e.execCmd(ctx, e.GitBin, "-c", "safe.directory=*", "-C", repoDir, "status", "--porcelain", "-uall")
	if err != nil {
		return nil, fmt.Errorf("git status failed: %w (%s)", err, out)
	}
	var files []string
	for _, line := range strings.Split(out, "\n") {
		if len(line) < 4 {
			continue
		}
		pathPart := strings.TrimSpace(line[3:])
		if idx := strings.Index(pathPart, " -> "); idx >= 0 {
			pathPart = strings.TrimSpace(pathPart[idx+4:])
		}
		if pathPart != "" {
			files = append(files, pathPart)
		}
	}
	return files, nil
}

func (e *Evolver) collectDiffAndUntracked(ctx context.Context, repoDir string, files []string) (string, error) {
	var sb strings.Builder
	diffOut, err := e.execCmd(ctx, e.GitBin, "-c", "safe.directory=*", "-C", repoDir, "diff", "HEAD")
	if err == nil {
		sb.WriteString(diffOut)
		sb.WriteByte('\n')
	}
	untrackedOut, _ := e.execCmd(ctx, e.GitBin, "-c", "safe.directory=*", "-C", repoDir, "ls-files", "--others", "--exclude-standard")
	for _, rel := range strings.Split(untrackedOut, "\n") {
		rel = strings.TrimSpace(rel)
		if rel == "" {
			continue
		}
		data, readErr := os.ReadFile(filepath.Join(repoDir, rel))
		if readErr == nil {
			sb.WriteString("+ " + rel + "\n")
			sb.Write(data)
			sb.WriteByte('\n')
		}
	}
	return sb.String(), nil
}

func (e *Evolver) ensureChrootBuildMounts(ctx context.Context) error {
	script := fmt.Sprintf(`
set -e
mkdir -p %[1]s/src %[1]s/go-cache %[1]s/go-pkg %[1]s/go-tmp /opt/go-cache /opt/go-pkg /tmp/alice-go-tmp
rm -rf /tmp/alice-go-tmp/go-build* 2>/dev/null || true
grep -q " %[1]s/src " /proc/mounts || mount --bind /opt/src %[1]s/src
grep -q " %[1]s/go-cache " /proc/mounts || mount --bind /opt/go-cache %[1]s/go-cache
grep -q " %[1]s/go-pkg " /proc/mounts || mount --bind /opt/go-pkg %[1]s/go-pkg
grep -q " %[1]s/go-tmp " /proc/mounts || mount --bind /tmp/alice-go-tmp %[1]s/go-tmp
cp -f /etc/resolv.conf %[1]s/etc/resolv.conf
`, e.ChrootDir)
	out, err := e.execCmd(ctx, "/bin/sh", "-c", script)
	if err != nil {
		return fmt.Errorf("ensure chroot build mounts failed: %w (%s)", err, out)
	}
	return nil
}

// Deploy synchronously runs Gate 1 (security/secret check) and Gate 2 (tests + build).
// When both pass, it schedules Gate 3 (backup, atomic swap, 15s healthcheck, auto-rollback)
// after SwapDelay so the calling agent can deliver its reply cleanly before restart.
func (e *Evolver) Deploy(ctx context.Context, req DeployRequest) (DeployRecord, int) {
	started := time.Now()
	target := strings.ToLower(strings.TrimSpace(req.Target))
	if target != "picoclaw" && target != "oxbridge" {
		return DeployRecord{
			Time:   time.Now().Format(time.RFC3339),
			Target: target,
			Status: "failed",
			Detail: "target must be 'picoclaw' or 'oxbridge'",
		}, http.StatusBadRequest
	}
	msg := strings.TrimSpace(req.Message)
	if msg == "" {
		msg = "self-evolution update"
	}

	if !e.deploying.CompareAndSwap(false, true) {
		return DeployRecord{
			Time:   time.Now().Format(time.RFC3339),
			Target: target,
			Status: "failed",
			Detail: "another deploy is already in progress",
		}, http.StatusConflict
	}

	scheduledAsync := false
	defer func() {
		if !scheduledAsync {
			e.deploying.Store(false)
		}
	}()

	repoDir := e.PicoclawSrcDir
	wantBranch := "alice-settings"
	if target == "oxbridge" {
		repoDir = e.OxbridgeSrcDir
		wantBranch = "alice"
	}

	// Gate 1: Branch, changed files, security boundary, secret scan.
	branch, err := e.execCmd(ctx, e.GitBin, "-c", "safe.directory=*", "-C", repoDir, "rev-parse", "--abbrev-ref", "HEAD")
	if err != nil {
		return e.failRecord(target, msg, nil, started, fmt.Sprintf("gate1 git branch check failed: %v", err)), http.StatusInternalServerError
	}
	if strings.TrimSpace(branch) != wantBranch {
		return e.failRecord(target, msg, nil, started, fmt.Sprintf("gate1 branch mismatch: on %q, expected %q", strings.TrimSpace(branch), wantBranch)), http.StatusBadRequest
	}

	files, err := e.gitChangedFiles(ctx, repoDir)
	if err != nil {
		return e.failRecord(target, msg, nil, started, fmt.Sprintf("gate1 git status failed: %v", err)), http.StatusInternalServerError
	}
	if err := CheckChangedFiles(target, files); err != nil {
		return e.failRecord(target, msg, files, started, "gate1 "+err.Error()), http.StatusForbidden
	}

	diffText, err := e.collectDiffAndUntracked(ctx, repoDir, files)
	if err != nil {
		return e.failRecord(target, msg, files, started, fmt.Sprintf("gate1 diff scan failed: %v", err)), http.StatusInternalServerError
	}
	if err := ScanDiffForSecrets(diffText); err != nil {
		return e.failRecord(target, msg, files, started, "gate1 "+err.Error()), http.StatusForbidden
	}

	// Gate 2: Test & build (synchronous so compiler/test errors return directly to caller).
	var gate2Detail string
	if target == "picoclaw" {
		gate2Detail, err = e.buildAndTestPicoclaw(ctx, files)
	} else {
		gate2Detail, err = e.testOxbridge(ctx, files)
	}
	if err != nil {
		return e.failRecord(target, msg, files, started, fmt.Sprintf("gate2 failed: %v\n%s", err, truncateTail(gate2Detail, 3000))), http.StatusUnprocessableEntity
	}

	rec := DeployRecord{
		Time:         time.Now().Format(time.RFC3339),
		Target:       target,
		Status:       "scheduled_swap",
		Message:      msg,
		ChangedFiles: files,
		DurationMs:   time.Since(started).Milliseconds(),
		Detail:       fmt.Sprintf("Gate 1 & Gate 2 passed (%dms). Atomic swap + %ds healthcheck scheduled in %ds.", time.Since(started).Milliseconds(), int(e.HealthTimeout.Seconds()), int(e.SwapDelay.Seconds())),
	}
	e.recordLog(rec)

	scheduledAsync = true
	go e.runSwapAndVerify(target, msg, files, started)

	return rec, http.StatusAccepted
}

func (e *Evolver) buildAndTestPicoclaw(ctx context.Context, files []string) (string, error) {
	if err := e.ensureChrootBuildMounts(ctx); err != nil {
		return "", err
	}

	var logs strings.Builder
	pkgs := ChangedGoPackages(files)
	if len(pkgs) > 0 {
		testCmd := fmt.Sprintf(
			"cd /src/picoclaw && export PATH=/usr/local/go/bin:/usr/bin:/bin CGO_ENABLED=0 GOMAXPROCS=2 GOMEMLIMIT=900MiB GOGC=100 GOCACHE=/go-cache GOPATH=/go-pkg GOTMPDIR=/go-tmp GOPROXY=off && go test -tags goolm,stdjson -p 1 %s",
			strings.Join(pkgs, " "),
		)
		out, err := e.execCmd(ctx, "/usr/sbin/chroot", e.ChrootDir, "/bin/bash", "-c", testCmd)
		logs.WriteString("=== go test ===\n" + out + "\n")
		if err != nil {
			return logs.String(), fmt.Errorf("go test failed: %w", err)
		}
	}

	verTag := fmt.Sprintf("0.3.2+alice.evolve.%s", time.Now().Format("01021504"))
	buildCmd := fmt.Sprintf(
		`cd /src/picoclaw && export PATH=/usr/local/go/bin:/usr/bin:/bin CGO_ENABLED=0 GOMAXPROCS=2 GOMEMLIMIT=900MiB GOGC=100 GOCACHE=/go-cache GOPATH=/go-pkg GOTMPDIR=/go-tmp GOPROXY=off && go build -tags goolm,stdjson -p 1 -ldflags "-X github.com/sipeed/picoclaw/pkg/config.Version=%s -s -w" -o /go-tmp/picoclaw.evolve.new ./cmd/picoclaw`,
		verTag,
	)
	out, err := e.execCmd(ctx, "/usr/sbin/chroot", e.ChrootDir, "/bin/bash", "-c", buildCmd)
	logs.WriteString("=== go build ===\n" + out + "\n")
	if err != nil {
		return logs.String(), fmt.Errorf("go build failed: %w", err)
	}

	chrootOutBin := filepath.Join("/tmp/alice-go-tmp", "picoclaw.evolve.new")
	if err := copyFile(chrootOutBin, e.PicoclawStagedBin, 0o755); err != nil {
		return logs.String(), fmt.Errorf("stage binary failed: %w", err)
	}
	_ = os.Remove(chrootOutBin)

	verOut, err := e.execCmd(ctx, e.PicoclawStagedBin, "version")
	logs.WriteString("=== binary sanity ===\n" + verOut + "\n")
	if err != nil {
		_ = os.Remove(e.PicoclawStagedBin)
		return logs.String(), fmt.Errorf("staged binary failed version sanity check: %w", err)
	}
	return logs.String(), nil
}

func (e *Evolver) testOxbridge(ctx context.Context, files []string) (string, error) {
	if err := e.ensureChrootBuildMounts(ctx); err != nil {
		return "", err
	}

	var pyFiles []string
	testModules := map[string]bool{
		"tests/test_runtime_settings_and_streaming.py": true,
		"tests/test_openai.py":                         true,
		"tests/test_wakeup_keywords.py":                true,
	}
	for _, raw := range files {
		rel := normalizeRelPath(raw)
		if strings.HasSuffix(rel, ".py") {
			pyFiles = append(pyFiles, rel)
			if strings.HasPrefix(rel, "tests/test_") {
				testModules[rel] = true
			}
		}
	}

	var logs strings.Builder
	if len(pyFiles) > 0 {
		compileCmd := fmt.Sprintf(
			"cd /src/open-xiaoai-bridge && /app/.venv/bin/python -m py_compile %s",
			strings.Join(pyFiles, " "),
		)
		out, err := e.execCmd(ctx, "/usr/sbin/chroot", e.ChrootDir, "/bin/bash", "-c", compileCmd)
		logs.WriteString("=== py_compile ===\n" + out + "\n")
		if err != nil {
			return logs.String(), fmt.Errorf("py_compile failed: %w", err)
		}
	}

	var tests []string
	for t := range testModules {
		if _, err := os.Stat(filepath.Join(e.OxbridgeSrcDir, t)); err == nil {
			tests = append(tests, t)
		}
	}
	if len(tests) > 0 {
		testCmd := fmt.Sprintf(
			"cd /src/open-xiaoai-bridge && PYTHONPATH=/src/open-xiaoai-bridge /app/.venv/bin/python -m unittest -v %s",
			strings.Join(tests, " "),
		)
		out, err := e.execCmd(ctx, "/usr/sbin/chroot", e.ChrootDir, "/bin/bash", "-c", testCmd)
		logs.WriteString("=== unittest ===\n" + out + "\n")
		if err != nil {
			return logs.String(), fmt.Errorf("unittest failed: %w", err)
		}
	}

	return logs.String(), nil
}

func (e *Evolver) runSwapAndVerify(target, msg string, files []string, started time.Time) {
	defer e.deploying.Store(false)

	time.Sleep(e.SwapDelay)
	ctx := context.Background()

	if target == "picoclaw" {
		e.swapPicoclaw(ctx, msg, files, started)
	} else {
		e.swapOxbridge(ctx, msg, files, started)
	}
}

func (e *Evolver) swapPicoclaw(ctx context.Context, msg string, files []string, started time.Time) {
	_ = os.MkdirAll(filepath.Dir(e.PicoclawRollbackBin), 0o755)
	if err := copyFile(e.PicoclawBin, e.PicoclawRollbackBin, 0o755); err != nil {
		e.recordAndNotify(DeployRecord{
			Time: time.Now().Format(time.RFC3339), Target: "picoclaw", Status: "failed",
			Message: msg, ChangedFiles: files, DurationMs: time.Since(started).Milliseconds(),
			Detail: fmt.Sprintf("snapshot backup failed: %v", err),
		})
		return
	}

	_, _ = e.execCmd(ctx, "/opt/bin/picoclaw-service", "stop")
	time.Sleep(1 * time.Second)

	if err := os.Rename(e.PicoclawStagedBin, e.PicoclawBin); err != nil {
		_, _ = e.execCmd(ctx, "/opt/bin/picoclaw-service", "start")
		e.recordAndNotify(DeployRecord{
			Time: time.Now().Format(time.RFC3339), Target: "picoclaw", Status: "failed",
			Message: msg, ChangedFiles: files, DurationMs: time.Since(started).Milliseconds(),
			Detail: fmt.Sprintf("atomic binary swap failed: %v", err),
		})
		return
	}
	_, _ = e.execCmd(ctx, "/bin/chown", "nobody:nogroup", e.PicoclawBin)
	_ = os.Chmod(e.PicoclawBin, 0o755)
	_, _ = e.execCmd(ctx, "/opt/bin/picoclaw-service", "start")

	if err := e.waitHealthy(e.PicoclawHealthURL); err != nil {
		// Automatic rollback!
		_, _ = e.execCmd(ctx, "/opt/bin/picoclaw-service", "stop")
		time.Sleep(1 * time.Second)
		_ = copyFile(e.PicoclawRollbackBin, e.PicoclawBin, 0o755)
		_, _ = e.execCmd(ctx, "/bin/chown", "nobody:nogroup", e.PicoclawBin)
		_, _ = e.execCmd(ctx, "/opt/bin/picoclaw-service", "start")
		diag := strings.Join(tailLines(e.AgentLogFile, 25), "\n")
		e.recordAndNotify(DeployRecord{
			Time: time.Now().Format(time.RFC3339), Target: "picoclaw", Status: "rolled_back",
			Message: msg, ChangedFiles: files, DurationMs: time.Since(started).Milliseconds(),
			Detail: fmt.Sprintf("healthcheck failed (%v); auto-rolled back to previous binary.\nRecent agent.log:\n%s", err, diag),
		})
		return
	}

	sha := e.commitSrcRepo(ctx, e.PicoclawSrcDir, "picoclaw", msg)
	e.recordAndNotify(DeployRecord{
		Time: time.Now().Format(time.RFC3339), Target: "picoclaw", Status: "success",
		Message: msg, ChangedFiles: files, CommitSHA: sha, DurationMs: time.Since(started).Milliseconds(),
		Detail: "picoclaw self-evolution deployed and passed 15s healthcheck + stability hold",
	})
	go e.triggerBackup()
}

func (e *Evolver) swapOxbridge(ctx context.Context, msg string, files []string, started time.Time) {
	_ = os.RemoveAll(e.OxbridgeRollbackCoreDir)
	if err := copyDir(e.OxbridgeAppCoreDir, e.OxbridgeRollbackCoreDir); err != nil {
		e.recordAndNotify(DeployRecord{
			Time: time.Now().Format(time.RFC3339), Target: "oxbridge", Status: "failed",
			Message: msg, ChangedFiles: files, DurationMs: time.Since(started).Milliseconds(),
			Detail: fmt.Sprintf("oxbridge core backup failed: %v", err),
		})
		return
	}

	// Copy ONLY changed files under core/ into live app/core/.
	for _, raw := range files {
		rel := normalizeRelPath(raw)
		if !strings.HasPrefix(rel, "core/") {
			continue
		}
		src := filepath.Join(e.OxbridgeSrcDir, rel)
		dst := filepath.Join(filepath.Dir(e.OxbridgeAppCoreDir), rel)
		if _, err := os.Stat(src); os.IsNotExist(err) {
			_ = os.Remove(dst)
			continue
		}
		if err := copyFile(src, dst, 0o644); err != nil {
			e.rollbackOxbridgeFiles(ctx)
			e.recordAndNotify(DeployRecord{
				Time: time.Now().Format(time.RFC3339), Target: "oxbridge", Status: "rolled_back",
				Message: msg, ChangedFiles: files, DurationMs: time.Since(started).Milliseconds(),
				Detail: fmt.Sprintf("copy %s failed (%v); restored backup", rel, err),
			})
			return
		}
	}

	_, _ = e.execCmd(ctx, "/opt/bin/oxbridge-service", "restart")
	if err := e.waitHealthy(e.OxbridgeHealthURL); err != nil {
		e.rollbackOxbridgeFiles(ctx)
		_, _ = e.execCmd(ctx, "/opt/bin/oxbridge-service", "restart")
		diag := strings.Join(tailLines(e.OxbridgeLogFile, 25), "\n")
		e.recordAndNotify(DeployRecord{
			Time: time.Now().Format(time.RFC3339), Target: "oxbridge", Status: "rolled_back",
			Message: msg, ChangedFiles: files, DurationMs: time.Since(started).Milliseconds(),
			Detail: fmt.Sprintf("healthcheck failed (%v); auto-rolled back oxbridge core.\nRecent oxbridge.log:\n%s", err, diag),
		})
		return
	}

	sha := e.commitSrcRepo(ctx, e.OxbridgeSrcDir, "oxbridge", msg)
	e.recordAndNotify(DeployRecord{
		Time: time.Now().Format(time.RFC3339), Target: "oxbridge", Status: "success",
		Message: msg, ChangedFiles: files, CommitSHA: sha, DurationMs: time.Since(started).Milliseconds(),
		Detail: "oxbridge self-evolution deployed and passed 15s healthcheck + stability hold",
	})
	go e.triggerBackup()
}

func (e *Evolver) rollbackOxbridgeFiles(ctx context.Context) {
	if _, err := os.Stat(e.OxbridgeRollbackCoreDir); err != nil {
		return
	}
	_ = os.RemoveAll(e.OxbridgeAppCoreDir)
	_ = copyDir(e.OxbridgeRollbackCoreDir, e.OxbridgeAppCoreDir)
}

func (e *Evolver) Rollback(ctx context.Context, target string) (DeployRecord, int) {
	started := time.Now()
	target = strings.ToLower(strings.TrimSpace(target))
	if target != "picoclaw" && target != "oxbridge" {
		return DeployRecord{Time: time.Now().Format(time.RFC3339), Target: target, Status: "failed", Detail: "target must be picoclaw or oxbridge"}, http.StatusBadRequest
	}
	if !e.deploying.CompareAndSwap(false, true) {
		return DeployRecord{Time: time.Now().Format(time.RFC3339), Target: target, Status: "failed", Detail: "deploy/rollback already in progress"}, http.StatusConflict
	}

	if target == "picoclaw" {
		if _, err := os.Stat(e.PicoclawRollbackBin); err != nil {
			e.deploying.Store(false)
			return DeployRecord{Time: time.Now().Format(time.RFC3339), Target: target, Status: "failed", Detail: "no last-good-picoclaw backup available"}, http.StatusNotFound
		}
		go func() {
			defer e.deploying.Store(false)
			time.Sleep(e.SwapDelay)
			_, _ = e.execCmd(context.Background(), "/opt/bin/picoclaw-service", "stop")
			time.Sleep(1 * time.Second)
			_ = copyFile(e.PicoclawRollbackBin, e.PicoclawBin, 0o755)
			_, _ = e.execCmd(context.Background(), "/bin/chown", "nobody:nogroup", e.PicoclawBin)
			_, _ = e.execCmd(context.Background(), "/opt/bin/picoclaw-service", "start")
			e.recordAndNotify(DeployRecord{
				Time: time.Now().Format(time.RFC3339), Target: "picoclaw", Status: "manual_rollback",
				DurationMs: time.Since(started).Milliseconds(), Detail: "restored last-good-picoclaw and restarted picoclaw-service",
			})
		}()
		return DeployRecord{Time: time.Now().Format(time.RFC3339), Target: target, Status: "scheduled_swap", Detail: "picoclaw rollback scheduled in 3s"}, http.StatusAccepted
	}

	if _, err := os.Stat(e.OxbridgeRollbackCoreDir); err != nil {
		e.deploying.Store(false)
		return DeployRecord{Time: time.Now().Format(time.RFC3339), Target: target, Status: "failed", Detail: "no last-good-oxbridge-core backup available"}, http.StatusNotFound
	}
	go func() {
		defer e.deploying.Store(false)
		time.Sleep(e.SwapDelay)
		e.rollbackOxbridgeFiles(context.Background())
		_, _ = e.execCmd(context.Background(), "/opt/bin/oxbridge-service", "restart")
		e.recordAndNotify(DeployRecord{
			Time: time.Now().Format(time.RFC3339), Target: "oxbridge", Status: "manual_rollback",
			DurationMs: time.Since(started).Milliseconds(), Detail: "restored last-good-oxbridge-core and restarted oxbridge-service",
		})
	}()
	return DeployRecord{Time: time.Now().Format(time.RFC3339), Target: target, Status: "scheduled_swap", Detail: "oxbridge rollback scheduled in 3s"}, http.StatusAccepted
}

func (e *Evolver) commitSrcRepo(ctx context.Context, repoDir, target, msg string) string {
	_, _ = e.execCmd(ctx, e.GitBin, "-c", "safe.directory=*", "-C", repoDir, "add", "-A")
	commitMsg := fmt.Sprintf("evolve(%s): %s", target, msg)
	_, _ = e.execCmd(ctx, e.GitBin, "-c", "safe.directory=*", "-c", "user.name=edte", "-c", "user.email=zzzzip6@gmail.com", "-C", repoDir, "commit", "-m", commitMsg)
	_, _ = e.execCmd(ctx, "/bin/chown", "-R", "nobody:nogroup", repoDir)
	sha, _ := e.execCmd(ctx, e.GitBin, "-c", "safe.directory=*", "-C", repoDir, "rev-parse", "--short", "HEAD")
	return strings.TrimSpace(sha)
}

func (e *Evolver) triggerBackup() {
	if _, err := os.Stat(e.BackupScript); err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	_, _ = e.execCmd(ctx, e.BackupScript)
}

func (e *Evolver) failRecord(target, msg string, files []string, started time.Time, detail string) DeployRecord {
	rec := DeployRecord{
		Time:         time.Now().Format(time.RFC3339),
		Target:       target,
		Status:       "failed",
		Message:      msg,
		ChangedFiles: files,
		DurationMs:   time.Since(started).Milliseconds(),
		Detail:       detail,
	}
	e.recordLog(rec)
	return rec
}

func (e *Evolver) recordLog(rec DeployRecord) {
	e.mu.Lock()
	cp := rec
	e.lastDeploy = &cp
	e.mu.Unlock()

	if e.LogFile == "" {
		return
	}
	_ = os.MkdirAll(filepath.Dir(e.LogFile), 0o755)
	line, err := json.Marshal(rec)
	if err != nil {
		return
	}
	f, err := os.OpenFile(e.LogFile, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = f.Write(append(line, '\n'))
}

func (e *Evolver) recordAndNotify(rec DeployRecord) {
	e.recordLog(rec)
	if e.WakeEventsFile == "" {
		return
	}
	_ = os.MkdirAll(filepath.Dir(e.WakeEventsFile), 0o755)
	entry := map[string]any{
		"role":       "assistant",
		"content":    fmt.Sprintf("[自进化 %s %s] %s (%s)", rec.Target, rec.Status, rec.Message, truncateTail(rec.Detail, 300)),
		"created_at": time.Now().Format(time.RFC3339),
		"source":     "self_evolve",
		"job":        rec.Target,
	}
	data, err := json.Marshal(entry)
	if err != nil {
		return
	}
	f, err := os.OpenFile(e.WakeEventsFile, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = f.Write(append(data, '\n'))
}

func copyFile(src, dst string, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	tmp := dst + ".tmp"
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, dst)
}

func copyDir(src, dst string) error {
	return filepath.Walk(src, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		if info.Name() == "__pycache__" {
			if info.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		target := filepath.Join(dst, rel)
		if info.IsDir() {
			return os.MkdirAll(target, info.Mode())
		}
		return copyFile(p, target, info.Mode())
	})
}

func tailLines(path string, n int) []string {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	lines := strings.Split(strings.TrimRight(string(data), "\n"), "\n")
	if len(lines) <= n {
		return lines
	}
	return lines[len(lines)-n:]
}

func truncateTail(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	return "...(truncated)...\n" + s[len(s)-maxBytes:]
}
