package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sipeed/picoclaw/pkg/config"
)

func TestWorkspaceSettingsSaveAndRead(t *testing.T) {
	mux, workspace := newWorkspaceSettingsTest(t)
	for _, tc := range []struct {
		id       string
		filename string
	}{
		{id: "soul", filename: "SOUL.md"},
		{id: "agent", filename: "AGENT.md"},
		{id: "user", filename: "USER.md"},
		{id: "memory", filename: "memory/MEMORY.md"},
		{id: "voice", filename: "VOICE.md"},
	} {
		t.Run(tc.id, func(t *testing.T) {
			url := "/api/workspace/settings/" + tc.id
			setting := requestWorkspaceSetting(t, mux, http.MethodGet, url, "")
			if setting.Filename != tc.filename || setting.Content != "" || setting.Revision == "" {
				t.Fatalf("unexpected empty setting: %+v", setting)
			}

			content := "# 测试\n\n用中文回答。\n"
			write := workspaceSettingUpdate{Content: &content, Revision: setting.Revision}
			saved := requestWorkspaceSetting(t, mux, http.MethodPut, url, marshalWorkspaceUpdate(t, write))
			if saved.Content != content || saved.Revision == setting.Revision {
				t.Fatalf("unexpected saved setting: %+v", saved)
			}

			onDisk, err := os.ReadFile(filepath.Join(workspace, filepath.FromSlash(tc.filename)))
			if err != nil || string(onDisk) != content {
				t.Fatalf("saved file = %q, error = %v", onDisk, err)
			}

			empty := ""
			clear := workspaceSettingUpdate{Content: &empty, Revision: saved.Revision}
			requestWorkspaceSetting(t, mux, http.MethodPut, url, marshalWorkspaceUpdate(t, clear))
			if loaded := requestWorkspaceSetting(t, mux, http.MethodGet, url, ""); loaded.Content != "" {
				t.Fatalf("cleared setting = %+v", loaded)
			}
		})
	}
}

func TestWorkspaceSettingsStaleRevision(t *testing.T) {
	mux, workspace := newWorkspaceSettingsTest(t)
	legacyPath := filepath.Join(workspace, "AGENTS.md")
	if err := os.WriteFile(legacyPath, []byte("existing rules"), 0o600); err != nil {
		t.Fatal(err)
	}

	const url = "/api/workspace/settings/agent"
	legacy := requestWorkspaceSetting(t, mux, http.MethodGet, url, "")
	if legacy.Filename != "AGENTS.md" || legacy.Content != "existing rules" {
		t.Fatalf("legacy workspace file was not loaded: %+v", legacy)
	}

	staleContent := "my saved rules"
	update := workspaceSettingUpdate{Content: &staleContent, Revision: legacy.Revision}
	requestWorkspaceSetting(t, mux, http.MethodPut, url, marshalWorkspaceUpdate(t, update))
	stored, err := os.ReadFile(legacyPath)
	if err != nil || string(stored) != staleContent {
		t.Fatalf("legacy file = %q, error = %v", stored, err)
	}
	newRevision := requestWorkspaceSetting(t, mux, http.MethodGet, url, "")

	// PicoClaw now reads AGENT.md even though the legacy file still exists.
	currentPath := filepath.Join(workspace, "AGENT.md")
	if err := os.WriteFile(currentPath, stored, 0o600); err != nil {
		t.Fatal(err)
	}
	update.Revision = newRevision.Revision
	response := httptest.NewRecorder()
	mux.ServeHTTP(response, httptest.NewRequest(
		http.MethodPut, url, strings.NewReader(marshalWorkspaceUpdate(t, update)),
	))
	if response.Code != http.StatusConflict {
		t.Fatalf("status = %d, want %d", response.Code, http.StatusConflict)
	}
	if actual := requestWorkspaceSetting(t, mux, http.MethodGet, url, ""); actual.Filename != "AGENT.md" {
		t.Fatalf("expected AGENT.md, got %+v", actual)
	}
}

func TestWorkspaceSettingsRefusesInvalidFiles(t *testing.T) {
	mux, workspace := newWorkspaceSettingsTest(t)
	for _, tc := range []struct {
		method string
		url    string
		body   string
		status int
	}{
		{http.MethodGet, "/api/workspace/settings/config.json", "", http.StatusNotFound},
		{http.MethodGet, "/api/workspace/settings/memory%2FMEMORY.md", "", http.StatusNotFound},
		{http.MethodPut, "/api/workspace/settings/soul", `{"revision":"value"}`, http.StatusBadRequest},
		{http.MethodPut, "/api/workspace/settings/soul", `{"revision":"value","content":"` + strings.Repeat("a", maxWorkspaceSettingBytes+1) + `"}`, http.StatusRequestEntityTooLarge},
	} {
		response := httptest.NewRecorder()
		mux.ServeHTTP(response, httptest.NewRequest(tc.method, tc.url, strings.NewReader(tc.body)))
		if response.Code != tc.status {
			t.Errorf("%s %s status = %d, want %d", tc.method, tc.url, response.Code, tc.status)
		}
	}

	outside := t.TempDir()
	outsideFile := filepath.Join(outside, "MEMORY.md")
	if err := os.WriteFile(outsideFile, []byte("outside the workspace"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(workspace, "memory")); err != nil {
		t.Skipf("could not create test symlink: %v", err)
	}
	response := httptest.NewRecorder()
	mux.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/workspace/settings/memory", nil))
	if response.Code != http.StatusInternalServerError || strings.Contains(response.Body.String(), "outside the workspace") {
		t.Fatalf("refused symlink response = %d %q", response.Code, response.Body.String())
	}
}

func newWorkspaceSettingsTest(t *testing.T) (*http.ServeMux, string) {
	t.Helper()
	workspace := t.TempDir()
	configPath := filepath.Join(t.TempDir(), "config.json")
	cfg := config.DefaultConfig()
	cfg.Agents.Defaults.Workspace = workspace
	if err := config.SaveConfig(configPath, cfg); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	NewHandler(configPath).RegisterRoutes(mux)
	return mux, workspace
}

func requestWorkspaceSetting(t *testing.T, mux *http.ServeMux, method, url, body string) workspaceSetting {
	t.Helper()
	response := httptest.NewRecorder()
	mux.ServeHTTP(response, httptest.NewRequest(method, url, strings.NewReader(body)))
	if response.Code != http.StatusOK {
		t.Fatalf("%s %s status = %d: %s", method, url, response.Code, response.Body.String())
	}
	var setting workspaceSetting
	if err := json.Unmarshal(response.Body.Bytes(), &setting); err != nil {
		t.Fatal(err)
	}
	return setting
}

func marshalWorkspaceUpdate(t *testing.T, update workspaceSettingUpdate) string {
	t.Helper()
	body, err := json.Marshal(update)
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}
