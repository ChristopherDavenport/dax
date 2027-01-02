// Package liverun knows the sessions this process is recording a run in.
// A store's hold does not tell one apart from a session a dax that stopped
// left with a run open: the hold is this process's own.
package liverun

import "sync"

var (
	mu    sync.Mutex
	going = map[string]int{}
)

// Begin says that a run is recorded in the session id, until the func it
// returns is called, which is to be once.
func Begin(id string) (end func()) {
	mu.Lock()
	defer mu.Unlock()
	going[id]++
	return func() {
		mu.Lock()
		defer mu.Unlock()
		if going[id]--; going[id] == 0 {
			delete(going, id)
		}
	}
}

// Going reports whether a run is recorded in the session id.
func Going(id string) bool {
	mu.Lock()
	defer mu.Unlock()
	return going[id] > 0
}
