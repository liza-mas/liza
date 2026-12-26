package procscan

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

const testSelf = 100

// host is a process table whose processes die when killed. Killing a parent
// hands its children to init, as the kernel does.
type host struct {
	processes sessionSnapshot
	killed    []int
	scans     int
	noHandle  map[int]bool
	// beforeScan changes the table right before the given scan, from 1.
	beforeScan map[int]func(h *host)
}

type hostHandle struct {
	host  *host
	pid   int
	start uint64
}

func (h hostHandle) alive() bool {
	facts, ok := h.host.processes[h.pid]
	return ok && facts.start == h.start
}

func (h hostHandle) kill() error {
	if !h.alive() {
		return errors.New("process ended")
	}
	h.host.killed = append(h.host.killed, h.pid)
	delete(h.host.processes, h.pid)
	for pid, facts := range h.host.processes {
		if facts.ppid == h.pid {
			facts.ppid = initPID
			h.host.processes[pid] = facts
		}
	}
	return nil
}

func (hostHandle) close() {}

func (h *host) stopper() sessionStopper {
	return sessionStopper{
		self:  testSelf,
		limit: 200 * time.Millisecond,
		scan: func(string) (sessionSnapshot, error) {
			h.scans++
			if change := h.beforeScan[h.scans]; change != nil {
				change(h)
			}
			copied := make(sessionSnapshot)
			for pid, facts := range h.processes {
				copied[pid] = facts
			}
			return copied, nil
		},
		open: func(pid int) (processHandle, error) {
			facts, ok := h.processes[pid]
			if h.noHandle[pid] || !ok {
				return nil, errors.New("no handle")
			}
			return hostHandle{h, pid, facts.start}, nil
		},
	}
}

func newHost(processes ...sessionFacts) *host {
	h := &host{processes: sessionSnapshot{
		initPID:  {pid: initPID, name: "init"},
		testSelf: {pid: testSelf, ppid: initPID, start: 1, name: "supervisor", cwd: "/project", operation: true},
	}, beforeScan: map[int]func(*host){}, noHandle: map[int]bool{}}
	for _, facts := range processes {
		if facts.start == 0 {
			facts.start = uint64(facts.pid)
		}
		h.processes[facts.pid] = facts
	}
	return h
}

func stopOn(t *testing.T, h *host, live ...int) SessionStopResult {
	t.Helper()
	result, err := h.stopper().stop(SessionStopOptions{Generation: "gen", ProjectRoot: "/project", LiveProviders: live})
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func pidsOf(processes []SessionProcess) []int {
	pids := []int{}
	for _, process := range processes {
		pids = append(pids, process.PID)
	}
	return pids
}

const inProject, outside = "/project/.worktrees/task-1", "/tmp/elsewhere"

func TestSessionStopSelectsOnlyTheSessionsOwnCommands(t *testing.T) {
	for _, tc := range []struct {
		name      string
		processes []sessionFacts
		live      []int
		killed    []int // in order
		survivors []int
	}{
		{name: "marked orphan", processes: []sessionFacts{{pid: 201, ppid: 1, cwd: inProject, marked: true}}, killed: []int{201}},
		{name: "orphan adopted by the supervisor", processes: []sessionFacts{{pid: 201, ppid: testSelf, cwd: inProject, marked: true}}, killed: []int{201}},
		{name: "orphan adopted by a supervisor the engine started", processes: []sessionFacts{
			{pid: 90, ppid: 1, cwd: "/project", operation: true},
			{pid: testSelf, ppid: 90, cwd: "/project", operation: true},
			{pid: 201, ppid: testSelf, cwd: inProject, marked: true},
		}, killed: []int{201}},
		{name: "unmarked process in the project", processes: []sessionFacts{{pid: 201, ppid: 1, cwd: inProject}}},
		{name: "unmarked child of the supervisor", processes: []sessionFacts{{pid: 201, ppid: testSelf, cwd: inProject}}},
		{name: "marked process outside the project", processes: []sessionFacts{{pid: 201, ppid: 1, cwd: outside, marked: true}}, survivors: []int{201}},
		{name: "marked process in a sibling of the project", processes: []sessionFacts{{pid: 201, ppid: 1, cwd: "/project-other", marked: true}}, survivors: []int{201}},
		{name: "marked process with an unreadable directory", processes: []sessionFacts{{pid: 201, ppid: 1, marked: true}}, survivors: []int{201}},
		{name: "child that changed directory", processes: []sessionFacts{
			{pid: 201, ppid: 1, cwd: inProject, marked: true}, {pid: 202, ppid: 201, cwd: outside},
		}, killed: []int{201}, survivors: []int{202}},
		{name: "child with a cleared environment, before its parent", processes: []sessionFacts{
			{pid: 201, ppid: 1, cwd: inProject, marked: true}, {pid: 202, ppid: 201, cwd: inProject},
		}, killed: []int{202, 201}},
		{name: "submit under a shell, beside a sibling", processes: []sessionFacts{
			{pid: 201, ppid: 1, cwd: inProject, marked: true},
			{pid: 202, ppid: 201, cwd: inProject, marked: true, operation: true},
			{pid: 203, ppid: 202, cwd: inProject, marked: true},
			{pid: 204, ppid: 201, cwd: inProject, marked: true},
		}, killed: []int{204}},
		{name: "command carrier and its command", processes: []sessionFacts{
			{pid: 201, ppid: 1, cwd: inProject, marked: true}, {pid: 202, ppid: 201, cwd: inProject, marked: true},
		}, killed: []int{202, 201}},
		{name: "queue owner tree or detached operation", processes: []sessionFacts{
			{pid: 201, ppid: 1, cwd: inProject, marked: true, operation: true},
			{pid: 202, ppid: 201, cwd: inProject, marked: true},
			{pid: 203, ppid: 202, cwd: inProject, marked: true},
		}},
		{name: "live provider tree", live: []int{201}, processes: []sessionFacts{
			{pid: 201, ppid: testSelf, cwd: inProject, marked: true}, {pid: 202, ppid: 201, cwd: inProject, marked: true},
		}},
		{name: "command of another user", processes: []sessionFacts{
			{pid: 201, ppid: 1, cwd: inProject, marked: true, otherUser: true},
		}, survivors: []int{201}},
		{name: "child of another user's process", processes: []sessionFacts{
			{pid: 201, ppid: 1, cwd: inProject, marked: true, otherUser: true}, {pid: 202, ppid: 201, cwd: inProject},
		}, survivors: []int{201}},
		{name: "environment naming two generations", processes: []sessionFacts{
			{pid: 201, ppid: 1, cwd: inProject, marked: true, foreign: true},
		}},
		{name: "another session's worker below a marked process", processes: []sessionFacts{
			{pid: 201, ppid: 1, cwd: inProject, marked: true},
			{pid: 202, ppid: 201, cwd: inProject, foreign: true},
			{pid: 203, ppid: 202, cwd: inProject},
		}, killed: []int{201}},
		{name: "workers of a service that left the project", processes: []sessionFacts{
			{pid: 201, ppid: 1, cwd: outside, marked: true},
			{pid: 202, ppid: 201, cwd: inProject, foreign: true},
			{pid: 203, ppid: 201, cwd: inProject, marked: true},
			{pid: 204, ppid: 201, cwd: inProject},
		}, survivors: []int{201, 203}},
		{name: "worker below a process that may be an operation", processes: []sessionFacts{
			{pid: 201, ppid: 1, cwd: inProject, marked: true, unidentified: true},
			{pid: 202, ppid: 201, cwd: inProject, marked: true},
		}, survivors: []int{201, 202}},
		{name: "shell above a process that may be an operation, beside a sibling", processes: []sessionFacts{
			{pid: 201, ppid: 1, cwd: inProject, marked: true},
			{pid: 202, ppid: 201, cwd: inProject, marked: true, unidentified: true},
			{pid: 203, ppid: 201, cwd: inProject, marked: true},
		}, killed: []int{203}, survivors: []int{201, 202}},
		{name: "marked process whose parent could not be read", processes: []sessionFacts{
			{pid: 202, ppid: 201, cwd: inProject, marked: true},
		}, survivors: []int{202}},
		{name: "orphan adopted by a user's service manager", processes: []sessionFacts{
			{pid: 150, ppid: 1, cwd: "/"}, {pid: 201, ppid: 150, cwd: inProject, marked: true},
		}, killed: []int{201}},
		{name: "child of a reused parent PID", processes: []sessionFacts{
			{pid: 201, ppid: 1, start: 900, cwd: inProject, marked: true}, {pid: 202, ppid: 201, start: 300, cwd: inProject},
		}, killed: []int{201}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHost(tc.processes...)
			result := stopOn(t, h, tc.live...)
			if !slices.Equal(h.killed, tc.killed) {
				t.Errorf("killed %v, want %v", h.killed, tc.killed)
			}
			if got := pidsOf(result.Stopped); !slices.Equal(got, append([]int{}, tc.killed...)) {
				t.Errorf("reported stopped %v, want %v", got, tc.killed)
			}
			if got := pidsOf(result.Survivors); !slices.Equal(got, append([]int{}, tc.survivors...)) {
				t.Errorf("reported survivors %v, want %v", got, tc.survivors)
			}
		})
	}
}

func TestSessionStopWithoutIdentitySelectsNothing(t *testing.T) {
	for _, opts := range []SessionStopOptions{{ProjectRoot: "/project"}, {Generation: "gen"}} {
		h := newHost(sessionFacts{pid: 201, ppid: 1, cwd: inProject, marked: true})
		if result, err := h.stopper().stop(opts); err != nil || len(result.Survivors) != 0 || h.scans != 0 {
			t.Errorf("stop(%+v) = %+v, %v after %d scans; want nothing done", opts, result, err, h.scans)
		}
	}
}

// A parent that ended between two reads leaves its child's ancestry incomplete
// for one scan only; the next one sees the child adopted.
func TestSessionStopRetriesAnIncompleteAncestry(t *testing.T) {
	h := newHost(sessionFacts{pid: 202, ppid: 201, cwd: inProject, marked: true})
	h.beforeScan[2] = func(h *host) {
		h.processes[202] = sessionFacts{pid: 202, ppid: initPID, start: 202, cwd: inProject, marked: true}
	}
	stopper := h.stopper()
	stopper.limit = 10 * time.Second
	if _, err := stopper.stop(SessionStopOptions{Generation: "gen", ProjectRoot: "/project"}); err != nil || !slices.Equal(h.killed, []int{202}) {
		t.Fatalf("killed %v, %v; want [202]", h.killed, err)
	}
}

func TestSessionStopNeedsAHandleOnTheWholeChain(t *testing.T) {
	for _, missing := range []int{201, 202} {
		h := newHost(
			sessionFacts{pid: 201, ppid: 1, cwd: inProject, marked: true},
			sessionFacts{pid: 202, ppid: 201, cwd: inProject},
		)
		h.noHandle[missing] = true
		result := stopOn(t, h)
		if slices.Contains(h.killed, 202) || slices.Contains(h.killed, missing) {
			t.Errorf("no handle on %d: killed %v", missing, h.killed)
		}
		if !slices.Contains(pidsOf(result.Survivors), 202) {
			t.Errorf("no handle on %d: survivors %v do not name 202", missing, result.Survivors)
		}
	}
}

// The process a scan described may end, and its PID pass to another process,
// before or after its handle is taken.
func TestSessionStopSparesAReusedPID(t *testing.T) {
	marked := sessionFacts{pid: 201, ppid: 1, cwd: inProject, marked: true}
	for name, reused := range map[string]sessionFacts{
		"unrelated":   {pid: 201, ppid: 1, start: 999, cwd: inProject},
		"also marked": {pid: 201, ppid: 1, start: 999, cwd: inProject, marked: true},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHost(marked)
			h.beforeScan[2] = func(h *host) { h.processes[201] = reused }
			stopper := h.stopper()
			stopper.limit = time.Nanosecond
			// One pass only: a marked newcomer is a fair target of the next.
			snapshot, _ := stopper.scan("gen")
			stopped, err := stopper.pass(snapshot, []int{201}, "/project", SessionStopOptions{Generation: "gen"}, sessionSnapshot{}, time.Now())
			if err != nil || len(stopped) != 0 || len(h.killed) != 0 {
				t.Fatalf("pass stopped %v, %v; want the new process spared", stopped, err)
			}
		})
	}
}

// The parent that proved a child's origin ends, and its PID passes to another
// marked process within the clock tick the child started in, so start times
// cannot tell them apart. Only the handle on the parent can.
func TestSessionStopSparesTheChildOfAReusedParent(t *testing.T) {
	h := newHost(
		sessionFacts{pid: 201, ppid: 1, start: 200, cwd: inProject, marked: true},
		sessionFacts{pid: 202, ppid: 201, start: 202, cwd: inProject},
	)
	first, _ := h.stopper().scan("gen")
	h.beforeScan[2] = func(h *host) {
		h.processes[201] = sessionFacts{pid: 201, ppid: 1, start: 202, cwd: inProject, marked: true}
	}
	stopped, err := h.stopper().pass(first, []int{202, 201}, "/project", SessionStopOptions{Generation: "gen"}, sessionSnapshot{}, time.Now())
	if err != nil || len(stopped) != 0 || len(h.killed) != 0 {
		t.Fatalf("pass stopped %v, %v; want both spared", stopped, err)
	}
}

func TestSessionStopSparesAProcessProtectedMeanwhile(t *testing.T) {
	h := newHost(sessionFacts{pid: 201, ppid: 1, cwd: inProject, marked: true})
	h.beforeScan[2] = func(h *host) {
		h.processes[202] = sessionFacts{pid: 202, ppid: 201, start: 202, cwd: inProject, marked: true, operation: true}
	}
	if stopOn(t, h); len(h.killed) != 0 {
		t.Fatalf("killed %v, want the shell of a starting submit spared", h.killed)
	}
}

func TestSessionStopCatchesAProcessForkedMeanwhile(t *testing.T) {
	h := newHost(sessionFacts{pid: 201, ppid: 1, cwd: inProject, marked: true})
	h.beforeScan[3] = func(h *host) {
		h.processes[205] = sessionFacts{pid: 205, ppid: 1, start: 205, cwd: inProject, marked: true}
	}
	stopper := h.stopper()
	stopper.limit = 10 * time.Second
	if _, err := stopper.stop(SessionStopOptions{Generation: "gen", ProjectRoot: "/project"}); err != nil || !slices.Equal(h.killed, []int{201, 205}) {
		t.Fatalf("killed %v, %v; want [201 205]", h.killed, err)
	}
}

// A leftover that exhausts the host can make one scan outlast the limit. It is
// stopped all the same.
func TestSessionStopRunsOnePassWhateverTheLimit(t *testing.T) {
	h := newHost(sessionFacts{pid: 201, ppid: 1, cwd: inProject, marked: true})
	stopper := h.stopper()
	stopper.limit = 0
	result, err := stopper.stop(SessionStopOptions{Generation: "gen", ProjectRoot: "/project"})
	if err != nil || !slices.Equal(pidsOf(result.Stopped), []int{201}) || len(result.Survivors) != 0 {
		t.Fatalf("result = %+v, %v; want 201 stopped", result, err)
	}
}

func TestIsSessionOperation(t *testing.T) {
	for _, tc := range []struct {
		argv []string
		same bool
		want bool
	}{
		{[]string{"/bin/renamed", "submit-for-review", "task-1"}, true, true},
		{[]string{"liza", "submit-for-review"}, false, true},
		{[]string{"liza", "admit", "--", "pytest"}, false, false},
		{[]string{"liza", "--verbose", "tool-result", "run"}, false, false},
		{[]string{"/bin/renamed", "run-live"}, true, false},
		{[]string{"node", "/x/acpx/cli.js", "__queue-owner"}, false, true},
		{[]string{"node", "/x/acpx/cli.js", "prompt"}, false, false},
		{[]string{"grep", "liza"}, false, false},
	} {
		if got := isSessionOperation(tc.argv, tc.same); got != tc.want {
			t.Errorf("isSessionOperation(%q, %t) = %t, want %t", tc.argv, tc.same, got, tc.want)
		}
	}
}

func TestCheckOwnPIDNamespace(t *testing.T) {
	for name, tc := range map[string]struct {
		status string
		ok     bool
	}{
		"own namespace":         {"Name:\tx\nNSpid:\t42\n", true},
		"nested namespace":      {"NSpid:\t9042\t42\n", false},
		"nested with equal PID": {"NSpid:\t42\t42\n", false},
		"another namespace":     {"NSpid:\t9042\n", false},
		"field not supported":   {"Name:\tx\n", false},
	} {
		root := t.TempDir()
		if err := os.Mkdir(filepath.Join(root, "self"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, "self", "status"), []byte(tc.status), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := checkOwnPIDNamespace(root, 42); (err == nil) != tc.ok {
			t.Errorf("%s: error = %v, want accepted = %t", name, err, tc.ok)
		}
	}
	if err := checkOwnPIDNamespace(t.TempDir(), 42); err == nil {
		t.Error("missing status accepted")
	}
}

// The real process table: facts come from procfs, handles from the kernel.
func TestStopSessionProcessesOnThisHost(t *testing.T) {
	root := t.TempDir()
	start := func(env ...string) *exec.Cmd {
		dir := filepath.Join(root, "a worktree (x)")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command("sleep", "60")
		cmd.Dir, cmd.Env = dir, append(env, "PATH=/usr/bin:/bin")
		cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
		return cmd
	}
	// Unique, so that a concurrent run of this test is not another survivor.
	generation := fmt.Sprintf("host-gen-%d-%d", os.Getpid(), time.Now().UnixNano())
	legacy := start("LIZA_AGENT_GENERATION=" + generation)
	other := start("LIZA_AGENT_GENERATION=" + generation + "-2")
	unmarked := start()
	exited, err := WatchExit(legacy.Process.Pid)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(root); err != nil {
		t.Fatal(err)
	}

	result, err := StopSessionProcesses(SessionStopOptions{Generation: generation, ProjectRoot: root})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Stopped) != 1 || result.Stopped[0] != (SessionProcess{PID: legacy.Process.Pid, Name: "sleep"}) || len(result.Survivors) != 0 {
		t.Fatalf("result = %+v, want only %d (sleep) stopped", result, legacy.Process.Pid)
	}
	select {
	case <-exited:
	case <-time.After(3 * time.Second):
		t.Error("WatchExit did not report the end")
	}
	for _, cmd := range []*exec.Cmd{other, unmarked} {
		if _, err := readStat(procDir(defaultProcRoot, cmd.Process.Pid), cmd.Process.Pid); err != nil {
			t.Errorf("process %d was stopped: %v", cmd.Process.Pid, err)
		}
	}
}

// fakeProcess is one entry of a procfs built in a directory.
type fakeProcess struct {
	pid, ppid          int
	name, env, cmdline string
	cwd, exe, status   string
}

func fakeProc(t *testing.T, processes ...fakeProcess) string {
	t.Helper()
	root := t.TempDir()
	processes = append(processes, fakeProcess{pid: testSelf, ppid: 1, exe: "/bin/engine", cmdline: "engine\x00agent"})
	for _, p := range processes {
		dir := procDir(root, p.pid)
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if p.status == "" {
			p.status = fmt.Sprintf("Uid:\t%[1]d\t%[1]d\t%[1]d\t%[1]d\n", os.Getuid())
		}
		if p.exe == "" {
			p.exe = "/bin/tool"
		}
		if p.cwd == "" {
			p.cwd = inProject
		}
		if p.cmdline == "" {
			p.cmdline = "tool"
		}
		stat := fmt.Sprintf("%d (%s) S %d%s %d 0", p.pid, p.name, p.ppid, strings.Repeat(" 0", 17), p.pid)
		for name, content := range map[string]string{"stat": stat, "environ": p.env, "cmdline": p.cmdline, "status": p.status} {
			if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		for name, target := range map[string]string{"cwd": p.cwd, "exe": p.exe} {
			if err := os.Symlink(target, filepath.Join(dir, name)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := os.Symlink(strconv.Itoa(testSelf), filepath.Join(root, "self")); err != nil {
		t.Fatal(err)
	}
	return root
}

const fakeMark = "A=b\x00LIZA_AGENT_GENERATION=gen\x00"

// killedOn runs one stop against a fake procfs and returns what it would kill.
func killedOn(t *testing.T, root string) (killed, survivors []int, err error) {
	t.Helper()
	h := newHost()
	stopper := h.stopper()
	stopper.scan = func(generation string) (sessionSnapshot, error) {
		snapshot, err := scanSession(root, testSelf, generation)
		for _, pid := range h.killed {
			delete(snapshot, pid)
		}
		h.processes = snapshot
		return snapshot, err
	}
	result, err := stopper.stop(SessionStopOptions{Generation: "gen", ProjectRoot: "/project"})
	slices.Sort(h.killed)
	return h.killed, pidsOf(result.Survivors), err
}

// A worker below a running submit survives whichever fact about the submit
// cannot be read, while the same worker without that parent is stopped.
func TestSessionStopSparesAWorkerWhoseOperationCannotBeRead(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root reads files whatever their mode")
	}
	tree := func(t *testing.T) string {
		return fakeProc(t,
			fakeProcess{pid: 201, ppid: 1, env: fakeMark, exe: "/bin/engine", cmdline: "renamed\x00submit-for-review"},
			fakeProcess{pid: 202, ppid: 201, env: fakeMark},
		)
	}
	hide := func(t *testing.T, root string, names ...string) {
		for _, name := range names {
			path := filepath.Join(procDir(root, 201), name)
			if err := os.Chmod(path, 0); err != nil {
				t.Fatal(err)
			}
		}
	}
	t.Run("readable", func(t *testing.T) {
		if killed, _, err := killedOn(t, tree(t)); err != nil || len(killed) != 0 {
			t.Fatalf("killed %v, %v; want none", killed, err)
		}
	})
	t.Run("stat withheld", func(t *testing.T) {
		root := tree(t)
		hide(t, root, "stat")
		if killed, survivors, err := killedOn(t, root); err != nil || len(killed) != 0 || !slices.Equal(survivors, []int{202}) {
			t.Fatalf("killed %v, survivors %v, %v; want 202 to survive", killed, survivors, err)
		}
	})
	t.Run("arguments withheld and executable replaced", func(t *testing.T) {
		root := tree(t)
		hide(t, root, "cmdline")
		exe := filepath.Join(procDir(root, 201), "exe")
		if err := os.Remove(exe); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink("/bin/other", exe); err != nil {
			t.Fatal(err)
		}
		if killed, _, err := killedOn(t, root); err != nil || len(killed) != 0 {
			t.Fatalf("killed %v, %v; want none", killed, err)
		}
	})
	// Any failure but a withheld fact, such as having no free descriptor.
	for _, name := range []string{"stat", "environ", "cmdline", "status"} {
		t.Run(name+" fails", func(t *testing.T) {
			root := tree(t)
			path := filepath.Join(procDir(root, 201), name)
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(path, 0o755); err != nil {
				t.Fatal(err)
			}
			if killed, _, err := killedOn(t, root); err == nil || len(killed) != 0 {
				t.Fatalf("killed %v, error %v; want a failed scan that kills nothing", killed, err)
			}
		})
	}
	t.Run("orphan", func(t *testing.T) {
		root := fakeProc(t, fakeProcess{pid: 202, ppid: 1, env: fakeMark})
		if killed, _, err := killedOn(t, root); err != nil || !slices.Equal(killed, []int{202}) {
			t.Fatalf("killed %v, %v; want [202]", killed, err)
		}
	})
}

func TestScanSessionReadsOwnership(t *testing.T) {
	other := fmt.Sprintf("Uid:\t%[1]d\t%[1]d\t%[1]d\t%[1]d\n", os.Getuid()+1)
	setuid := fmt.Sprintf("Uid:\t%d\t%d\t0\t0\n", os.Getuid(), os.Getuid()+1)
	root := fakeProc(t,
		fakeProcess{pid: 201, ppid: 1, env: fakeMark},
		fakeProcess{pid: 202, ppid: 1, env: fakeMark, status: other},
		fakeProcess{pid: 203, ppid: 1, env: fakeMark, status: setuid},
		fakeProcess{pid: 204, ppid: 1, env: fakeMark, status: "Name:\tx\n"},
		fakeProcess{pid: 205, ppid: 201, env: "LIZA_AGENT_GENERATION=peer\x00"},
		fakeProcess{pid: 206, ppid: 1, env: fakeMark + "LIZA_AGENT_GENERATION=peer\x00"},
		fakeProcess{pid: 207, ppid: 201, env: "LIZA_AGENT_GENERATION=\x00"},
	)
	killed, survivors, err := killedOn(t, root)
	if err != nil || !slices.Equal(killed, []int{201, 207}) || !slices.Equal(survivors, []int{202, 203, 204}) {
		t.Fatalf("killed %v, survivors %v, %v; want [201 207] and [202 203 204]", killed, survivors, err)
	}
}

func TestPrintableName(t *testing.T) {
	for name, want := range map[string]string{
		"pytest": "pytest", "a b(c)": "a b(c)", "é": "é",
		"x\ny": "x?y", "\x1b[2J": "?[2J", "\xff\r": "??", "\u202e": "?",
	} {
		if got := printableName(name); got != want {
			t.Errorf("printableName(%q) = %q, want %q", name, got, want)
		}
	}
}

// A scan reads the costly facts only of the session's own processes and their
// family: enough for a protected ancestor and an unmarked child to be judged.
func TestScanSessionReadsTheSessionsFamily(t *testing.T) {
	dir := canonicalPath(t.TempDir())
	cmd := exec.Command("sh", "-c", `LIZA_AGENT_GENERATION=family-gen sh -c 'echo $$; env -i /bin/sh -c "echo \$\$; exec /bin/sleep 60" & wait' & wait`)
	cmd.Dir, cmd.Env = dir, []string{"PATH=/usr/bin:/bin"}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); _ = cmd.Wait() })
	var shell, child int
	if _, err := fmt.Fscan(stdout, &shell, &child); err != nil {
		t.Fatal(err)
	}

	snapshot, err := scanSession(defaultProcRoot, os.Getpid(), "family-gen")
	if err != nil {
		t.Fatal(err)
	}
	for name, pid := range map[string]int{"ancestor": cmd.Process.Pid, "marked shell": shell, "cleared child": child} {
		facts, live := snapshot[pid]
		if !live || facts.cwd != dir || facts.marked != (pid == shell) || facts.foreign || facts.otherUser || facts.operation || facts.unidentified {
			t.Errorf("%s: facts = %+v, want cwd %s and marked = %t", name, facts, dir, pid == shell)
		}
	}
	if chain := (sessionStopper{self: os.Getpid()}).origin(snapshot, dir, child); !slices.Equal(chain, []int{child, shell}) {
		t.Errorf("child's chain = %v, want [%d %d]", chain, child, shell)
	}
}

func TestWatchExitSeesAnUnreapedExit(t *testing.T) {
	cmd := exec.Command("true")
	cmd.Env = []string{"PATH=/usr/bin:/bin"}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := cmd.Wait(); err != nil {
			t.Errorf("the watch consumed the exit status: %v", err)
		}
	}()
	exited, err := WatchExit(cmd.Process.Pid)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-exited:
	case <-time.After(3 * time.Second):
		t.Fatal("exit not reported")
	}
}
