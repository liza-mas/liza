package db

import (
	"testing"
	"testing/synctest"
	"time"

	"github.com/fsnotify/fsnotify"
)

// Drive the real event loop inside synctest without an OS file descriptor.
func startWatcherWithPendingWrite() *stateWatcher {
	sw := &stateWatcher{
		watcher: &fsnotify.Watcher{Events: make(chan fsnotify.Event), Errors: make(chan error)},
		events:  make(chan struct{}, 1),
		errors:  make(chan error, 1),
		done:    make(chan struct{}),
	}
	go sw.processEvents("state.yaml")
	sw.watcher.Events <- fsnotify.Event{Name: "state.yaml", Op: fsnotify.Write}
	synctest.Wait()
	return sw
}

// A backend can end before Close is called. No pending debounce may send
// after the processing loop has closed the notification channels.
func TestStateWatcherBackendShutdownWithPendingDebounce(t *testing.T) {
	for _, end := range []string{"events", "errors", "done"} {
		t.Run(end, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				sw := startWatcherWithPendingWrite()
				switch end {
				case "events":
					close(sw.watcher.Events)
				case "errors":
					close(sw.watcher.Errors)
				case "done":
					close(sw.done)
				}
				synctest.Wait()
				if _, ok := <-sw.Events(); ok {
					t.Fatal("notification after backend shutdown")
				}
				if _, ok := <-sw.Errors(); ok {
					t.Fatal("error after backend shutdown")
				}
				// Virtual time lets any old callback run without a wall-clock sleep.
				<-time.After(2 * stateWatchDebounce)
			})
		})
	}
}

func TestStateWatcherDebounceRestartsAfterRelevantEvents(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		sw := startWatcherWithPendingWrite()
		<-time.After(3 * stateWatchDebounce / 4)
		sw.watcher.Events <- fsnotify.Event{Name: "state.yaml", Op: fsnotify.Create}
		synctest.Wait()
		<-time.After(stateWatchDebounce / 2)
		synctest.Wait()
		select {
		case <-sw.Events():
			t.Fatal("notification before the last event's debounce elapsed")
		default:
		}
		<-time.After(stateWatchDebounce / 2)
		synctest.Wait()
		select {
		case <-sw.Events():
		default:
			t.Fatal("missing coalesced notification")
		}
		close(sw.done)
		synctest.Wait()
		if _, ok := <-sw.Events(); ok {
			t.Fatal("more than one coalesced notification")
		}
	})
}
