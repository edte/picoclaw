package media

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/google/uuid"
)

const chatFilePrefix = "media://chat-"

var ErrChatFileTooLarge = errors.New("chat attachment exceeds the size limit")

// WithChatFiles enables attachments that remain available across gateway restarts.
// Call it before sharing the store with channels and tools.
func (s *FileMediaStore) WithChatFiles(dir string) *FileMediaStore {
	s.chatFilesDir = dir
	return s
}

func (s *FileMediaStore) KeepsChatFiles() bool { return s.chatFilesDir != "" }

func IsChatFile(ref string) bool {
	return strings.HasPrefix(ref, chatFilePrefix)
}

// SaveChatFile streams an attachment into a new directory with its metadata.
func (s *FileMediaStore) SaveChatFile(r io.Reader, filename string, limit int64) (string, MediaMeta, error) {
	if !s.KeepsChatFiles() {
		return "", MediaMeta{}, errors.New("chat attachment storage is unavailable")
	}
	filename = filepath.Base(strings.ReplaceAll(strings.TrimSpace(filename), "\\", "/"))
	if filename == "." || filename == ".." || filename == "/" {
		return "", MediaMeta{}, errors.New("invalid attachment filename")
	}

	reader := bufio.NewReader(r)
	header, err := reader.Peek(512)
	if err != nil && !errors.Is(err, io.EOF) {
		return "", MediaMeta{}, err
	}
	if len(header) == 0 {
		return "", MediaMeta{}, errors.New("chat attachment is empty")
	}
	contentType := http.DetectContentType(header)
	if contentType == "application/octet-stream" {
		if extType := mime.TypeByExtension(filepath.Ext(filename)); extType != "" {
			contentType = extType
		}
	}
	meta := MediaMeta{Filename: filename, ContentType: contentType}

	ref := chatFilePrefix + uuid.NewString()
	dir, err := s.chatFileDir(ref)
	if err != nil {
		return "", MediaMeta{}, err
	}
	if err := os.MkdirAll(s.chatFilesDir, 0o700); err != nil {
		return "", MediaMeta{}, err
	}
	if err := os.Mkdir(dir, 0o700); err != nil {
		return "", MediaMeta{}, err
	}
	kept := false
	defer func() {
		if !kept {
			_ = os.RemoveAll(dir)
		}
	}()

	file, err := os.OpenFile(chatFilePayload(dir, filename), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", MediaMeta{}, err
	}
	written, writeErr := io.Copy(file, io.LimitReader(reader, limit+1))
	closeErr := file.Close()
	if writeErr != nil || closeErr != nil {
		return "", MediaMeta{}, errors.Join(writeErr, closeErr)
	}
	if written > limit {
		return "", MediaMeta{}, ErrChatFileTooLarge
	}
	data, err := json.Marshal(meta)
	if err != nil {
		return "", MediaMeta{}, err
	}
	if err := os.WriteFile(filepath.Join(dir, "meta.json"), data, 0o600); err != nil {
		return "", MediaMeta{}, err
	}
	kept = true
	return ref, meta, nil
}

func (s *FileMediaStore) RemoveChatFile(ref string) error {
	dir, err := s.chatFileDir(ref)
	if err != nil {
		return err
	}
	return os.RemoveAll(dir)
}

func (s *FileMediaStore) resolveChatFile(ref string) (string, MediaMeta, error) {
	dir, err := s.chatFileDir(ref)
	if err != nil {
		return "", MediaMeta{}, err
	}
	data, err := os.ReadFile(filepath.Join(dir, "meta.json"))
	if err != nil {
		return "", MediaMeta{}, err
	}
	var meta MediaMeta
	if err := json.Unmarshal(data, &meta); err != nil {
		return "", MediaMeta{}, err
	}
	return chatFilePayload(dir, meta.Filename), meta, nil
}

func (s *FileMediaStore) chatFileDir(ref string) (string, error) {
	id, ok := strings.CutPrefix(ref, chatFilePrefix)
	if !s.KeepsChatFiles() || !ok || len(id) != 36 || uuid.Validate(id) != nil {
		return "", fmt.Errorf("invalid chat attachment reference %q", ref)
	}
	return filepath.Join(s.chatFilesDir, id), nil
}

func chatFilePayload(dir, filename string) string {
	ext := filepath.Ext(filename)
	if len(ext) > 16 {
		ext = ""
	}
	return filepath.Join(dir, "content"+ext)
}
