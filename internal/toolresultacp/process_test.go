package toolresultacp

import (
	"context"
	"io"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/liza-mas/liza/internal/subprocess"
)

func TestProcessCancellationReapsShellDescendants(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("requires sh")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cmd := exec.CommandContext(ctx, "sh", "-c", "sleep 30 & wait")
	configureProcess(cmd)
	if err := subprocess.Start(cmd); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	cancel()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("cancellation succeeded unexpectedly")
		}
	case <-time.After(time.Second * 3):
		t.Fatal("process not reaped")
	}
}

// The proxy kills what the native agent left behind after waiting for it.
func TestKillProcessAfterWaitReapsRemainingDescendant(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("requires sh")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	output, childOutput, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer output.Close()
	cmd := exec.CommandContext(ctx, "sh", "-c", "sleep 30 &")
	configureProcess(cmd)
	cmd.Stdout = childOutput
	err = subprocess.Start(cmd)
	_ = childOutput.Close()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}
	// The pipe reaches EOF once sleep, its last holder, is gone.
	ended := make(chan error, 1)
	go func() { _, err := io.Copy(io.Discard, output); ended <- err }()
	select {
	case <-ended:
		t.Fatal("sleep ended before the kill: nothing left to reap")
	case <-time.After(200 * time.Millisecond):
	}
	if err := killProcess(cmd); err != nil {
		t.Fatalf("killProcess() error = %v", err)
	}
	select {
	case <-ended:
	case <-time.After(5 * time.Second):
		t.Fatal("descendant survived the kill")
	}
}
