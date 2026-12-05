package tools

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
)

type ChatSendMediaTool struct {
	registry   *ToolRegistry
	workspace  string
	restricted bool
	allowPaths []*regexp.Regexp
	kind       string
}

func NewChatSendMediaTools(registry *ToolRegistry, workspace string, restricted bool, allowPaths []*regexp.Regexp) []Tool {
	var tools []Tool
	for _, kind := range []string{"file", "image", "voice"} {
		tools = append(tools, &ChatSendMediaTool{registry, workspace, restricted, allowPaths, kind})
	}
	return tools
}
func (t *ChatSendMediaTool) Name() string { return "send_" + t.kind }
func (t *ChatSendMediaTool) Description() string {
	if t.kind == "voice" {
		return "Send a local audio recording as a playable voice message in the current chat. MP3, WAV and Ogg work directly; FFmpeg converts other audio files."
	}
	return fmt.Sprintf("Send a local %s in the current chat, using the same delivery queue as message.", t.kind)
}
func (t *ChatSendMediaTool) Parameters() map[string]any {
	properties := map[string]any{"path": map[string]any{"type": "string", "description": "Local path relative to the workspace."}}
	if t.kind == "file" {
		properties["name"] = map[string]any{"type": "string", "description": "Optional filename shown in chat."}
	}
	if t.kind == "image" {
		properties["caption"] = map[string]any{"type": "string", "description": "Optional image caption."}
	}
	return map[string]any{"type": "object", "properties": properties, "required": []string{"path"}}
}
func (t *ChatSendMediaTool) Execute(ctx context.Context, args map[string]any) *ToolResult {
	path, kind := strings.TrimSpace(stringArg(args, "path")), t.kind
	if path == "" {
		return ErrorResult("path is required")
	}
	if kind == "voice" {
		kind = "audio"
		resolved, err := validatePathWithAllowPaths(path, t.workspace, t.restricted, t.allowPaths)
		if err != nil {
			return ErrorResult(err.Error())
		}
		path = resolved
		if info, err := os.Stat(path); err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
			return ErrorResult("audio input must be a nonempty readable regular file")
		}
		switch strings.ToLower(filepath.Ext(path)) {
		case ".mp3", ".wav", ".ogg":
		default:
			ffmpeg, err := exec.LookPath("ffmpeg")
			if err != nil {
				return ErrorResult("FFmpeg is required to convert this audio format")
			}
			file, err := os.CreateTemp(t.workspace, ".alice-voice-*.wav")
			if err != nil {
				return ErrorResult(err.Error())
			}
			_ = file.Close()
			path = file.Name()
			defer os.Remove(path)
			const maxVoiceBytes = 16 << 20
			if _, err := runVideoFFmpeg(ctx, ffmpeg, "-i", resolved, "-map", "0:a:0", "-vn", "-ac", "1", "-ar", "16000",
				"-c:a", "pcm_s16le", "-fs", fmt.Sprint(maxVoiceBytes+1), path); err != nil {
				return ErrorResult(fmt.Sprintf("could not convert audio: %v", err))
			}
		}
		if info, err := os.Stat(path); err != nil || info.Size() > 16<<20 {
			return ErrorResult("voice file is unavailable or exceeds 16 MiB")
		}
	}
	return t.registry.ExecuteWithContext(ctx, "message", map[string]any{
		"content": stringArg(args, "caption"), "media": []any{map[string]any{
			"path": path, "type": kind, "filename": stringArg(args, "name"),
		}},
	}, ToolChannel(ctx), ToolChatID(ctx), nil)
}
