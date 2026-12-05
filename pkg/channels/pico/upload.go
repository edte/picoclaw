package pico

import (
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/sipeed/picoclaw/pkg/config"
	"github.com/sipeed/picoclaw/pkg/media"
)

const (
	maxUploadFiles   = 4
	maxUploadCaption = 64 * 1024
)

func (c *PicoChannel) handleAttachmentSend(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !c.IsRunning() {
		http.Error(w, "channel not running", http.StatusServiceUnavailable)
		return
	}
	if !c.authenticate(r) || !c.IsAllowedSender(picoUserSender()) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	store, ok := c.GetMediaStore().(*media.FileMediaStore)
	if !ok || !store.KeepsChatFiles() {
		http.Error(w, "attachment storage unavailable", http.StatusServiceUnavailable)
		return
	}

	sessionID := strings.TrimSpace(r.URL.Query().Get("session_id"))
	if sessionID == "" || len(sessionID) > 128 || strings.ContainsAny(sessionID, "/\\") {
		http.Error(w, "invalid session_id", http.StatusBadRequest)
		return
	}
	id := strings.TrimSpace(r.URL.Query().Get("message_id"))
	if len(id) > 128 {
		http.Error(w, "invalid message_id", http.StatusBadRequest)
		return
	}

	const fileLimit = config.DefaultMaxMediaSize
	r.Body = http.MaxBytesReader(w, r.Body, maxUploadFiles*fileLimit+2*maxUploadCaption)
	reader, err := r.MultipartReader()
	if err != nil {
		http.Error(w, "expected a multipart attachment message", http.StatusBadRequest)
		return
	}
	var refs []string
	var attachments []map[string]any
	accepted := false
	defer func() {
		if !accepted {
			for _, ref := range refs {
				_ = store.RemoveChatFile(ref)
			}
		}
	}()

	var content string
	for {
		part, err := reader.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			writeUploadError(w, err)
			return
		}
		switch part.FormName() {
		case "content":
			caption, err := io.ReadAll(io.LimitReader(part, maxUploadCaption+1))
			if err != nil {
				writeUploadError(w, err)
				return
			}
			if len(caption) > maxUploadCaption {
				http.Error(w, "caption is too long", http.StatusRequestEntityTooLarge)
				return
			}
			content = string(caption)
		case "file":
			if len(refs) == maxUploadFiles {
				http.Error(w, "at most four attachments per message", http.StatusBadRequest)
				return
			}
			ref, meta, err := store.SaveChatFile(part, part.FileName(), fileLimit)
			if err != nil {
				writeUploadError(w, err)
				return
			}
			refs = append(refs, ref)
			attachmentURL, _ := picoDownloadURLForRef(ref)
			attachments = append(attachments, map[string]any{
				"type":         picoInferAttachmentType(meta.Filename, meta.ContentType),
				"url":          attachmentURL,
				"filename":     meta.Filename,
				"content_type": meta.ContentType,
			})
		default:
			http.Error(w, "unexpected upload field", http.StatusBadRequest)
			return
		}
	}
	if len(refs) == 0 {
		http.Error(w, "attachment is required", http.StatusBadRequest)
		return
	}
	if r.Context().Err() != nil {
		return
	}
	c.receiveChatMessage(sessionID, id, "", content, refs, attachments)
	accepted = true
	w.WriteHeader(http.StatusNoContent)
}

func writeUploadError(w http.ResponseWriter, err error) {
	var maxErr *http.MaxBytesError
	if errors.Is(err, media.ErrChatFileTooLarge) || errors.As(err, &maxErr) {
		http.Error(w, "attachment exceeds the 20 MiB limit", http.StatusRequestEntityTooLarge)
		return
	}
	http.Error(w, "could not read or store attachment", http.StatusBadRequest)
}
