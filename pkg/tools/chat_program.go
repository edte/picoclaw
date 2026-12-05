package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

type SayTool struct {
	send func(context.Context, string, string) ([]string, error)
}

func NewSayTool(send func(context.Context, string, string) ([]string, error)) *SayTool {
	return &SayTool{send: send}
}

func (t *SayTool) Name() string { return "say" }
func (t *SayTool) Description() string {
	return "Send text to the current chat directly, including from a background shell. Returns the platform message IDs."
}
func (t *SayTool) Parameters() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"text":     map[string]any{"type": "string", "description": "Text to send."},
			"reply_to": map[string]any{"type": "string", "description": "Optional platform message ID to reply to."},
		},
		"required": []string{"text"},
	}
}
func (t *SayTool) Execute(ctx context.Context, args map[string]any) *ToolResult {
	text, _ := args["text"].(string)
	text = strings.TrimSpace(text)
	if text == "" {
		return ErrorResult("text is required")
	}
	replyTo, _ := args["reply_to"].(string)
	ids, err := t.send(ctx, text, strings.TrimSpace(replyTo))
	if err != nil {
		if len(ids) != 0 {
			return ErrorResult(fmt.Sprintf("send stopped after delivering messages %s: %v", strings.Join(ids, ", "), err))
		}
		return ErrorResult(err.Error())
	}
	data, _ := json.Marshal(struct {
		Messages []string `json:"messages"`
	}{append([]string{}, ids...)})
	return NewToolResult(string(data))
}

type ChatWakeTool struct {
	wake func(context.Context, string) error
}

func NewChatWakeTool(wake func(context.Context, string) error) *ChatWakeTool {
	return &ChatWakeTool{wake: wake}
}

func (t *ChatWakeTool) Name() string { return "wake" }
func (t *ChatWakeTool) Description() string {
	return "Queue a message for Alice in the current chat, typically from a background shell when a script has something to report."
}
func (t *ChatWakeTool) Parameters() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"text": map[string]any{"type": "string", "description": "What happened and what Alice should know."},
		},
		"required": []string{"text"},
	}
}
func (t *ChatWakeTool) Execute(ctx context.Context, args map[string]any) *ToolResult {
	text, _ := args["text"].(string)
	text = strings.TrimSpace(text)
	if text == "" {
		return ErrorResult("text is required")
	}
	if err := t.wake(ctx, text); err != nil {
		return ErrorResult(err.Error())
	}
	return NewToolResult(`{"queued":true}`)
}
