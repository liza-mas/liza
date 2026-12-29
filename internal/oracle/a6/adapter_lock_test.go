package a6

import (
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/liza-mas/liza/internal/filelock"
)

// holdOracleRunnerLock keeps the production runner fence, and the batch lock of a
// runner that wrote its record, held until the matching
// CLI invocation returns. The persisted record alone never simulates liveness.
func holdOracleRunnerLock(t *testing.T, root string) func() {
	t.Helper()
	dir := filepath.Join(root, ".liza", "deferred-validation")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	var held []*filelock.Held
	for _, name := range []string{"runner", "batch"} {
		lock, acquired, err := filelock.New(filepath.Join(dir, name)).TryHold("oracle-runner")
		if err != nil || !acquired {
			t.Fatalf("acquire oracle %s fence: acquired=%t error=%v", name, acquired, err)
		}
		held = append(held, lock)
	}
	var once sync.Once
	release := func() {
		once.Do(func() {
			for _, lock := range held {
				if err := lock.Release(); err != nil {
					t.Errorf("release oracle runner fence: %v", err)
				}
			}
		})
	}
	t.Cleanup(release)
	return release
}
