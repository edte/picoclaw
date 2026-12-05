package tools

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/sipeed/picoclaw/pkg/media"
)

type ChatFileTool struct {
	dir   string
	store media.MediaStore
}

func NewChatFileTool(workspace string) *ChatFileTool {
	return &ChatFileTool{dir: filepath.Join(workspace, "sessions")}
}

func (t *ChatFileTool) SetMediaStore(store media.MediaStore) { t.store = store }
func (t *ChatFileTool) Name() string                         { return "file" }
func (t *ChatFileTool) Description() string {
	return "Get the local path, name, type, and size of an attachment in the current chat. Pass the attachment handle returned by rows or events."
}
func (t *ChatFileTool) Parameters() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"handle": map[string]any{"type": "string", "description": "Attachment handle, for example video#42.0."},
		},
		"required": []string{"handle"},
	}
}

func (t *ChatFileTool) Execute(ctx context.Context, args map[string]any) *ToolResult {
	handle := strings.TrimSpace(stringArg(args, "handle"))
	_, position, _ := strings.Cut(handle, "#")
	row, index, _ := strings.Cut(position, ".")
	rowID, rowErr := strconv.Atoi(row)
	ordinal, ordinalErr := strconv.Atoi(index)
	if rowErr != nil || ordinalErr != nil || rowID <= 0 || ordinal < 0 {
		return ErrorResult("expected an attachment handle like file#42.0")
	}
	if t.store == nil {
		return ErrorResult("attachment storage is unavailable")
	}
	transcript, err := currentChatTranscript(ctx, t.dir)
	if err != nil {
		return ErrorResult(err.Error())
	}
	var match chatRowAttachment
	err = transcript.scan(ctx, rowID-1, func(row chatRow) error {
		if row.ID == rowID && ordinal < len(row.Attachments) && row.Attachments[ordinal].Handle == handle {
			match = row.Attachments[ordinal]
		}
		return io.EOF
	})
	if err != nil && !errors.Is(err, io.EOF) {
		return ErrorResult(err.Error())
	}
	if match.Ref == "" {
		return ErrorResult("attachment was not found in this chat")
	}
	path, meta, err := t.store.ResolveWithMeta(match.Ref)
	if err != nil {
		return ErrorResult("the attachment is no longer available")
	}
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return ErrorResult("the attachment file is no longer available")
	}
	name, contentType := meta.Filename, meta.ContentType
	if name == "" {
		name = match.Filename
	}
	if contentType == "" {
		contentType = match.ContentType
	}
	data, _ := json.Marshal(struct {
		Path        string `json:"path"`
		Name        string `json:"name"`
		ContentType string `json:"content_type"`
		Size        int64  `json:"size"`
	}{path, name, contentType, info.Size()})
	return NewToolResult(string(data))
}
