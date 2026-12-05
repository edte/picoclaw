package tools

import (
	"context"
	"encoding/base64"
	"fmt"
	"net/http"
	"os"
	"strings"

	"github.com/sipeed/picoclaw/pkg/media"
)

const maxShowImageBytes = 4 << 20

type ShowTool struct {
	registry *ToolRegistry
	store    media.MediaStore
}

func NewShowTool(registry *ToolRegistry) *ShowTool       { return &ShowTool{registry: registry} }
func (t *ShowTool) Name() string                         { return "show" }
func (t *ShowTool) SetMediaStore(store media.MediaStore) { t.store = store }
func (t *ShowTool) Description() string {
	return "Show Alice an image from a workspace path, or pass screenshot bytes directly as tools.show(await page.screenshot()) in Node.js."
}
func (t *ShowTool) Parameters() map[string]any {
	return map[string]any{
		"type": "object", "properties": map[string]any{
			"path":         map[string]any{"type": "string", "description": "Path to an image in the workspace."},
			"image_base64": map[string]any{"type": "string", "description": "Alternative base64 image bytes, up to 4 MiB decoded."},
		},
		"anyOf": []map[string]any{{"required": []string{"path"}}, {"required": []string{"image_base64"}}},
	}
}
func (t *ShowTool) Execute(ctx context.Context, args map[string]any) *ToolResult {
	path, _ := args["path"].(string)
	encoded, _ := args["image_base64"].(string)
	if path != "" && encoded != "" {
		return ErrorResult("pass either path or image_base64")
	}
	if path != "" {
		res := t.registry.ExecuteWithContext(ctx, "load_image", map[string]any{"path": path}, ToolChannel(ctx), ToolChatID(ctx), nil)
		res.Silent = true
		return res
	}
	if t.store == nil || encoded == "" || len(encoded) > base64.StdEncoding.EncodedLen(maxShowImageBytes) {
		return ErrorResult("image storage is unavailable or image_base64 is empty or too large")
	}
	data, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil || len(data) > maxShowImageBytes {
		return ErrorResult("invalid or oversized image_base64")
	}
	contentType := http.DetectContentType(data)
	if !strings.HasPrefix(contentType, "image/") {
		return ErrorResult("the supplied bytes are not a supported image")
	}
	file, err := os.CreateTemp("", "alice-image-*")
	if err != nil {
		return ErrorResult(err.Error())
	}
	name := file.Name()
	_, writeErr := file.Write(data)
	closeErr := file.Close()
	if writeErr != nil || closeErr != nil {
		_ = os.Remove(name)
		return ErrorResult(fmt.Sprintf("saving image: %v %v", writeErr, closeErr))
	}
	ref, err := t.store.Store(name, media.MediaMeta{
		Filename: "screenshot", ContentType: contentType, Source: "tool:show",
	}, "tool:show:"+ToolSessionKey(ctx))
	if err != nil {
		_ = os.Remove(name)
		return ErrorResult(err.Error())
	}
	return &ToolResult{ForLLM: "Image attached for analysis.", Media: []string{ref}, Silent: true}
}
