package qq

import (
	"net/http"
	"strings"

	"github.com/tencent-connect/botgo/openapi"
	"github.com/tencent-connect/botgo/token"

	"github.com/sipeed/picoclaw/pkg/bus"
	"github.com/sipeed/picoclaw/pkg/channels"
	"github.com/sipeed/picoclaw/pkg/config"
)

func init() {
	// BotGo v0.2.1 sets the client auth scheme after Resty has copied it to
	// the request. Fix the header at BotGo's final request filter.
	openapi.RegisterReqFilter("picoclaw-qq-auth-scheme", func(req *http.Request, _ *http.Response) error {
		switch req.URL.Hostname() {
		case "api.sgroup.qq.com", "sandbox.api.sgroup.qq.com":
			if accessToken, ok := strings.CutPrefix(req.Header.Get("Authorization"), "Bearer "); ok && accessToken != "" {
				req.Header.Set("Authorization", token.TypeQQBot+" "+accessToken)
			}
		}
		return nil
	})

	channels.RegisterFactory(
		config.ChannelQQ,
		func(channelName, channelType string, cfg *config.Config, b *bus.MessageBus) (channels.Channel, error) {
			bc := cfg.Channels[channelName]
			decoded, err := bc.GetDecoded()
			if err != nil {
				return nil, err
			}
			c, ok := decoded.(*config.QQSettings)
			if !ok {
				return nil, channels.ErrSendFailed
			}
			return NewQQChannel(bc, c, b)
		},
	)
}
