package api

import (
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestTryAutoStartGateway_DisabledSkipsSpawning(t *testing.T) {
	tmpDir := t.TempDir()
	cfgPath := filepath.Join(tmpDir, "config.json")
	if err := os.WriteFile(cfgPath, []byte(`{"agents":{"defaults":{"model_name":"deepseek-flash"}},"model_list":[{"model_name":"deepseek-flash","model":"deepseek/deepseek-chat","api_key":"test-key"}]}`), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}

	origExec := gatewayExecCommand
	spawned := false
	gatewayExecCommand = func(name string, args ...string) *exec.Cmd {
		spawned = true
		return origExec(name, args...)
	}
	t.Cleanup(func() { gatewayExecCommand = origExec })

	h := NewHandler(cfgPath)
	h.SetDisableGatewayAutoStart(true)
	h.TryAutoStartGateway()

	if spawned {
		t.Fatalf("expected TryAutoStartGateway not to spawn gateway when disableGatewayAutoStart is true")
	}
}

func TestMijiaProxyRoutes_OnlyExposeLoginEndpoints(t *testing.T) {
	var hitPaths []string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hitPaths = append(hitPaths, r.Method+" "+r.URL.Path)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("proxied:" + r.URL.Path))
	}))
	defer upstream.Close()

	t.Setenv("PICOCLAW_XIAOAI_BRIDGE_URL", upstream.URL)

	h := NewHandler(filepath.Join(t.TempDir(), "config.json"))
	mux := http.NewServeMux()
	h.registerMijiaProxyRoutes(mux)

	for _, tc := range []struct {
		method     string
		path       string
		wantStatus int
	}{
		{http.MethodGet, "/api/mijia/login", http.StatusOK},
		{http.MethodPost, "/api/mijia/login/start", http.StatusOK},
		{http.MethodGet, "/api/mijia/login/status", http.StatusOK},
		{http.MethodPost, "/api/mijia/device/control", http.StatusNotFound},
		{http.MethodGet, "/api/mijia/devices", http.StatusNotFound},
		{http.MethodPost, "/api/wakeup", http.StatusNotFound},
	} {
		req := httptest.NewRequest(tc.method, tc.path, nil)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != tc.wantStatus {
			t.Errorf("%s %s: status=%d, want %d (body=%q)", tc.method, tc.path, rec.Code, tc.wantStatus, rec.Body.String())
		}
	}

	if len(hitPaths) != 3 {
		t.Fatalf("expected exactly 3 proxied login calls, got %v", hitPaths)
	}
}
