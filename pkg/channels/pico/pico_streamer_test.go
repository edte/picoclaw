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

func TestPicoStreamer_EmitsStreamingAndFinalFlags(t *testing.T) {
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

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "?session_id=voice-stream-1"
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, http.Header{"Authorization": []string{"Bearer test-token"}})
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()

	deadline := time.Now().Add(2 * time.Second)
	for ch.currentConnCount() < 1 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if got := ch.currentConnCount(); got != 1 {
		t.Fatalf("conn count = %d, want 1", got)
	}

	streamer, err := ch.BeginStream(context.Background(), "pico:voice-stream-1")
	if err != nil {
		t.Fatalf("BeginStream: %v", err)
	}

	if err := streamer.Update(context.Background(), "第一句。"); err != nil {
		t.Fatalf("Update 1: %v", err)
	}
	// Finalize with identical content must still emit a final frame so streaming
	// clients (such as open-xiaoai-bridge) know the stream has completed.
	if err := streamer.Finalize(context.Background(), "第一句。"); err != nil {
		t.Fatalf("Finalize: %v", err)
	}

	readMsg := func() PicoMessage {
		t.Helper()
		_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
		var msg PicoMessage
		if err := conn.ReadJSON(&msg); err != nil {
			t.Fatalf("ReadJSON: %v", err)
		}
		return msg
	}

	first := readMsg()
	second := readMsg()

	if first.Type != TypeMessageCreate {
		t.Fatalf("first.Type = %q, want %q", first.Type, TypeMessageCreate)
	}
	if first.Payload["streaming"] != true || first.Payload["final"] != false {
		t.Fatalf("first flags = streaming:%v final:%v, want true/false", first.Payload["streaming"], first.Payload["final"])
	}
	if second.Type != TypeMessageUpdate {
		t.Fatalf("second.Type = %q, want %q", second.Type, TypeMessageUpdate)
	}
	if second.Payload["streaming"] != false || second.Payload["final"] != true {
		t.Fatalf("second flags = streaming:%v final:%v, want false/true", second.Payload["streaming"], second.Payload["final"])
	}
	if second.Payload[PayloadKeyContent] != "第一句。" {
		t.Fatalf("second content = %v, want %q", second.Payload[PayloadKeyContent], "第一句。")
	}
}
