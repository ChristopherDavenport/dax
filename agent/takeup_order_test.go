package agent

// A resume takes up the agents' sessions before the main one's tasks: the end
// of one of those may start a run, which may message an agent.

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agentsession/cas"
	"github.com/ChristopherDavenport/agentturn/session"
	"github.com/ChristopherDavenport/openresponses"

	daxa2a "github.com/ChristopherDavenport/dax/ext/a2a"
	"github.com/ChristopherDavenport/dax/ext/agents"
	"github.com/ChristopherDavenport/dax/policy"
)

// slowRead is a store on which reading the session slow waits for go on, and a
// while at most.
type slowRead struct {
	*cas.Store
	slow string
	on   <-chan struct{}
}

func (s slowRead) Read(ctx context.Context, id string) (*agentsession.Session, error) {
	if id == s.slow {
		select {
		case <-s.on:
		case <-time.After(3 * time.Second):
		}
	}
	return s.Store.Read(ctx, id)
}

// wakes is a main agent and one it makes. The main one starts a job and has the
// agent start a command; told that its own ended, it sends the agent "two", whose
// request is said on asked and does not end until release.
type wakes struct {
	agent          [][2]string
	asked, release chan struct{}
	once           sync.Once

	mu    sync.Mutex
	made  string // the context of the conversation with the agent
	woken bool
}

func (w *wakes) CreateStream(ctx context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	var said []string
	for _, it := range sentInput(req) {
		if m, ok := it.(*openresponses.Message); ok && m.Role == openresponses.RoleUser {
			said = append(said, m.Text())
		}
	}
	last := said[len(said)-1]
	calls := map[string][][2]string{
		"one": w.agent,
		"go": {
			{"job", `{"id":"main"}`},
			{daxa2a.CreateTool, `{"name":"worker","description":"d","tools":["background"]}`},
			{daxa2a.AgentSendTool, `{"agent":"worker","input":"one"}`},
		},
	}[last]
	switch {
	case last == "two":
		w.once.Do(func() { close(w.asked) })
		<-w.release
	case strings.Contains(strings.Join(said, "\n"), "job-main-finished"):
		// The first time the late result is heard, the one call of the run.
		sent := false
		w.mu.Lock()
		sent, w.woken = w.woken, true
		args, _ := json.Marshal(map[string]string{"agent": "worker", "input": "two", "context": w.made})
		w.mu.Unlock()
		if sent {
			return (&scripted{}).CreateStream(ctx, req, sink)
		}
		em := openresponses.NewEmitter(sink, openresponses.NewResponse(req))
		call, err := em.FunctionCall("", daxa2a.AgentSendTool)
		if err != nil {
			return err
		}
		if err := call.Arguments(string(args)); err != nil {
			return err
		}
		if err := call.Close(); err != nil {
			return err
		}
		return em.Complete()
	}
	return (&scripted{calls: calls}).CreateStream(ctx, req, sink)
}

func TestAResumeTakesUpItsAgentsBeforeATaskOfItsOwnCanWakeARunToOne(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	base := waitingBase(t)
	dir := t.TempDir()
	store, err := cas.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	board := &jobBoard{jobs: map[string]chan struct{}{}}
	model := &wakes{agent: [][2]string{{"background", `{"action":"start","command":"exec sleep 300"}`}}, asked: make(chan struct{}), release: make(chan struct{})}
	free := sync.OnceFunc(func() { close(model.release) })
	defer free()
	options := func(store agentsession.Store) Options {
		o := waitingOptions(base, model, policy.Rules{Allow: []string{daxa2a.CreateTool, daxa2a.AgentSendTool, "job", "background", "bash"}}, "")
		o.Extensions = append(o.Extensions, board.ext(), daxa2a.New(daxa2a.Options{Subagent: agents.Options{Model: "scripted"}}))
		o.Store = store
		return o
	}
	s, err := New(ctx, options(store))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Prompt(ctx, openresponses.UserText("go")); err != nil {
		t.Fatal(err)
	}
	var child string
	waitCond(t, "the agent's run to end with its command open", func() bool {
		for _, e := range sessionEntries(t, s) {
			if l, ok := e.(*agentsession.LinkEntry); ok && l.Session != "" {
				child = l.Session
				model.mu.Lock()
				model.made = l.SpawnID
				model.mu.Unlock()
			}
		}
		if child == "" {
			return false
		}
		sess, err := store.Read(ctx, child)
		if err != nil {
			return false
		}
		open, err := session.OpenTasks(sess)
		if err != nil || len(open) != 1 {
			return false
		}
		run, err := sess.OpenRun(sess.Leaf())
		return err == nil && run == nil
	})
	// The store as a dax killed here would leave it: the close ends the
	// command, and says so in the one it closes.
	id, left := s.ID(), t.TempDir()
	if err := os.CopyFS(left, os.DirFS(dir)); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if store, err = cas.Open(left); err != nil {
		t.Fatal(err)
	}

	// The main agent's job ended while no dax ran, so the resume finds it
	// ended, and its result starts a run.
	board.finish("main")
	r, err := Resume(ctx, options(slowRead{store, child, model.asked}), id)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer free()
	next := time.After(patience)
	select {
	case <-model.asked:
	case <-next:
		t.Fatal("the run the job's end started sent the agent nothing")
	}
	sess, err := store.Read(ctx, child)
	if err != nil {
		t.Fatal(err)
	}
	if open, err := session.OpenTasks(sess); err != nil || len(open) != 0 {
		t.Errorf("the agent's session has the open tasks %+v (%v) after the resume, want its command taken up", open, err)
	}
}
