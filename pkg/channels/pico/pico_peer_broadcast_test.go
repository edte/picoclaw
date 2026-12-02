package pico

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/sipeed/picoclaw/pkg/bus"
	"github.com/sipeed/picoclaw/pkg/config"
)

func TestHandleMessageSend_BroadcastsUserMessageToSessionPeersOnly(t *testing.T) {
	msgBus := bus.NewMessageBus()
	bc := &config.Channel{Type: config.ChannelPico, Enabled: true}
	cfg := &config.PicoSettings{MaxConnections: 4}
	cfg.SetToken("test-token")
	ch, err := NewPicoChannel(bc, cfg, msgBus)
	if err != nil {
		t.Fatalf("NewPicoChannel: %v", err)
	}
	ch.ctx = context.Background()
	ch.SetRunning(true)

	srv := httptest.NewServer(http.HandlerFunc(ch.handleWebSocket))
	defer srv.Close()

	dial := func(sessionID string) *websocket.Conn {
		t.Helper()
		wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "?session_id=" + sessionID
		headers := http.Header{"Authorization": []string{"Bearer test-token"}}
		conn, _, err := websocket.DefaultDialer.Dial(wsURL, headers)
		if err != nil {
			t.Fatalf("dial %s: %v", sessionID, err)
		}
		t.Cleanup(func() { _ = conn.Close() })
		return conn
	}

	sender := dial("voice-1")
	watcher := dial("voice-1")
	other := dial("voice-2")

	// Wait until all 3 connections are registered.
	deadline := time.Now().Add(2 * time.Second)
	for ch.currentConnCount() < 3 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if got := ch.currentConnCount(); got != 3 {
		t.Fatalf("conn count = %d, want 3", got)
	}

	if err := sender.WriteJSON(PicoMessage{
		Type: TypeMessageSend,
		ID:   "voice-msg-1",
		Payload: map[string]any{
			PayloadKeyContent: "明天天气怎么样",
		},
	}); err != nil {
		t.Fatalf("sender write: %v", err)
	}

	_ = watcher.SetReadDeadline(time.Now().Add(2 * time.Second))
	var got PicoMessage
	if err := watcher.ReadJSON(&got); err != nil {
		t.Fatalf("watcher read: %v", err)
	}
	if got.Type != TypeMessageUser {
		t.Fatalf("watcher type = %q, want %q", got.Type, TypeMessageUser)
	}
	if got.SessionID != "voice-1" {
		t.Fatalf("watcher session_id = %q, want voice-1", got.SessionID)
	}
	if got.Payload[PayloadKeyContent] != "明天天气怎么样" {
		t.Fatalf("watcher content = %v, want 明天天气怎么样", got.Payload[PayloadKeyContent])
	}

	// Sender and unrelated session should NOT receive the peer broadcast.
	for name, conn := range map[string]*websocket.Conn{"sender": sender, "other": other} {
		_ = conn.SetReadDeadline(time.Now().Add(150 * time.Millisecond))
		var unexpected PicoMessage
		if err := conn.ReadJSON(&unexpected); err == nil {
			t.Fatalf("%s unexpectedly received %+v", name, unexpected)
		}
	}
}
