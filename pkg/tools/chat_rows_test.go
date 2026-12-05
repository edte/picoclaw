package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/sipeed/picoclaw/pkg/media"
	"github.com/sipeed/picoclaw/pkg/memory"
	"github.com/sipeed/picoclaw/pkg/providers"
)

func TestChatRowsFromCurrentTranscript(t *testing.T) {
	dir := t.TempDir()
	store, err := memory.NewJSONLStore(filepath.Join(dir, "sessions"))
	require.NoError(t, err)
	ctx := WithToolSessionContext(context.Background(), "main", "test-chat", nil)
	require.NoError(t, store.AddFullMessage(ctx, "test-chat", providers.Message{
		Role: "user", Content: "hello",
		Chat: &providers.ChatMessage{ID: "m123", Sender: "someone", SenderID: "s123"},
	}))
	require.NoError(t, store.AddMessage(ctx, "test-chat", "tool", "internal"))
	require.NoError(t, store.AddMessage(ctx, "test-chat", "assistant", "hi"))
	require.NoError(t, store.AddFullMessage(ctx, "test-chat", providers.Message{
		Role: "user", Content: "scheduled report", Chat: &providers.ChatMessage{By: "system"},
	}))
	require.NoError(t, store.AddMessage(ctx, "other-chat", "user", "other conversation"))
	require.NoError(t, store.TruncateHistory(ctx, "test-chat", 1))

	result := NewChatRowsTool(dir).Execute(ctx, map[string]any{"after": 0, "before": 3})
	require.False(t, result.IsError, result.ForLLM)
	var page struct {
		Rows []chatRow
		Head int
	}
	require.NoError(t, json.Unmarshal([]byte(result.ForLLM), &page))
	require.Equal(t, 4, page.Head)
	require.Len(t, page.Rows, 1)
	require.Equal(t, 1, page.Rows[0].ID)
	require.Equal(t, "someone", page.Rows[0].Sender)
	require.Equal(t, "m123", page.Rows[0].MessageID)
	require.Equal(t, "hello", page.Rows[0].Text)
	result = NewChatRowsTool(dir).Execute(ctx, map[string]any{"after": 3})
	require.JSONEq(t, `{"rows":[],"head":4}`, result.ForLLM)
}

func TestChatEventsStreamFromNow(t *testing.T) {
	dir := t.TempDir()
	store, err := memory.NewJSONLStore(filepath.Join(dir, "sessions"))
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	ctx = WithToolSessionContext(ctx, "main", "test-chat", nil)
	require.NoError(t, store.AddMessage(ctx, "test-chat", "user", "old"))

	var events []chatRow
	err = NewChatEventsTool(dir).stream(ctx, map[string]any{"limit": 1}, func() error {
		// Appending during the handshake exercises the handoff from the
		// historical snapshot to live reads.
		return store.AddMessage(ctx, "test-chat", "user", "new")
	}, func(row chatRow) error {
		events = append(events, row)
		return nil
	})
	require.NoError(t, err)
	require.Len(t, events, 1)
	require.Equal(t, 2, events[0].ID)
	require.Equal(t, "new", events[0].Text)
}

func TestAliceCLIEventsReturnsNDJSON(t *testing.T) {
	dir := t.TempDir()
	store, err := memory.NewJSONLStore(filepath.Join(dir, "sessions"))
	require.NoError(t, err)
	ctx := WithToolSessionContext(context.Background(), "main", "test-chat", nil)
	require.NoError(t, store.AddMessage(ctx, "test-chat", "user", "hello"))

	registry := NewToolRegistry()
	registry.Register(NewChatEventsTool(dir))
	env, release := NewToolBridge(registry).Bind(ctx)
	defer release()
	require.NotEmpty(t, env)
	for _, entry := range env {
		name, value, _ := strings.Cut(entry, "=")
		t.Setenv(name, value)
	}
	var stdout, stderr bytes.Buffer
	code := RunToolCLI([]string{"events", "--after", "0", "--limit", "1"}, strings.NewReader(""), &stdout, &stderr)
	require.Zero(t, code, stderr.String())
	var row chatRow
	require.NoError(t, json.Unmarshal(stdout.Bytes(), &row))
	require.Equal(t, 1, row.ID)
	require.Equal(t, "hello", row.Text)
}

func TestSayReturnsDeliveryIDs(t *testing.T) {
	tool := NewSayTool(func(_ context.Context, text, replyTo string) ([]string, error) {
		require.Equal(t, "hello", text)
		require.Equal(t, "m123", replyTo)
		return []string{"m456"}, nil
	})
	result := tool.Execute(context.Background(), map[string]any{"text": "hello", "reply_to": "m123"})
	require.False(t, result.IsError)
	require.JSONEq(t, `{"messages":["m456"]}`, result.ForLLM)
}

func TestChatWakeQueuesScriptText(t *testing.T) {
	tool := NewChatWakeTool(func(_ context.Context, text string) error {
		require.Equal(t, "script finished", text)
		return nil
	})
	require.True(t, tool.Execute(context.Background(), map[string]any{"text": " "}).IsError)
	result := tool.Execute(context.Background(), map[string]any{"text": " script finished "})
	require.False(t, result.IsError)
	require.JSONEq(t, `{"queued":true}`, result.ForLLM)
}

func TestChatFileResolvesOnlyTheCurrentConversation(t *testing.T) {
	dir := t.TempDir()
	store := media.NewFileMediaStore().WithChatFiles(filepath.Join(dir, "media"))
	ref, _, err := store.SaveChatFile(strings.NewReader("sample"), "example.txt", 100)
	require.NoError(t, err)
	transcripts, err := memory.NewJSONLStore(filepath.Join(dir, "sessions"))
	require.NoError(t, err)
	ctx := WithToolSessionContext(context.Background(), "main", "chat-one", nil)
	require.NoError(t, transcripts.AddFullMessage(ctx, "chat-one", providers.Message{
		Role:        "user",
		Attachments: []providers.Attachment{{Type: "file", Ref: ref, Filename: "example.txt"}},
	}))
	rows := NewChatRowsTool(dir).Execute(ctx, nil)
	require.False(t, rows.IsError)
	require.Contains(t, rows.ForLLM, `"handle":"file#1.0"`)

	tool := NewChatFileTool(dir)
	tool.SetMediaStore(store)
	res := tool.Execute(ctx, map[string]any{"handle": "file#1.0"})
	require.False(t, res.IsError, res.ForLLM)
	require.Contains(t, res.ForLLM, `"name":"example.txt"`)
	require.Contains(t, res.ForLLM, `"size":6`)
	require.True(t, tool.Execute(ctx, map[string]any{"handle": "file#1.1"}).IsError)
	other := WithToolSessionContext(context.Background(), "main", "chat-two", nil)
	require.True(t, tool.Execute(other, map[string]any{"handle": "file#1.0"}).IsError)
}
