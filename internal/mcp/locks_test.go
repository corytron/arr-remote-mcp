package mcp

import (
	"sync"
	"sync/atomic"
	"testing"
)

func TestKeyLocks(t *testing.T) {
	l := newKeyLocks(AppSonarr)
	if !l.tryLock("series:1") || l.tryLock("series:1") {
		t.Fatal("second lock on a held key succeeded")
	}
	if !l.tryLock("series:2") || !l.tryLock("download:abc") {
		t.Fatal("other keys are not independent")
	}
	l.unlock("series:1")
	if !l.tryLock("series:1") {
		t.Fatal("unlock did not free the key")
	}
	// Many racers: exactly one wins.
	var wins atomic.Int32
	var wg sync.WaitGroup
	for range 64 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if l.tryLock("race") {
				wins.Add(1)
			}
		}()
	}
	wg.Wait()
	if wins.Load() != 1 {
		t.Fatalf("%d winners", wins.Load())
	}
}
