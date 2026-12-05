//go:build linux || darwin

package tools

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/sipeed/picoclaw/pkg/bus"
)

func TestDurableShellJobLivesThroughBridgeRestart(t *testing.T) {
	root := t.TempDir()
	work := t.TempDir()
	const id = "shell-job-ABCDE"
	dir := filepath.Join(root, id)
	require.NoError(t, os.Mkdir(dir, 0o700))
	origin := bus.InboundContext{Channel: "pico", ChatID: "pico:verify", SenderID: "test"}
	job := durableJob{shellJobInfo: shellJobInfo{
		ID: id, Status: "running", Command: "printf", Workdir: work, LogPath: filepath.Join(dir, "output.log"),
		StartedAt: time.Now(), TimeoutMS: 10000,
	}, Script: "printf 'began\\n'; while [ ! -f ready ]; do sleep 0.03; done; printf 'finished\\n'",
		Agent: "main", Workspace: work, Origin: origin, SessionKey: "session", Token: "test-token"}
	require.NoError(t, job.save(dir))
	reg := NewToolRegistry()
	reg.Register(&stubCodeTool{name: "scope", params: map[string]any{"type": "object"},
		exec: func(ctx context.Context, _ map[string]any) *ToolResult {
			return NewToolResult(ToolSessionKey(ctx) + " " + ToolChatID(ctx))
		}})
	resolve := func(agent, workspace string) *ToolRegistry {
		if agent == "main" && workspace == work {
			return reg
		}
		return nil
	}
	first := &DurableShellJobs{root: root, registry: resolve, notify: func(context.Context, bus.InboundContext, string, string) error {
		return errors.New("gateway unavailable")
	}}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	require.NoError(t, first.Serve(ctx))
	workerDone := make(chan error, 1)
	go func() { workerDone <- RunShellJobWorker(dir) }()
	require.Eventually(t, func() bool {
		data, _ := os.ReadFile(job.LogPath)
		return bytes.Contains(data, []byte("began"))
	}, 3*time.Second, 25*time.Millisecond)
	cancel()
	require.Eventually(t, func() bool { return !first.active.Load() }, time.Second, 20*time.Millisecond)

	notice := make(chan string, 1)
	second := &DurableShellJobs{root: root, registry: resolve, notify: func(_ context.Context, inbound bus.InboundContext, key, text string) error {
		if inbound.ChatID != origin.ChatID || key != job.SessionKey {
			return errors.New("wrong wake route")
		}
		select {
		case notice <- text:
		default:
		}
		return nil
	}}
	require.NoError(t, second.Serve(t.Context()))
	t.Setenv(ToolBridgeURLEnv, "file:"+filepath.Join(root, "bridge"))
	t.Setenv(ToolBridgeTokenEnv, id+"."+job.Token)
	var output bytes.Buffer
	code := RunToolCLI([]string{"scope", "{}"}, nil, &output, io.Discard)
	require.Zero(t, code)
	require.Contains(t, output.String(), "session pico:verify")
	require.Nil(t, second.inspect(t.Context(), shellJobScope{"someone-else", work}, "status", id))
	require.NoError(t, os.WriteFile(filepath.Join(work, "ready"), nil, 0o600))
	require.NoError(t, <-workerDone)
	select {
	case text := <-notice:
		require.Contains(t, text, "finished")
	case <-time.After(3 * time.Second):
		t.Fatal("job completion was not recovered")
	}
	status, err := second.load(id)
	require.NoError(t, err)
	require.Equal(t, "succeeded", status.Status)
	require.Eventually(t, func() bool {
		_, err := os.Stat(filepath.Join(dir, "notified"))
		return err == nil
	}, time.Second, 20*time.Millisecond)
}

func TestResidentUnitDefinitionsValidateBeforeApply(t *testing.T) {
	dir := t.TempDir()
	shell := newTestCodeModeShell(t, dir)
	tool := NewUnitsTool(shell)
	unitDir := filepath.Join(dir, ".alice", "units")
	require.NoError(t, os.MkdirAll(unitDir, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(unitDir, "tick.json"), []byte(`{"type":"timer","command":"printf tick","interval_seconds":5}`), 0o600))
	units, err := tool.readDefinitions()
	require.NoError(t, err)
	require.Len(t, units, 1)
	require.Equal(t, "tick", units[0].Name)
	require.NoError(t, os.WriteFile(filepath.Join(unitDir, "broken.json"), []byte(`{"type":"timer","command":"echo x","interval_seconds":0}`), 0o600))
	_, err = tool.readDefinitions()
	require.ErrorContains(t, err, "interval_seconds")
}
