// Package liverun is who in this process writes the session of an agent, one
// at a time. A store's hold does not tell a run still being written here from
// one that a dax that stopped left open: the hold is this process's own.
package liverun

import "sync"

var (
	mu   sync.Mutex
	held = map[string]bool{}
)

// Claim takes the session id for the caller alone, until release is called:
// false while another has it. release may be called more than once.
func Claim(id string) (release func(), ok bool) {
	mu.Lock()
	defer mu.Unlock()
	if held[id] {
		return nil, false
	}
	held[id] = true
	return sync.OnceFunc(func() {
		mu.Lock()
		defer mu.Unlock()
		delete(held, id)
	}), true
}

// Held reports whether the session id is claimed.
func Held(id string) bool {
	mu.Lock()
	defer mu.Unlock()
	return held[id]
}
