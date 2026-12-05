package tools

import (
	"context"
	"path/filepath"
	"strings"
	"time"
)

type ChatActions struct {
	dir    string
	change func(ctx context.Context, action, id, text string) error
	mute   func(ctx context.Context, member string, seconds int) (*time.Time, error)
}

func NewChatActions(workspace string, change func(context.Context, string, string, string) error,
	mute func(context.Context, string, int) (*time.Time, error),
) *ChatActions {
	return &ChatActions{dir: filepath.Join(workspace, "sessions"), change: change, mute: mute}
}

type ChatActionTool struct {
	name    string
	actions *ChatActions
}

func (a *ChatActions) Tools() []Tool {
	return []Tool{&ChatActionTool{"recall_message", a}, &ChatActionTool{"edit_message", a}, &ChatActionTool{"mute_member", a}}
}

func (t *ChatActionTool) Name() string { return t.name }
func (t *ChatActionTool) Description() string {
	switch t.name {
	case "recall_message":
		return "Recall a message in this chat by its rows ID, subject to platform permissions."
	case "edit_message":
		return "Edit an Alice text message in the current chat by its rows ID, on platforms that support editing."
	default:
		return "Mute the sender of a recent QQ group message by its rows ID. Set seconds to 0 to lift the mute. Requires group administrator rights."
	}
}
func (t *ChatActionTool) Parameters() map[string]any {
	properties := map[string]any{"row": map[string]any{"type": "integer", "minimum": 1, "description": "ID returned by rows or events."}}
	required := []string{"row"}
	switch t.name {
	case "edit_message":
		properties["text"] = map[string]any{"type": "string", "description": "Replacement text."}
		required = append(required, "text")
	case "mute_member":
		properties["seconds"] = map[string]any{"type": "integer", "minimum": 0, "maximum": 2592000, "description": "Mute duration in seconds. Zero lifts a mute."}
		required = append(required, "seconds")
	}
	return map[string]any{"type": "object", "properties": properties, "required": required}
}
func (t *ChatActionTool) Execute(ctx context.Context, args map[string]any) *ToolResult {
	row, err := findChatRow(ctx, t.actions.dir, intArg(args, "row", 0))
	if err != nil {
		return ErrorResult(err.Error())
	}
	if t.name == "mute_member" {
		seconds := intArg(args, "seconds", -1)
		if seconds < 0 || seconds > 30*24*60*60 || row.Role != "user" || row.SenderID == "" {
			return ErrorResult("a group member's message and a mute duration from 0 to 30 days are required")
		}
		until, err := t.actions.mute(ctx, row.SenderID, seconds)
		if err != nil {
			return ErrorResult(err.Error())
		}
		return shellJobsResult(map[string]any{"member": row.SenderID, "until": until})
	}
	if row.MessageID == "" {
		return ErrorResult("this row has no platform message ID")
	}
	text := strings.TrimSpace(stringArg(args, "text"))
	if t.name == "edit_message" && (row.Role != "assistant" || len(row.Attachments) > 0 || text == "") {
		return ErrorResult("editing requires Alice's text message and nonempty replacement text")
	}
	if err := t.actions.change(ctx, t.name, row.MessageID, text); err != nil {
		return ErrorResult(err.Error())
	}
	return shellJobsResult(map[string]any{"row": row.ID, "message_id": row.MessageID, "operation": t.name})
}
