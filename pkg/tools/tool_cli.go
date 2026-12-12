package tools

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/sipeed/picoclaw/pkg/config"
	"github.com/sipeed/picoclaw/pkg/fileutil"
	"github.com/sipeed/picoclaw/pkg/logger"
)

const aliceBinaryEnv = "PICOCLAW_TOOL_BINARY"

var aliceCLIInstallMu sync.Mutex

// cliBinDir installs the tiny launcher in the instance cache. Shell scripts
// and subprocesses can execute it through PATH just like any other command.
func (b *ToolBridge) cliBinDir() string {
	b.cliOnce.Do(func() {
		aliceCLIInstallMu.Lock()
		defer aliceCLIInstallMu.Unlock()
		dir, err := filepath.Abs(filepath.Join(config.GetHome(), "cache", "tool-cli"))
		if err == nil {
			name, script := "alice", "#!/bin/sh\nexec \"$"+aliceBinaryEnv+"\" tool \"$@\"\n"
			if runtime.GOOS == "windows" {
				name, script = "alice.cmd", "@echo off\r\n\"%"+aliceBinaryEnv+"%\" tool %*\r\n"
			}
			path := filepath.Join(dir, name)
			if current, readErr := os.ReadFile(path); readErr != nil || string(current) != script {
				err = fileutil.WriteFileAtomic(path, []byte(script), 0o700)
			}
		}
		if err != nil {
			logger.WarnCF("tool_bridge", "Could not install alice CLI launcher", map[string]any{"error": err.Error()})
			return
		}
		b.cliDir = dir
	})
	return b.cliDir
}

type toolCLIDescription struct {
	Description string         `json:"description"`
	Parameters  map[string]any `json:"parameters"`
	Output      string         `json:"output,omitempty"`
}

const toolCLIUsage = `Usage
  alice                             List built-in tools
  alice jobs --help                 Show background job commands
  alice <tool> --help               Show arguments for a tool
  alice <tool> [arguments]          Pass flags, required positional values, or one JSON object
  alice <tool> -                    Read a JSON object from standard input
`

const jobsCLIUsage = `Usage
  alice jobs                        List background jobs
  alice jobs JOB_ID                 Show a job's status
  alice jobs tail JOB_ID            Read recent output
  alice jobs stop JOB_ID            Stop a job
`

// RunToolCLI implements the alice launcher and the picoclaw tool subcommand
// inside commands started by the shell tool.
func RunToolCLI(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	fail := func(code int, message string) int {
		fmt.Fprintln(stderr, "alice:", message)
		return code
	}
	base, token := os.Getenv(ToolBridgeURLEnv), os.Getenv(ToolBridgeTokenEnv)
	if base == "" || token == "" {
		return fail(2, "only available inside the agent's shell tool")
	}
	client := &http.Client{Timeout: 10 * time.Minute, Transport: &http.Transport{Proxy: nil}}
	defer client.CloseIdleConnections()
	request := func(method, path string, body io.Reader) (*http.Response, error) {
		return requestToolBridge(client, method, base, path, token, body)
	}

	name := ""
	if len(args) > 0 {
		name = args[0]
	}
	if name == "" || name == "-h" || name == "--help" || name == "list" || name == "help" && len(args) == 1 {
		resp, err := request(http.MethodGet, "/tools", nil)
		if err != nil {
			return fail(1, err.Error())
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return fail(1, toolCLIError(resp))
		}
		if name != "list" {
			fmt.Fprint(stdout, toolCLIUsage)
		}
		if _, err := io.Copy(stdout, resp.Body); err != nil {
			return fail(1, err.Error())
		}
		return 0
	}

	rest := args[1:]
	if name == "agent" {
		name = "agent_job"
	}
	var values map[string]any
	var err error
	if name == "units" {
		if len(rest) == 1 && (rest[0] == "--help" || rest[0] == "-h") {
			fmt.Fprintln(stdout, "alice units [list|apply]\nSee alice help units for the definition format.")
			return 0
		}
		name, values = "units_apply", map[string]any{"action": "list"}
		if len(rest) == 1 && (rest[0] == "apply" || rest[0] == "list") {
			values["action"] = rest[0]
		} else if len(rest) > 0 {
			return fail(2, "usage: alice units [list|apply]")
		}
	} else if name == "jobs" {
		if len(rest) == 1 && (rest[0] == "--help" || rest[0] == "-h") {
			fmt.Fprint(stdout, jobsCLIUsage)
			return 0
		}
		name = ShellJobsToolName
		values, err = parseJobsCLIArgs(rest)
	} else if raw, ok := rawToolCLIArgs(rest); ok {
		values, err = parseToolCLIJSON(raw, stdin)
	} else {
		resp, requestErr := request(http.MethodGet, "/tools/"+url.PathEscape(name), nil)
		if requestErr != nil {
			return fail(1, requestErr.Error())
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return fail(1, toolCLIError(resp))
		}
		var tool toolCLIDescription
		if err := json.NewDecoder(resp.Body).Decode(&tool); err != nil {
			return fail(1, "bad tool description: "+err.Error())
		}
		if len(rest) == 1 && (rest[0] == "--help" || rest[0] == "-h") {
			printToolCLIHelp(stdout, name, tool)
			return 0
		}
		if name == ModelToolName && len(rest) > 0 && !strings.HasPrefix(rest[0], "-") {
			rest = append([]string{"--target", rest[0]}, rest[1:]...)
		}
		values, err = parseToolCLIOptions(rest, tool.Parameters, stdin)
	}
	if err != nil {
		return fail(2, err.Error())
	}
	stream := name == chatEventsToolName
	body, err := json.Marshal(bridgeCallRequest{Name: name, Args: values, Stream: stream})
	if err != nil {
		return fail(2, err.Error())
	}
	if stream {
		// The hosting shell job supplies the lifetime of a subscription.
		client.Timeout = 0
	}
	resp, err := request(http.MethodPost, "/call", bytes.NewReader(body))
	if err != nil {
		return fail(1, err.Error())
	}
	defer resp.Body.Close()
	if stream && resp.StatusCode == http.StatusOK && resp.Header.Get("Content-Type") == "application/x-ndjson" {
		if _, err := io.Copy(stdout, resp.Body); err != nil {
			return fail(1, err.Error())
		}
		if message := resp.Trailer.Get(toolStreamErrorHeader); message != "" {
			return fail(1, message)
		}
		return 0
	}
	var out bridgeCallResponse
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return fail(1, "bad response: "+err.Error())
	}
	if !out.OK {
		fmt.Fprintln(stderr, strings.TrimSpace(out.Output))
		return 1
	}
	fmt.Fprintln(stdout, strings.TrimSuffix(out.Output, "\n"))
	return 0
}

func requestToolBridge(client *http.Client, method, base, path, token string, body io.Reader) (*http.Response, error) {
	file, durable := strings.CutPrefix(base, "file:")
	until := time.Now().Add(8 * time.Second)
	for {
		endpoint := base
		if durable {
			data, err := os.ReadFile(file)
			if errors.Is(err, os.ErrNotExist) && time.Now().Before(until) {
				time.Sleep(150 * time.Millisecond)
				continue
			}
			if err != nil {
				return nil, fmt.Errorf("gateway tool bridge is unavailable: %w", err)
			}
			endpoint = strings.TrimSpace(string(data))
		}
		req, err := http.NewRequest(method, endpoint+path, body)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Authorization", "Bearer "+token)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		response, err := client.Do(req)
		var dial *net.OpError
		if !durable || !errors.As(err, &dial) || dial.Op != "dial" || !time.Now().Before(until) {
			return response, err
		}
		// A failed dial did not reach the tool. Re-read the gateway's new
		// endpoint before attempting to send it again, even for a mutation.
		time.Sleep(150 * time.Millisecond)
	}
}

func toolCLIError(resp *http.Response) string {
	var out bridgeCallResponse
	if err := json.NewDecoder(resp.Body).Decode(&out); err == nil && out.Output != "" {
		return out.Output
	}
	return resp.Status
}
