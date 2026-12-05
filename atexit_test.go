package dax

import "testing"

// What closeAtExit holds runs once: when its done is called, or before
// an exit a front makes itself, which skips deferred calls.
func TestCloseAtExit(t *testing.T) {
	exit := osExit
	defer func() { osExit = exit }()
	code := -1
	osExit = func(c int) { code = c }

	calls := 0
	done := closeAtExit(func() error { calls++; return nil })
	exitNow(130)
	if calls != 1 || code != 130 {
		t.Fatalf("after exitNow: %d calls, code %d", calls, code)
	}
	done()
	if calls != 1 {
		t.Errorf("closed %d times, want once", calls)
	}

	calls = 0
	closeAtExit(func() error { calls++; return nil })()
	exitNow(1)
	if calls != 1 {
		t.Errorf("after done and exitNow: %d calls, want 1", calls)
	}
}
