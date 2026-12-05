package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"

	"github.com/sipeed/picoclaw/pkg/audio/asr"
	"github.com/sipeed/picoclaw/pkg/isolation"
	"github.com/sipeed/picoclaw/pkg/media"
)

var videoDurationPattern = regexp.MustCompile(`Duration: (\d+:\d\d:\d\d(?:\.\d+)?)`)

type VideoTool struct {
	workspace  string
	restricted bool
	allowPaths []*regexp.Regexp
	store      media.MediaStore
	file       *ChatFileTool
	asr        func() asr.Transcriber
}

func NewVideoTool(workspace string, restricted bool, allowPaths []*regexp.Regexp, transcription func() asr.Transcriber) *VideoTool {
	return &VideoTool{workspace: workspace, restricted: restricted, allowPaths: allowPaths,
		file: NewChatFileTool(workspace), asr: transcription}
}

func (t *VideoTool) Name() string { return "video" }
func (t *VideoTool) SetMediaStore(store media.MediaStore) {
	t.store = store
	t.file.SetMediaStore(store)
}
func (t *VideoTool) Description() string {
	return "Analyze a local video or chat attachment using sampled frames and, when speech recognition is configured, its audio transcript. Select a clip up to 10 minutes."
}
func (t *VideoTool) Parameters() map[string]any {
	return map[string]any{
		"type": "object", "properties": map[string]any{
			"path":   map[string]any{"type": "string", "description": "Local video path, relative to the workspace."},
			"handle": map[string]any{"type": "string", "description": "Alternative chat attachment handle returned by rows or events."},
			"start":  map[string]any{"type": "string", "description": "Start in seconds or mm:ss. Defaults to 0."},
			"end":    map[string]any{"type": "string", "description": "End in seconds or mm:ss. Defaults to the earlier of the video end or start plus 10 minutes."},
		},
		"anyOf": []map[string]any{{"required": []string{"path"}}, {"required": []string{"handle"}}},
	}
}

func (t *VideoTool) Execute(ctx context.Context, args map[string]any) *ToolResult {
	if t.store == nil {
		return ErrorResult("video media storage is unavailable")
	}
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		return ErrorResult("FFmpeg is unavailable in the gateway PATH")
	}
	path := stringArg(args, "path")
	if handle := stringArg(args, "handle"); handle != "" {
		if path != "" {
			return ErrorResult("pass either path or handle")
		}
		res := t.file.Execute(ctx, map[string]any{"handle": handle})
		if res.IsError {
			return res
		}
		var attachment struct{ Path string }
		if err := json.Unmarshal([]byte(res.ForLLM), &attachment); err != nil {
			return ErrorResult(err.Error())
		}
		path = attachment.Path
	} else {
		if strings.TrimSpace(path) == "" {
			return ErrorResult("path or handle is required")
		}
		path, err = validatePathWithAllowPaths(path, t.workspace, t.restricted, t.allowPaths)
		if err != nil {
			return ErrorResult(err.Error())
		}
	}
	if info, err := os.Stat(path); err != nil || !info.Mode().IsRegular() {
		return ErrorResult("video input must be a readable regular file")
	}
	probe, _ := runVideoFFmpeg(ctx, ffmpeg, "-i", path)
	match := videoDurationPattern.FindStringSubmatch(probe)
	if len(match) < 2 || !strings.Contains(probe, "Video:") {
		return ErrorResult("FFmpeg could not read video duration or find a video track")
	}
	duration, err := parseVideoTime(match[1])
	if err != nil || duration <= 0 {
		return ErrorResult("could not read a positive video duration")
	}
	start, err := parseVideoTime(stringArg(args, "start"))
	if err != nil || start >= duration {
		return ErrorResult("start must be within the video")
	}
	end := min(duration, start+600)
	if endArg := stringArg(args, "end"); endArg != "" {
		end, err = parseVideoTime(endArg)
		if err != nil || end <= start || end > duration || end-start > 600 {
			return ErrorResult("end must be after start, within the video, and no more than 10 minutes later")
		}
	}
	var refs []string
	var times []float64
	for i := range 6 {
		at := start + (end-start)*(float64(i)+0.5)/6
		image, err := os.CreateTemp("", "alice-video-*.jpg")
		if err != nil {
			return ErrorResult(err.Error())
		}
		_ = image.Close()
		name := image.Name()
		_, err = runVideoFFmpeg(ctx, ffmpeg, "-ss", fmt.Sprintf("%.3f", at), "-i", path,
			"-map", "0:v:0", "-frames:v", "1", "-vf", "scale=640:640:force_original_aspect_ratio=decrease", "-q:v", "4", "-threads", "1", name)
		info, statErr := os.Stat(name)
		if err != nil || statErr != nil || info.Size() == 0 {
			_ = os.Remove(name)
			if ctx.Err() != nil {
				break
			}
			continue
		}
		ref, err := t.store.Store(name, media.MediaMeta{
			Filename: fmt.Sprintf("frame-%.3fs.jpg", at), ContentType: "image/jpeg", Source: "tool:video",
		}, "tool:video:"+ToolSessionKey(ctx))
		if err != nil {
			_ = os.Remove(name)
			continue
		}
		refs = append(refs, ref)
		times = append(times, math.Round(at*1000)/1000)
	}
	if len(refs) == 0 {
		return ErrorResult("FFmpeg did not produce any readable video frames")
	}
	result := map[string]any{"seconds": end - start, "frame_times": times, "audio": "no audio track"}
	if strings.Contains(probe, "Audio:") {
		result["audio"] = "speech recognition is unconfigured"
		if t.asr != nil {
			if transcriber := t.asr(); transcriber != nil {
				result["audio"] = transcribeVideo(ctx, ffmpeg, path, start, end-start, transcriber)
			}
		}
	}
	data, _ := json.Marshal(result)
	return &ToolResult{ForLLM: string(data), Media: refs, Silent: true}
}

func parseVideoTime(raw string) (float64, error) {
	if strings.TrimSpace(raw) == "" {
		return 0, nil
	}
	var seconds float64
	parts := strings.Split(strings.TrimSpace(raw), ":")
	if len(parts) > 3 {
		return 0, fmt.Errorf("invalid time %q", raw)
	}
	for i, part := range parts {
		val, err := strconv.ParseFloat(part, 64)
		if err != nil || math.IsNaN(val) || math.IsInf(val, 0) || val < 0 || (i > 0 && val >= 60) ||
			(i < len(parts)-1 && val != math.Trunc(val)) {
			return 0, fmt.Errorf("invalid time %q", raw)
		}
		seconds = seconds*60 + val
	}
	return seconds, nil
}

func runVideoFFmpeg(ctx context.Context, executable string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, executable, append([]string{
		"-nostdin", "-hide_banner", "-loglevel", "info", "-y", "-protocol_whitelist", "file,pipe", "-threads", "1", "-filter_threads", "1",
	}, args...)...)
	var output shellOutput
	cmd.Stderr = &output
	err := isolation.Run(cmd)
	return output.String(), err
}

func transcribeVideo(ctx context.Context, executable, path string, start, duration float64, transcriber asr.Transcriber) string {
	file, err := os.CreateTemp("", "alice-video-*.wav")
	if err != nil {
		return "could not create audio clip: " + err.Error()
	}
	_ = file.Close()
	defer os.Remove(file.Name())
	_, err = runVideoFFmpeg(ctx, executable, "-ss", fmt.Sprintf("%.3f", start), "-i", path, "-t", fmt.Sprintf("%.3f", duration),
		"-map", "0:a:0", "-vn", "-ac", "1", "-ar", "16000", "-c:a", "pcm_s16le", file.Name())
	if err != nil {
		return "could not extract audio: " + err.Error()
	}
	resp, err := transcriber.Transcribe(ctx, file.Name())
	if err != nil {
		return "could not transcribe audio: " + err.Error()
	}
	return resp.Text
}
