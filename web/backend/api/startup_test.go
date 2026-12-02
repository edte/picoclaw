package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sipeed/picoclaw/web/backend/launcherconfig"
)

func TestBootAutoStartRoutes(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, ".start-on-boot")
	t.Setenv(bootAutoStartMarkerEnv, marker)
	mux := http.NewServeMux()
	NewHandler(filepath.Join(dir, "config.json")).registerStartupRoutes(mux)

	for _, step := range []struct {
		name    string
		method  string
		body    string
		enabled bool
	}{
		{name: "initial", method: http.MethodGet},
		{name: "enable", method: http.MethodPut, body: `{"enabled":true}`, enabled: true},
		{name: "enable again", method: http.MethodPut, body: `{"enabled":true}`, enabled: true},
		{name: "read enabled", method: http.MethodGet, enabled: true},
		{name: "disable", method: http.MethodPut, body: `{"enabled":false}`},
		{name: "disable again", method: http.MethodPut, body: `{"enabled":false}`},
	} {
		t.Run(step.name, func(t *testing.T) {
			res := httptest.NewRecorder()
			mux.ServeHTTP(res, httptest.NewRequest(step.method, "/api/system/autostart", strings.NewReader(step.body)))
			if res.Code != http.StatusOK {
				t.Fatalf("status = %d, body = %s", res.Code, res.Body)
			}
			var status autoStartResponse
			if err := json.Unmarshal(res.Body.Bytes(), &status); err != nil {
				t.Fatal(err)
			}
			if !status.Supported || status.Mode != "boot" || status.Enabled != step.enabled {
				t.Fatalf("status = %+v, want boot mode with enabled = %v", status, step.enabled)
			}
			_, err := os.Stat(marker)
			if step.enabled && err != nil || !step.enabled && !os.IsNotExist(err) {
				t.Fatalf("marker stat error = %v, enabled = %v", err, step.enabled)
			}
		})
	}
}

func TestBootAutoStartReportsWriteFailure(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(bootAutoStartMarkerEnv, filepath.Join(dir, "missing", ".start-on-boot"))
	mux := http.NewServeMux()
	NewHandler(filepath.Join(dir, "config.json")).registerStartupRoutes(mux)

	res := httptest.NewRecorder()
	mux.ServeHTTP(res, httptest.NewRequest(http.MethodPut, "/api/system/autostart", strings.NewReader(`{"enabled":true}`)))
	if res.Code != http.StatusInternalServerError || !strings.Contains(res.Body.String(), "Failed to update startup setting") {
		t.Fatalf("status = %d, body = %s", res.Code, res.Body)
	}
}

func TestResolveLaunchCommandUsesConfigFileDefaults(t *testing.T) {
	configPath := filepath.Join(t.TempDir(), "config.json")
	h := NewHandler(configPath)

	// Persist non-default launcher options to ensure resolveLaunchCommand does not
	// pin them into autostart args.
	launcherPath := launcherconfig.PathForAppConfig(configPath)
	if err := launcherconfig.Save(launcherPath, launcherconfig.Config{
		Port:   19999,
		Public: true,
	}); err != nil {
		t.Fatalf("launcherconfig.Save() error = %v", err)
	}

	exePath, args, err := h.resolveLaunchCommand()
	if err != nil {
		t.Fatalf("resolveLaunchCommand() error = %v", err)
	}
	if exePath == "" {
		t.Fatal("resolveLaunchCommand() returned empty executable path")
	}
	if len(args) != 2 {
		t.Fatalf("args len = %d, want 2 (got %v)", len(args), args)
	}
	if args[0] != "-no-browser" {
		t.Fatalf("args[0] = %q, want %q", args[0], "-no-browser")
	}
	if args[1] != configPath {
		t.Fatalf("args[1] = %q, want %q", args[1], configPath)
	}
	for _, arg := range args {
		if arg == "-port" || arg == "-public" {
			t.Fatalf("autostart args should not pin network flags, got %v", args)
		}
	}
}

func TestResolveLaunchCommandIncludesDebugFlagWhenEnabled(t *testing.T) {
	configPath := filepath.Join(t.TempDir(), "config.json")
	h := NewHandler(configPath)
	h.SetDebug(true)

	_, args, err := h.resolveLaunchCommand()
	if err != nil {
		t.Fatalf("resolveLaunchCommand() error = %v", err)
	}
	if len(args) != 3 {
		t.Fatalf("args len = %d, want 3 (got %v)", len(args), args)
	}
	if args[0] != "-no-browser" {
		t.Fatalf("args[0] = %q, want %q", args[0], "-no-browser")
	}
	if args[1] != "-d" {
		t.Fatalf("args[1] = %q, want %q", args[1], "-d")
	}
	if args[2] != configPath {
		t.Fatalf("args[2] = %q, want %q", args[2], configPath)
	}
}

func TestBuildDarwinPlistIncludesRunAtLoad(t *testing.T) {
	plist := buildDarwinPlist("/tmp/picoclaw-web", []string{"-no-browser", "/tmp/config.json"})
	if !strings.Contains(plist, "<key>RunAtLoad</key>") {
		t.Fatalf("plist missing RunAtLoad key:\n%s", plist)
	}
	if !strings.Contains(plist, "<true/>") {
		t.Fatalf("plist missing RunAtLoad true value:\n%s", plist)
	}
}
