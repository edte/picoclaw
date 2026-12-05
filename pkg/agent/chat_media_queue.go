package agent

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/sipeed/picoclaw/pkg/bus"
	"github.com/sipeed/picoclaw/pkg/config"
	"github.com/sipeed/picoclaw/pkg/fileutil"
	"github.com/sipeed/picoclaw/pkg/logger"
	"github.com/sipeed/picoclaw/pkg/media"
	"github.com/sipeed/picoclaw/pkg/providers"
	"github.com/sipeed/picoclaw/pkg/tools"
)

type queuedChatMedia struct {
	Message bus.OutboundMediaMessage `json:"message"`
	Content string                   `json:"content"`
	Sending bool                     `json:"sending,omitempty"`
}

func (al *AgentLoop) queueLargeQQAttachment(ctx context.Context, msg bus.OutboundMediaMessage, content string) error {
	if msg.Channel != "qq" || msg.SessionKey == "" || msg.Channel != tools.ToolChannel(ctx) ||
		msg.ChatID != tools.ToolChatID(ctx) || al.mediaStore == nil {
		return nil
	}
	large := false
	for _, part := range msg.Parts {
		if !media.IsChatFile(part.Ref) {
			return nil
		}
		path, err := al.mediaStore.Resolve(part.Ref)
		if err != nil {
			return err
		}
		info, err := os.Stat(path)
		if err != nil {
			return err
		}
		large = large || info.Size() > 5<<20
	}
	if !large {
		return nil
	}
	if _, ok := al.channelManager.GetChannel("qq"); !ok {
		return fmt.Errorf("QQ channel is unavailable")
	}
	dir := filepath.Join(config.GetHome(), "outbox", "qq-media")
	entries, _ := filepath.Glob(filepath.Join(dir, "*.json"))
	if len(entries) >= 32 {
		return fmt.Errorf("QQ file queue is full")
	}
	path := filepath.Join(dir, fmt.Sprintf("%019d-%s.json", time.Now().UnixNano(), rand.Text()))
	if err := saveQueuedChatMedia(path, queuedChatMedia{Message: msg, Content: content}); err != nil {
		return err
	}
	return tools.ErrMediaQueued
}

func saveQueuedChatMedia(path string, item queuedChatMedia) error {
	data, err := json.Marshal(item)
	if err != nil {
		return err
	}
	return fileutil.WriteFileAtomic(path, data, 0o600)
}

func (al *AgentLoop) runChatMediaQueue(ctx context.Context) {
	type delivery struct{ chat string }
	done := make(chan delivery, 2)
	active := make(map[string]bool)
	dir := filepath.Join(config.GetHome(), "outbox", "qq-media")
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		if al.channelManager != nil && len(active) < cap(done) {
			_, connected := al.channelManager.GetChannel("qq")
			if connected {
				files, _ := filepath.Glob(filepath.Join(dir, "*.json"))
				for _, path := range files {
					data, err := os.ReadFile(path)
					var item queuedChatMedia
					if err != nil || json.Unmarshal(data, &item) != nil || item.Message.Channel != "qq" || active[item.Message.ChatID] {
						continue
					}
					agent, ok := al.GetRegistry().GetAgent(item.Message.AgentID)
					if !ok {
						continue
					}
					active[item.Message.ChatID] = true
					go func() {
						al.processQueuedChatMedia(ctx, agent, path, item)
						done <- delivery{chat: item.Message.ChatID}
					}()
					if len(active) == cap(done) {
						break
					}
				}
			}
		}
		select {
		case <-ctx.Done():
			return
		case outcome := <-done:
			delete(active, outcome.chat)
		case <-ticker.C:
		}
	}
}

func (al *AgentLoop) processQueuedChatMedia(ctx context.Context, agent *AgentInstance, path string, item queuedChatMedia) {
	msg := item.Message
	if item.Sending {
		al.recordQueuedMediaFailure(agent, msg, "the gateway restarted during delivery; QQ may have received the attachment")
	} else {
		item.Sending = true
		if err := saveQueuedChatMedia(path, item); err != nil {
			logger.ErrorCF("agent", "Cannot start QQ file delivery", map[string]any{"error": err.Error()})
			return
		}
		sendCtx, cancel := context.WithTimeout(tools.WithToolContext(ctx, msg.Channel, msg.ChatID), 10*time.Minute)
		_, err := al.deliverChatAttachments(sendCtx, agent, msg, item.Content)
		cancel()
		if ctx.Err() != nil && err != nil {
			return // Leave the sending marker for restart recovery.
		}
		if err != nil {
			al.recordQueuedMediaFailure(agent, msg, err.Error())
		}
	}
	if err := os.Remove(path); err != nil {
		logger.ErrorCF("agent", "Could not remove finished QQ file queue item", map[string]any{"error": err.Error()})
	}
}

func (al *AgentLoop) recordQueuedMediaFailure(agent *AgentInstance, msg bus.OutboundMediaMessage, reason string) {
	text := "QQ attachment delivery was not confirmed: " + reason
	agent.Sessions.AddFullMessage(msg.SessionKey, providers.Message{
		Role: "assistant", Content: text, Chat: &providers.ChatMessage{By: "program"},
	})
	logger.WarnCF("agent", text, map[string]any{"channel": msg.Channel, "chat_id": msg.ChatID})
}
