package procscan

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/liza-mas/liza/internal/brand"
	"github.com/liza-mas/liza/internal/paths"
	"golang.org/x/sys/unix"
)

const (
	// sessionStopLimit bounds the passes that catch processes forked while
	// others were being stopped. The first pass always runs: a leftover that
	// exhausts the host slows the very scan that finds it.
	sessionStopLimit = 2 * time.Second
	// sessionStopPoll spaces the checks for a killed process to be gone.
	sessionStopPoll = 5 * time.Millisecond
	// sessionStopRetry spaces passes that could stop nothing.
	sessionStopRetry = 100 * time.Millisecond

	// deletedPathSuffix is what procfs appends to the path of an unlinked file
	// or directory.
	deletedPathSuffix = " (deleted)"
	// generationEnvSuffix is the suffix brand turns into the variable that
	// carries a session's registration token.
	generationEnvSuffix = "AGENT_GENERATION"
	// acpxQueueOwnerArg marks the process acpx detaches to serve later turns.
	acpxQueueOwnerArg = "__queue-owner"
	// initPID adopts orphans, so being its child says nothing about origin.
	initPID = 1
	// scanWorkers reads procfs concurrently.
	scanWorkers = 8
)

// commandCarriers are the engine subcommands that only run an agent's own
// command. Any other engine process is an engine operation: it stops itself
// once its claim is gone, and killing it could cut a transaction short.
var commandCarriers = []string{"admit", "run-live", "tool-result"}

// sessionFacts is what one scan read about one process. A flag about missing
// evidence is phrased so that it blocks a kill when set.
type sessionFacts struct {
	pid, ppid int
	start     uint64
	name      string
	cwd       string // without the deleted suffix; empty when unreadable
	marked    bool   // its environment holds the session's generation
	// foreign: its environment names another generation, or cannot be read.
	foreign bool
	// otherUser: it runs as another user, or its user cannot be read.
	otherUser bool
	operation bool // engine operation or acpx queue owner
	// unidentified: whether it is an operation could not be established.
	unidentified bool
}

type sessionSnapshot map[int]sessionFacts

// processHandle refers to one process for good: unlike a PID, it never comes
// to mean another one.
type processHandle interface {
	alive() bool
	kill() error
	close()
}

// sessionStopper holds the host access of StopSessionProcesses, so tests can
// replace it.
type sessionStopper struct {
	self  int
	limit time.Duration
	scan  func(generation string) (sessionSnapshot, error)
	open  func(pid int) (processHandle, error)
}

// StopSessionProcesses kills the commands an ended session left running.
//
// A process is stopped only when all of these hold, on two scans made around
// taking a handle on it:
//   - it runs as this user, with its working directory in the project, removed
//     directories included. A daemon an agent happened to start usually changes
//     directory, and peers may be using it;
//   - it carries the session's generation and no other. Without any, it
//     descends from a process that does, through live parents that meet the
//     same conditions;
//   - it does not work for a process of the session that left the project;
//   - it is not a live provider, an engine operation or the acpx queue owner,
//     nor a descendant or a live ancestor of one.
//
// Evidence that is missing never counts as permission: a process whose family
// cannot be read is left alone. So is one it cannot take a handle on, because a
// PID alone could come to mean another process.
func StopSessionProcesses(opts SessionStopOptions) (SessionStopResult, error) {
	if err := checkOwnPIDNamespace(defaultProcRoot, os.Getpid()); err != nil {
		return SessionStopResult{}, err
	}
	self := os.Getpid()
	stopper := sessionStopper{
		self:  self,
		limit: sessionStopLimit,
		scan: func(generation string) (sessionSnapshot, error) {
			return scanSession(defaultProcRoot, self, generation)
		},
		open: openPIDFD,
	}
	return stopper.stop(opts)
}

func (s sessionStopper) stop(opts SessionStopOptions) (SessionStopResult, error) {
	var result SessionStopResult
	if opts.Generation == "" || opts.ProjectRoot == "" {
		return result, nil
	}
	root, err := filepath.Abs(opts.ProjectRoot)
	if err != nil {
		return result, fmt.Errorf("resolve project root: %w", err)
	}
	root = canonicalPath(root)
	// Processes of the session seen in any scan. Killing a parent can hide that
	// a survivor belonged to the session.
	seen := make(sessionSnapshot)
	deadline := time.Now().Add(s.limit)
	for passes := 0; ; passes++ {
		first, err := s.scan(opts.Generation)
		if err != nil {
			return result, err
		}
		selected, undecided := s.classify(first, root, opts.LiveProviders, seen)
		if len(selected) == 0 && !undecided || passes > 0 && !time.Now().Before(deadline) {
			result.Survivors = stillRunning(first, seen)
			return result, nil
		}
		var stopped []SessionProcess
		if len(selected) > 0 {
			stopped, err = s.pass(first, selected, root, opts, seen, deadline)
			result.Stopped = append(result.Stopped, stopped...)
			if err != nil {
				return result, err
			}
		}
		if len(stopped) == 0 {
			time.Sleep(min(sessionStopRetry, s.limit))
		}
	}
}

// pass stops what both first and a second scan select. The handles are opened
// between the two: a process whose handle is still alive after the second scan
// is the one that scan described.
func (s sessionStopper) pass(first sessionSnapshot, selected []int, root string, opts SessionStopOptions, seen sessionSnapshot, deadline time.Time) ([]SessionProcess, error) {
	handles := make(map[int]processHandle)
	defer func() {
		for _, handle := range handles {
			handle.close()
		}
	}()
	for _, pid := range selected {
		for _, member := range s.origin(first, root, pid) {
			if _, held := handles[member]; held {
				continue
			}
			if handle, err := s.open(member); err == nil {
				handles[member] = handle
			}
		}
	}
	second, err := s.scan(opts.Generation)
	if err != nil {
		return nil, err
	}
	var stopped []SessionProcess
	var killed []processHandle
	// classify orders children before their parents, so killing a process never
	// breaks the chain that still has to prove another one's origin.
	confirmed, _ := s.classify(second, root, opts.LiveProviders, seen)
	for _, pid := range confirmed {
		if !slices.Contains(selected, pid) || !chainHeld(handles, s.origin(second, root, pid)) {
			continue
		}
		if handles[pid].kill() == nil {
			stopped = append(stopped, SessionProcess{PID: pid, Name: second[pid].name})
			killed = append(killed, handles[pid])
		}
	}
	for _, handle := range killed {
		for handle.alive() && time.Now().Before(deadline) {
			time.Sleep(sessionStopPoll)
		}
	}
	return stopped, nil
}

func chainHeld(handles map[int]processHandle, chain []int) bool {
	for _, pid := range chain {
		if handle, held := handles[pid]; !held || !handle.alive() {
			return false
		}
	}
	return len(chain) > 0
}

// classify returns the processes to stop, children before parents, and records
// in seen every process of the session that is not protected. undecided tells
// that evidence was missing about one of them, which a later scan may find.
func (s sessionStopper) classify(snapshot sessionSnapshot, root string, liveProviders []int, seen sessionSnapshot) (selected []int, undecided bool) {
	protected := s.families(snapshot, func(facts sessionFacts) bool {
		return facts.pid == s.self || facts.operation || slices.Contains(liveProviders, facts.pid)
	})
	unclear := s.families(snapshot, func(facts sessionFacts) bool { return facts.unidentified })
	for pid, facts := range snapshot {
		if protected[pid] || len(s.origin(snapshot, root, pid)) == 0 {
			continue
		}
		seen[pid] = facts
		ancestors, complete := snapshot.ancestors(s.self, pid)
		if facts.otherUser || !pathWithin(root, facts.cwd) || slices.ContainsFunc(ancestors, func(pid int) bool {
			return snapshot[pid].marked && !pathWithin(root, snapshot[pid].cwd)
		}) {
			continue
		}
		if !complete || unclear[pid] {
			undecided = true
			continue
		}
		selected = append(selected, pid)
	}
	depth := func(pid int) int {
		ancestors, _ := snapshot.ancestors(s.self, pid)
		return len(ancestors)
	}
	slices.SortFunc(selected, func(a, b int) int {
		if deeper := depth(b) - depth(a); deeper != 0 {
			return deeper
		}
		return a - b
	})
	return selected, undecided
}

// families returns the processes that match, with their descendants and live
// ancestors. An ancestor's other children are not included.
func (s sessionStopper) families(snapshot sessionSnapshot, matches func(sessionFacts) bool) map[int]bool {
	members := make(map[int]bool)
	for pid, facts := range snapshot {
		ancestors, _ := snapshot.ancestors(s.self, pid)
		if matches(facts) {
			members[pid] = true
			for _, ancestor := range ancestors {
				members[ancestor] = true
			}
		} else if slices.ContainsFunc(ancestors, func(pid int) bool { return matches(snapshot[pid]) }) {
			members[pid] = true
		}
	}
	return members
}

// ancestors lists the live parents of pid, nearest first, up to and excluding
// self or init. Those adopt orphans, so their child may be exactly what a
// session left behind. complete is false when the list ends before that, at a
// parent that could not be read or that ended meanwhile.
func (snapshot sessionSnapshot) ancestors(self, pid int) (chain []int, complete bool) {
	child := snapshot[pid]
	// A parent outside the PID namespace reads as 0.
	for child.ppid != initPID && child.ppid != 0 && (child.ppid != self || pid == self) {
		parent, live := snapshot[child.ppid]
		// A parent younger than its child is a reused PID.
		if !live || parent.start > child.start || slices.Contains(chain, parent.pid) {
			return chain, false
		}
		chain = append(chain, parent.pid)
		child = parent
	}
	return chain, true
}

// origin returns the processes that prove pid belongs to the session: pid
// alone when it carries the generation, else pid and its live parents up to the
// nearest that does. It returns nil without such proof. Origin does not pass
// through a process that belongs to something else or left the project.
func (s sessionStopper) origin(snapshot sessionSnapshot, root string, pid int) []int {
	facts := snapshot[pid]
	if facts.foreign {
		return nil
	}
	if facts.marked {
		return []int{pid}
	}
	ancestors, _ := snapshot.ancestors(s.self, pid)
	for i, ancestor := range ancestors {
		facts := snapshot[ancestor]
		if facts.foreign || facts.otherUser || !pathWithin(root, facts.cwd) {
			return nil
		}
		if facts.marked {
			return append([]int{pid}, ancestors[:i+1]...)
		}
	}
	return nil
}

func stillRunning(snapshot, seen sessionSnapshot) []SessionProcess {
	var running []SessionProcess
	for pid, facts := range seen {
		if current, live := snapshot[pid]; live && current.start == facts.start {
			running = append(running, SessionProcess{PID: pid, Name: current.name})
		}
	}
	slices.SortFunc(running, func(a, b SessionProcess) int { return a.PID - b.PID })
	return running
}

// pathWithin reports whether path is root or below it.
func pathWithin(root, path string) bool {
	if path == "" {
		return false
	}
	rel, err := filepath.Rel(root, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, "../")
}

// checkOwnPIDNamespace refuses a procfs mounted for another PID namespace: its
// numbers would name other processes to this one.
func checkOwnPIDNamespace(procRoot string, self int) error {
	data, err := os.ReadFile(filepath.Join(procRoot, "self", "status"))
	if err != nil {
		return fmt.Errorf("read own process status: %w", err)
	}
	for line := range strings.Lines(string(data)) {
		if value, ok := strings.CutPrefix(line, "NSpid:"); ok {
			if pids := strings.Fields(value); len(pids) == 1 && pids[0] == strconv.Itoa(self) {
				return nil
			}
			break
		}
	}
	return errors.New("procfs does not show this process's own PID namespace")
}

// scanSession reads the live processes. Every process gets its identity and
// parent. The other facts take more reads, so only processes they can matter
// for get them: those of the session, their descendants and their ancestors.
//
// A process that ends meanwhile is left out. A fact the kernel withholds from
// this user is recorded as missing. Any other failure, such as having no free
// descriptor, could hide anything, so it fails the scan.
func scanSession(procRoot string, self int, generation string) (sessionSnapshot, error) {
	engine, err := os.Readlink(filepath.Join(procRoot, "self", "exe"))
	if err != nil {
		return nil, fmt.Errorf("read own executable: %w", err)
	}
	engine = strings.TrimSuffix(engine, deletedPathSuffix)
	pids, err := listProcesses(procRoot)
	if err != nil {
		return nil, err
	}
	snapshot := make(sessionSnapshot, len(pids))
	if err := snapshot.read(pids, func(pid int) (sessionFacts, error) {
		facts, err := readStat(procDir(procRoot, pid), pid)
		if errors.Is(err, os.ErrPermission) {
			// Its children then have an incomplete ancestry.
			err = errProcessGone
		}
		return facts, err
	}); err != nil {
		return nil, err
	}

	// This process received the generation, so it is older than every process
	// that inherited it.
	var candidates []int
	for pid, facts := range snapshot {
		if pid != self && facts.start >= snapshot[self].start {
			candidates = append(candidates, pid)
		}
	}
	if err := snapshot.read(candidates, func(pid int) (sessionFacts, error) {
		facts := snapshot[pid]
		var err error
		facts.marked, facts.foreign, err = readGeneration(procDir(procRoot, pid), generation)
		return facts, err
	}); err != nil {
		return nil, err
	}

	family, relevant := make(map[int]bool), make(map[int]bool)
	for pid := range snapshot {
		ancestors, _ := snapshot.ancestors(self, pid)
		if snapshot[pid].marked || slices.ContainsFunc(ancestors, func(pid int) bool { return snapshot[pid].marked }) {
			family[pid], relevant[pid] = true, true
			for _, ancestor := range ancestors {
				relevant[ancestor] = true
			}
		}
	}
	if err := snapshot.read(slices.Collect(maps.Keys(relevant)), func(pid int) (sessionFacts, error) {
		return readDetails(procDir(procRoot, pid), snapshot[pid], engine, family[pid])
	}); err != nil {
		return nil, err
	}
	return snapshot, nil
}

// read replaces the facts of pids with what readOne returns, on a few
// goroutines, and drops the processes that are gone.
func (snapshot sessionSnapshot) read(pids []int, readOne func(pid int) (sessionFacts, error)) error {
	type outcome struct {
		facts sessionFacts
		err   error
	}
	for i, got := range readEach(pids, func(pid int) outcome {
		facts, err := readOne(pid)
		return outcome{facts, err}
	}) {
		switch {
		case errors.Is(got.err, errProcessGone), errors.Is(got.err, os.ErrNotExist), errors.Is(got.err, unix.ESRCH):
			delete(snapshot, pids[i])
		case got.err != nil:
			return fmt.Errorf("read process %d: %w", pids[i], got.err)
		default:
			snapshot[pids[i]] = got.facts
		}
	}
	return nil
}

// readGeneration reports whether the environment of the process at dir holds
// generation, and whether it holds another one or cannot be read.
func readGeneration(dir, generation string) (marked, foreign bool, err error) {
	environ, err := os.ReadFile(filepath.Join(dir, "environ"))
	if errors.Is(err, os.ErrPermission) {
		return false, true, nil
	}
	if err != nil {
		return false, false, err
	}
	for entry := range strings.SplitSeq(string(environ), "\x00") {
		name, value, _ := strings.Cut(entry, "=")
		if value == "" || name != brand.EnvName(generationEnvSuffix) && name != brand.LegacyEnvName(generationEnvSuffix) {
			continue
		}
		if value == generation {
			marked = true
		} else {
			foreign = true
		}
	}
	return marked, foreign, nil
}

// readDetails adds the facts that decide what may be done with a process.
// inFamily tells a process of the session, or below one, from a mere ancestor.
func readDetails(dir string, facts sessionFacts, engine string, inFamily bool) (sessionFacts, error) {
	status, err := os.ReadFile(filepath.Join(dir, "status"))
	if err != nil && !errors.Is(err, os.ErrPermission) {
		return facts, err
	}
	facts.otherUser = !runsAs(string(status), os.Getuid())
	if facts.cwd, _, err = readCWD(dir); err != nil && !errors.Is(err, os.ErrPermission) {
		return facts, err
	}
	argv, argvErr := readCmdline(filepath.Join(dir, "cmdline"))
	if argvErr != nil && !errors.Is(argvErr, os.ErrPermission) {
		return facts, argvErr
	}
	exe, exeErr := os.Readlink(filepath.Join(dir, "exe"))
	if exeErr != nil && !errors.Is(exeErr, os.ErrPermission) {
		return facts, exeErr
	}
	facts.operation = isSessionOperation(argv, exeErr == nil && strings.TrimSuffix(exe, deletedPathSuffix) == engine)
	// An ancestor from outside the session, such as a login service, may hide
	// its executable. Its arguments then identify it well enough.
	facts.unidentified = !facts.operation && (len(argv) == 0 || exeErr != nil && inFamily)
	return facts, nil
}

// runsAs reports whether a /proc/<pid>/status text names uid as both the real
// and the effective user.
func runsAs(status string, uid int) bool {
	for line := range strings.Lines(status) {
		if value, ok := strings.CutPrefix(line, "Uid:"); ok {
			ids := strings.Fields(value)
			want := strconv.Itoa(uid)
			return len(ids) > 1 && ids[0] == want && ids[1] == want
		}
	}
	return false
}

func procDir(procRoot string, pid int) string { return filepath.Join(procRoot, strconv.Itoa(pid)) }

// readEach calls read for every PID on a few goroutines, since a scan is many
// small reads, and returns the results in the order of pids.
func readEach[T any](pids []int, read func(pid int) T) []T {
	results := make([]T, len(pids))
	var next atomic.Int64
	var workers sync.WaitGroup
	for range min(scanWorkers, len(pids)) {
		workers.Go(func() {
			for i := next.Add(1) - 1; i < int64(len(pids)); i = next.Add(1) - 1 {
				results[i] = read(pids[i])
			}
		})
	}
	workers.Wait()
	return results
}

// isSessionOperation reports whether argv is an engine operation or the acpx
// queue owner, which outlive a session on purpose.
func isSessionOperation(argv []string, sameExecutable bool) bool {
	if len(argv) == 0 {
		return sameExecutable
	}
	if sameExecutable || isAgentImageName(filepath.Base(argv[0])) {
		for _, arg := range argv[1:] {
			if !strings.HasPrefix(arg, "-") {
				return !slices.Contains(commandCarriers, arg)
			}
		}
		return true
	}
	return slices.Contains(argv, acpxQueueOwnerArg)
}

func listProcesses(procRoot string) ([]int, error) {
	dir, err := os.Open(procRoot)
	if err != nil {
		return nil, fmt.Errorf("scan procfs: %w", err)
	}
	defer dir.Close()
	names, err := dir.Readdirnames(-1)
	if err != nil {
		return nil, fmt.Errorf("scan procfs: %w", err)
	}
	var pids []int
	for _, name := range names {
		if pid, err := strconv.Atoi(name); err == nil {
			pids = append(pids, pid)
		}
	}
	return pids, nil
}

// Positions in /proc/<pid>/stat counted from the state, the first field after
// the parenthesized name.
const (
	statStateField = 0
	statPPIDField  = 1
	statStartField = 19
)

// errProcessGone reports a process that ended, a zombie included.
var errProcessGone = errors.New("process ended")

// readStat reads the identity and parent of a process.
func readStat(dir string, pid int) (sessionFacts, error) {
	data, err := os.ReadFile(filepath.Join(dir, "stat"))
	if err != nil {
		return sessionFacts{}, err
	}
	text := string(data)
	// The name may itself contain spaces and parentheses.
	open, end := strings.IndexByte(text, '('), strings.LastIndexByte(text, ')')
	if open < 0 || end < open {
		return sessionFacts{}, errors.New("malformed process stat")
	}
	fields := strings.Fields(text[end+1:])
	if len(fields) <= statStartField {
		return sessionFacts{}, errors.New("short process stat")
	}
	if fields[statStateField] == "Z" || fields[statStateField] == "X" {
		return sessionFacts{}, errProcessGone
	}
	ppid, ppidErr := strconv.Atoi(fields[statPPIDField])
	start, startErr := strconv.ParseUint(fields[statStartField], 10, 64)
	if err := errors.Join(ppidErr, startErr); err != nil {
		return sessionFacts{}, err
	}
	return sessionFacts{pid: pid, ppid: ppid, start: start, name: printableName(text[open+1 : end])}, nil
}

// printableName keeps a name on one line of a log or terminal: a process can
// set its own to anything.
func printableName(name string) string {
	return strings.Map(func(r rune) rune {
		if r == utf8.RuneError || !unicode.IsPrint(r) {
			return '?'
		}
		return r
	}, name)
}

// readCWD returns the working directory of the process at dir and whether that
// directory was removed.
func readCWD(dir string) (cwd string, removed bool, err error) {
	cwd, err = os.Readlink(filepath.Join(dir, "cwd"))
	if err != nil {
		return "", false, err
	}
	path, marked := strings.CutSuffix(cwd, deletedPathSuffix)
	if !marked {
		return cwd, false, nil
	}
	// A live directory may really be named that way.
	if _, err := os.Lstat(cwd); err == nil {
		return cwd, false, nil
	}
	return path, true, nil
}

type pidfdHandle int

func openPIDFD(pid int) (processHandle, error) {
	fd, err := unix.PidfdOpen(pid, 0)
	if err != nil {
		return nil, fmt.Errorf("open process handle: %w", err)
	}
	return pidfdHandle(fd), nil
}

func (h pidfdHandle) alive() bool {
	ready, err := pollPIDFD(int(h), 0)
	return err == nil && !ready
}

func (h pidfdHandle) kill() error {
	return unix.PidfdSendSignal(int(h), unix.SIGKILL, nil, 0)
}

func (h pidfdHandle) close() { _ = unix.Close(int(h)) }

// pollPIDFD reports whether the process of fd has ended; a zombie has.
func pollPIDFD(fd, timeoutMillis int) (bool, error) {
	fds := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}
	for {
		n, err := unix.Poll(fds, timeoutMillis)
		if errors.Is(err, unix.EINTR) {
			continue
		}
		return n > 0, err
	}
}

// WatchExit returns a channel closed when pid, an unreaped child of this
// process, ends. It leaves the exit status for Wait, which may win the race.
// The channel stays open if the watch itself fails, so a caller must not rely
// on it alone.
func WatchExit(pid int) (<-chan struct{}, error) {
	fd, err := unix.PidfdOpen(pid, 0)
	if err != nil {
		return nil, fmt.Errorf("open process handle: %w", err)
	}
	exited := make(chan struct{})
	go func() {
		defer unix.Close(fd)
		if ended, err := pollPIDFD(fd, -1); err == nil && ended {
			close(exited)
		}
	}()
	return exited, nil
}

// FindRemovedWorktreeProcesses lists the processes whose working directory was
// in a task worktree of worktreesDir that no longer exists, as far as this user
// may read it. A directory deleted inside a worktree that still exists does not
// count. The directory does not tell who started a process, so callers only
// report it.
//
// Ceiling: once a worktree is created again under the same task ID, a process
// left in the old one is no longer listed.
func FindRemovedWorktreeProcesses(worktreesDir string) ([]RemovedWorktreeProcess, error) {
	pids, err := listProcesses(defaultProcRoot)
	if err != nil {
		return nil, err
	}
	// The worktrees directory itself may be gone; its parent is the project.
	root := filepath.Join(canonicalPath(filepath.Dir(worktreesDir)), filepath.Base(worktreesDir))
	var found []RemovedWorktreeProcess
	for i, cwd := range readEach(pids, func(pid int) string {
		if cwd, removed, err := readCWD(procDir(defaultProcRoot, pid)); err == nil && removed {
			return cwd
		}
		return ""
	}) {
		if cwd == root || !pathWithin(root, cwd) {
			continue
		}
		rel, _ := filepath.Rel(root, cwd)
		taskID, _, _ := strings.Cut(rel, "/")
		if paths.ValidateTaskID(taskID) != nil {
			continue
		}
		if _, err := os.Lstat(filepath.Join(root, taskID)); !errors.Is(err, os.ErrNotExist) {
			continue
		}
		facts, err := readStat(procDir(defaultProcRoot, pids[i]), pids[i])
		if err != nil {
			continue
		}
		found = append(found, RemovedWorktreeProcess{
			SessionProcess: SessionProcess{PID: facts.pid, Name: facts.name},
			TaskID:         taskID,
			StartTicks:     facts.start,
		})
	}
	slices.SortFunc(found, func(a, b RemovedWorktreeProcess) int { return a.PID - b.PID })
	return found, nil
}
