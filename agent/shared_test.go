package agent

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/extension"
)

// listedTask is a task that runs until it is cancelled, or has ended.
type listedTask struct {
	id   string
	done chan struct{}
	// stuck, when set, is why it takes no cancel.
	stuck error
}

func newListed(id string, ended bool) *listedTask {
	t := &listedTask{id: id, done: make(chan struct{})}
	if ended {
		close(t.done)
	}
	return t
}

func (t *listedTask) ID() string            { return t.id }
func (t *listedTask) Done() <-chan struct{} { return t.done }

func (t *listedTask) State(context.Context) (agenttool.TaskState, error) {
	return agenttool.TaskState{ID: t.id, Status: agenttool.TaskWorking}, nil
}

func (t *listedTask) Cancel(context.Context) error {
	if t.stuck != nil {
		return t.stuck
	}
	close(t.done)
	return nil
}

// addListed adds a task of the tool tool as a call on ctx handed it back,
// with a run attached to the conversation of a caller's.
func addListed(l *sharedList, ctx context.Context, tool, id string, ended bool) *listedTask {
	t := newListed(id, ended)
	if who, ok := callerOf(ctx); ok {
		l.attach(who)
	}
	l.add(ctx, sharedTask{call: "call_" + id, tool: tool, task: t})
	return t
}

func callerCtx(who string) context.Context {
	return context.WithValue(context.Background(), peerKey{}, who)
}

func placeCtx(key string) context.Context {
	cell := &extension.PlaceCell{}
	cell.Set(key)
	return extension.WithPlaceCell(context.Background(), cell)
}

// The list keeps callers and places apart, takes the tasks of its tools
// alone, and shows nothing where the reader's place cannot be told or it
// holds no tool.
func TestTheSharedListKeepsCallersAndPlacesApart(t *testing.T) {
	l := &sharedList{tools: map[string]bool{"background": true, "bash": true}}
	person := context.Background()
	addListed(l, person, "background", "person", false)
	addListed(l, extension.WithAgentName(person, "bee"), "bash", "peer", false)
	addListed(l, callerCtx("alice"), "background", "alice", false)
	addListed(l, callerCtx("bob"), "background", "bob", false)
	addListed(l, placeCtx("place-1"), "background", "placed", false)
	addListed(l, placeCtx(""), "background", "nowhere", false)
	addListed(l, person, "peer_send", "kit", false)

	every := func(string) bool { return true }
	for _, tc := range []struct {
		name  string
		ctx   context.Context
		holds func(string) bool
		want  []string
	}{
		{"the person's", person, every, []string{"person", "peer"}},
		{"alice's", callerCtx("alice"), every, []string{"alice"}},
		{"bob's", callerCtx("bob"), every, []string{"bob"}},
		{"another caller's", callerCtx("carol"), every, nil},
		{"a place's", placeCtx("place-1"), every, []string{"placed"}},
		{"another place's", placeCtx("place-2"), every, nil},
		{"a place not open", placeCtx(""), every, nil},
		{"one that holds bash", person, func(tool string) bool { return tool == "bash" }, []string{"peer"}},
		{"one that holds nothing", person, nil, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got []string
			for _, s := range l.visible(tc.ctx, tc.holds) {
				got = append(got, s.task.ID())
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("sees %q, want %q", got, tc.want)
			}
		})
	}
}

// An ended task is dropped after keepEndedShared more of the same caller's
// have ended, a running one never, and one caller's drop no other's.
func TestTheSharedListDropsEndedTasks(t *testing.T) {
	l := &sharedList{tools: map[string]bool{"background": true}}
	person, alice := context.Background(), callerCtx("alice")
	addListed(l, person, "background", "running", false)
	addListed(l, alice, "background", "hers", true)
	for i := range keepEndedShared + 3 {
		addListed(l, person, "background", fmt.Sprintf("ended-%02d", i), true)
	}
	var got []string
	for _, s := range l.visible(person, func(string) bool { return true }) {
		got = append(got, s.task.ID())
	}
	if len(got) != keepEndedShared+1 || got[0] != "running" || got[1] != "ended-03" {
		t.Errorf("the person's list holds %d, from %q", len(got), got[:min(len(got), 3)])
	}
	if hers := l.visible(alice, func(string) bool { return true }); len(hers) != 1 {
		t.Errorf("alice's list holds %d, want hers", len(hers))
	}
}

// A caller's task that ends stops that caller's running work, in every
// place, with a reason that says why, and nobody else's.
func TestACallersEndStopsItsTasksAlone(t *testing.T) {
	l := &sharedList{tools: map[string]bool{"background": true}}
	person := addListed(l, context.Background(), "background", "person", false)
	bob := addListed(l, callerCtx("bob"), "background", "bob", false)
	hers := addListed(l, callerCtx("alice"), "background", "alice", false)
	cell := &extension.PlaceCell{}
	cell.Set("place-1")
	placed := addListed(l, extension.WithPlaceCell(callerCtx("alice"), cell), "background", "placed", false)
	// One of agenttool's own, whose state says why it was cancelled.
	said, err := new(agenttool.LocalTasks).Start(context.Background(), func(ctx context.Context) (agenttool.Result, error) {
		<-ctx.Done()
		return agenttool.Result{}, ctx.Err()
	})
	if err != nil {
		t.Fatal(err)
	}
	l.add(callerCtx("alice"), sharedTask{call: "call_said", tool: "background", task: said})
	l.detach(context.Background(), "alice", true)
	if st, err := said.State(context.Background()); err != nil || !strings.Contains(st.Message, callerEndedReason) {
		t.Errorf("the cancelled task says %q (%v), want %q in it", st.Message, err, callerEndedReason)
	}
	for _, tc := range []struct {
		task    *listedTask
		stopped bool
	}{{person, false}, {bob, false}, {hers, true}, {placed, true}} {
		if got := taskEnded(tc.task); got != tc.stopped {
			t.Errorf("%s stopped = %v, want %v", tc.task.id, got, tc.stopped)
		}
	}
}

// A caller's tasks leave the list when its task ends, so a long serve keeps
// nothing of the callers it has finished with; one whose cancel failed stays.
func TestAnEndedCallersTasksLeaveTheList(t *testing.T) {
	l := &sharedList{tools: map[string]bool{"background": true}}
	alice := callerCtx("alice")
	addListed(l, context.Background(), "background", "person", false)
	addListed(l, alice, "background", "done", true)
	addListed(l, alice, "background", "running", false)
	addListed(l, alice, "background", "stuck", false).stuck = errors.New("unreachable")
	addListed(l, callerCtx("bob"), "background", "bob", true)
	l.detach(context.Background(), "alice", true)
	var got []string
	for _, s := range l.all {
		got = append(got, s.task.ID())
	}
	if want := []string{"person", "stuck", "bob"}; !slices.Equal(got, want) {
		t.Errorf("the list holds %q, want %q", got, want)
	}
}

// A caller's task that waits on an answer has not ended, and its work goes
// on; one whose run was cancelled has.
func TestACallerThatWaitsKeepsItsTasks(t *testing.T) {
	waiting := agentturn.New(agentturn.Config{},
		agentturn.WithTranscript(agentturn.Transcript{&openresponses.FunctionCall{CallID: "c1", Name: "ask"}}),
		agentturn.WithPending([]agentturn.PendingCall{{Call: &openresponses.FunctionCall{CallID: "c1", Name: "ask"}, Reason: agentturn.PendingDeferred}}))
	if len(waiting.State().Pending) != 1 {
		t.Fatalf("the agent waits on %d calls", len(waiting.State().Pending))
	}
	live := context.Background()
	cut, cancel := context.WithCancel(live)
	cancel()
	for _, tc := range []struct {
		name string
		ctx  context.Context
		a    *agentturn.Agent
		over bool
	}{
		{"waiting on an answer", live, waiting, false},
		{"cancelled while waiting", cut, waiting, true},
		{"answered", live, agentturn.New(agentturn.Config{}), true},
	} {
		if got := callerTaskOver(tc.ctx, tc.a); got != tc.over {
			t.Errorf("%s: over = %v, want %v", tc.name, got, tc.over)
		}
	}

	s, err := New(t.Context(), options(t, &scripted{}))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	s.shared.tools["background"] = true
	p, err := s.OpenPeer(t.Context(), "")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		a    *agentturn.Agent
		// peers says the run's letting go stops the caller's peers' work too.
		peers bool
	}{
		{"waiting", agentturn.New(s.PeerConfig(), agentturn.WithTranscript(waiting.State().Transcript), agentturn.WithPending(waiting.State().Pending)), false},
		{"over", agentturn.New(s.PeerConfig()), true},
	} {
		ctx, detach, err := p.Attach(t.Context(), tc.a, "A2A caller "+tc.name)
		if err != nil {
			t.Fatal(err)
		}
		own := newListed(tc.name+"-own", false)
		s.shared.add(ctx, sharedTask{call: "c1", tool: "background", task: own})
		peers := newListed(tc.name+"-peer", false)
		s.shared.add(extension.WithAgentName(ctx, "bee"), sharedTask{call: "c2", tool: "background", task: peers})
		detach()
		if !taskEnded(own) {
			t.Errorf("%s: the caller's own task still runs", tc.name)
		}
		if got := taskEnded(peers); got != tc.peers {
			t.Errorf("%s: the peer's task stopped = %v, want %v", tc.name, got, tc.peers)
		}
	}
}

// A task handed back once the caller's conversation is let go of, by a peer
// still winding down, is cancelled and not listed.
func TestATaskOfALetGoCallerIsCancelled(t *testing.T) {
	l := &sharedList{tools: map[string]bool{"background": true}}
	alice := callerCtx("alice")
	hand := func(id string) *listedTask {
		task := newListed(id, false)
		l.add(extension.WithAgentName(alice, "bee"), sharedTask{call: id, tool: "background", task: task})
		return task
	}
	stops := func(task *listedTask) bool {
		select {
		case <-task.done:
			return true
		case <-time.After(5 * time.Second):
			return false
		}
	}
	l.attach("alice")
	l.attach("alice")
	l.detach(context.Background(), "alice", false)
	during := hand("during")
	l.detach(context.Background(), "alice", false)
	after := hand("after")
	if taskEnded(during) {
		t.Error("a task handed back while a run of the caller's was attached was cancelled")
	}
	if !stops(after) {
		t.Error("a task handed back with no run attached still runs")
	}
	var got []string
	for _, s := range l.visible(alice, func(string) bool { return true }) {
		got = append(got, s.task.ID())
	}
	if !slices.Equal(got, []string{"during"}) {
		t.Errorf("the list holds %q, want the task handed back during the run", got)
	}
}

// The ended tasks of all callers together are bounded, the oldest dropped
// first.
func TestTheSharedListIsBoundedOverAllCallers(t *testing.T) {
	l := &sharedList{tools: map[string]bool{"background": true}}
	addListed(l, context.Background(), "background", "running", false)
	for c := range keepEndedAllShared/keepEndedShared + 1 {
		who := callerCtx(fmt.Sprintf("caller-%02d", c))
		for i := range keepEndedShared {
			addListed(l, who, "background", fmt.Sprintf("%02d-%02d", c, i), true)
		}
	}
	if len(l.all) != keepEndedAllShared+1 || l.all[0].task.ID() != "running" || l.all[1].task.ID() != "01-00" {
		t.Errorf("the list holds %d, from %q and %q", len(l.all), l.all[0].task.ID(), l.all[1].task.ID())
	}
}

// Two tools' tasks of one ID are two items; the same tool's is one, with the
// handle last given.
func TestTheSharedListTellsTasksApartByTool(t *testing.T) {
	l := &sharedList{tools: map[string]bool{"background": true, "bash": true}}
	ctx := context.Background()
	addListed(l, ctx, "background", "one", false)
	addListed(l, ctx, "bash", "one", false)
	again := addListed(l, ctx, "bash", "one", false)
	if len(l.all) != 2 || l.all[1].task != again {
		t.Errorf("the list holds %d items", len(l.all))
	}
}

// A tool of a set no extension claims runs through the executor, so its
// tasks are listed; a kit tool's are not.
func TestAnUnclaimedToolsTasksAreListed(t *testing.T) {
	ex := inMemoryExecutor(t, ExecutorOptions{Name: "dax", Version: "test"}, inMemoryServe(), hiddenSet)
	s, err := New(t.Context(), offeredOptions(t, &scripted{}, ex))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for name, listed := range map[string]bool{"test_hidden__poke": true, "read": true, "peer_send": false} {
		if s.shared.tools[name] != listed {
			t.Errorf("%s listed = %v, want %v", name, s.shared.tools[name], listed)
		}
	}
}
