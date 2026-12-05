package tools

import (
	"context"
	"os/exec"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/sipeed/picoclaw/pkg/media"
	"github.com/sipeed/picoclaw/pkg/memory"
)

func TestRunCodeNodeWorkspaceEventsAndParallelCalls(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("Node.js is not installed")
	}
	dir := t.TempDir()
	store, err := memory.NewJSONLStore(filepath.Join(dir, "sessions"))
	require.NoError(t, err)
	ctx := WithToolSessionContext(WithToolContext(context.Background(), "pico", "web"), "main", "chat", nil)
	require.NoError(t, store.AddMessage(ctx, "chat", "user", "first"))
	reg := NewToolRegistry()
	reg.Register(NewChatEventsTool(dir))
	show := NewShowTool(reg)
	show.SetMediaStore(media.NewFileMediaStore())
	reg.Register(show)
	var entered atomic.Int32
	both := make(chan struct{})
	reg.Register(&stubCodeTool{
		name: "ready", params: map[string]any{"type": "object"},
		exec: func(ctx context.Context, _ map[string]any) *ToolResult {
			if entered.Add(1) == 2 {
				close(both)
			}
			select {
			case <-both:
				return NewToolResult(`{"ok":true}`)
			case <-ctx.Done():
				return ErrorResult(ctx.Err().Error())
			}
		},
	})
	run := NewRunCodeTool(reg, 8*time.Second)
	run.workspace = dir
	result := run.Execute(ctx, map[string]any{"runtime": "node", "code": `
await fs.writeFile('sample.txt', 'ok');
const data = await Promise.all([tools.ready(), tools.ready()]);
const image = Buffer.from('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+j4n8AAAAASUVORK5CYII=', 'base64');
await tools.show(image);
for await (const row of tools.events({after: 0, limit: 1})) {
  return {text: row.text, contents: await fs.readFile('sample.txt', 'utf8'), data};
}`})
	require.False(t, result.IsError, result.ForLLM)
	require.JSONEq(t, `{"text":"first","contents":"ok","data":[{"ok":true},{"ok":true}]}`, result.ForLLM)
	require.Len(t, result.Media, 1)
	path, err := show.store.Resolve(result.Media[0])
	require.NoError(t, err)
	t.Cleanup(func() { _ = show.store.ReleaseAll("tool:show:chat") })
	require.FileExists(t, path)

	failed := run.Execute(ctx, map[string]any{"runtime": "node", "code": `await tools.does_not_exist()`})
	require.True(t, failed.IsError, failed.ForLLM)
	require.Contains(t, failed.ForLLM, "does_not_exist")
	timedOut := run.Execute(ctx, map[string]any{"runtime": "node", "timeout_ms": 100, "code": `while (true) {}`})
	require.True(t, timedOut.IsError, timedOut.ForLLM)
	require.Contains(t, timedOut.ForLLM, "deadline exceeded")
}
