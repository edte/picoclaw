package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/sipeed/picoclaw/pkg/config"
)

func TestShellJobsInspectLiveOutputAndStop(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses POSIX shell commands")
	}
	t.Setenv(config.EnvHome, t.TempDir())
	ws := t.TempDir()
	sh := newTestCodeModeShell(t, ws)
	ctx := WithToolSessionContext(context.Background(), "agent", "start-session", nil)
	wake := make(chan *ToolResult, 1)
	start := sh.ExecuteAsync(ctx, map[string]any{
		"command":    "echo building; echo diagnostic >&2; sleep 20",
		"background": true,
	}, func(_ context.Context, result *ToolResult) { wake <- result })
	if start.IsError || !start.Async {
		t.Fatalf("start = %#v", start)
	}
	id, _, _ := strings.Cut(start.ForLLM, " ")

	// The new registry instance models a config reload. An operator in another
	// session of the same agent can still manage the job.
	reg := NewToolRegistry()
	reg.Register(NewShellJobsTool(newTestCodeModeShell(t, ws)))
	viewCtx, cancel := context.WithTimeout(WithToolSessionContext(context.Background(), "agent", "view-session", nil), 5*time.Second)
	defer cancel()
	defer reg.ExecuteWithContext(viewCtx, ShellJobsToolName,
		map[string]any{"action": "stop", "job_id": id}, "pico", "web", nil)
	call := func(action string, result any) {
		t.Helper()
		res := reg.ExecuteWithContext(viewCtx, ShellJobsToolName,
			map[string]any{"action": action, "job_id": id}, "pico", "web", nil)
		if res.IsError {
			t.Fatalf("%s: %s", action, res.ForLLM)
		}
		if err := json.Unmarshal([]byte(res.ForLLM), result); err != nil {
			t.Fatalf("%s response is not JSON: %v", action, err)
		}
	}

	var jobs []shellJobInfo
	call("list", &jobs)
	if len(jobs) != 1 || jobs[0].ID != id || jobs[0].Status != "running" || !strings.Contains(start.ForLLM, jobs[0].LogPath) {
		t.Fatalf("unexpected live job list: %#v", jobs)
	}
	var tail struct {
		shellJobInfo
		Output string `json:"output"`
	}
	for {
		call("tail", &tail)
		if strings.Contains(tail.Output, "building\n") && strings.Contains(tail.Output, "diagnostic\n") {
			break
		}
		select {
		case <-viewCtx.Done():
			t.Fatalf("did not see live stdout/stderr: %#v", tail)
		case <-time.After(20 * time.Millisecond):
		}
	}
	if tail.Status != "running" || tail.LogBytes == 0 {
		t.Fatalf("expected a running job with output: %#v", tail)
	}
	log, err := os.ReadFile(tail.LogPath)
	if err != nil || string(log) != tail.Output {
		t.Fatalf("live log path did not contain both streams: %q, err=%v", log, err)
	}
	otherCtx := WithToolSessionContext(context.Background(), "other-agent", "other-session", nil)
	if res := reg.ExecuteWithContext(otherCtx, ShellJobsToolName,
		map[string]any{"action": "stop", "job_id": id}, "pico", "other", nil); !res.IsError {
		t.Fatalf("other agent could stop job %s: %#v", id, res)
	}

	for _, action := range []string{"stop", "status", "stop"} {
		var info shellJobInfo
		call(action, &info)
		if info.Status != "stopped" || info.FinishedAt.IsZero() {
			t.Fatalf("%s after stop: %#v", action, info)
		}
	}
	call("tail", &tail)
	if tail.Output != string(log) {
		t.Fatalf("stopped job's output changed or disappeared: %q", tail.Output)
	}
	select {
	case msg := <-wake:
		t.Fatalf("manual stop triggered a redundant completion wake: %s", msg.ForLLM)
	case <-time.After(50 * time.Millisecond):
	}
}

func TestShellJobLogCompactsAndContinuesWriting(t *testing.T) {
	path := filepath.Join(t.TempDir(), "job.log")
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	log := &shellJobLog{file: file}
	first := bytes.Repeat([]byte("x"), shellJobLogLimit-len("previous\n"))
	for _, chunk := range [][]byte{first, []byte("previous\n"), []byte("latest\n")} {
		if n, err := log.Write(chunk); err != nil || n != len(chunk) {
			t.Fatalf("write = %d, %v", n, err)
		}
	}
	if !log.rotated || log.size > shellJobLogLimit {
		t.Fatalf("log exceeded its limit: %d bytes, rotated = %v", log.size, log.rotated)
	}
	out, err := log.tail(64)
	if err != nil || !strings.HasSuffix(out, "previous\nlatest\n") {
		t.Fatalf("unexpected log tail %q, err = %v", out, err)
	}
}

func TestShellJobStartFailsWhenLogCannotBeCreated(t *testing.T) {
	home := t.TempDir()
	t.Setenv(config.EnvHome, home)
	if err := os.WriteFile(filepath.Join(home, "logs"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	shell := newTestCodeModeShell(t, t.TempDir())
	result := shell.ExecuteAsync(context.Background(), map[string]any{
		"command": "echo started", "background": true,
	}, func(context.Context, *ToolResult) { t.Error("a job without a log was started") })
	if !result.IsError || result.Async || !strings.Contains(result.ForLLM, "create job log directory") {
		t.Fatalf("unexpected result when log directory is unavailable: %#v", result)
	}
}
