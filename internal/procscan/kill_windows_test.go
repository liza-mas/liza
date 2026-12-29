//go:build windows

package procscan

import (
	"os/exec"
	"reflect"
	"slices"
	"testing"
	"time"
)

// TestOrderProcessTree_BreaksCycleWithUnreadableCreationTimes covers the case
// the creation-time recycled-PID check cannot resolve on its own: a cycle in
// childrenByParent (stale parent pointers plus PID recycling) where every
// creation time is unreadable. Without the visited set, this would grow
// order without bound and never return.
func TestOrderProcessTree_BreaksCycleWithUnreadableCreationTimes(t *testing.T) {
	childrenByParent := map[uint32][]uint32{
		1: {2},
		2: {3},
		3: {1, 4}, // cycles back to root, and also reaches a real descendant
	}
	unreadable := func(uint32) (int64, bool) { return 0, false }

	done := make(chan []uint32, 1)
	go func() { done <- orderProcessTree(1, childrenByParent, unreadable) }()

	select {
	case order := <-done:
		want := []uint32{1, 2, 3, 4}
		if !reflect.DeepEqual(order, want) {
			t.Fatalf("orderProcessTree() = %v, want %v", order, want)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("orderProcessTree did not return: the cycle was not broken")
	}
}

// TestOrderProcessTree_RecycledPIDIsExcludedByCreationTime covers the
// existing recycled-PID heuristic still working once creation times are
// readable: a "child" that started before its recorded parent cannot really
// be its descendant.
func TestOrderProcessTree_RecycledPIDIsExcludedByCreationTime(t *testing.T) {
	childrenByParent := map[uint32][]uint32{
		1: {2, 3},
	}
	creationTime := func(pid uint32) (int64, bool) {
		switch pid {
		case 1:
			return 100, true
		case 2:
			return 150, true // started after the root: a real child
		case 3:
			return 50, true // started before the root: a recycled PID
		default:
			return 0, false
		}
	}

	order := orderProcessTree(1, childrenByParent, creationTime)
	want := []uint32{1, 2}
	if !reflect.DeepEqual(order, want) {
		t.Fatalf("orderProcessTree() = %v, want %v", order, want)
	}
}

func TestKillTreeDeadlineIsFiveSeconds(t *testing.T) {
	if killTreeDeadline != 5*time.Second {
		t.Fatalf("killTreeDeadline = %s, want 5s", killTreeDeadline)
	}
}

// TestProcessTreeOfAnExitedRootIsEmpty covers a running process whose recorded
// parent PID is that of an exited root. The parent may have been an earlier,
// unrelated process with the same number, so the running one must not be taken
// for a descendant of root and killed.
func TestProcessTreeOfAnExitedRootIsEmpty(t *testing.T) {
	root := exec.Command("cmd.exe", "/c", "ping -n 60 127.0.0.1")
	if err := root.Start(); err != nil {
		t.Fatalf("start root: %v", err)
	}
	rootPID := uint32(root.Process.Pid)

	isPing := func(pid uint32) bool {
		argv, err := ProcessCommandLine(int(pid))
		return err == nil && len(argv) == 4 && argv[1] == "-n"
	}
	var orphans []uint32
	for deadline := time.Now().Add(10 * time.Second); len(orphans) == 0 && time.Now().Before(deadline); {
		tree, err := ProcessTreeDeepestFirst(rootPID)
		if err != nil {
			t.Fatalf("read tree of the running root: %v", err)
		}
		orphans = slices.DeleteFunc(tree, func(pid uint32) bool { return !isPing(pid) })
	}
	t.Cleanup(func() {
		for _, pid := range orphans {
			_ = KillProcessTree(int(pid))
		}
	})
	_ = root.Process.Kill()
	_ = root.Wait()
	if len(orphans) == 0 {
		t.Fatal("the root did not start ping within 10s")
	}
	// An exited process stays readable, and its PID reserved, until its last
	// handle closes; its tree is still trustworthy then. Wait for it to be gone.
	for deadline := time.Now().Add(10 * time.Second); ; <-time.After(10 * time.Millisecond) {
		if _, readable := processCreationTime(rootPID); !readable {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the exited root was still readable after 10s")
		}
	}

	tree, err := ProcessTreeDeepestFirst(rootPID)
	if err != nil {
		t.Fatalf("read tree of the exited root: %v", err)
	}
	if len(tree) != 0 {
		t.Fatalf("tree of the exited root = %v, want none (orphans %v)", tree, orphans)
	}
}
