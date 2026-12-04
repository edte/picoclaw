package tools

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/sipeed/picoclaw/pkg/logger"
)

const (
	// ToolBridgeURLEnv / ToolBridgeTokenEnv are injected into every `shell`
	// command so `picoclaw tool <name> '<json>'` can call built-in tools.
	ToolBridgeURLEnv   = "PICOCLAW_TOOL_URL"
	ToolBridgeTokenEnv = "PICOCLAW_TOOL_TOKEN"
)

// ToolBridge exposes the agent's built-in tools to commands started by shell.
type ToolBridge struct {
	registry *ToolRegistry
}

func NewToolBridge(registry *ToolRegistry) *ToolBridge {
	return &ToolBridge{registry: registry}
}

// Bind starts a loopback endpoint for one command. Requests inherit the
// command's context, including its originating chat and session.
func (b *ToolBridge) Bind(ctx context.Context) ([]string, func()) {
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
	mux.HandleFunc("POST /call", b.handleCall)
	mux.HandleFunc("GET /tools", b.handleList)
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
	Name string         `json:"name"`
	Args map[string]any `json:"args"`
}

type bridgeCallResponse struct {
	OK     bool   `json:"ok"`
	Output string `json:"output"`
}

func (b *ToolBridge) handleCall(w http.ResponseWriter, r *http.Request) {
	var req bridgeCallRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		writeBridgeJSON(w, http.StatusBadRequest, bridgeCallResponse{Output: "bad request: " + err.Error()})
		return
	}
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
	res := b.registry.ExecuteWithContext(ctx, req.Name, req.Args, ToolChannel(ctx), ToolChatID(ctx), nil)
	out := bridgeCallResponse{OK: !res.IsError, Output: res.ContentForLLM()}
	if out.Output == "" && res.Err != nil {
		out.Output = res.Err.Error()
	}
	logger.DebugCF("tool_bridge", "Bridge tool result", map[string]any{"tool": req.Name, "ok": out.OK, "output": out.Output})
	writeBridgeJSON(w, http.StatusOK, out)
}

func (b *ToolBridge) handleList(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = io.WriteString(w, b.registry.RenderCodeModeDeclarations())
}

func writeBridgeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

const toolCLIUsage = `usage: picoclaw tool                 list built-in tools (TypeScript declarations)
       picoclaw tool <name> [json]     call a tool; json defaults to {}, "-" reads stdin
`

// RunToolCLI implements `picoclaw tool ...`, the client side of ToolBridge.
// It only works inside commands started by the shell tool.
func RunToolCLI(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	base, token := os.Getenv(ToolBridgeURLEnv), os.Getenv(ToolBridgeTokenEnv)
	if base == "" || token == "" {
		fmt.Fprintln(stderr, "picoclaw tool: only available inside the agent's shell tool")
		return 2
	}
	client := &http.Client{
		Timeout:   10 * time.Minute,
		Transport: &http.Transport{Proxy: nil},
	}
	defer client.CloseIdleConnections()

	list := len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "list"
	method, path := http.MethodGet, "/tools"
	var body io.Reader
	if !list {
		toolArgs, err := parseToolCLIArgs(args[1:], stdin)
		if err != nil {
			fmt.Fprintln(stderr, "picoclaw tool:", err)
			return 2
		}
		encoded, _ := json.Marshal(bridgeCallRequest{Name: args[0], Args: toolArgs})
		body = bytes.NewReader(encoded)
		method, path = http.MethodPost, "/call"
	}
	req, err := http.NewRequest(method, base+path, body)
	if err != nil {
		fmt.Fprintln(stderr, "picoclaw tool:", err)
		return 1
	}
	req.Header.Set("Authorization", "Bearer "+token)
	if !list {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := client.Do(req)
	if err != nil {
		fmt.Fprintln(stderr, "picoclaw tool:", err)
		return 1
	}
	defer resp.Body.Close()
	if list && resp.StatusCode == http.StatusOK {
		if len(args) > 0 && args[0] != "list" {
			fmt.Fprint(stdout, toolCLIUsage)
		}
		_, _ = io.Copy(stdout, resp.Body)
		return 0
	}
	var out bridgeCallResponse
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		fmt.Fprintln(stderr, "picoclaw tool: bad response:", err)
		return 1
	}
	if !out.OK {
		fmt.Fprintln(stderr, strings.TrimSpace(out.Output))
		return 1
	}
	fmt.Fprintln(stdout, strings.TrimSuffix(out.Output, "\n"))
	return 0
}

func parseToolCLIArgs(rest []string, stdin io.Reader) (map[string]any, error) {
	if len(rest) > 1 {
		return nil, fmt.Errorf("pass arguments as one JSON object or use - to read stdin")
	}
	raw := "{}"
	if len(rest) > 0 {
		raw = rest[0]
	}
	if raw == "-" {
		data, err := io.ReadAll(stdin)
		if err != nil {
			return nil, err
		}
		raw = string(data)
	}
	if strings.TrimSpace(raw) == "" {
		raw = "{}"
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		return nil, fmt.Errorf("args must be a JSON object: %w", err)
	}
	if m == nil {
		return nil, fmt.Errorf("args must be a JSON object")
	}
	return m, nil
}
