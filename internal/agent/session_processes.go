package agent

import (
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/liza-mas/liza/internal/procscan"
)

// providerProcesses are the headless providers this process runs. Its lock also
// keeps a provider from starting unregistered while leftovers are stopped.
var providerProcesses = struct {
	sync.Mutex
	pids []int
}{}

// watchExit is a variable so a test can take the exit observer away.
var watchExit = procscan.WatchExit

// startSessionProvider starts a provider and makes its end stop the commands
// it leaves behind. The returned func must be called after the provider was
// waited for; it returns once those commands were dealt with.
//
// They are stopped as soon as the provider ends, not after Wait: one that
// holds the provider's output pipes would keep the output from draining.
func startSessionProvider(req LLMAgentRunRequest, start func() (pid int, err error)) (settle func(), err error) {
	providerProcesses.Lock()
	pid, err := start()
	if err != nil {
		providerProcesses.Unlock()
		return nil, err
	}
	providerProcesses.pids = append(providerProcesses.pids, pid)
	providerProcesses.Unlock()

	var once sync.Once
	end := func() {
		once.Do(func() {
			providerProcesses.Lock()
			defer providerProcesses.Unlock()
			for i, running := range providerProcesses.pids {
				if running == pid {
					providerProcesses.pids = append(providerProcesses.pids[:i], providerProcesses.pids[i+1:]...)
					break
				}
			}
			stopSessionCommandsLocked(req)
		})
	}
	settled := make(chan struct{})
	if exited, watchErr := watchExit(pid); watchErr == nil {
		go func() {
			select {
			case <-exited:
				end()
			case <-settled:
			}
		}()
	}
	return func() {
		end()
		close(settled)
	}, nil
}

// stopSessionCommands stops what a session left behind without ever having had
// a provider process, as when its setup failed.
func stopSessionCommands(req LLMAgentRunRequest) {
	providerProcesses.Lock()
	defer providerProcesses.Unlock()
	stopSessionCommandsLocked(req)
}

func stopSessionCommandsLocked(req LLMAgentRunRequest) {
	result, err := procscan.StopSessionProcesses(procscan.SessionStopOptions{
		Generation:    req.Generation,
		ProjectRoot:   req.ProjectRoot,
		LiveProviders: providerProcesses.pids,
	})
	if err != nil && !errors.Is(err, procscan.ErrSessionStopUnsupported) {
		GetLogger().Warn("Could not check for commands the session left running", "agent_id", req.AgentID, "task_id", req.TaskID, "error", err)
	}
	if len(result.Stopped) > 0 {
		GetLogger().Warn("Stopped commands that outlived their session", "agent_id", req.AgentID, "task_id", req.TaskID, "processes", describeSessionProcesses(result.Stopped))
	}
	if len(result.Survivors) > 0 {
		GetLogger().Warn("Commands of an ended session still run; inspect them", "agent_id", req.AgentID, "task_id", req.TaskID, "processes", describeSessionProcesses(result.Survivors))
	}
}

func describeSessionProcesses(processes []procscan.SessionProcess) string {
	described := make([]string, 0, len(processes))
	for _, process := range processes {
		described = append(described, fmt.Sprintf("%d (%s)", process.PID, process.Name))
	}
	return strings.Join(described, ", ")
}
