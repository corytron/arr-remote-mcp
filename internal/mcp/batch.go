package mcp

// Write locks (design §5.3): a per-key lock registry, lifted from the
// sister project's per-app locks. Keys are "series:<id>" and
// "download:<id>"; a second write on a busy key is refused as busy for that
// key only. Previews never lock.

import "sync"

type keyLocks struct {
	mu   sync.Mutex
	held map[string]bool
}

func newKeyLocks() *keyLocks { return &keyLocks{held: map[string]bool{}} }

// tryLock takes key and reports whether it was free.
func (l *keyLocks) tryLock(key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.held[key] {
		return false
	}
	l.held[key] = true
	return true
}

func (l *keyLocks) unlock(key string) {
	l.mu.Lock()
	delete(l.held, key)
	l.mu.Unlock()
}
