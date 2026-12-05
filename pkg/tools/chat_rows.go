package tools

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/sipeed/picoclaw/pkg/memory"
	"github.com/sipeed/picoclaw/pkg/providers"
	"github.com/sipeed/picoclaw/pkg/providers/messageutil"
)

const (
	chatEventsToolName = "events"
	chatRowsDefault    = 20
	chatRowsMax        = 100
	chatMaxLineBytes   = 10 * 1024 * 1024
)

type chatRowAttachment struct {
	providers.Attachment
	Handle string `json:"handle,omitempty"`
}

type chatRow struct {
	ID          int                 `json:"id"`
	At          *time.Time          `json:"at,omitempty"`
	Role        string              `json:"role"`
	Text        string              `json:"text"`
	By          string              `json:"by,omitempty"`
	Sender      string              `json:"sender,omitempty"`
	SenderID    string              `json:"sender_id,omitempty"`
	MessageID   string              `json:"message_id,omitempty"`
	ReplyTo     string              `json:"reply_to,omitempty"`
	Operation   string              `json:"operation,omitempty"`
	QuoteID     string              `json:"quote_id,omitempty"`
	Attachments []chatRowAttachment `json:"attachments,omitempty"`
}

type chatTranscript struct {
	path   string
	info   os.FileInfo
	offset int64
	line   int
}

func currentChatTranscript(ctx context.Context, dir string) (*chatTranscript, error) {
	key := strings.TrimSpace(ToolSessionKey(ctx))
	if key == "" {
		return nil, errors.New("no active chat session")
	}
	return &chatTranscript{path: memory.SessionTranscriptPath(dir, key)}, nil
}

// scan reads up to the size seen on open. An incomplete final line is left
// for the next scan, so an append racing a reader cannot drop a message.
func (t *chatTranscript) scan(ctx context.Context, after int, visit func(chatRow) error) error {
	f, err := os.Open(t.path)
	if errors.Is(err, os.ErrNotExist) && t.info == nil {
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if info.Size() < t.offset || (t.info != nil && !os.SameFile(t.info, info)) {
		return errors.New("chat transcript was replaced; read rows again before resuming")
	}
	t.info = info
	scanner := bufio.NewScanner(io.NewSectionReader(f, t.offset, info.Size()-t.offset))
	scanner.Buffer(make([]byte, 0, 64*1024), chatMaxLineBytes)
	scanner.Split(func(data []byte, atEOF bool) (int, []byte, error) {
		if i := bytes.IndexByte(data, '\n'); i >= 0 {
			return i + 1, data[:i], nil
		}
		return 0, nil, nil
	})
	for scanner.Scan() {
		if err := ctx.Err(); err != nil {
			return err
		}
		line := scanner.Bytes()
		t.offset += int64(len(line)) + 1
		if len(line) == 0 {
			continue
		}
		t.line++
		if visit == nil || t.line <= after {
			continue
		}
		msg, err := memory.DecodeTranscriptMessage(line)
		if err != nil || (msg.Role != "user" && msg.Role != "assistant") ||
			messageutil.IsTransientAssistantThoughtMessage(msg) || len(msg.ToolCalls) != 0 ||
			(msg.Chat != nil && msg.Chat.By == "system") ||
			msg.Content == "Requested output delivered via tool attachment." {
			continue
		}
		if strings.TrimSpace(msg.Content) == "" && len(msg.Media) == 0 && len(msg.Attachments) == 0 &&
			(msg.Chat == nil || msg.Chat.Operation == "") {
			continue
		}
		row := chatRow{ID: t.line, At: msg.CreatedAt, Role: msg.Role, Text: msg.Content, By: msg.Role}
		if msg.Chat != nil {
			row.MessageID, row.ReplyTo = msg.Chat.ID, msg.Chat.ReplyTo
			row.Operation, row.QuoteID = msg.Chat.Operation, msg.Chat.QuoteID
			row.Sender, row.SenderID = msg.Chat.Sender, msg.Chat.SenderID
			if msg.Chat.By != "" {
				row.By = msg.Chat.By
			}
		}
		for _, attachment := range msg.Attachments {
			row.Attachments = append(row.Attachments, chatRowAttachment{Attachment: attachment})
		}
		for _, ref := range msg.Media {
			if strings.HasPrefix(ref, "media://") {
				found := false
				for _, item := range row.Attachments {
					found = found || item.Ref == ref
				}
				if !found {
					row.Attachments = append(row.Attachments, chatRowAttachment{Attachment: providers.Attachment{Ref: ref}})
				}
			}
		}
		for i := range row.Attachments {
			attachment := &row.Attachments[i]
			if strings.HasPrefix(attachment.URL, "data:") {
				attachment.URL = ""
			}
			if strings.HasPrefix(attachment.Ref, "media://") {
				kind := attachment.Type
				if kind == "" {
					kind = "file"
				}
				attachment.Handle = fmt.Sprintf("%s#%d.%d", kind, row.ID, i)
			}
		}
		if err := visit(row); err != nil {
			return err
		}
	}
	return scanner.Err()
}

func findChatRow(ctx context.Context, dir string, id int) (chatRow, error) {
	if id < 1 {
		return chatRow{}, errors.New("a positive chat row ID is required")
	}
	transcript, err := currentChatTranscript(ctx, dir)
	if err != nil {
		return chatRow{}, err
	}
	var match chatRow
	err = transcript.scan(ctx, id-1, func(row chatRow) error {
		if row.ID == id && row.Operation == "" {
			match = row
		}
		return io.EOF
	})
	if err != nil && !errors.Is(err, io.EOF) {
		return chatRow{}, err
	}
	if match.ID == 0 {
		return chatRow{}, fmt.Errorf("row %d was not found in the current chat", id)
	}
	return match, nil
}

type ChatRowsTool struct{ dir string }

func NewChatRowsTool(workspace string) *ChatRowsTool {
	return &ChatRowsTool{dir: filepath.Join(workspace, "sessions")}
}

func (t *ChatRowsTool) Name() string { return "rows" }
func (t *ChatRowsTool) Description() string {
	return "Read the current chat's messages as structured data. IDs are transcript line numbers. " +
		"Returns rows and the latest cursor (head). Use after or before to page through them."
}
func (t *ChatRowsTool) Parameters() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"after":  map[string]any{"type": "integer", "minimum": 0.0, "description": "Return messages after this cursor."},
			"before": map[string]any{"type": "integer", "minimum": 1.0, "description": "Return messages before this cursor."},
			"limit":  map[string]any{"type": "integer", "minimum": 1.0, "maximum": float64(chatRowsMax), "default": chatRowsDefault},
		},
	}
}
func (t *ChatRowsTool) Execute(ctx context.Context, args map[string]any) *ToolResult {
	transcript, err := currentChatTranscript(ctx, t.dir)
	if err != nil {
		return ErrorResult(err.Error())
	}
	after := intArg(args, "after", 0)
	before := intArg(args, "before", 0)
	limit := min(max(intArg(args, "limit", chatRowsDefault), 1), chatRowsMax)
	_, oldestFirst := args["after"]
	rows := make([]chatRow, 0, limit)
	err = transcript.scan(ctx, after, func(row chatRow) error {
		if before > 0 && row.ID >= before {
			return nil
		}
		if len(rows) == limit {
			if oldestFirst {
				return nil
			}
			rows = rows[1:]
		}
		rows = append(rows, row)
		return nil
	})
	if err != nil {
		return ErrorResult(err.Error())
	}
	data, err := json.Marshal(struct {
		Rows []chatRow `json:"rows"`
		Head int       `json:"head"`
	}{rows, transcript.line})
	if err != nil {
		return ErrorResult(err.Error())
	}
	return NewToolResult(string(data))
}

type ChatEventsTool struct{ dir string }

func NewChatEventsTool(workspace string) *ChatEventsTool {
	return &ChatEventsTool{dir: filepath.Join(workspace, "sessions")}
}

func (t *ChatEventsTool) Name() string { return chatEventsToolName }
func (t *ChatEventsTool) Description() string {
	return "Follow new messages in the current chat. alice events streams one JSON line per message; " +
		"run it in a background shell to keep listening. tools.events returns a batch after a cursor, " +
		"or the current cursor if called without after."
}
func (t *ChatEventsTool) Parameters() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"after": map[string]any{"type": "integer", "minimum": 0.0, "description": "Resume after this cursor. Omit to start from now."},
			"limit": map[string]any{"type": "integer", "minimum": 1.0, "maximum": float64(chatRowsMax), "description": "Stop after this many messages. Omit for continuous shell streaming."},
		},
	}
}
func (t *ChatEventsTool) Execute(ctx context.Context, args map[string]any) *ToolResult {
	transcript, err := currentChatTranscript(ctx, t.dir)
	if err != nil {
		return ErrorResult(err.Error())
	}
	after, hasAfter := args["after"]
	rows := make([]chatRow, 0)
	if hasAfter && after != nil {
		limit := min(max(intArg(args, "limit", chatRowsDefault), 1), chatRowsMax)
		err = transcript.scan(ctx, intArg(args, "after", 0), func(row chatRow) error {
			if len(rows) < limit {
				rows = append(rows, row)
			}
			return nil
		})
	} else {
		err = transcript.scan(ctx, 0, nil)
	}
	if err != nil {
		return ErrorResult(err.Error())
	}
	next := transcript.line
	if len(rows) > 0 {
		next = rows[len(rows)-1].ID
	}
	data, err := json.Marshal(struct {
		Events []chatRow `json:"events"`
		Next   int       `json:"next"`
	}{rows, next})
	if err != nil {
		return ErrorResult(err.Error())
	}
	return NewToolResult(string(data))
}

var errChatStreamLimit = errors.New("chat stream limit reached")

func (t *ChatEventsTool) stream(
	ctx context.Context,
	args map[string]any,
	ready func() error,
	send func(chatRow) error,
) error {
	transcript, err := currentChatTranscript(ctx, t.dir)
	if err != nil {
		return err
	}
	after := intArg(args, "after", 0)
	if _, ok := args["after"]; !ok {
		if err := transcript.scan(ctx, 0, nil); err != nil {
			return err
		}
		after = transcript.line
	}
	if err := ready(); err != nil {
		return err
	}
	limit := intArg(args, "limit", 0)
	count := 0
	tick := time.NewTicker(400 * time.Millisecond)
	defer tick.Stop()
	for {
		err := transcript.scan(ctx, after, func(row chatRow) error {
			if err := send(row); err != nil {
				return err
			}
			count++
			if limit > 0 && count >= limit {
				return errChatStreamLimit
			}
			return nil
		})
		if errors.Is(err, errChatStreamLimit) {
			return nil
		}
		if err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-tick.C:
		}
	}
}
