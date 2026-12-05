package pico

import (
	"bytes"
	"context"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/sipeed/picoclaw/pkg/bus"
	"github.com/sipeed/picoclaw/pkg/config"
	"github.com/sipeed/picoclaw/pkg/media"
)

func TestPicoAttachmentUploadAndDownload(t *testing.T) {
	msgBus := bus.NewMessageBus()
	cfg := &config.PicoSettings{}
	cfg.SetToken("test-token")
	ch, err := NewPicoChannel(&config.Channel{Type: config.ChannelPico, Enabled: true}, cfg, msgBus)
	require.NoError(t, err)
	dir := t.TempDir()
	ch.SetMediaStore(media.NewFileMediaStore().WithChatFiles(dir))
	require.NoError(t, ch.Start(context.Background()))
	t.Cleanup(func() { _ = ch.Stop(context.Background()) })

	for _, tc := range []struct {
		files  int
		token  string
		status int
	}{
		{1, "", http.StatusUnauthorized},
		{5, "test-token", http.StatusBadRequest},
		{1, "test-token", http.StatusNoContent},
	} {
		var body bytes.Buffer
		writer := multipart.NewWriter(&body)
		require.NoError(t, writer.WriteField("content", "A test attachment"))
		for range tc.files {
			part, err := writer.CreateFormFile("file", "sample.mp4")
			require.NoError(t, err)
			_, err = part.Write([]byte("\x00\x00\x00\x18ftypisom\x00\x00\x00\x00isommp42"))
			require.NoError(t, err)
		}
		require.NoError(t, writer.Close())
		req := httptest.NewRequest(http.MethodPost, "/pico/send?session_id=upload&message_id=upload-1", &body)
		req.Header.Set("Content-Type", writer.FormDataContentType())
		req.Header.Set("Authorization", "Bearer "+tc.token)
		rec := httptest.NewRecorder()
		ch.ServeHTTP(rec, req)
		require.Equal(t, tc.status, rec.Code, rec.Body.String())
		entries, err := os.ReadDir(dir)
		require.NoError(t, err)
		if tc.status != http.StatusNoContent {
			require.Empty(t, entries)
		}
	}

	select {
	case inbound := <-msgBus.InboundChan():
		require.Equal(t, "upload-1", inbound.MessageID)
		require.Equal(t, "A test attachment", inbound.Content)
		require.Len(t, inbound.Media, 1)
		ch.SetMediaStore(media.NewFileMediaStore().WithChatFiles(dir))
		req := httptest.NewRequest(http.MethodGet, "/pico/media/"+strings.TrimPrefix(inbound.Media[0], "media://"), nil)
		req.Header.Set("Authorization", "Bearer test-token")
		req.Header.Set("Range", "bytes=4-7")
		rec := httptest.NewRecorder()
		ch.ServeHTTP(rec, req)
		require.Equal(t, http.StatusPartialContent, rec.Code)
		require.Equal(t, "video/mp4", rec.Header().Get("Content-Type"))
		require.Contains(t, rec.Header().Get("Content-Disposition"), "inline")
		require.Equal(t, "ftyp", rec.Body.String())
	case <-time.After(time.Second):
		t.Fatal("expected attachment message on the inbound bus")
	}
}
