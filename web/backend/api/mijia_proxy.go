package api

import (
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"strings"

	"github.com/sipeed/picoclaw/pkg/logger"
)

const defaultXiaoAIBridgeURL = "http://127.0.0.1:9092"

// registerMijiaProxyRoutes exposes ONLY the Mijia QR login flow through the
// launcher HTTP server so open-xiaoai-bridge (:9092) can stay bound strictly
// to 127.0.0.1 without exposing speaker/device control APIs on the LAN.
func (h *Handler) registerMijiaProxyRoutes(mux *http.ServeMux) {
	rawTarget := strings.TrimSpace(os.Getenv("PICOCLAW_XIAOAI_BRIDGE_URL"))
	if rawTarget == "" {
		rawTarget = defaultXiaoAIBridgeURL
	}
	target, err := url.Parse(rawTarget)
	if err != nil || target.Host == "" {
		logger.WarnCF("web", "Invalid PICOCLAW_XIAOAI_BRIDGE_URL; skipping mijia login proxy", map[string]any{
			"url": rawTarget,
		})
		return
	}

	proxy := httputil.NewSingleHostReverseProxy(target)
	proxy.ErrorHandler = func(w http.ResponseWriter, r *http.Request, err error) {
		logger.ErrorCF("web", "Mijia login proxy error", map[string]any{
			"path":  r.URL.Path,
			"error": err.Error(),
		})
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte(`{"success":false,"error":"mijia bridge unavailable"}`))
	}

	mux.HandleFunc("GET /api/mijia/login", proxy.ServeHTTP)
	mux.HandleFunc("POST /api/mijia/login/start", proxy.ServeHTTP)
	mux.HandleFunc("GET /api/mijia/login/status", proxy.ServeHTTP)
}
