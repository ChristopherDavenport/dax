package a2a

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agentkit"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"

	"github.com/ChristopherDavenport/dax/extension"
)

// watchingEnv is a session's environment that watches a source which says
// nothing, holds the tool bash, and lists a command of the agent helper's
// for whoever holds its tool.
type watchingEnv struct{ extension.Env }

func (watchingEnv) PersonPrompts() uint64 { return 0 }

func (watchingEnv) WatchEvents(ctx context.Context, a *agentturn.Agent, _ []string, cursors agentturn.CursorStore) error {
	return a.Watch(ctx, agentturn.WatchedSource{ID: "s", Src: silentSource{}, Consent: agenttool.ConsentConfig, Cursors: cursors})
}

func (watchingEnv) Tool(name string) (agenttool.Tool, bool) { return nil, name == "bash" }

func (watchingEnv) SharedTasks(_ context.Context, holds func(string) bool) []extension.SharedTask {
	all := []extension.SharedTask{{Tool: "bash", Agent: "helper", Task: runningTask{}}}
	return slices.DeleteFunc(all, func(t extension.SharedTask) bool { return !holds(t.Tool) })
}

type silentSource struct{}

func (silentSource) Watch(ctx context.Context, _ string, _ agenttool.EventSink) error {
	<-ctx.Done()
	return ctx.Err()
}

type runningTask struct{ agenttool.Task }

func (runningTask) Done() <-chan struct{} { return nil }

// The release of a task's watching ends the agent's watches, for a task
// whose run never started, which nothing else ends.
func TestTheReleaseEndsTheWatches(t *testing.T) {
	t.Parallel()
	h := &hub{env: watchingEnv{}, watches: watchCount{agents: map[*agentturn.Agent]bool{}}}
	p := barePeer(&peerSet{hub: h}, "w")
	p.events = []string{"ci/deploy"}
	a := agentturn.New(agentturn.Config{})
	release := p.startWatching(t.Context(), "c", a)
	if len(a.Watched()) != 1 {
		t.Fatalf("watched %v, want one source", a.Watched())
	}
	release()
	for deadline := time.Now().Add(time.Minute); len(a.Watched()) > 0; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the watch was left open")
		}
	}
}

// While the limit is reached a new task opens no watch, rather than one
// that is ended at once.
func TestNothingIsOpenedAtTheLimit(t *testing.T) {
	t.Parallel()
	h := &hub{env: watchingEnv{}}
	h.spend(maxWatchRuns)
	p := barePeer(&peerSet{hub: h}, "w")
	p.events = []string{"ci/deploy"}
	a := agentturn.New(agentturn.Config{})
	defer p.startWatching(t.Context(), "c", a)()
	if n := len(a.Watched()) + len(a.EndedWatches()); n != 0 {
		t.Errorf("%d watches were opened", n)
	}
}

// A command left running is said only where the loop's tasks would list it.
func TestLeftRunningIsOfToolsTheLoopHolds(t *testing.T) {
	t.Parallel()
	h := &hub{env: watchingEnv{}}
	for _, tc := range []struct {
		name string
		c    *peerSet
		want bool
	}{
		{"the main conversation", &peerSet{hub: h}, true},
		{"a peer that holds the tool", &peerSet{hub: h, key: "peer_a_main", noted: loopNote{has: agentkit.Definition{Tools: []string{"bash"}}, holder: &extension.Holder{}}}, true},
		{"a peer that does not", &peerSet{hub: h, key: "peer_a_main", noted: loopNote{has: agentkit.Definition{Tools: []string{"read"}}, holder: &extension.Holder{}}}, false},
	} {
		if got := tc.c.leftRunning(t.Context(), "helper"); got != tc.want {
			t.Errorf("%s: leftRunning = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// endedTask is a task that is over, in the state st.
type endedTask struct {
	agenttool.Task
	st agenttool.TaskState
}

func (e endedTask) State(context.Context) (agenttool.TaskState, error) { return e.st, nil }

// The end of an agent's work says a command of its goes on only when the agent
// is a made one, the work ended in an error and the session goes on.
func TestOnlyAFailedEndNamesTheCommandsLeftRunning(t *testing.T) {
	t.Parallel()
	completed := func(isError bool) agenttool.TaskState {
		return agenttool.TaskState{Status: agenttool.TaskCompleted, Result: &agenttool.Result{IsError: isError}}
	}
	for _, tc := range []struct {
		name           string
		st             agenttool.TaskState
		given, closing bool // a configured agent's; the session's close
		want           bool
	}{
		{name: "an error", st: completed(true), want: true},
		{name: "a good end", st: completed(false)},
		{name: "a cancel", st: agenttool.TaskState{Status: agenttool.TaskCancelled}},
		{name: "the session's close", st: completed(true), closing: true},
		{name: "a configured agent's error", st: completed(true), given: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := &peerSet{hub: &hub{env: watchingEnv{}}}
			c.closing = tc.closing
			e := barePeer(c, "helper").entry
			if tc.given {
				e.mine = nil
			}
			if got := c.leftBy(t.Context(), e, endedTask{st: tc.st}); (got != "") != tc.want {
				t.Errorf("said %q, want something: %v", got, tc.want)
			}
		})
	}
}
