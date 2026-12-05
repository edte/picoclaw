package agent

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/sipeed/picoclaw/pkg/bus"
	"github.com/sipeed/picoclaw/pkg/channels"
	"github.com/sipeed/picoclaw/pkg/channels/pico"
	"github.com/sipeed/picoclaw/pkg/constants"
	"github.com/sipeed/picoclaw/pkg/logger"
	"github.com/sipeed/picoclaw/pkg/providers"
	"github.com/sipeed/picoclaw/pkg/session"
	"github.com/sipeed/picoclaw/pkg/tools"
)

const chatWakeSourceKey = "alice_wake_source"

func (al *AgentLoop) notifyShellJob(ctx context.Context, origin bus.InboundContext, sessionKey, text string) error {
	if constants.IsInternalChannel(origin.Channel) {
		return nil
	}
	if origin.Raw == nil {
		origin.Raw = make(map[string]string)
	}
	origin.Raw[chatWakeSourceKey] = tools.ShellToolName
	return al.bus.PublishInbound(ctx, bus.InboundMessage{
		Context: origin, SessionKey: sessionKey,
		Content: "[System: async:shell] " + al.GetConfig().FilterSensitiveData(text),
	})
}

func chatMessageMetadata(inbound *bus.InboundContext, displayName string) *providers.ChatMessage {
	if inbound == nil {
		return nil
	}
	if inbound.Raw[chatWakeSourceKey] != "" {
		return &providers.ChatMessage{By: "system"}
	}
	if inbound.MessageID == "" && inbound.SenderID == "" && displayName == "" && inbound.ReplyToMessageID == "" {
		return nil
	}
	return &providers.ChatMessage{
		ID: inbound.MessageID, Sender: displayName, SenderID: inbound.SenderID, ReplyTo: inbound.ReplyToMessageID,
		QuoteID: inbound.ReplyHandles["qq_message_ref"],
	}
}

func (al *AgentLoop) changeChatMessage(ctx context.Context, agent *AgentInstance, action, id, text string) error {
	channel, chatID, sessionKey := tools.ToolChannel(ctx), tools.ToolChatID(ctx), tools.ToolSessionKey(ctx)
	if al.channelManager == nil || sessionKey == "" {
		return fmt.Errorf("chat is unavailable")
	}
	ch, ok := al.channelManager.GetChannel(channel)
	if !ok {
		return fmt.Errorf("channel %s is unavailable", channel)
	}
	var err error
	if action == "recall_message" {
		deleter, ok := ch.(channels.MessageDeleter)
		if !ok {
			return fmt.Errorf("channel %s does not support recalling messages", channel)
		}
		err = deleter.DeleteMessage(ctx, chatID, id)
	} else {
		editor, ok := ch.(channels.MessageEditor)
		if !ok {
			return fmt.Errorf("channel %s does not support editing messages", channel)
		}
		err = editor.EditMessage(ctx, chatID, id, text)
	}
	if err != nil && !(channel == "pico" && errors.Is(err, channels.ErrSendFailed)) {
		return err
	}
	agent.Sessions.AddFullMessage(sessionKey, providers.Message{
		Role: "assistant", Content: text,
		Chat: &providers.ChatMessage{ID: id, By: "program", Operation: action},
	})
	return nil
}

func (al *AgentLoop) muteChatMember(ctx context.Context, member string, seconds int) (*time.Time, error) {
	if al.channelManager == nil || tools.ToolChannel(ctx) != "qq" {
		return nil, fmt.Errorf("muting is supported in QQ groups")
	}
	ch, _ := al.channelManager.GetChannel("qq")
	mute, ok := ch.(interface {
		MuteMember(context.Context, string, string, int) (*time.Time, error)
	})
	if !ok {
		return nil, fmt.Errorf("QQ moderation is unavailable")
	}
	return mute.MuteMember(ctx, tools.ToolChatID(ctx), member, seconds)
}

func (al *AgentLoop) wakeCurrentChat(ctx context.Context, text string) error {
	channel, chatID := tools.ToolChannel(ctx), tools.ToolChatID(ctx)
	sessionKey := tools.ToolSessionKey(ctx)
	if channel == "" || chatID == "" || sessionKey == "" || constants.IsInternalChannel(channel) {
		return fmt.Errorf("wake requires a connected chat")
	}
	scope := tools.ToolSessionScope(ctx)
	inbound := bus.InboundContext{
		Channel: channel, ChatID: chatID, SenderID: "async:wake",
		ChatType: inferChatTypeFromSessionScope(scope),
		Raw:      map[string]string{chatWakeSourceKey: "wake"},
	}
	if scope != nil {
		inbound.Account = scope.Account
	}
	return al.bus.PublishInbound(ctx, bus.InboundMessage{
		Context: inbound, SessionKey: sessionKey, Content: "[System: async:wake] " + text,
	})
}

func (al *AgentLoop) sayInCurrentChat(
	ctx context.Context,
	agent *AgentInstance,
	text, replyTo string,
) ([]string, error) {
	channel, chatID := tools.ToolChannel(ctx), tools.ToolChatID(ctx)
	if channel == "" || chatID == "" {
		return nil, fmt.Errorf("no active chat")
	}
	sender, ok := al.channelManager.(interface {
		SendMessageWithIDs(context.Context, bus.OutboundMessage) ([]channels.SentMessagePart, error)
	})
	if !ok {
		return nil, fmt.Errorf("direct chat delivery is unavailable")
	}
	agentID, sessionKey, scope := outboundTurnMetadata(
		tools.ToolAgentID(ctx), tools.ToolSessionKey(ctx), tools.ToolSessionScope(ctx),
	)
	msg := bus.OutboundMessage{
		Channel:          channel,
		ChatID:           chatID,
		AgentID:          agentID,
		SessionKey:       sessionKey,
		Scope:            scope,
		Context:          bus.NewOutboundContext(channel, chatID, replyTo),
		Content:          text,
		ReplyToMessageID: replyTo,
	}
	parts, err := sender.SendMessageWithIDs(ctx, msg)
	var ids []string
	for _, part := range parts {
		ids = append(ids, part.IDs...)
		if sessionKey != "" {
			chat := &providers.ChatMessage{By: "program", ReplyTo: replyTo}
			if len(part.IDs) > 0 {
				chat.ID = part.IDs[0]
			}
			agent.Sessions.AddFullMessage(sessionKey, providers.Message{
				Role: "assistant", Content: part.Content, Chat: chat,
			})
		}
	}
	return ids, err
}

func reactInPicoChat(ctx context.Context, agent *AgentInstance, ch *pico.PicoChannel, chatID, messageID string) error {
	sessionKey := tools.ToolSessionKey(ctx)
	if tools.ToolChannel(ctx) != ch.Name() || tools.ToolChatID(ctx) != chatID || sessionKey == "" {
		return fmt.Errorf("Pico reactions require the current chat")
	}
	store, ok := agent.Sessions.(*session.JSONLBackend)
	if !ok {
		return fmt.Errorf("chat reaction storage is unavailable")
	}
	const emoji = "👍"
	if err := store.SetChatReaction(sessionKey, messageID, emoji); err != nil {
		return err
	}
	if err := ch.BroadcastMessageReaction(chatID, messageID, emoji); err != nil {
		logger.DebugCF("pico", "Chat reaction saved without live delivery", map[string]any{
			"chat_id": chatID, "message_id": messageID, "error": err.Error(),
		})
	}
	return nil
}
