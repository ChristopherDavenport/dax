package dax

import (
	"strings"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/internal/herdr"
)

// notices is the notifications the fake herdr took, in order.
func notices(sock *fakeHerdrSocket) []herdrRequest {
	var out []herdrRequest
	for _, r := range sock.requests() {
		if r.Method == "notification.show" {
			out = append(out, r)
		}
	}
	return out
}

// A notice goes to herdr once on each entry into blocked: not again while
// the session stays blocked, and again after it leaves and re-enters.
// Serial: a wrong notice has 20 ms to come, which under load it might not
// reach.
func TestHerdrNotifiesOnEntryToBlocked(t *testing.T) {
	sock := newFakeHerdrSocket(t)
	c := herdr.New("w1:p1", sock.path, "dax", nil)
	s := &fakeHerdrSession{id: "s1"}
	h := startHerdr(c, nil, s)
	defer h.Close()
	waitUntil(t, "the idle report", func() bool { return sock.count(reportOf("pane.report_agent", "idle", "s1")) == 1 })

	s.emit(&agentturn.Question{Elicitation: agenttool.Elicitation{Message: "Delete the build cache?"}})
	waitUntil(t, "the notice on entry", func() bool { return len(notices(sock)) == 1 })
	n := notices(sock)[0]
	if n.Params["title"] != "dax needs input" || n.Params["body"] != "Delete the build cache?" || n.Params["sound"] != herdr.SoundRequest {
		t.Errorf("notice %+v, want the question as its body with the request sound", n.Params)
	}

	// Still blocked: another question, and one of the two answered.
	s.emit(&agentturn.Question{Elicitation: agenttool.Elicitation{Message: "And this?"}})
	s.emit(&agentturn.QuestionClosed{})
	time.Sleep(20 * time.Millisecond)
	if got := len(notices(sock)); got != 1 {
		t.Errorf("%d notices while blocked, want the one on entry", got)
	}

	// Out of blocked, then back in: a new notice.
	s.emit(&agentturn.QuestionClosed{})
	waitUntil(t, "the working report", func() bool { return sock.count(reportOf("pane.report_agent", "working", "s1")) >= 1 })
	s.emit(&agentturn.Question{Elicitation: agenttool.Elicitation{Message: "Again?"}})
	waitUntil(t, "the second notice", func() bool { return len(notices(sock)) == 2 })
	time.Sleep(20 * time.Millisecond)
	if got := len(notices(sock)); got != 2 {
		t.Errorf("%d notices after re-entering blocked, want 2", got)
	}
}

// A session that starts blocked (a permission waiting when dax attaches)
// raises no notice: the person is not told of a wait they may know of.
// Serial: a wrong notice has 20 ms to come, which under load it might not
// reach.
func TestHerdrNoNoticeWhenStartingBlocked(t *testing.T) {
	sock := newFakeHerdrSocket(t)
	c := herdr.New("w1:p1", sock.path, "dax", nil)
	s := &fakeHerdrSession{id: "s1"}
	s.state.Pending = []agentturn.PendingCall{{Call: &openresponses.FunctionCall{Name: "bash"}}}
	h := startHerdr(c, nil, s)
	defer h.Close()
	waitUntil(t, "the blocked report", func() bool { return sock.count(reportOf("pane.report_agent", "blocked", "s1")) >= 1 })
	time.Sleep(20 * time.Millisecond)
	if got := notices(sock); len(got) != 0 {
		t.Errorf("notices at startup: %+v, want none", got)
	}
}

// A run that ends waiting on a permission notices with the held call's
// name as the body.
func TestHerdrNoticeNamesTheHeldCall(t *testing.T) {
	t.Parallel()
	sock := newFakeHerdrSocket(t)
	c := herdr.New("w1:p1", sock.path, "dax", nil)
	s := &fakeHerdrSession{id: "s1"}
	h := startHerdr(c, nil, s)
	defer h.Close()
	waitUntil(t, "the idle report", func() bool { return sock.count(reportOf("pane.report_agent", "idle", "s1")) == 1 })

	s.emit(&agentturn.RunEnd{Reason: agentturn.ReasonInputRequired, Pending: []agentturn.PendingCall{{Call: &openresponses.FunctionCall{Name: "bash"}}}})
	waitUntil(t, "the notice", func() bool { return len(notices(sock)) == 1 })
	if body := notices(sock)[0].Params["body"]; body != "bash" {
		t.Errorf("notice body %q, want the held call's name", body)
	}
}

// The notice body is one clean line of at most noticeRunes runes, and the
// state's own words when there is no reason to say.
func TestNoticeBody(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("x", 200)
	for _, tc := range []struct {
		name, why, fallback, want string
	}{
		{"plain", "Run it?", "a question waits", "Run it?"},
		{"no reason", "", "a question waits", "a question waits"},
		{"blank reason", "  \n ", "a permission waits", "a permission waits"},
		{"newline is a space", "one\ntwo", "a question waits", "one two"},
		{"clipped", long, "a question waits", strings.Repeat("x", noticeRunes-1) + "…"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := noticeBody(tc.why, tc.fallback); got != tc.want {
				t.Errorf("noticeBody(%q) = %q, want %q", tc.why, got, tc.want)
			}
		})
	}

	// Control characters are dropped, whatever CleanLine keeps of them.
	got := noticeBody("ok\x1b[2J\x07 done", "x")
	if strings.ContainsAny(got, "\x1b\x07") || !strings.HasPrefix(got, "ok") {
		t.Errorf("noticeBody kept control characters: %q", got)
	}
	if n := len([]rune(got)); n > noticeRunes {
		t.Errorf("noticeBody is %d runes, want at most %d", n, noticeRunes)
	}
}
