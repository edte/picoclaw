package qq

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/sipeed/picoclaw/pkg/channels"
	"github.com/tencent-connect/botgo/dto"
)

var qqMarkdownMention = regexp.MustCompile(`<qqbot-at-user id="([a-zA-Z0-9_-]+)" />`)

func qqReplyHandles(event *dto.WSPayload) map[string]string {
	if event == nil {
		return nil
	}
	var data struct {
		Body struct {
			MessageIndex json.RawMessage `json:"msg_idx"`
			RefIndex     json.RawMessage `json:"ref_idx"`
		} `json:"d"`
	}
	if json.Unmarshal(event.RawMessage, &data) != nil {
		return nil
	}
	for _, raw := range []json.RawMessage{data.Body.MessageIndex, data.Body.RefIndex} {
		if id := strings.Trim(string(raw), `"`); id != "" && id != "null" {
			return map[string]string{"qq_message_ref": id}
		}
	}
	return nil
}

func (c *QQChannel) DeleteMessage(ctx context.Context, chatID, messageID string) error {
	if !c.IsRunning() {
		return channels.ErrNotRunning
	}
	endpoint := c.chatEndpoint(c.getChatKind(chatID), chatID)
	_, err := c.api.Transport(ctx, http.MethodDelete, endpoint+"/messages/"+url.PathEscape(messageID), nil)
	return err
}

func (c *QQChannel) MuteMember(ctx context.Context, chatID, member string, seconds int) (*time.Time, error) {
	if !c.IsRunning() {
		return nil, channels.ErrNotRunning
	}
	if c.getChatKind(chatID) != "group" || member == "" || seconds < 0 || seconds > 30*24*60*60 {
		return nil, fmt.Errorf("QQ mute requires a group member and a duration from 0 to 30 days")
	}
	endpoint := c.chatEndpoint("group", chatID) + "/restrict_chat_setting"
	op, expiry := "del", ""
	var until *time.Time
	if seconds > 0 {
		op = "add"
		body, err := c.api.Transport(ctx, http.MethodGet, endpoint, nil)
		if err != nil {
			return nil, err
		}
		var muted struct {
			Members []struct {
				ID string `json:"member_openid"`
			} `json:"members"`
		}
		if err := json.Unmarshal(body, &muted); err != nil {
			return nil, err
		}
		for _, previous := range muted.Members {
			if previous.ID == member {
				op = "update"
				break
			}
		}
		when := time.Now().In(time.FixedZone("CST", 8*60*60)).Add(time.Duration(seconds) * time.Second)
		until, expiry = &when, when.Format(time.RFC3339)
	}
	_, err := c.api.Transport(ctx, http.MethodPost, endpoint, map[string]any{
		"members": []map[string]string{{"op": op, "member_openid": member, "mute_expire_at": expiry}},
	})
	return until, err
}
