package ops

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/liza-mas/liza/internal/db"
	"github.com/liza-mas/liza/internal/filelock"
	"github.com/liza-mas/liza/internal/models"
	"github.com/liza-mas/liza/internal/paths"
	"github.com/liza-mas/liza/internal/testhelpers"
)

func shortAdmissionSlotPoll(t *testing.T) {
	t.Helper()
	previous := admissionSlotPollInterval
	admissionSlotPollInterval = 10 * time.Millisecond
	t.Cleanup(func() { admissionSlotPollInterval = previous })
}

func setupAdmitProject(t *testing.T, limits ...models.AdmissionLimit) string {
	t.Helper()
	shortAdmissionSlotPoll(t)
	root := t.TempDir()
	statePath, _ := testhelpers.SetupLizaDir(t, root)
	state := testhelpers.CreateValidState()
	state.Config.AdmissionLimits = limits
	testhelpers.WriteInitialState(t, statePath, state)
	return root
}

func testAdmissionLimit(class string, max int) models.AdmissionLimit {
	return models.AdmissionLimit{Class: class, MaxConcurrent: max, Match: []string{"heavy"}}
}

// holdAdmissionSlots takes limits' slots for the test, released at cleanup.
func holdAdmissionSlots(t *testing.T, root string, limits ...models.AdmissionLimit) *admissionSlots {
	t.Helper()
	slots := &admissionSlots{deadline: time.Now()}
	if err := slots.acquire(context.Background(), root, limits); err != nil {
		t.Fatalf("hold admission slots: %v", err)
	}
	t.Cleanup(slots.release)
	return slots
}

func slotFree(t *testing.T, root, class string, index int) bool {
	t.Helper()
	held, acquired, err := filelock.New(filepath.Join(paths.New(root).AdmissionSlotsDir(), class, fmt.Sprintf("slot-%d", index))).TryHold("test-probe")
	if err != nil {
		t.Fatal(err)
	}
	if acquired {
		_ = held.Release()
	}
	return acquired
}

func queuedTickets(t *testing.T, root, class string) int {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(paths.New(root).AdmissionSlotsDir(), class, "queue"))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	count := 0
	for _, entry := range entries {
		if filepath.Ext(entry.Name()) == ".lock" {
			count++
		}
	}
	return count
}

func waitForTickets(t *testing.T, root, class string, want int) {
	t.Helper()
	ticker := time.NewTicker(5 * time.Millisecond)
	defer ticker.Stop()
	deadline := time.After(testhelpers.LivenessTimeout)
	for queuedTickets(t, root, class) != want {
		select {
		case <-ticker.C:
		case <-deadline:
			t.Fatalf("class %s queue never reached %d tickets (has %d)", class, want, queuedTickets(t, root, class))
		}
	}
}

func TestAdmissionSlotWaitSharesTheAcceptanceCap(t *testing.T) {
	if got := admissionSlotWait(3600); got != admissionSlotCap-time.Hour {
		t.Fatalf("wait for a 3600 s budget = %s", got)
	}
	if got := admissionSlotWait(0); got != admissionSlotCap-10*time.Minute {
		t.Fatalf("wait for the default budget = %s", got)
	}
	// Callers no submit grace covers (update-review-commit, the heal) keep it.
	if got := admissionSlotWait(int(admissionSlotCap / time.Second)); got != 0 {
		t.Fatalf("a budget at the cap must get a single try, wait = %s", got)
	}
}

func TestSubmitAdmissionSlotWaitHasAFloor(t *testing.T) {
	cap := int(admissionSlotCap / time.Second)
	floor := int(submitSlotWaitFloor / time.Second)
	if got := submitAdmissionSlotWait(cap); got != submitSlotWaitFloor {
		t.Fatalf("submit budgeted at the cap waits %s, want the floor %s", got, submitSlotWaitFloor)
	}
	if got := submitAdmissionSlotWait(cap - floor + 1); got != submitSlotWaitFloor {
		t.Fatalf("submit budgeted just past cap - floor waits %s, want the floor", got)
	}
	if got := submitAdmissionSlotWait(3600); got != admissionSlotCap-time.Hour {
		t.Fatalf("submit budgeted 3600 s waits %s, want cap - budget", got)
	}
	for _, budget := range []int{0, 1, 3600, cap - floor, cap} {
		if total := submitAdmissionSlotWait(budget) + acceptanceBatchTimeout(budget); total > admissionSlotCap+submitSlotWaitFloor {
			t.Fatalf("budget %d: wait plus batch %s exceeds cap plus floor", budget, total)
		}
	}
	if MaxInflightSubmitGrace < admissionSlotCap+SubmitSlotWaitFloor+submitGraceMargin {
		t.Fatalf("submit grace %s does not cover the cap, the floor and the margin", MaxInflightSubmitGrace)
	}
}

// TestAdmissionTicketDropWaitsForTheQueueLock pins that a waiter removes its own
// ticket only under the queue lock that every probe of a ticket holds: on
// Windows, a probe opening a ticket while its owner deletes it fails with a
// sharing violation.
func TestAdmissionTicketDropWaitsForTheQueueLock(t *testing.T) {
	queue := t.TempDir()
	ticketPath := filepath.Join(queue, "0-ticket")
	ticket, acquired, err := filelock.New(ticketPath).TryHold(admissionWaitLockOperation)
	if err != nil || !acquired {
		t.Fatalf("ticket hold: acquired=%v err=%v", acquired, err)
	}
	locked, unlock := make(chan struct{}), make(chan struct{})
	lockErr := make(chan error, 1)
	go func() {
		lockErr <- filelock.New(queue).WithLockOperation(admissionQueueLockOperation, func() error {
			close(locked)
			<-unlock
			return nil
		})
	}()
	<-locked
	dropped := make(chan struct{})
	go func() {
		dropAdmissionTicket(filelock.New(queue), ticketPath, ticket)
		close(dropped)
	}()
	select {
	case <-dropped:
		close(unlock)
		t.Fatal("the ticket was dropped while another process held the queue lock")
	case <-time.After(200 * time.Millisecond):
	}
	if _, err := os.Stat(ticketPath + admissionLockFileSuffix); err != nil {
		t.Fatalf("ticket gone while the queue lock is held: %v", err)
	}
	close(unlock)
	if err := <-lockErr; err != nil {
		t.Fatal(err)
	}
	<-dropped
	if _, err := os.Stat(ticketPath + admissionLockFileSuffix); !os.IsNotExist(err) {
		t.Fatalf("ticket left after the queue lock freed: %v", err)
	}
}

func TestAdmissionSlotsNeverExceedMaxConcurrent(t *testing.T) {
	shortAdmissionSlotPoll(t)
	root := t.TempDir()
	const waiters = 5
	for _, max := range []int{1, 2} {
		limit := testAdmissionLimit(fmt.Sprintf("cap-%d", max), max)
		var holding atomic.Int32
		acquired := make(chan struct{}, waiters)
		proceed := make(chan struct{})
		var wg sync.WaitGroup
		// A failed check must not leave waiters behind: holders would block on
		// proceed forever, and queued ones would report on a finished test.
		ctx, cancel := context.WithCancel(context.Background())
		var closeProceed sync.Once
		t.Cleanup(func() {
			cancel()
			closeProceed.Do(func() { close(proceed) })
			wg.Wait()
		})
		for range waiters {
			wg.Add(1)
			go func() {
				defer wg.Done()
				slots := &admissionSlots{deadline: time.Now().Add(10 * time.Second)}
				err := slots.acquire(ctx, root, []models.AdmissionLimit{limit})
				if err != nil {
					if ctx.Err() == nil {
						t.Error(err)
					}
				} else if holding.Add(1) > int32(max) {
					t.Errorf("max_concurrent %d: more holders at once", max)
				}
				acquired <- struct{}{}
				if err == nil {
					<-proceed
					holding.Add(-1)
					slots.release()
				}
			}()
		}
		// The first max waiters hold; every other one queues behind them.
		for range max {
			<-acquired
		}
		waitForTickets(t, root, limit.Class, waiters-max)
		if got := holding.Load(); got != int32(max) {
			t.Fatalf("max_concurrent %d: %d holders with %d queued", max, got, waiters-max)
		}
		for range waiters - max {
			proceed <- struct{}{}
			<-acquired
		}
		closeProceed.Do(func() { close(proceed) })
		wg.Wait()
	}
}

// queueAdmissionWaiters queues n waiters for limit in order, each with a 10 s
// deadline, and sends each acquisition's result on the returned channel. At
// cleanup, waiters still queued are cancelled and slots taken are released.
func queueAdmissionWaiters(t *testing.T, root string, limit models.AdmissionLimit, n int) <-chan error {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	results := make(chan error, n)
	var wg sync.WaitGroup
	var mu sync.Mutex
	var taken []*admissionSlots
	t.Cleanup(func() {
		cancel()
		wg.Wait()
		for _, slots := range taken {
			slots.release()
		}
	})
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			slots := &admissionSlots{deadline: time.Now().Add(10 * time.Second)}
			err := slots.acquire(ctx, root, []models.AdmissionLimit{limit})
			if err == nil {
				mu.Lock()
				taken = append(taken, slots)
				mu.Unlock()
			}
			results <- err
		}()
		waitForTickets(t, root, limit.Class, i+1)
	}
	return results
}

// requireAdmitted fails unless a waiter eventually acquires.
func requireAdmitted(t *testing.T, results <-chan error, what string) {
	t.Helper()
	select {
	case err := <-results:
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
	case <-time.After(testhelpers.LivenessTimeout):
		t.Fatalf("%s: no waiter acquired within %s", what, testhelpers.LivenessTimeout)
	}
}

// requireStillQueued fails if a waiter returns within settle.
func requireStillQueued(t *testing.T, results <-chan error, settle time.Duration, what string) {
	t.Helper()
	select {
	case err := <-results:
		t.Fatalf("%s: a waiter returned (err = %v)", what, err)
	case <-time.After(settle):
	}
}

func shortAdmissionLimitRefresh(t *testing.T) {
	t.Helper()
	previous := admissionLimitRefreshInterval
	admissionLimitRefreshInterval = 20 * time.Millisecond
	t.Cleanup(func() { admissionLimitRefreshInterval = previous })
}

func TestQueuedAdmissionWaitersSeeARaisedLimit(t *testing.T) {
	shortAdmissionLimitRefresh(t)
	limit := testAdmissionLimit("raised", 1)
	root := setupAdmitProject(t, limit)
	// GIVEN the class's only slot held and two waiters queued behind it
	holdAdmissionSlots(t, root, limit)
	results := queueAdmissionWaiters(t, root, limit, 2)

	// WHEN the operator raises the class to 3
	limit.MaxConcurrent = 3
	if _, err := SetAdmissionLimit(root, SetAdmissionLimitInput{Limit: limit, Replace: true, Reason: "test raise"}); err != nil {
		t.Fatal(err)
	}

	// THEN both queued waiters take the new slots while slot-0 stays held
	requireAdmitted(t, results, "first queued waiter after the raise")
	requireAdmitted(t, results, "second queued waiter after the raise")
	for i := range 3 {
		if slotFree(t, root, "raised", i) {
			t.Fatalf("slot-%d is free; want slot-0 still held and slots 1-2 taken by the queued waiters", i)
		}
	}
}

func TestQueuedAdmissionWaiterSeesALoweredLimit(t *testing.T) {
	shortAdmissionLimitRefresh(t)
	limit := testAdmissionLimit("lowered", 2)
	root := setupAdmitProject(t, limit)
	// GIVEN both slots of a class at max 2 held and a waiter queued
	first := holdAdmissionSlots(t, root, limit)
	second := holdAdmissionSlots(t, root, limit)
	results := queueAdmissionWaiters(t, root, limit, 1)

	// WHEN the operator lowers the class to 1 and the waiter has re-read it
	limit.MaxConcurrent = 1
	if _, err := SetAdmissionLimit(root, SetAdmissionLimitInput{Limit: limit, Replace: true, Reason: "test lower"}); err != nil {
		t.Fatal(err)
	}
	requireStillQueued(t, results, 300*time.Millisecond, "waiter while both slots are held")

	// THEN slot-1, now above the limit, frees without admitting it
	second.release()
	requireStillQueued(t, results, 300*time.Millisecond, "waiter after slot-1 above the lowered limit freed")
	// AND slot-0 admits it
	first.release()
	requireAdmitted(t, results, "waiter after slot-0 freed")
	if !slotFree(t, root, "lowered", 1) {
		t.Fatal("the waiter took slot-1 above the lowered limit")
	}
}

func TestQueuedAdmissionWaiterKeepsItsLimitWhenARefreshFindsNone(t *testing.T) {
	cases := map[string]func(t *testing.T, root string){
		"class removed": func(t *testing.T, root string) {
			if _, err := RemoveAdmissionLimit(root, "kept", "test remove"); err != nil {
				t.Fatal(err)
			}
		},
		"entry invalid": func(t *testing.T, root string) {
			err := db.For(paths.New(root).StatePath()).Modify(func(state *models.State) error {
				state.Config.AdmissionLimits[0].MaxConcurrent = 0
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
		},
		"state unreadable": func(t *testing.T, root string) {
			if err := os.WriteFile(paths.New(root).StatePath(), []byte("config: ["), 0o644); err != nil {
				t.Fatal(err)
			}
		},
	}
	for name, change := range cases {
		t.Run(name, func(t *testing.T) {
			shortAdmissionLimitRefresh(t)
			limit := testAdmissionLimit("kept", 1)
			root := setupAdmitProject(t, limit)
			// GIVEN the class's only slot held and a waiter queued
			holder := holdAdmissionSlots(t, root, limit)
			results := queueAdmissionWaiters(t, root, limit, 1)

			// WHEN its refreshes find no valid limit for the class
			change(t, root)

			// THEN it keeps waiting for the slot it knew, and takes it
			requireStillQueued(t, results, 300*time.Millisecond, "waiter after the refresh found no limit")
			holder.release()
			requireAdmitted(t, results, "waiter after its known slot freed")
		})
	}
}

func TestAdmissionSlotsServeWaitersInArrivalOrder(t *testing.T) {
	shortAdmissionSlotPoll(t)
	root := t.TempDir()
	limit := testAdmissionLimit("fifo", 1)
	first := holdAdmissionSlots(t, root, limit)

	order := make(chan string, 2)
	release := map[string]chan struct{}{"early": make(chan struct{}), "late": make(chan struct{})}
	waiter := func(name string) {
		slots := &admissionSlots{deadline: time.Now().Add(10 * time.Second)}
		if err := slots.acquire(context.Background(), root, []models.AdmissionLimit{limit}); err != nil {
			t.Error(err)
			return
		}
		order <- name
		<-release[name]
		slots.release()
	}
	go waiter("early")
	waitForTickets(t, root, "fifo", 1)
	go waiter("late")
	waitForTickets(t, root, "fifo", 2)

	first.release()
	if got := <-order; got != "early" {
		t.Fatalf("freed slot went to %s ahead of the earlier waiter", got)
	}
	select {
	case got := <-order:
		t.Fatalf("%s acquired while the only slot was held", got)
	case <-time.After(100 * time.Millisecond):
	}
	close(release["early"])
	if got := <-order; got != "late" {
		t.Fatalf("second slot holder = %s", got)
	}
	close(release["late"])
}

func TestAdmissionSlotsServeCanonicalThenDeferredThenLocalWaiters(t *testing.T) {
	shortAdmissionSlotPoll(t)
	root := t.TempDir()
	limit := testAdmissionLimit("priority", 1)
	first := holdAdmissionSlots(t, root, limit)
	// The deferred waiter has no deadline; the context ends it if it is never served.
	ctx, cancel := context.WithTimeout(context.Background(), testhelpers.LivenessTimeout)
	var running sync.WaitGroup
	defer func() { // Also on failure: no waiter may outlive the test.
		cancel()
		running.Wait()
	}()

	waiters := []struct {
		name  string
		slots *admissionSlots
	}{
		{"local", newLocalAdmissionSlots(testhelpers.LivenessTimeout)},
		{"deferred", newQueuedAdmissionSlots()},
		{"canonical", &admissionSlots{deadline: time.Now().Add(testhelpers.LivenessTimeout)}},
	}
	order := make(chan string, len(waiters))
	release := map[string]chan struct{}{}
	for _, w := range waiters {
		release[w.name] = make(chan struct{})
	}
	waiter := func(name string, slots *admissionSlots) {
		if err := slots.acquire(ctx, root, []models.AdmissionLimit{limit}); err != nil {
			if !errors.Is(err, context.Canceled) {
				t.Error(err)
			}
			return
		}
		defer slots.release()
		order <- name
		select {
		case <-release[name]:
		case <-ctx.Done():
		}
	}
	// GIVEN a local, then a deferred, then a canonical waiter queued in turn
	for i, w := range waiters {
		running.Go(func() { waiter(w.name, w.slots) })
		waitForTickets(t, root, "priority", i+1)
	}

	// WHEN the slot frees and each holder releases in turn, THEN the
	// canonical waiter is served first, the deferred probe next, admit last
	first.release()
	for _, want := range []string{"canonical", "deferred", "local"} {
		select {
		case got := <-order:
			if got != want {
				t.Fatalf("freed slot went to the %s waiter, want %s", got, want)
			}
		case <-ctx.Done():
			t.Fatalf("the freed slot never went to the %s waiter", want)
		}
		select {
		case got := <-order:
			t.Fatalf("%s acquired while the only slot was held", got)
		case <-time.After(100 * time.Millisecond):
		}
		close(release[want])
	}
}

// A waiter that found itself first can be paused before it takes a slot, while
// a waiter that outranks it queues and the slot frees. ADR-0209 still serves
// the higher tier first.
func TestAdmissionWaiterTakesNoSlotOnceAHigherTierQueued(t *testing.T) {
	shortAdmissionSlotPoll(t)
	root := t.TempDir()
	limit := testAdmissionLimit("overtaken", 1)
	first := holdAdmissionSlots(t, root, limit)
	dir := filepath.Join(paths.New(root).AdmissionSlotsDir(), limit.Class)

	// GIVEN a deferred head that re-reads the limit, which it does between
	// finding itself first and trying the slot; meanwhile a canonical ticket
	// queues and the only slot frees
	canonicalTicket := filelock.New(filepath.Join(dir, admissionQueueDirName, fmt.Sprintf("%d-%020d-canonical", admissionTierCanonical, time.Now().UnixNano())))
	queued := make(chan *filelock.Held, 1)
	var once sync.Once
	overtake := func() (int, bool) {
		once.Do(func() {
			held, acquired, err := canonicalTicket.TryHold(admissionWaitLockOperation)
			if err != nil || !acquired {
				t.Errorf("queue the canonical ticket: acquired %t, err %v", acquired, err)
			}
			first.release()
			queued <- held
		})
		return 0, false
	}
	ctx, cancel := context.WithTimeout(context.Background(), testhelpers.LivenessTimeout)
	defer cancel()
	waiting := make(chan int, 1)
	reportAhead := func(ahead int) {
		if ahead > 0 {
			select {
			case waiting <- ahead:
			default:
			}
		}
	}
	type result struct {
		held *admissionSlot
		err  error
	}
	results := make(chan result, 1)
	go func() {
		held, err := acquireAdmissionSlot(ctx, dir, limit, time.Time{}, admissionTierDeferred, reportAhead, overtake)
		results <- result{held, err}
	}()

	// THEN the deferred waiter goes back to waiting and leaves the slot free
	var canonical *filelock.Held
	select {
	case canonical = <-queued:
	case got := <-results:
		t.Fatalf("deferred waiter returned before it re-read the limit: held %t, err %v", got.held != nil, got.err)
	}
	if canonical == nil {
		t.Fatal("no canonical ticket to wait behind")
	}
	select {
	case got := <-results:
		if got.held != nil {
			_ = got.held.Release()
		}
		t.Fatalf("deferred waiter took the slot past a queued canonical one (err %v)", got.err)
	case ahead := <-waiting:
		if ahead != 1 {
			t.Errorf("deferred waiter sees %d ahead, want 1", ahead)
		}
	}
	if !slotFree(t, root, limit.Class, 0) {
		t.Error("the slot is still held while the canonical waiter is queued")
	}

	// AND it is served once the canonical waiter is gone
	if err := canonical.Release(); err != nil {
		t.Fatal(err)
	}
	got := <-results
	if got.err != nil {
		t.Fatalf("deferred waiter after the canonical one left: %v", got.err)
	}
	if err := got.held.Release(); err != nil {
		t.Fatal(err)
	}
}

// A canonical caller may have a single attempt (update-review-commit at the
// acceptance cap). A lower waiter past its first check must not show it a held
// slot that it then gives back.
func TestAdmissionSlotIsNeverHeldProvisionally(t *testing.T) {
	shortAdmissionSlotPoll(t)
	root := t.TempDir()
	limit := testAdmissionLimit("single-attempt", 1)
	first := holdAdmissionSlots(t, root, limit)
	dir := filepath.Join(paths.New(root).AdmissionSlotsDir(), limit.Class)
	queue := filepath.Join(dir, admissionQueueDirName)
	queueLock := filelock.New(queue)
	canonicalPath := filepath.Join(queue, fmt.Sprintf("%d-%020d-canonical", admissionTierCanonical, time.Now().UnixNano()))

	// GIVEN a deferred head paused between finding itself first and trying the
	// slot; meanwhile a canonical ticket queues, the only slot frees, and the
	// queue lock is held so that the deferred waiter cannot check again
	var canonical, lock *filelock.Held
	paused := make(chan struct{})
	var once sync.Once
	ctx, cancel := context.WithTimeout(context.Background(), testhelpers.LivenessTimeout)
	defer cancel()
	overtake := func() (int, bool) {
		once.Do(func() {
			defer close(paused)
			var acquired bool
			var err error
			if canonical, acquired, err = filelock.New(canonicalPath).TryHold(admissionWaitLockOperation); err != nil || !acquired {
				t.Errorf("queue the canonical ticket: acquired %t, err %v", acquired, err)
			}
			for lock == nil { // Another probe may hold it for an instant.
				if lock, _, err = queueLock.TryHold(admissionQueueLockOperation); err == nil && lock == nil {
					err = ctx.Err()
				}
				if err != nil {
					t.Errorf("hold the queue lock: %v", err)
					return
				}
			}
			first.release()
		})
		return 0, false
	}
	served := make(chan error, 1)
	go func() {
		held, err := acquireAdmissionSlot(ctx, dir, limit, time.Time{}, admissionTierDeferred, nil, overtake)
		if err == nil {
			err = held.Release()
		}
		served <- err
	}()
	select {
	case <-paused:
	case err := <-served:
		t.Fatalf("deferred waiter returned before it was paused: %v", err)
	case <-ctx.Done():
		t.Fatalf("deferred waiter was not paused: %v", ctx.Err())
	}
	if canonical == nil || lock == nil {
		t.Fatal("the deferred waiter was not overtaken")
	}

	// THEN it holds no slot while it cannot know that it is still first
	for end := time.Now().Add(200 * time.Millisecond); time.Now().Before(end); {
		if !slotFree(t, root, limit.Class, 0) {
			t.Error("the deferred waiter holds the slot before checking the queue again")
			break
		}
	}
	if err := lock.Release(); err != nil {
		t.Fatal(err)
	}

	// AND the canonical caller's single attempt gets the slot
	held, ahead, err := takeAdmissionSlot(dir, 1, queueLock, queue, canonicalPath)
	if err != nil || held == nil {
		t.Fatalf("single canonical attempt: held %t, %d ahead, err %v", held != nil, ahead, err)
	}
	if err := errors.Join(held.Release(), canonical.Release()); err != nil {
		t.Fatal(err)
	}

	// AND the deferred waiter is served once it is gone
	if err := <-served; err != nil {
		t.Fatalf("deferred waiter after the canonical one left: %v", err)
	}
}

func TestLocalAdmissionLeavesTheLastSlotToCanonicalWaiters(t *testing.T) {
	shortAdmissionSlotPoll(t)
	root := t.TempDir()
	limit := testAdmissionLimit("reserve", 2)
	// GIVEN a local run holding one of the class's two slots
	holder := newLocalAdmissionSlots(time.Second)
	if err := holder.acquire(context.Background(), root, []models.AdmissionLimit{limit}); err != nil {
		t.Fatalf("first local run: %v", err)
	}
	t.Cleanup(holder.release)
	// AND a second local waiter queued at the head with time to wait
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	capped := newLocalAdmissionSlots(10 * time.Second)
	results := make(chan error, 1)
	go func() { results <- capped.acquire(ctx, root, []models.AdmissionLimit{limit}) }()
	waitForTickets(t, root, "reserve", 1)

	// THEN it does not take the last slot
	requireStillQueued(t, results, 300*time.Millisecond, "second local waiter with only the last slot free")
	if !slotFree(t, root, "reserve", 1) {
		t.Fatal("a local run took the class's last slot")
	}
	// AND a later canonical waiter takes that slot past the queued local one
	canonical := &admissionSlots{deadline: time.Now().Add(2 * time.Second)}
	if err := canonical.acquire(context.Background(), root, []models.AdmissionLimit{limit}); err != nil {
		t.Fatalf("canonical waiter behind a capped local head: %v", err)
	}
	canonical.release()
	// AND so does a later deferred probe
	probeCtx, probeCancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer probeCancel()
	probe := newQueuedAdmissionSlots()
	if err := probe.acquire(probeCtx, root, []models.AdmissionLimit{limit}); err != nil {
		t.Fatalf("deferred probe behind a capped local head: %v", err)
	}
	probe.release()
	requireStillQueued(t, results, 100*time.Millisecond, "capped local waiter after the reserved slot freed")

	// WHEN the local waiter is cancelled, THEN it holds nothing and leaves no ticket
	cancel()
	var wait *AdmissionSlotWaitError
	if err := <-results; !errors.As(err, &wait) || !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled local waiter = %v", err)
	}
	if got := queuedTickets(t, root, "reserve"); got != 0 {
		t.Fatalf("cancelled local waiter left %d tickets", got)
	}
	if !slotFree(t, root, "reserve", 1) {
		t.Fatal("the cancelled local waiter holds the last slot")
	}

	// A class of one slot keeps no reservation: a local run may take it.
	single := testAdmissionLimit("single", 1)
	only := newLocalAdmissionSlots(0)
	if err := only.acquire(context.Background(), root, []models.AdmissionLimit{single}); err != nil {
		t.Fatalf("local run on a free one-slot class: %v", err)
	}
	only.release()
}

func TestAdmissionSlotQueueRanksAnOlderBinarysWaiterBetweenPriorities(t *testing.T) {
	shortAdmissionSlotPoll(t)
	root := t.TempDir()
	limit := testAdmissionLimit("mixed", 1)
	// GIVEN a live waiter of an older binary, whose ticket name has no
	// priority digit, and a free slot
	queue := filepath.Join(paths.New(root).AdmissionSlotsDir(), "mixed", "queue")
	if err := os.MkdirAll(queue, 0o755); err != nil {
		t.Fatal(err)
	}
	old, acquired, err := filelock.New(filepath.Join(queue, fmt.Sprintf("%020d-0011223344556677", time.Now().UnixNano()))).TryHold("test-old-waiter")
	if err != nil || !acquired {
		t.Fatalf("hold old-format ticket: acquired=%v err=%v", acquired, err)
	}
	t.Cleanup(func() { _ = old.Release() })

	// WHEN a local waiter arrives later, THEN it stays behind the old waiter
	local := newLocalAdmissionSlots(100 * time.Millisecond)
	var wait *AdmissionSlotWaitError
	if err := local.acquire(context.Background(), root, []models.AdmissionLimit{limit}); !errors.As(err, &wait) {
		t.Fatalf("local waiter behind a live older-binary ticket: err = %v", err)
	}
	// WHEN a deferred probe arrives later, THEN it stays behind the old waiter too
	probeCtx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if err := newQueuedAdmissionSlots().acquire(probeCtx, root, []models.AdmissionLimit{limit}); !errors.As(err, &wait) {
		t.Fatalf("deferred probe behind a live older-binary ticket: err = %v", err)
	}
	// WHEN a canonical waiter arrives later, THEN it goes ahead of the old one
	canonical := &admissionSlots{deadline: time.Now().Add(100 * time.Millisecond)}
	if err := canonical.acquire(context.Background(), root, []models.AdmissionLimit{limit}); err != nil {
		t.Fatalf("canonical waiter must rank ahead of an older-binary ticket: %v", err)
	}
	canonical.release()
}

func TestAdmissionSlotQueueSkipsADeadWaitersTicket(t *testing.T) {
	shortAdmissionSlotPoll(t)
	root := t.TempDir()
	queue := filepath.Join(paths.New(root).AdmissionSlotsDir(), "dead", "queue")
	if err := os.MkdirAll(queue, 0o755); err != nil {
		t.Fatal(err)
	}
	// An earlier ticket whose waiter died: its file remains, its lock is gone.
	held, acquired, err := filelock.New(filepath.Join(queue, "0-00000000000000000001-dead")).TryHold("test")
	if err != nil || !acquired {
		t.Fatalf("seed ticket: %v %v", acquired, err)
	}
	_ = held.Release()

	slots := &admissionSlots{deadline: time.Now().Add(2 * time.Second)}
	if err := slots.acquire(context.Background(), root, []models.AdmissionLimit{testAdmissionLimit("dead", 1)}); err != nil {
		t.Fatalf("a dead waiter's ticket stalled the queue: %v", err)
	}
	slots.release()
	if got := queuedTickets(t, root, "dead"); got != 0 {
		t.Fatalf("queue keeps %d tickets after the dead one was pruned", got)
	}
}

func TestAdmissionSlotsShareOneDeadlineAcrossClasses(t *testing.T) {
	shortAdmissionSlotPoll(t)
	root := t.TempDir()
	a, b := testAdmissionLimit("a", 1), testAdmissionLimit("b", 1)
	heldA := holdAdmissionSlots(t, root, a)
	holdAdmissionSlots(t, root, b)
	// Wall-clock behavior under test: class a frees after 700ms of a 1s
	// allowance; a restarted allowance for class b would end near 1.7s.
	// The join is registered after both holders' cleanups, so it runs first
	// and heldA's own release follows the goroutine's, also on t.Fatal.
	released := make(chan struct{})
	t.Cleanup(func() { <-released })
	go func() {
		defer close(released)
		time.Sleep(700 * time.Millisecond)
		heldA.release()
	}()

	started := time.Now()
	slots := &admissionSlots{deadline: started.Add(time.Second)}
	err := slots.acquire(context.Background(), root, []models.AdmissionLimit{a, b})
	elapsed := time.Since(started)
	var wait *AdmissionSlotWaitError
	if !errors.As(err, &wait) || wait.Class != "b" || wait.Err != nil {
		t.Fatalf("acquire = %v, want class b to stay full", err)
	}
	if elapsed < 700*time.Millisecond || elapsed > 1350*time.Millisecond {
		t.Fatalf("waited %s for a 1s allowance shared by both classes", elapsed)
	}
	if !slotFree(t, root, "a", 0) {
		t.Fatal("class a's slot stayed held after the acquisition failed")
	}
}

func TestAdmissionSlotWaitStopsOnCancelAndTriesOnceAtZeroWait(t *testing.T) {
	shortAdmissionSlotPoll(t)
	root := t.TempDir()
	limit := testAdmissionLimit("busy", 1)
	holdAdmissionSlots(t, root, limit)

	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(50*time.Millisecond, cancel)
	err := (&admissionSlots{deadline: time.Now().Add(time.Minute)}).acquire(ctx, root, []models.AdmissionLimit{limit})
	var wait *AdmissionSlotWaitError
	if !errors.As(err, &wait) || !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled wait = %v", err)
	}
	if refusal := admissionSlotRefusal("t", err); refusal != err {
		t.Fatalf("a cancelled wait must not become an admission refusal: %v", refusal)
	}

	started := time.Now()
	err = (&admissionSlots{deadline: started}).acquire(context.Background(), root, []models.AdmissionLimit{limit})
	if !errors.As(err, &wait) || wait.Err != nil || time.Since(started) > 500*time.Millisecond {
		t.Fatalf("zero wait = %v after %s, want one immediate try", err, time.Since(started))
	}
	var evidence *AcceptanceEvidenceError
	if !errors.As(admissionSlotRefusal("t", err), &evidence) || evidence.Class != AcceptanceFaultAdmissionSlot || evidence.Field != "acceptance.admission_slot" {
		t.Fatalf("full class refusal = %v", admissionSlotRefusal("t", err))
	}
	if got := queuedTickets(t, root, "busy"); got != 0 {
		t.Fatalf("refused waiters left %d tickets", got)
	}
}

func TestOrphanedBaseHealRetriesAFullAdmissionClass(t *testing.T) {
	full := admissionSlotRefusal("t", &AdmissionSlotWaitError{Class: "suite"})
	if deterministicHealRefusal(full) {
		t.Fatal("a full admission class would route the heal to integration recovery")
	}
	if !deterministicHealRefusal(acceptanceError("t", "acceptance.execution", "command failed")) {
		t.Fatal("content refusals must stay deterministic")
	}
}

func TestAdmissionSlotFollowsTheCommandThatInheritedIt(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("lock descriptor inheritance is Unix-only; filelock.Held.File is nil on Windows")
	}
	requirePosixShell(t)
	root := t.TempDir()
	limit := testAdmissionLimit("inherit", 1)

	// Owner killed: the kernel closes its descriptor without unlocking; the
	// running command keeps the slot until it exits.
	slots := holdAdmissionSlots(t, root, limit)
	cmd := exec.Command("sleep", "1")
	cmd.ExtraFiles = slots.files()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	slots.abandon()
	if slotFree(t, root, "inherit", 0) {
		t.Fatal("slot was free while the inheriting command still ran")
	}
	if err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}
	if !slotFree(t, root, "inherit", 0) {
		t.Fatal("slot stayed held after the inheriting command exited")
	}

	// Normal release unlocks for every holder, so a lingering descendant
	// cannot keep the slot.
	slots = holdAdmissionSlots(t, root, limit)
	lingering := exec.Command("sleep", "5")
	lingering.ExtraFiles = slots.files()
	if err := lingering.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = lingering.Process.Kill(); _ = lingering.Wait() })
	slots.release()
	if !slotFree(t, root, "inherit", 0) {
		t.Fatal("released slot stayed held by a lingering inheritor")
	}
}

func TestAcquireAdmissionSlot_SurvivesQueueLockTimeout(t *testing.T) {
	shortAdmissionSlotPoll(t)
	prevTimeout := admissionQueueLockTimeout
	admissionQueueLockTimeout = 40 * time.Millisecond
	t.Cleanup(func() { admissionQueueLockTimeout = prevTimeout })

	root := t.TempDir()
	limit := testAdmissionLimit("contended", 1)
	dir := filepath.Join(paths.New(root).AdmissionSlotsDir(), limit.Class)
	queue := filepath.Join(dir, admissionQueueDirName)

	// Hold the only slot so the waiter enters the poll loop.
	holder := holdAdmissionSlots(t, root, limit)

	type result struct {
		slot *admissionSlot
		err  error
	}
	resCh := make(chan result, 1)
	go func() {
		slot, err := acquireAdmissionSlot(
			context.Background(),
			dir,
			limit,
			time.Now().Add(5*time.Second),
			admissionTierLocal,
			nil,
			nil,
		)
		resCh <- result{slot: slot, err: err}
	}()

	waitForTickets(t, root, limit.Class, 1)

	// Hold the queue lock until the waiter hits a real acquisition timeout,
	// then release both the queue lock and the admission slot.
	timedOut := make(chan struct{})
	var once sync.Once
	restoreHook := filelock.SetAcquisitionTimeoutHookForTest(queue, func() {
		once.Do(func() { close(timedOut) })
	})
	defer restoreHook()

	qHeld, acquired, err := filelock.New(queue).TryHold("test-queue-contention")
	if err != nil {
		t.Fatalf("TryHold queue: %v", err)
	}
	if !acquired {
		// Retry briefly until the waiter is between polls.
		deadline := time.Now().Add(time.Second)
		for !acquired && time.Now().Before(deadline) {
			time.Sleep(5 * time.Millisecond)
			qHeld, acquired, err = filelock.New(queue).TryHold("test-queue-contention")
			if err != nil {
				t.Fatalf("TryHold queue: %v", err)
			}
		}
	}
	if !acquired {
		t.Fatal("could not acquire queue lock to simulate contention")
	}

	select {
	case <-timedOut:
	case <-time.After(2 * time.Second):
		_ = qHeld.Release()
		t.Fatal("waiter never hit queue lock acquisition timeout")
	}

	if err := qHeld.Release(); err != nil {
		t.Fatalf("release queue lock: %v", err)
	}
	holder.release()

	select {
	case res := <-resCh:
		if res.err != nil {
			t.Fatalf("acquireAdmissionSlot failed on transient queue lock timeout: %v", res.err)
		}
		if res.slot == nil {
			t.Fatal("acquireAdmissionSlot returned nil slot without error")
		}
		t.Cleanup(func() { _ = res.slot.Release() })
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for acquireAdmissionSlot to recover after lock timeout")
	}
}

func TestAcquireAdmissionSlot_DeadlineStillFiresUnderQueueLockTimeout(t *testing.T) {
	shortAdmissionSlotPoll(t)
	prevTimeout := admissionQueueLockTimeout
	admissionQueueLockTimeout = 30 * time.Millisecond
	t.Cleanup(func() { admissionQueueLockTimeout = prevTimeout })

	root := t.TempDir()
	limit := testAdmissionLimit("contended-deadline", 1)
	dir := filepath.Join(paths.New(root).AdmissionSlotsDir(), limit.Class)
	queue := filepath.Join(dir, admissionQueueDirName)

	holder := holdAdmissionSlots(t, root, limit)
	defer holder.release()

	errCh := make(chan error, 1)
	go func() {
		_, err := acquireAdmissionSlot(
			context.Background(),
			dir,
			limit,
			time.Now().Add(150*time.Millisecond),
			admissionTierLocal,
			nil,
			nil,
		)
		errCh <- err
	}()

	waitForTickets(t, root, limit.Class, 1)

	qHeld, acquired, err := filelock.New(queue).TryHold("test-queue-deadline")
	for !acquired && err == nil {
		time.Sleep(5 * time.Millisecond)
		qHeld, acquired, err = filelock.New(queue).TryHold("test-queue-deadline")
	}
	if err != nil {
		t.Fatalf("TryHold queue: %v", err)
	}
	defer func() { _ = qHeld.Release() }()

	select {
	case err := <-errCh:
		var waitErr *AdmissionSlotWaitError
		if !errors.As(err, &waitErr) || waitErr.Err != nil {
			t.Fatalf("got err %v, want *AdmissionSlotWaitError with nil cause", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for deadline to fire under continuous queue lock timeout")
	}
}
