package mcp

import (
	"context"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/corytron/arr-remote-mcp/internal/sonarr"
)

// The read cache is emptied when a command is seen to have ended, in the
// call that waited for it and in the follower of a command that outlived
// its call: a list read while the command ran is not served again as the
// state after it (design §4, #94).
func TestCommandEndEmptiesCache(t *testing.T) {
	for _, tc := range []struct {
		name   string
		endsIn time.Duration
		inCall bool
	}{{"within the call", 700 * time.Millisecond, true}, {"after the call", 90 * time.Second, false}} {
		synctest.Test(t, func(t *testing.T) {
			start := time.Now()
			var emptied atomic.Int32
			bg, cancel := context.WithCancel(context.Background())
			defer cancel()
			w := waiter{locks: newKeyLocks(AppSonarr), responseWait: 60 * time.Second, poll: 2 * time.Second, bg: bg,
				byID: func(context.Context, int) (sonarr.Command, error) {
					st := "started"
					if time.Since(start) >= tc.endsIn {
						st = "completed"
					}
					return sonarr.Command{ID: 7, Status: st}, nil
				},
				changed: func() { emptied.Add(1) }}
			if !w.locks.tryLock("series:1") {
				t.Fatal("lock")
			}
			cmd, ended := w.await(context.Background(), start, sonarr.Command{ID: 7, Status: "queued"})
			if ended != tc.inCall || (tc.inCall && emptied.Load() != 1) || (!tc.inCall && emptied.Load() != 0) {
				t.Fatalf("%s: ended %v, emptied %d at the answer", tc.name, ended, emptied.Load())
			}
			w.releaseAll([]string{"series:1"}, cmd, ended, func(sonarr.Command, bool) {})
			time.Sleep(2 * time.Minute)
			synctest.Wait()
			if emptied.Load() != 1 {
				t.Fatalf("%s: emptied %d times in all, want once", tc.name, emptied.Load())
			}
			if !w.locks.tryLock("series:1") {
				t.Fatalf("%s: the lock is still held", tc.name)
			}
		})
	}
}
