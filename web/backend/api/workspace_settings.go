package api

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path"
	"unicode/utf8"

	"github.com/sipeed/picoclaw/pkg/config"
	"github.com/sipeed/picoclaw/pkg/logger"
)

const maxWorkspaceSettingBytes = 1 << 20

var workspaceSettingFiles = map[string]string{
	"soul":   "SOUL.md",
	"agent":  "AGENT.md",
	"user":   "USER.md",
	"memory": "memory/MEMORY.md",
	"voice":  "VOICE.md",
}

type workspaceSetting struct {
	Filename string `json:"filename"`
	Content  string `json:"content"`
	Revision string `json:"revision"`
}

type workspaceSettingUpdate struct {
	Content  *string `json:"content"`
	Revision string  `json:"revision"`
}

func (h *Handler) handleWorkspaceSetting(w http.ResponseWriter, r *http.Request) {
	filename, allowed := workspaceSettingFiles[r.PathValue("id")]
	if !allowed {
		http.NotFound(w, r)
		return
	}

	var update workspaceSettingUpdate
	if r.Method == http.MethodPut {
		// A JSON escape sequence can use six bytes for one content byte.
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 6*maxWorkspaceSettingBytes+1024))
		var limitError *http.MaxBytesError
		if errors.As(err, &limitError) {
			http.Error(w, "Setting file is too large", http.StatusRequestEntityTooLarge)
			return
		}
		if err != nil || json.Unmarshal(body, &update) != nil || update.Content == nil || update.Revision == "" {
			http.Error(w, "Expected setting content and revision", http.StatusBadRequest)
			return
		}
		if len(*update.Content) > maxWorkspaceSettingBytes {
			http.Error(w, "Setting file is too large", http.StatusRequestEntityTooLarge)
			return
		}

		h.workspaceMu.Lock()
		defer h.workspaceMu.Unlock()
	}

	cfg, err := config.LoadConfig(h.configPath)
	if err != nil {
		workspaceSettingError(w, filename, err)
		return
	}

	root, err := os.OpenRoot(cfg.WorkspacePath())
	if err != nil {
		workspaceSettingError(w, filename, err)
		return
	}
	defer root.Close()

	setting, mode, err := readWorkspaceSetting(root, filename)
	if err != nil {
		workspaceSettingError(w, filename, err)
		return
	}

	if update.Content != nil {
		if update.Revision != setting.Revision {
			http.Error(w, "Setting file changed since it was opened", http.StatusConflict)
			return
		}
		if *update.Content != setting.Content {
			if err := writeWorkspaceSetting(root, setting.Filename, *update.Content, mode); err != nil {
				workspaceSettingError(w, setting.Filename, err)
				return
			}
			setting.Content = *update.Content
			setting.Revision = workspaceSettingRevision(root, setting.Filename, "file", setting.Content)
			logger.DebugCF("workspace", "Saved workspace setting", map[string]any{"file": setting.Filename})
		}
	}

	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(setting)
}

func readWorkspaceSetting(root *os.Root, filename string) (workspaceSetting, fs.FileMode, error) {
	info, err := root.Lstat(filename)
	if errors.Is(err, fs.ErrNotExist) && filename == "AGENT.md" {
		legacy, legacyErr := root.Lstat("AGENTS.md")
		if !errors.Is(legacyErr, fs.ErrNotExist) {
			filename, info, err = "AGENTS.md", legacy, legacyErr
		}
	}

	setting := workspaceSetting{Filename: filename}
	if errors.Is(err, fs.ErrNotExist) {
		setting.Revision = workspaceSettingRevision(root, filename, "missing", "")
		return setting, 0o600, nil
	}
	if err != nil {
		return setting, 0, err
	}
	if !info.Mode().IsRegular() {
		return setting, 0, fmt.Errorf("%s is not a regular file", filename)
	}

	file, err := root.Open(filename)
	if err != nil {
		return setting, 0, err
	}
	defer file.Close()

	data, err := io.ReadAll(io.LimitReader(file, maxWorkspaceSettingBytes+1))
	if err != nil {
		return setting, 0, err
	}
	if len(data) > maxWorkspaceSettingBytes || !utf8.Valid(data) {
		return setting, 0, fmt.Errorf("%s must be UTF-8 text at most %d bytes", filename, maxWorkspaceSettingBytes)
	}
	setting.Content = string(data)
	setting.Revision = workspaceSettingRevision(root, filename, "file", setting.Content)
	return setting, info.Mode().Perm(), nil
}

func workspaceSettingRevision(root *os.Root, filename, state, content string) string {
	input := root.Name() + "\x00" + filename + "\x00" + state + "\x00" + content
	return fmt.Sprintf("%x", sha256.Sum256([]byte(input)))
}

func writeWorkspaceSetting(root *os.Root, filename, content string, mode fs.FileMode) error {
	dir := path.Dir(filename)
	if err := root.MkdirAll(dir, 0o700); err != nil {
		return err
	}

	// Use a temporary file in the same directory so readers see the old or new file.
	temp := path.Join(dir, ".setting-"+rand.Text())
	file, err := root.OpenFile(temp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	defer root.Remove(temp)
	defer file.Close()

	if _, err := file.WriteString(content); err != nil {
		return err
	}
	if err := file.Sync(); err != nil {
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	if err := root.Rename(temp, filename); err != nil {
		return err
	}
	if parent, err := root.Open(dir); err == nil {
		_ = parent.Sync()
		_ = parent.Close()
	}
	return nil
}

func workspaceSettingError(w http.ResponseWriter, filename string, err error) {
	logger.ErrorCF("workspace", "Could not read or save workspace setting", map[string]any{
		"file": filename, "error": err,
	})
	http.Error(w, "Could not read or save workspace setting", http.StatusInternalServerError)
}
