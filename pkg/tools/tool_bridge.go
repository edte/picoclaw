package tools

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/sipeed/picoclaw/pkg/logger"
)

const (
	// ToolBridgeURLEnv / ToolBridgeTokenEnv connect a shell's alice CLI to its agent.
	ToolBridgeURLEnv      = "PICOCLAW_TOOL_URL"
	ToolBridgeTokenEnv    = "PICOCLAW_TOOL_TOKEN"
	toolStreamErrorHeader = "X-Alice-Stream-Error"
)

// ToolBridge exposes the agent's built-in tools to commands started by shell.
type ToolBridge struct {
	registry *ToolRegistry
	cliOnce  sync.Once
	cliDir   string
}

func NewToolBridge(registry *ToolRegistry) *ToolBridge {
	return &ToolBridge{registry: registry}
}

// Bind starts a loopback endpoint for one command. Requests inherit the
// command's context, including its originating chat and session.
func (b *ToolBridge) Bind(ctx context.Context) ([]string, func()) {
	return b.bind(ctx, nil)
}

func (b *ToolBridge) bind(ctx context.Context, observe func(*ToolResult)) ([]string, func()) {
	if b == nil {
		return nil, func() {}
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		logger.WarnCF("tool_bridge", "Tool bridge unavailable", map[string]any{"error": err.Error()})
		return nil, func() {}
	}
	base := "http://" + ln.Addr().String()
	token := rand.Text()
	mux := http.NewServeMux()
	mux.HandleFunc("POST /call", func(w http.ResponseWriter, r *http.Request) { b.handleCall(w, r, observe) })
	mux.HandleFunc("GET /tools", b.handleList)
	mux.HandleFunc("GET /tools/{name}", b.handleDescribe)
	srv := &http.Server{
		BaseContext:       func(net.Listener) context.Context { return ctx },
		ReadHeaderTimeout: 10 * time.Second,
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "Bearer "+token {
				writeBridgeJSON(w, http.StatusForbidden, bridgeCallResponse{Output: "invalid tool token"})
				return
			}
			mux.ServeHTTP(w, r)
		}),
	}
	go func() { _ = srv.Serve(ln) }()
	return []string{ToolBridgeURLEnv + "=" + base, ToolBridgeTokenEnv + "=" + token}, func() { _ = srv.Close() }
}

type bridgeCallRequest struct {
	Name   string         `json:"name"`
	Args   map[string]any `json:"args"`
	Stream bool           `json:"stream,omitempty"`
}

type bridgeCallResponse struct {
	OK     bool   `json:"ok"`
	Output string `json:"output"`
}

func (b *ToolBridge) handleCall(w http.ResponseWriter, r *http.Request, observe func(*ToolResult)) {
	var req bridgeCallRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 6<<20)).Decode(&req); err != nil {
		writeBridgeJSON(w, http.StatusBadRequest, bridgeCallResponse{Output: "bad request: " + err.Error()})
		return
	}
	req.Name = b.toolCLIName(req.Name)
	if isCodeModeHidden(req.Name) {
		writeBridgeJSON(w, http.StatusNotFound, bridgeCallResponse{
			Output: fmt.Sprintf("tool %q cannot be called from shell", req.Name),
		})
		return
	}
	if req.Args == nil {
		req.Args = map[string]any{}
	}
	ctx := r.Context()
	logger.DebugCF("tool_bridge", "Bridge tool call", map[string]any{"tool": req.Name, "args": req.Args})
	if req.Stream {
		b.handleEventsStream(w, ctx, req)
		return
	}
	res := b.registry.ExecuteWithContext(ctx, req.Name, req.Args, ToolChannel(ctx), ToolChatID(ctx), nil)
	if observe != nil {
		observe(res)
	}
	out := bridgeCallResponse{OK: !res.IsError, Output: res.ContentForLLM()}
	if out.Output == "" && res.Err != nil {
		out.Output = res.Err.Error()
	}
	logger.DebugCF("tool_bridge", "Bridge tool result", map[string]any{"tool": req.Name, "ok": out.OK, "output": out.Output})
	writeBridgeJSON(w, http.StatusOK, out)
}

func (b *ToolBridge) handleEventsStream(w http.ResponseWriter, ctx context.Context, req bridgeCallRequest) {
	tool, _ := b.registry.Get(req.Name)
	events, ok := tool.(*ChatEventsTool)
	if !ok {
		writeBridgeJSON(w, http.StatusNotFound, bridgeCallResponse{Output: "chat event streaming is unavailable"})
		return
	}
	if err := validateToolArgs(events.Parameters(), req.Args); err != nil {
		writeBridgeJSON(w, http.StatusBadRequest, bridgeCallResponse{Output: err.Error()})
		return
	}
	controller := http.NewResponseController(w)
	encoder := json.NewEncoder(w)
	started := false
	err := events.stream(ctx, req.Args, func() error {
		w.Header().Set("Content-Type", "application/x-ndjson")
		w.Header().Set("Trailer", toolStreamErrorHeader)
		started = true
		return controller.Flush()
	}, func(row chatRow) error {
		if err := encoder.Encode(row); err != nil {
			return err
		}
		return controller.Flush()
	})
	if err == nil || errors.Is(err, context.Canceled) {
		return
	}
	if started {
		w.Header().Set(toolStreamErrorHeader, err.Error())
		return
	}
	writeBridgeJSON(w, http.StatusBadRequest, bridgeCallResponse{Output: err.Error()})
}

func (b *ToolBridge) handleList(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = io.WriteString(w, b.registry.RenderCodeModeDeclarations())
}

func (b *ToolBridge) handleDescribe(w http.ResponseWriter, r *http.Request) {
	name := b.toolCLIName(r.PathValue("name"))
	tool, ok := b.registry.Get(name)
	if !ok || isCodeModeHidden(name) {
		writeBridgeJSON(w, http.StatusNotFound, bridgeCallResponse{Output: fmt.Sprintf("tool %q is not available from shell", name)})
		return
	}
	writeBridgeJSON(w, http.StatusOK, toolCLIDescription{Description: tool.Description(), Parameters: tool.Parameters()})
}

func (b *ToolBridge) toolCLIName(name string) string {
	if _, ok := b.registry.Get(name); ok {
		return name
	}
	return strings.ReplaceAll(name, "-", "_")
}

func writeBridgeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
