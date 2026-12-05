package tools

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"os/exec"
	"strings"
	"sync"

	"github.com/sipeed/picoclaw/pkg/isolation"
)

//go:embed run_code_node.js
var nodeCodeRunner string

func (t *RunCodeTool) executeNode(ctx context.Context, code string) *ToolResult {
	if t.registry == nil || t.workspace == "" {
		return ErrorResult("the Node.js runtime requires a configured workspace")
	}
	if t.shell != nil && !t.shell.exec.allowsChannel(ToolChannel(ctx)) {
		return ErrorResult("the Node.js runtime is restricted to internal channels")
	}
	node, err := exec.LookPath("node")
	if err != nil {
		return ErrorResult("Node.js is unavailable in the gateway PATH")
	}
	bridge := NewToolBridge(t.registry)
	var mu sync.Mutex
	var media, forUser []string
	env, release := bridge.bind(ctx, func(res *ToolResult) {
		mu.Lock()
		defer mu.Unlock()
		media = append(media, res.Media...)
		if !res.Silent && strings.TrimSpace(res.ForUser) != "" {
			forUser = append(forUser, res.ForUser)
		}
	})
	defer release()
	if len(env) == 0 {
		return ErrorResult("could not start the Node.js tool bridge")
	}
	program, _ := json.Marshal(code)
	var stdout, stderr shellOutput
	cmd := exec.CommandContext(ctx, node, "--max-old-space-size=96", "--input-type=commonjs", "-")
	cmd.Dir = t.workspace
	cmd.Env = append(shellBaseEnv(""), env...)
	cmd.Stdin = strings.NewReader(nodeCodeRunner + "\nrun(" + string(program) + ");\n")
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	prepareCommandForTermination(cmd)
	cmd.Cancel = func() error { return terminateProcessTree(cmd) }
	cmd.WaitDelay = shellPipeWaitLimit
	if err := isolation.Start(cmd); err != nil {
		return ErrorResult(fmt.Sprintf("could not start Node.js: %v", err))
	}
	err = cmd.Wait()
	if ctx.Err() != nil {
		return ErrorResult(fmt.Sprintf("Node.js execution stopped: %v\n%s", ctx.Err(), stderr.String()))
	}
	if err != nil {
		return ErrorResult(fmt.Sprintf("Node.js execution failed: %v\n%s", err, stderr.String()))
	}
	output := strings.TrimSpace(stdout.String())
	if extra := strings.TrimSpace(stderr.String()); extra != "" {
		output = strings.TrimSpace(output + "\n\n[console]\n" + extra)
	}
	mu.Lock()
	defer mu.Unlock()
	res := NewToolResult(output)
	res.Media = append(res.Media, media...)
	res.ForUser = strings.Join(forUser, "\n")
	return res
}
