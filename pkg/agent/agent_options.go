package agent

import (
	runtimeevents "github.com/sipeed/picoclaw/pkg/events"
	"github.com/sipeed/picoclaw/pkg/tools"
)

// AgentLoopOption configures an AgentLoop at construction time.
type AgentLoopOption func(*AgentLoop)

// WithRuntimeEvents injects the runtime event bus used for new observation APIs.
//
// The injected bus is treated as externally owned and will not be closed by
// AgentLoop.Close. Passing nil leaves the default owned runtime bus enabled.
func WithRuntimeEvents(bus runtimeevents.Bus) AgentLoopOption {
	return func(al *AgentLoop) {
		if bus == nil {
			return
		}
		al.runtimeEvents = bus
		al.ownsRuntimeEvents = false
	}
}

// WithShellJobWorker enables detached jobs in a gateway with a worker CLI.
func WithShellJobWorker(executable string) AgentLoopOption {
	return func(al *AgentLoop) {
		if executable == "" {
			return
		}
		al.jobs = tools.NewDurableShellJobs(executable, func(id, workspace string) *tools.ToolRegistry {
			agent, ok := al.GetRegistry().GetAgent(id)
			if !ok || agent.Workspace != workspace {
				return nil
			}
			return agent.Tools
		}, al.notifyShellJob)
	}
}
