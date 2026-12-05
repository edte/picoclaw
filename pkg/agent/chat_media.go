package agent

import (
	"context"
	"strings"

	"github.com/sipeed/picoclaw/pkg/bus"
	"github.com/sipeed/picoclaw/pkg/media"
	"github.com/sipeed/picoclaw/pkg/providers"
	"github.com/sipeed/picoclaw/pkg/tools"
)

func chatAttachmentMetadata(store media.MediaStore, refs []string) []providers.Attachment {
	var attachments []providers.Attachment
	if store == nil {
		return nil
	}
	for _, ref := range refs {
		if !media.IsChatFile(ref) {
			continue
		}
		_, meta, err := store.ResolveWithMeta(ref)
		if err != nil {
			continue
		}
		kind := "file"
		if prefix, _, ok := strings.Cut(meta.ContentType, "/"); ok {
			switch prefix {
			case "image", "audio", "video":
				kind = prefix
			}
		}
		attachments = append(attachments, providers.Attachment{
			Type: kind, Ref: ref, Filename: meta.Filename, ContentType: meta.ContentType,
		})
	}
	return attachments
}

func (al *AgentLoop) sendChatAttachments(
	ctx context.Context,
	agent *AgentInstance,
	msg bus.OutboundMediaMessage,
	content string,
) error {
	sender, ok := al.channelManager.(interface {
		SendMediaWithIDs(context.Context, bus.OutboundMediaMessage) ([]string, error)
	})
	if !ok {
		return al.channelManager.SendMedia(ctx, msg)
	}
	ids, err := sender.SendMediaWithIDs(ctx, msg)
	if err != nil {
		return err
	}
	if msg.SessionKey == "" || msg.Channel != tools.ToolChannel(ctx) || msg.ChatID != tools.ToolChatID(ctx) {
		return nil
	}
	chat := &providers.ChatMessage{By: "program", ReplyTo: msg.Context.ReplyToMessageID}
	if len(ids) == 1 {
		chat.ID = ids[0]
	}
	attachments := make([]providers.Attachment, 0, len(msg.Parts))
	for _, part := range msg.Parts {
		attachments = append(attachments, providers.Attachment{
			Type: part.Type, Ref: part.Ref, Filename: part.Filename, ContentType: part.ContentType,
		})
	}
	agent.Sessions.AddFullMessage(msg.SessionKey, providers.Message{
		Role: "assistant", Content: content, Chat: chat, Attachments: attachments,
	})
	return nil
}
