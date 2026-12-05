package tools

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
)

type FindStickersTool struct{ dir string }

func NewFindStickersTool(workspace string) *FindStickersTool {
	return &FindStickersTool{dir: filepath.Join(workspace, "sessions")}
}
func (t *FindStickersTool) Name() string { return "find_stickers" }
func (t *FindStickersTool) Description() string {
	return "Find stickers or GIFs from this chat by caption or filename. Use the returned sticker handle inside say text to send one."
}
func (t *FindStickersTool) Parameters() map[string]any {
	return map[string]any{"type": "object", "required": []string{"query"}, "properties": map[string]any{
		"query": map[string]any{"type": "string", "description": "Up to eight space-separated keywords."},
		"limit": map[string]any{"type": "integer", "default": 5, "minimum": 1, "maximum": 10},
	}}
}
func (t *FindStickersTool) Execute(ctx context.Context, args map[string]any) *ToolResult {
	words := strings.Fields(strings.ToLower(stringArg(args, "query")))
	if len(words) == 0 || len(words) > 8 {
		return ErrorResult("provide one to eight sticker search keywords")
	}
	limit := max(1, min(intArg(args, "limit", 5), 10))
	transcript, err := currentChatTranscript(ctx, t.dir)
	if err != nil {
		return ErrorResult(err.Error())
	}
	type sticker struct {
		Handle      string `json:"handle"`
		Description string `json:"description"`
		score       int
		row         int
	}
	matches := make(map[string]sticker)
	err = transcript.scan(ctx, 0, func(row chatRow) error {
		if row.Operation != "" {
			return nil
		}
		for i, attachment := range row.Attachments {
			if attachment.Handle == "" || (attachment.Type != "sticker" && attachment.ContentType != "image/gif") {
				continue
			}
			description := strings.TrimSpace(row.Text + " " + attachment.Filename)
			lower := strings.ToLower(description)
			var score int
			for _, word := range words {
				if strings.Contains(lower, word) {
					score++
				}
			}
			if score > 0 && score >= matches[attachment.Ref].score {
				matches[attachment.Ref] = sticker{fmt.Sprintf("sticker#%d.%d", row.ID, i), description, score, row.ID}
			}
		}
		return nil
	})
	if err != nil {
		return ErrorResult(err.Error())
	}
	result := make([]sticker, 0, len(matches))
	for _, match := range matches {
		result = append(result, match)
	}
	slices.SortFunc(result, func(a, b sticker) int {
		if a.score != b.score {
			return b.score - a.score
		}
		return b.row - a.row
	})
	return shellJobsResult(map[string]any{"stickers": result[:min(limit, len(result))]})
}
