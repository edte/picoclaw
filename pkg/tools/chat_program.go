package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/sipeed/picoclaw/pkg/providers"
)

type SayTool struct {
	send  func(context.Context, string, string) ([]string, error)
	dir   string
	media func(context.Context, providers.Attachment, string) ([]string, error)
}

func NewSayTool(send func(context.Context, string, string) ([]string, error)) *SayTool {
	return &SayTool{send: send}
}

func (t *SayTool) WithMarkup(workspace string, sendMedia func(context.Context, providers.Attachment, string) ([]string, error)) *SayTool {
	t.dir, t.media = filepath.Join(workspace, "sessions"), sendMedia
	return t
}

func (t *SayTool) Name() string { return "say" }
func (t *SayTool) Description() string {
	return "Send to the current chat and return platform message IDs. Text can use [split], [reply#ROW], [mention#ROW] (QQ), and [image#ROW.INDEX] or [sticker#ROW.INDEX] from rows."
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
	var ids []string
	var err error
	if t.dir != "" && sayMarkup.MatchString(text) {
		ids, err = t.sendMarkup(ctx, text, strings.TrimSpace(replyTo))
	} else {
		ids, err = t.send(ctx, text, strings.TrimSpace(replyTo))
	}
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

var (
	sayMarkup  = regexp.MustCompile(`\[(split|reply#\d+|mention#\d+|(?:image|sticker)#\d+\.\d+)\]`)
	qqMemberID = regexp.MustCompile(`^[a-zA-Z0-9_-]+$`)
)

func (t *SayTool) sendMarkup(ctx context.Context, text, replyTo string) ([]string, error) {
	type part struct {
		text       string
		replyTo    string
		attachment *providers.Attachment
	}
	var parts []part
	var buf strings.Builder
	flush := func() {
		if chunk := strings.TrimSpace(buf.String()); chunk != "" {
			parts = append(parts, part{text: chunk, replyTo: replyTo})
		}
		buf.Reset()
	}
	matches := sayMarkup.FindAllStringSubmatchIndex(text, 51)
	if len(matches) > 50 {
		return nil, fmt.Errorf("too many message directives")
	}
	pos := 0
	for _, match := range matches {
		buf.WriteString(text[pos:match[0]])
		pos = match[1]
		directive, target, _ := strings.Cut(text[match[2]:match[3]], "#")
		if directive == "split" {
			flush()
			continue
		}
		id, index, _ := strings.Cut(target, ".")
		rowID, _ := strconv.Atoi(id)
		row, err := findChatRow(ctx, t.dir, rowID)
		if err != nil {
			return nil, err
		}
		switch directive {
		case "reply":
			replyTo = row.MessageID
			if ToolChannel(ctx) == "qq" && row.QuoteID != "" {
				replyTo = row.QuoteID
			}
			if replyTo == "" {
				return nil, fmt.Errorf("row %d has no reply target", row.ID)
			}
		case "mention":
			if ToolChannel(ctx) != "qq" || !qqMemberID.MatchString(row.SenderID) {
				return nil, fmt.Errorf("row %d has no QQ member to mention", row.ID)
			}
			fmt.Fprintf(&buf, `<qqbot-at-user id="%s" />`, row.SenderID)
		default:
			ordinal, err := strconv.Atoi(index)
			if err != nil || ordinal < 0 || ordinal >= len(row.Attachments) {
				return nil, fmt.Errorf("attachment %s was not found", target)
			}
			attachment := row.Attachments[ordinal].Attachment
			if attachment.Ref == "" || (attachment.Type != "image" && attachment.Type != "sticker") || t.media == nil {
				return nil, fmt.Errorf("attachment %s is not an available picture", target)
			}
			flush()
			parts = append(parts, part{attachment: &attachment, replyTo: replyTo})
		}
	}
	buf.WriteString(text[pos:])
	flush()
	if len(parts) == 0 {
		return nil, fmt.Errorf("message has no text or attachments")
	}
	var ids []string
	for _, part := range parts {
		var sent []string
		var err error
		if part.attachment != nil {
			sent, err = t.media(ctx, *part.attachment, part.replyTo)
		} else {
			sent, err = t.send(ctx, part.text, part.replyTo)
		}
		ids = append(ids, sent...)
		if err != nil {
			return ids, err
		}
	}
	return ids, nil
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
