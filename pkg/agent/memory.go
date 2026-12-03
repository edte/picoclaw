// PicoClaw - Ultra-lightweight personal AI agent
// Inspired by and based on nanobot: https://github.com/HKUDS/nanobot
// License: MIT
//
// Copyright (c) 2026 PicoClaw contributors

package agent

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/sipeed/picoclaw/pkg/fileutil"
)

const (
	// defaultMemoryMaxTokens caps injected MEMORY.md content so long-term memory
	// stays concise and never crowds out conversation context (inspired by max).
	defaultMemoryMaxTokens = 2500
	// defaultMemoryMaxFileBytes guards against accidentally reading huge files.
	defaultMemoryMaxFileBytes = 256 * 1024
	// defaultDailyNotesMaxTokens caps recent daily notes injected into volatile context.
	defaultDailyNotesMaxTokens = 1000
	// memoryWarnPercent triggers a self-tidying reminder once MEMORY.md reaches 80% of cap.
	memoryWarnPercent = 80
)

// MemoryStore manages persistent memory for the agent.
// - Long-term memory: memory/MEMORY.md
// - Daily notes: memory/YYYYMM/YYYYMMDD.md
type MemoryStore struct {
	workspace  string
	memoryDir  string
	memoryFile string
}

// NewMemoryStore creates a new MemoryStore with the given workspace path.
// It ensures the memory directory exists.
func NewMemoryStore(workspace string) *MemoryStore {
	memoryDir := filepath.Join(workspace, "memory")
	memoryFile := filepath.Join(memoryDir, "MEMORY.md")

	// Ensure memory directory exists
	os.MkdirAll(memoryDir, 0o755)

	return &MemoryStore{
		workspace:  workspace,
		memoryDir:  memoryDir,
		memoryFile: memoryFile,
	}
}

// getTodayFile returns the path to today's daily note file (memory/YYYYMM/YYYYMMDD.md).
func (ms *MemoryStore) getTodayFile() string {
	today := time.Now().Format("20060102") // YYYYMMDD
	monthDir := today[:6]                  // YYYYMM
	filePath := filepath.Join(ms.memoryDir, monthDir, today+".md")
	return filePath
}

// ReadLongTerm reads the long-term memory (MEMORY.md).
// Returns empty string if the file doesn't exist.
func (ms *MemoryStore) ReadLongTerm() string {
	if data, err := os.ReadFile(ms.memoryFile); err == nil {
		return string(data)
	}
	return ""
}

// WriteLongTerm writes content to the long-term memory file (MEMORY.md).
func (ms *MemoryStore) WriteLongTerm(content string) error {
	// Use unified atomic write utility with explicit sync for flash storage reliability.
	// Using 0o600 (owner read/write only) for secure default permissions.
	return fileutil.WriteFileAtomic(ms.memoryFile, []byte(content), 0o600)
}

// ReadToday reads today's daily note.
// Returns empty string if the file doesn't exist.
func (ms *MemoryStore) ReadToday() string {
	todayFile := ms.getTodayFile()
	if data, err := os.ReadFile(todayFile); err == nil {
		return string(data)
	}
	return ""
}

// AppendToday appends content to today's daily note.
// If the file doesn't exist, it creates a new file with a date header.
func (ms *MemoryStore) AppendToday(content string) error {
	todayFile := ms.getTodayFile()

	// Ensure month directory exists
	monthDir := filepath.Dir(todayFile)
	if err := os.MkdirAll(monthDir, 0o755); err != nil {
		return err
	}

	var existingContent string
	if data, err := os.ReadFile(todayFile); err == nil {
		existingContent = string(data)
	}

	var newContent string
	if existingContent == "" {
		// Add header for new day
		header := fmt.Sprintf("# %s\n\n", time.Now().Format("2006-01-02"))
		newContent = header + content
	} else {
		// Append to existing content
		newContent = existingContent + "\n" + content
	}

	// Use unified atomic write utility with explicit sync for flash storage reliability.
	return fileutil.WriteFileAtomic(todayFile, []byte(newContent), 0o600)
}

// GetRecentDailyNotes returns daily notes from the last N days.
// Contents are joined with "---" separator.
func (ms *MemoryStore) GetRecentDailyNotes(days int) string {
	var sb strings.Builder
	first := true

	for i := range days {
		date := time.Now().AddDate(0, 0, -i)
		dateStr := date.Format("20060102") // YYYYMMDD
		monthDir := dateStr[:6]            // YYYYMM
		filePath := filepath.Join(ms.memoryDir, monthDir, dateStr+".md")

		if data, err := os.ReadFile(filePath); err == nil {
			if !first {
				sb.WriteString("\n\n---\n\n")
			}
			sb.Write(data)
			first = false
		}
	}

	return sb.String()
}

// estimateMemoryTokens approximates token count for mixed CJK/Latin markdown text.
// CJK runes map to ~1 token each; non-CJK runes map to ~0.25 tokens each.
func estimateMemoryTokens(s string) int {
	total := utf8.RuneCountInString(s)
	if total == 0 {
		return 0
	}
	cjk := 0
	for _, r := range s {
		if r >= 0x2E80 && r <= 0x9FFF || r >= 0xF900 && r <= 0xFAFF || r >= 0xAC00 && r <= 0xD7AF {
			cjk++
		}
	}
	tokens := cjk + (total-cjk+3)/4
	if tokens < 1 {
		return 1
	}
	return tokens
}

// truncateMarkdownByTokens keeps whole lines that fit within maxTokens.
func truncateMarkdownByTokens(text string, maxTokens int) (kept string, truncated bool) {
	if maxTokens <= 0 || estimateMemoryTokens(text) <= maxTokens {
		return text, false
	}
	lines := strings.Split(text, "\n")
	var out []string
	used := 0
	for _, line := range lines {
		lineTokens := estimateMemoryTokens(line) + 1
		if used+lineTokens > maxTokens && len(out) > 0 {
			truncated = true
			break
		}
		out = append(out, line)
		used += lineTokens
	}
	return strings.Join(out, "\n"), truncated
}

// GetMemoryContext returns formatted memory context for the agent prompt.
// Includes long-term memory (with token budget + 80% self-tidying reminder)
// and recent daily notes.
func (ms *MemoryStore) GetMemoryContext() string {
	return ms.GetMemoryContextWithBudget(defaultMemoryMaxTokens)
}

// GetMemoryContextWithBudget returns formatted memory context bounded to maxTokens
// for MEMORY.md, appending a self-tidying reminder when usage hits >= 80%.
func (ms *MemoryStore) GetMemoryContextWithBudget(maxTokens int) string {
	if maxTokens <= 0 {
		maxTokens = defaultMemoryMaxTokens
	}

	var longTerm string
	var longTermNote string
	if info, err := os.Stat(ms.memoryFile); err == nil {
		if info.Size() > defaultMemoryMaxFileBytes {
			longTermNote = fmt.Sprintf(
				"[记忆警告：MEMORY.md 超过 %d KiB 上限，本次未加载；请尽快精简整理并拆分细节到子文件。]",
				defaultMemoryMaxFileBytes/1024,
			)
		} else {
			raw := strings.TrimSpace(ms.ReadLongTerm())
			if raw != "" {
				tokens := estimateMemoryTokens(raw)
				pct := tokens * 100 / maxTokens
				if tokens > maxTokens {
					kept, _ := truncateMarkdownByTokens(raw, maxTokens)
					longTerm = kept
					longTermNote = fmt.Sprintf(
						"[记忆容量超限：MEMORY.md 约 %d/%d tokens（已截断后续行），请主动合并重复条目、删除过期内容或将细节拆到 memory/ 子文件。]",
						tokens, maxTokens,
					)
				} else {
					longTerm = raw
					if pct >= memoryWarnPercent {
						longTermNote = fmt.Sprintf(
							"[记忆容量提醒：MEMORY.md 已使用 %d%%（约 %d/%d tokens），请在合适时机合并重复项、清理过期记录以保持精简。]",
							pct, tokens, maxTokens,
						)
					}
				}
			}
		}
	}

	recentNotes := strings.TrimSpace(ms.GetRecentDailyNotes(3))
	recentTruncated := false
	if recentNotes != "" {
		recentNotes, recentTruncated = truncateMarkdownByTokens(recentNotes, defaultDailyNotesMaxTokens)
	}

	if longTerm == "" && longTermNote == "" && recentNotes == "" {
		return ""
	}

	var sb strings.Builder

	if longTerm != "" || longTermNote != "" {
		sb.WriteString("## Long-term Memory\n\n")
		if longTerm != "" {
			sb.WriteString(longTerm)
		}
		if longTermNote != "" {
			if longTerm != "" {
				sb.WriteString("\n\n")
			}
			sb.WriteString(longTermNote)
		}
	}

	if recentNotes != "" {
		if sb.Len() > 0 {
			sb.WriteString("\n\n---\n\n")
		}
		sb.WriteString("## Recent Daily Notes\n\n")
		sb.WriteString(recentNotes)
		if recentTruncated {
			sb.WriteString("\n\n[近期每日笔记较长，已截断；需要完整内容可用 read_file 查看对应日期文件。]")
		}
	}

	return sb.String()
}
