package memory

import (
	"context"
	"strings"
	"time"

	"github.com/sipeed/picoclaw/pkg/providers"
)

const WakeEventsSessionKey = "wake_events"

// RecordWakeEvent appends a proactive wake event (cron job or heartbeat alert)
// to the dedicated append-only wake_events timeline under sessionsDir so future
// turns across any channel can discover what was proactively announced via the
// `history` tool (inspired by HCHogan/max's wakes-are-rows design).
func RecordWakeEvent(sessionsDir, source, channel, chatID, summary, content string) error {
	sessionsDir = strings.TrimSpace(sessionsDir)
	content = strings.TrimSpace(content)
	if sessionsDir == "" || content == "" {
		return nil
	}

	store, err := NewJSONLStore(sessionsDir)
	if err != nil {
		return err
	}
	defer store.Close()

	var header strings.Builder
	header.WriteString("[主动唤醒")
	if src := strings.TrimSpace(source); src != "" {
		header.WriteString(" | ")
		header.WriteString(src)
	}
	if ch := strings.TrimSpace(channel); ch != "" {
		header.WriteString(" -> ")
		header.WriteString(ch)
		if id := strings.TrimSpace(chatID); id != "" {
			header.WriteString(":")
			header.WriteString(id)
		}
	}
	header.WriteString("]")
	if title := strings.TrimSpace(summary); title != "" {
		header.WriteString(" ")
		header.WriteString(title)
		header.WriteString("\n")
	} else {
		header.WriteString(" ")
	}

	now := time.Now()
	msg := providers.Message{
		Role:      "assistant",
		Content:   header.String() + content,
		CreatedAt: &now,
	}
	return store.AddFullMessage(context.Background(), WakeEventsSessionKey, msg)
}
