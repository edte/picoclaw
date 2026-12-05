package tools

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/sipeed/picoclaw/pkg/logger"
	"github.com/sipeed/picoclaw/pkg/memory"
	"github.com/sipeed/picoclaw/pkg/providers"
)

const HistoryToolName = "history"

const (
	defaultHistoryLimit = 15
	maxHistoryLimit     = 50
	maxHistoryTerms     = 8
	maxHistoryTermLen   = 50
	maxSnippetRunes     = 240
	defaultAroundRadius = 8
	maxAroundRadius     = 30
	maxHistoryLineBytes = 4 * 1024 * 1024
)

// HistoryTool provides unified cross-session keyword search and reading over
// append-only session JSONL transcripts (voice, web, qq, wake events),
// inspired by HCHogan/max's single `history` recall tool.
type HistoryTool struct {
	sessionsDir string
}

func NewHistoryTool(workspace string) *HistoryTool {
	return &HistoryTool{
		sessionsDir: filepath.Join(strings.TrimSpace(workspace), "sessions"),
	}
}

func (t *HistoryTool) Name() string {
	return HistoryToolName
}

func (t *HistoryTool) Description() string {
	return "Search or read past chat transcripts across all sessions and channels (XiaoAI voice, Web UI, QQ, and scheduled cron/heartbeat wakes). Provide `query` (space-separated short keywords) to search by keyword, omit `query` to read recent messages matching filters, or pass `around_session` + `around_line` to read surrounding context around a hit. Set `include_tools=true` only when looking up past tool calls or command/device outputs."
}

func (t *HistoryTool) Parameters() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"query": map[string]any{
				"type":        "string",
				"description": "Optional space-separated keywords (short 2-4 char Chinese terms work best). Omit to read recent messages.",
			},
			"channel": map[string]any{
				"type":        "string",
				"enum":        []string{"all", "voice", "web", "qq", "wake"},
				"description": "Filter by channel source: all (default), voice (XiaoAI voice-*), web (Web UI), qq, or wake (cron/heartbeat proactive events).",
			},
			"who": map[string]any{
				"type":        "string",
				"description": "Only include messages from this sender name or ID (case-insensitive substring). Use 'assistant' for Alice's replies.",
			},
			"session_key": map[string]any{
				"type":        "string",
				"description": "Optional exact session key or file stem to restrict search/read, or 'current' for the active session.",
			},
			"from": map[string]any{
				"type":        "string",
				"description": "Optional local start time filter: 'YYYY-MM-DD' or 'YYYY-MM-DD HH:MM' (inclusive).",
			},
			"to": map[string]any{
				"type":        "string",
				"description": "Optional local end time filter: 'YYYY-MM-DD' or 'YYYY-MM-DD HH:MM' (inclusive; date-only includes the full day).",
			},
			"include_tools": map[string]any{
				"type":        "boolean",
				"description": "If true, search/read past tool calls and tool outputs instead of hiding them. Default false.",
			},
			"around_session": map[string]any{
				"type":        "string",
				"description": "Session file stem from a previous hit's ref to read surrounding context.",
			},
			"around_line": map[string]any{
				"type":        "integer",
				"description": "1-indexed line number from a previous hit's ref to read surrounding context.",
			},
			"radius": map[string]any{
				"type":        "integer",
				"description": "Number of lines before and after `around_line` to return (default 8, max 30).",
			},
			"limit": map[string]any{
				"type":        "integer",
				"description": "Maximum number of results/messages to return (default 15, max 50).",
			},
		},
	}
}

type historySessionMeta struct {
	Key       string          `json:"key"`
	CreatedAt time.Time       `json:"created_at"`
	UpdatedAt time.Time       `json:"updated_at"`
	Scope     json.RawMessage `json:"scope,omitempty"`
	Aliases   []string        `json:"aliases,omitempty"`
}

type historyScope struct {
	Channel    string `json:"channel"`
	Dimensions []struct {
		Kind string `json:"kind"`
		ID   string `json:"id"`
	} `json:"dimensions"`
}

type historySessionFile struct {
	stem      string
	jsonlPath string
	key       string
	channel   string // normalized: voice | web | qq | wake | other
	updatedAt time.Time
}

type historyEntry struct {
	sessionStem string
	channel     string
	line        int
	role        string
	timestamp   time.Time
	text        string
	matchScore  float64
	matchPos    int
}

func (t *HistoryTool) Execute(ctx context.Context, args map[string]any) *ToolResult {
	if strings.TrimSpace(t.sessionsDir) == "" {
		return ErrorResult("history sessions directory is not configured")
	}

	aroundSession, _ := args["around_session"].(string)
	aroundSession = strings.TrimSpace(aroundSession)
	aroundLine := intArg(args, "around_line", 0)
	includeTools := boolArg(args, "include_tools", false)

	if aroundSession != "" || aroundLine > 0 {
		if aroundSession == "" || aroundLine <= 0 {
			return ErrorResult("around_session and around_line must both be provided")
		}
		radius := intArg(args, "radius", defaultAroundRadius)
		if radius < 0 {
			radius = 0
		}
		if radius > maxAroundRadius {
			radius = maxAroundRadius
		}
		return t.readAround(aroundSession, aroundLine, radius, includeTools)
	}

	query, _ := args["query"].(string)
	query = strings.TrimSpace(query)
	who := strings.ToLower(strings.TrimSpace(stringArg(args, "who")))
	channelFilter, _ := args["channel"].(string)
	channelFilter = strings.ToLower(strings.TrimSpace(channelFilter))
	if channelFilter == "" {
		channelFilter = "all"
	}
	sessionFilter, _ := args["session_key"].(string)
	sessionFilter = strings.TrimSpace(sessionFilter)
	if strings.EqualFold(sessionFilter, "current") {
		sessionFilter = strings.TrimSpace(ToolSessionKey(ctx))
	}

	fromTime, hasFrom, err := parseHistoryTimeBound(stringArg(args, "from"), false)
	if err != nil {
		return ErrorResult(fmt.Sprintf("invalid from time: %v", err))
	}
	toTime, hasTo, err := parseHistoryTimeBound(stringArg(args, "to"), true)
	if err != nil {
		return ErrorResult(fmt.Sprintf("invalid to time: %v", err))
	}

	limit := intArg(args, "limit", defaultHistoryLimit)
	if limit <= 0 {
		limit = defaultHistoryLimit
	}
	if limit > maxHistoryLimit {
		limit = maxHistoryLimit
	}

	terms := parseHistoryTerms(query)
	sessions, err := t.listSessionFiles()
	if err != nil {
		logger.ErrorCF("tools", "Failed to list sessions for history tool", map[string]any{
			"dir":   t.sessionsDir,
			"error": err.Error(),
		})
		return ErrorResult(fmt.Sprintf("failed to read history directory: %v", err))
	}

	logger.DebugCF("tools", "History query", map[string]any{
		"query":         query,
		"who":           who,
		"channel":       channelFilter,
		"session":       sessionFilter,
		"include_tools": includeTools,
		"limit":         limit,
		"files":         len(sessions),
	})

	var entries []historyEntry
	for _, sf := range sessions {
		if !matchesChannelFilter(sf.channel, channelFilter) {
			continue
		}
		if sessionFilter != "" && !matchesSessionFilter(sf, sessionFilter) {
			continue
		}
		// Quick skip if session's last update is strictly before `from` (when known).
		if hasFrom && !sf.updatedAt.IsZero() && sf.updatedAt.Before(fromTime) {
			continue
		}

		fileEntries := scanSessionFile(sf, terms, who, fromTime, hasFrom, toTime, hasTo, includeTools)
		entries = append(entries, fileEntries...)
	}

	if len(entries) == 0 {
		return NewToolResult("没有找到匹配的历史记录。")
	}

	if len(terms) > 0 {
		// Rank by matched term share (desc), then newest first.
		sort.Slice(entries, func(i, j int) bool {
			if entries[i].matchScore != entries[j].matchScore {
				return entries[i].matchScore > entries[j].matchScore
			}
			if !entries[i].timestamp.Equal(entries[j].timestamp) {
				return entries[i].timestamp.After(entries[j].timestamp)
			}
			return entries[i].line > entries[j].line
		})
		if len(entries) > limit {
			entries = entries[:limit]
		}
	} else {
		// Read mode: newest `limit` entries, then displayed in chronological order.
		sort.Slice(entries, func(i, j int) bool {
			if !entries[i].timestamp.Equal(entries[j].timestamp) {
				return entries[i].timestamp.After(entries[j].timestamp)
			}
			if entries[i].sessionStem != entries[j].sessionStem {
				return entries[i].sessionStem > entries[j].sessionStem
			}
			return entries[i].line > entries[j].line
		})
		if len(entries) > limit {
			entries = entries[:limit]
		}
		// Reverse into chronological order for natural reading.
		for l, r := 0, len(entries)-1; l < r; l, r = l+1, r-1 {
			entries[l], entries[r] = entries[r], entries[l]
		}
	}

	var sb strings.Builder
	if len(terms) > 0 {
		fmt.Fprintf(&sb, "共找到 %d 条匹配记录（可用 around_session + around_line 读取上下文）：\n", len(entries))
	} else {
		fmt.Fprintf(&sb, "最近 %d 条记录（按时间正序）：\n", len(entries))
	}
	for _, e := range entries {
		ts := "未知时间"
		if !e.timestamp.IsZero() {
			ts = e.timestamp.Local().Format("2006-01-02 15:04")
		}
		snippet := formatHistorySnippet(e.text, e.matchPos, maxSnippetRunes)
		fmt.Fprintf(&sb, "- [%s] [%s] (%s:%d) %s: %s\n", ts, e.channel, e.sessionStem, e.line, e.role, snippet)
	}
	return NewToolResult(strings.TrimRight(sb.String(), "\n"))
}

func (t *HistoryTool) readAround(stem string, targetLine, radius int, includeTools bool) *ToolResult {
	// Prevent directory traversal.
	cleanStem := filepath.Base(strings.TrimSuffix(stem, ".jsonl"))
	if cleanStem == "" || cleanStem == "." || cleanStem == ".." || strings.ContainsAny(cleanStem, `/\`) {
		return ErrorResult("invalid around_session")
	}

	sessions, err := t.listSessionFiles()
	if err != nil {
		return ErrorResult(fmt.Sprintf("failed to list sessions: %v", err))
	}
	var target *historySessionFile
	for i := range sessions {
		if sessions[i].stem == cleanStem || sessions[i].key == stem {
			target = &sessions[i]
			break
		}
	}
	if target == nil {
		return ErrorResult(fmt.Sprintf("session %q not found", stem))
	}

	f, err := os.Open(target.jsonlPath)
	if err != nil {
		return ErrorResult(fmt.Sprintf("failed to open session: %v", err))
	}
	defer f.Close()

	minLine := targetLine - radius
	if minLine < 1 {
		minLine = 1
	}
	maxLine := targetLine + radius

	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 64*1024), maxHistoryLineBytes)

	var sb strings.Builder
	fmt.Fprintf(&sb, "会话 %s [%s] 第 %d-%d 行上下文：\n", target.stem, target.channel, minLine, maxLine)
	lineNum := 0
	found := 0
	for scanner.Scan() {
		raw := scanner.Bytes()
		if len(raw) == 0 {
			continue
		}
		lineNum++
		if lineNum < minLine {
			continue
		}
		if lineNum > maxLine {
			break
		}
		var msg providers.Message
		if err := json.Unmarshal(raw, &msg); err != nil {
			continue
		}
		text, role, ok := renderHistoryMessage(msg, includeTools)
		if !ok {
			continue
		}
		ts := ""
		if msg.CreatedAt != nil && !msg.CreatedAt.IsZero() {
			ts = msg.CreatedAt.Local().Format("2006-01-02 15:04")
		}
		marker := " "
		if lineNum == targetLine {
			marker = ">"
		}
		// Give full text on radius==0 (single-line expand), bounded text otherwise.
		display := text
		if radius > 0 {
			display = formatHistorySnippet(text, -1, 600)
		} else {
			display = formatHistorySnippet(text, -1, 4000)
		}
		fmt.Fprintf(&sb, "%s #%d [%s] %s: %s\n", marker, lineNum, ts, role, display)
		found++
	}
	if found == 0 {
		return NewToolResult("该行号附近没有可显示的消息。")
	}
	return NewToolResult(strings.TrimRight(sb.String(), "\n"))
}

func (t *HistoryTool) listSessionFiles() ([]historySessionFile, error) {
	entries, err := os.ReadDir(t.sessionsDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}

	var files []historySessionFile
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".jsonl") {
			continue
		}
		stem := strings.TrimSuffix(entry.Name(), ".jsonl")
		jsonlPath := filepath.Join(t.sessionsDir, entry.Name())

		sf := historySessionFile{
			stem:      stem,
			jsonlPath: jsonlPath,
			key:       stem,
		}
		if info, statErr := entry.Info(); statErr == nil {
			sf.updatedAt = info.ModTime()
		}

		metaPath := filepath.Join(t.sessionsDir, stem+".meta.json")
		if metaData, readErr := os.ReadFile(metaPath); readErr == nil {
			var meta historySessionMeta
			if json.Unmarshal(metaData, &meta) == nil {
				if strings.TrimSpace(meta.Key) != "" {
					sf.key = meta.Key
				}
				if !meta.UpdatedAt.IsZero() {
					sf.updatedAt = meta.UpdatedAt
				}
				sf.channel = classifySessionChannel(stem, meta)
			}
		}
		if sf.channel == "" {
			sf.channel = classifySessionChannel(stem, historySessionMeta{Key: sf.key})
		}
		files = append(files, sf)
	}

	sort.Slice(files, func(i, j int) bool {
		return files[i].updatedAt.After(files[j].updatedAt)
	})
	return files, nil
}

func classifySessionChannel(stem string, meta historySessionMeta) string {
	lowerStem := strings.ToLower(stem)
	lowerKey := strings.ToLower(meta.Key)
	if lowerStem == "wake_events" ||
		strings.HasPrefix(lowerStem, "agent_cron-") ||
		strings.HasPrefix(lowerKey, "agent:cron-") ||
		strings.Contains(lowerStem, "heartbeat") {
		return "wake"
	}

	var scope historyScope
	if len(meta.Scope) > 0 && json.Unmarshal(meta.Scope, &scope) == nil {
		ch := strings.ToLower(strings.TrimSpace(scope.Channel))
		for _, dim := range scope.Dimensions {
			if strings.HasPrefix(strings.ToLower(strings.TrimSpace(dim.ID)), "voice-") {
				return "voice"
			}
		}
		switch ch {
		case "qq":
			return "qq"
		case "voice":
			return "voice"
		case "pico":
			for _, alias := range meta.Aliases {
				if strings.Contains(strings.ToLower(alias), "voice-") {
					return "voice"
				}
			}
			return "web"
		}
	}

	for _, alias := range meta.Aliases {
		low := strings.ToLower(alias)
		if strings.Contains(low, "voice-") {
			return "voice"
		}
		if strings.Contains(low, ":qq:") {
			return "qq"
		}
		if strings.Contains(low, ":pico:") {
			return "web"
		}
	}
	if strings.Contains(lowerKey, "voice-") || strings.Contains(lowerStem, "voice-") {
		return "voice"
	}
	if strings.Contains(lowerKey, ":qq:") {
		return "qq"
	}
	return "web"
}

func matchesChannelFilter(channel, filter string) bool {
	if filter == "" || filter == "all" {
		return true
	}
	return channel == filter
}

func matchesSessionFilter(sf historySessionFile, filter string) bool {
	return sf.stem == filter || sf.key == filter
}

func parseHistoryTerms(query string) []string {
	if query == "" {
		return nil
	}
	fields := strings.Fields(query)
	seen := make(map[string]struct{}, len(fields))
	terms := make([]string, 0, len(fields))
	for _, f := range fields {
		t := strings.ToLower(strings.TrimSpace(f))
		if t == "" {
			continue
		}
		if utf8.RuneCountInString(t) > maxHistoryTermLen {
			t = string([]rune(t)[:maxHistoryTermLen])
		}
		if _, dup := seen[t]; dup {
			continue
		}
		seen[t] = struct{}{}
		terms = append(terms, t)
		if len(terms) >= maxHistoryTerms {
			break
		}
	}
	return terms
}

func parseHistoryTimeBound(raw string, isEnd bool) (time.Time, bool, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}, false, nil
	}
	loc := time.Local
	layouts := []string{
		"2006-01-02 15:04:05",
		"2006-01-02 15:04",
		time.RFC3339,
	}
	for _, layout := range layouts {
		if ts, err := time.ParseInLocation(layout, raw, loc); err == nil {
			return ts, true, nil
		}
	}
	if ts, err := time.ParseInLocation("2006-01-02", raw, loc); err == nil {
		if isEnd {
			return ts.Add(24*time.Hour - time.Nanosecond), true, nil
		}
		return ts, true, nil
	}
	return time.Time{}, false, fmt.Errorf("expected YYYY-MM-DD or 'YYYY-MM-DD HH:MM', got %q", raw)
}

func scanSessionFile(
	sf historySessionFile,
	terms []string,
	who string,
	fromTime time.Time,
	hasFrom bool,
	toTime time.Time,
	hasTo bool,
	includeTools bool,
) []historyEntry {
	f, err := os.Open(sf.jsonlPath)
	if err != nil {
		return nil
	}
	defer f.Close()

	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 64*1024), maxHistoryLineBytes)

	var matches []historyEntry
	lineNum := 0
	for scanner.Scan() {
		raw := scanner.Bytes()
		if len(raw) == 0 {
			continue
		}
		lineNum++

		msg, err := memory.DecodeTranscriptMessage(raw)
		if err != nil {
			continue
		}

		ts := sf.updatedAt
		if msg.CreatedAt != nil && !msg.CreatedAt.IsZero() {
			ts = *msg.CreatedAt
		}
		if hasFrom && !ts.IsZero() && ts.Before(fromTime) {
			continue
		}
		if hasTo && !ts.IsZero() && ts.After(toTime) {
			continue
		}

		text, role, ok := renderHistoryMessage(msg, includeTools)
		if !ok {
			continue
		}
		var sender, senderID string
		if msg.Chat != nil {
			sender, senderID = msg.Chat.Sender, msg.Chat.SenderID
		}
		if who != "" && who != msg.Role &&
			!strings.Contains(strings.ToLower(role), who) &&
			!strings.Contains(strings.ToLower(sender), who) &&
			!strings.Contains(strings.ToLower(senderID), who) {
			continue
		}
		if sender != "" {
			role = sender
		}

		score := 1.0
		matchPos := -1
		if len(terms) > 0 {
			lower := strings.ToLower(text)
			matched := 0
			for _, term := range terms {
				if idx := strings.Index(lower, term); idx >= 0 {
					matched++
					if matchPos < 0 || idx < matchPos {
						matchPos = idx
					}
				}
			}
			if matched == 0 {
				continue
			}
			score = float64(matched) / float64(len(terms))
		}

		matches = append(matches, historyEntry{
			sessionStem: sf.stem,
			channel:     sf.channel,
			line:        lineNum,
			role:        role,
			timestamp:   ts,
			text:        text,
			matchScore:  score,
			matchPos:    matchPos,
		})
	}
	return matches
}

func renderHistoryMessage(msg providers.Message, includeTools bool) (text, role string, ok bool) {
	if !includeTools && (msg.Role == "user" || msg.Role == "assistant") {
		for _, attachment := range msg.Attachments {
			if name := strings.TrimSpace(attachment.Filename); name != "" {
				msg.Content += "\n[附件: " + name + "]"
			}
		}
	}
	switch msg.Role {
	case "user":
		if includeTools {
			return "", "", false
		}
		content := strings.TrimSpace(msg.Content)
		// Strip legacy voice rule suffix if present in historical logs.
		if idx := strings.Index(content, "\n[语音规则]\n"); idx >= 0 {
			content = strings.TrimSpace(content[:idx])
		}
		return content, "主人", content != ""

	case "assistant":
		if includeTools {
			if len(msg.ToolCalls) == 0 {
				return "", "", false
			}
			parts := make([]string, 0, len(msg.ToolCalls))
			for _, tc := range msg.ToolCalls {
				name := tc.Name
				args := ""
				if tc.Function != nil {
					if name == "" {
						name = tc.Function.Name
					}
					args = tc.Function.Arguments
				}
				parts = append(parts, fmt.Sprintf("%s(%s)", name, args))
			}
			return "调用工具: " + strings.Join(parts, "; "), "tool_call", true
		}
		if len(msg.ToolCalls) > 0 {
			return "", "", false
		}
		content := strings.TrimSpace(msg.Content)
		if content == "" {
			return "", "", false
		}
		return content, "爱丽丝", true

	case "tool":
		if !includeTools {
			return "", "", false
		}
		content := strings.TrimSpace(msg.Content)
		if content == "" {
			return "", "", false
		}
		return content, "tool_result", true

	default:
		return "", "", false
	}
}

func formatHistorySnippet(text string, matchBytePos int, maxRunes int) string {
	clean := strings.Join(strings.Fields(text), " ")
	runes := []rune(clean)
	if len(runes) <= maxRunes {
		return clean
	}
	if matchBytePos <= 0 {
		return string(runes[:maxRunes]) + "…"
	}
	// Convert approximate byte offset into rune offset safely.
	if matchBytePos > len(text) {
		matchBytePos = len(text)
	}
	matchRune := utf8.RuneCountInString(text[:matchBytePos])
	start := matchRune - 40
	if start < 0 {
		start = 0
	}
	if start+maxRunes > len(runes) {
		start = len(runes) - maxRunes
		if start < 0 {
			start = 0
		}
	}
	end := start + maxRunes
	if end > len(runes) {
		end = len(runes)
	}
	prefix := ""
	suffix := ""
	if start > 0 {
		prefix = "…"
	}
	if end < len(runes) {
		suffix = "…"
	}
	return prefix + string(runes[start:end]) + suffix
}

func stringArg(args map[string]any, key string) string {
	v, _ := args[key].(string)
	return v
}

func boolArg(args map[string]any, key string, def bool) bool {
	switch v := args[key].(type) {
	case bool:
		return v
	case string:
		low := strings.ToLower(strings.TrimSpace(v))
		if low == "true" || low == "1" {
			return true
		}
		if low == "false" || low == "0" {
			return false
		}
	}
	return def
}

func intArg(args map[string]any, key string, def int) int {
	switch v := args[key].(type) {
	case int:
		return v
	case int64:
		return int(v)
	case float64:
		return int(v)
	}
	return def
}
