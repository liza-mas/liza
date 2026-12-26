package agent

import (
	"errors"
	"testing"
	"time"
)

// settle must end the session exactly once whichever sees the exit first, and
// also when the exit cannot be observed at all.
func TestStartSessionProviderSettles(t *testing.T) {
	exitedAlready := make(chan struct{})
	close(exitedAlready)
	for name, watch := range map[string]func(int) (<-chan struct{}, error){
		"observer unavailable":   func(int) (<-chan struct{}, error) { return nil, errors.New("no handle") },
		"wait returns first":     func(int) (<-chan struct{}, error) { return make(chan struct{}), nil },
		"observer returns first": func(int) (<-chan struct{}, error) { return exitedAlready, nil },
	} {
		t.Run(name, func(t *testing.T) {
			previous := watchExit
			watchExit = watch
			t.Cleanup(func() { watchExit = previous })
			// A PID no process can have.
			const pid = 1 << 30
			settle, err := startSessionProvider(LLMAgentRunRequest{}, func() (int, error) { return pid, nil })
			if err != nil {
				t.Fatal(err)
			}
			done := make(chan struct{})
			go func() { settle(); close(done) }()
			select {
			case <-done:
			case <-time.After(5 * time.Second):
				t.Fatal("settle did not return")
			}
			providerProcesses.Lock()
			defer providerProcesses.Unlock()
			for _, running := range providerProcesses.pids {
				if running == pid {
					t.Fatal("ended provider still counts as live")
				}
			}
		})
	}
}

func TestStartSessionProviderRefusedStartLeavesNoTrace(t *testing.T) {
	refused := errors.New("refused")
	if settle, err := startSessionProvider(LLMAgentRunRequest{}, func() (int, error) { return 0, refused }); !errors.Is(err, refused) || settle != nil {
		t.Fatalf("startSessionProvider = %t, %v; want the start error and no settle", settle != nil, err)
	}
	stopSessionCommands(LLMAgentRunRequest{}) // blocks if the lock was kept
}
