package dax

import (
	"testing"
	"time"

	"github.com/ChristopherDavenport/agentconsole/console"
	"github.com/ChristopherDavenport/agentconsole/view"

	"github.com/ChristopherDavenport/dax/internal/herdr"
)

// The cache segment counts down Claude's cache_ttl, on anthropic and on
// vertex's Claude models; every other provider and model has none.
func TestCacheTTLIsClaudesAlone(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		provider, ttl, model string
		want                 time.Duration
	}{
		{"anthropic", "", "claude-opus-5-5", time.Hour}, // provider.DefaultCacheTTL
		{"anthropic", "5m", "claude-haiku-4-5", 5 * time.Minute},
		{"anthropic", "1h", "claude-opus-5-5", time.Hour},
		{"vertex", "1h", "claude-sonnet-4-5", time.Hour},
		{"vertex", "", "claude-sonnet-4-5", time.Hour},
		{"vertex", "5m", "claude-sonnet-4-5", 5 * time.Minute},
		{"vertex", "1h", "gemini-2.5-pro", 0},
		{"openai", "1h", "gpt-5", 0},
		{"openrouter", "", "anthropic/claude-opus-5-5", 0},
		{"gemini", "", "gemini-2.5-pro", 0},
		{"ollama", "", "qwen3", 0},
		{"claude-cli", "", "opus", 0},
		{"echo", "", "echo", 0},
	} {
		var got time.Duration
		if f := cacheTTL(tc.provider, tc.ttl); f != nil {
			got = f(tc.model)
		}
		if got != tc.want {
			t.Errorf("%s %q %s: %v, want %v", tc.provider, tc.ttl, tc.model, got, tc.want)
		}
	}
}

// When the cache expires, a herdr pane gets one notice a call; outside
// one there is no hook.
// Serial: a second notice has 50 ms to come, which under load it might not
// reach.
func TestCacheExpiredNotifiesHerdr(t *testing.T) {
	if cacheExpired(nil) != nil {
		t.Fatal("outside a herdr pane the hook is set")
	}
	sock := newFakeHerdrSocket(t)
	c := herdr.New("w1:p1", sock.path, "dax", func(err error) { t.Errorf("warned: %v", err) })
	h := startHerdr(c, nil, &fakeHerdrSession{id: "s1"})
	defer h.Close()
	cacheExpired(h)()
	n := sock.waitFor(t, "the notice", func(r herdrRequest) bool { return r.Method == "notification.show" })
	if n.Params["title"] != "prompt cache expired" || n.Params["body"] != "the next prompt resends the whole context" {
		t.Errorf("notice %v", n.Params)
	}
	time.Sleep(50 * time.Millisecond)
	count := 0
	for _, r := range sock.requests() {
		if r.Method == "notification.show" {
			count++
		}
	}
	if count != 1 {
		t.Errorf("%d notices for one expiry", count)
	}
}

// A running bash call shows its own timeout, else bash's default; no
// other call shows one.
func TestCallTimeout(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, args string
		want       time.Duration
	}{
		{"bash", `{"command":"make check","timeout_seconds":600}`, 10 * time.Minute},
		{"bash", `{"command":"ls"}`, 2 * time.Minute},
		{"bash", `{"command":"ls","timeout_seconds":0}`, 2 * time.Minute},
		{"bash", `not json`, 0},
		{"read", `{"path":"a","timeout_seconds":5}`, 0},
	} {
		if got := callTimeout(view.Call{Name: tc.name, Args: tc.args}); got != tc.want {
			t.Errorf("%s %s: %v, want %v", tc.name, tc.args, got, tc.want)
		}
	}
}

// The terminal's title names the program, the session (its name, else
// the start of its ID) and the agent's state.
func TestTerminalTitle(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		t    console.Title
		want string
	}{
		{"", console.Title{Session: "0123456789abcdef", State: console.TitleWorking}, "dax · 01234567 · working"},
		{"fix the flaky test", console.Title{Session: "0123456789abcdef", State: console.TitleIdle}, "dax · fix the flaky test · idle"},
		{"", console.Title{Session: "s1", State: console.TitleWaiting}, "dax · s1 · waiting"},
		{"", console.Title{State: console.TitleError}, "dax · error"},
		{"two\nlines", console.Title{Session: "s1", State: console.TitleStopped}, "dax · two · stopped"},
	} {
		if got := terminalTitle("dax", func() string { return tc.name })(tc.t); got != tc.want {
			t.Errorf("%q %+v: %q, want %q", tc.name, tc.t, got, tc.want)
		}
	}
}
