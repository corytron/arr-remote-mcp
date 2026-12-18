package mcp

// Write locks (design §5.3): a per-key lock registry, lifted from the
// sister project's per-app locks. A second write on a busy key is refused
// as busy for that key only. Previews never lock.
//
// Every key carries its app (multi-app.md §5.1): a writer names a key as
// "series:<id>", "download:<id>", "history:<id>", "blocklist:<id>",
// "command:<name>", "folder:<path>", "release:<key>" or "tvdb:<id>", and
// the registry of its app holds it as "sonarr:series:<id>". Another app's
// 12 is another key.

import "sync"

type keyLocks struct {
	app  string // the prefix of every key
	mu   *sync.Mutex
	held map[string]bool
}

// newKeyLocks is the lock registry of one app's writes.
func newKeyLocks(app string) *keyLocks {
	return &keyLocks{app: app, mu: new(sync.Mutex), held: map[string]bool{}}
}

// tryLock takes key and reports whether it was free.
func (l *keyLocks) tryLock(key string) bool {
	key = l.app + ":" + key
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.held[key] {
		return false
	}
	l.held[key] = true
	return true
}

func (l *keyLocks) unlock(key string) {
	key = l.app + ":" + key
	l.mu.Lock()
	delete(l.held, key)
	l.mu.Unlock()
}
