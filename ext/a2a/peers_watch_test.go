package a2a_test

// A watching peer, seen from a whole session: an MCP server's events wake
// it, what it answers reaches its creator, and the watching ends.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agenttool/mcpserver"
	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/openresponses"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/ChristopherDavenport/dax/agent"
	daxa2a "github.com/ChristopherDavenport/dax/ext/a2a"
	"github.com/ChristopherDavenport/dax/ext/coding"
	"github.com/ChristopherDavenport/dax/ext/tasks"
	"github.com/ChristopherDavenport/dax/extension"
)

// deployServer is an MCP server over streamable HTTP with one event type,
// "deploy". fresh counts the polls answered that named no cursor: a new
// watch's first.
type deployServer struct {
	url   string
	et    *mcpserver.EventType
	fresh atomic.Int32
}

func newDeployServer(t *testing.T) *deployServer {
	t.Helper()
	srv := mcp.NewServer(&mcp.Implementation{Name: "ci", Version: "1"}, nil)
	ev, err := mcpserver.AddEvents(srv, mcpserver.EventsOptions{DefaultNextPoll: 10 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	et, err := ev.Register(mcpserver.EventDef{
		Name: "deploy", Description: "a deploy finished", EmitOnly: true,
		InputSchema:   json.RawMessage(`{"type":"object"}`),
		PayloadSchema: json.RawMessage(`{"type":"object"}`),
		Match:         func(mcpserver.EventContext, mcpserver.Event, json.RawMessage) bool { return true },
	})
	if err != nil {
		t.Fatal(err)
	}
	h := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv }, nil)
	es := &deployServer{et: et}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body []byte
		if r.Body != nil {
			body, _ = io.ReadAll(r.Body)
			r.Body = io.NopCloser(bytes.NewReader(body))
		}
		h.ServeHTTP(w, r)
		if bytes.Contains(body, []byte(`"events/poll"`)) && !bytes.Contains(body, []byte(`"cursor":"`)) {
			es.fresh.Add(1)
		}
	}))
	t.Cleanup(ts.Close)
	es.url = ts.URL
	return es
}

func (e *deployServer) emit(t *testing.T, id string) {
	t.Helper()
	if err := e.et.Emit(mcpserver.Event{ID: id, Data: json.RawMessage(`{"env":"prod"}`)}); err != nil {
		t.Fatal(err)
	}
}

// waking is told with watching agents: one whose last input is a deploy's event
// answers "woke" and its id.
type waking struct {
	told

	wmu sync.Mutex
	// params are the parameters of agent_create the main agent was last
	// offered, and every those any agent was.
	params string
	every  []string
}

var deployID = regexp.MustCompile(`dep-[a-z0-9]+`)

func (s *waking) CreateStream(ctx context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	made := roleMark.MatchString(req.Instructions)
	s.wmu.Lock()
	for _, t := range req.Tools {
		if f, ok := t.(*openresponses.FunctionTool); ok && f.Name == daxa2a.CreateTool {
			s.every = append(s.every, f.Description+string(f.Parameters))
			if !made {
				s.params = string(f.Parameters)
			}
		}
	}
	s.wmu.Unlock()
	in := presented(req)
	if m, ok := in[len(in)-1].(*openresponses.Message); ok && made {
		if id := deployID.FindString(m.Text()); id != "" {
			return agentSays(req, sink, "woke "+id)
		}
	}
	return s.told.CreateStream(ctx, req, sink)
}

// watchOptions are a session's that takes es's deploy events.
func watchOptions(t *testing.T, model openresponses.Streamer, es *deployServer, store agentsession.Store, dir, userDir string) agent.Options {
	t.Helper()
	o := peerOptions(model, store, dir, userDir)
	o.Events = true
	o.MCP = []agent.MCPServer{{Name: "ci", URL: es.url, Events: &agent.MCPEvents{Types: []agent.MCPEventType{{Name: "deploy"}}}}}
	o.Policy.User.Allow = append(o.Policy.User.Allow, daxa2a.CloseTool, "task_cancel")
	o.Extensions = append(o.Extensions, tasks.New())
	return o
}

// countedSession is a session of watchOptions, its own watch up, whose agents'
// count the Watch reads.
func countedSession(t *testing.T, model openresponses.Streamer, es *deployServer) (*agent.Session, *daxa2a.Watch) {
	t.Helper()
	w := &daxa2a.Watch{}
	o := watchOptions(t, model, es, agentsession.NewMemoryStore(), t.TempDir(), t.TempDir())
	o.Extensions = []extension.Extension{coding.New(0), daxa2a.New(daxa2a.Options{Subagent: scriptedSub}.Watching(w)), tasks.New()}
	sess, err := agent.New(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sess.Close() })
	es.waitFresh(t, 1)
	return sess, w
}

func (e *deployServer) waitFresh(t *testing.T, n int32) {
	t.Helper()
	eventually(t, fmt.Sprintf("%d watches polling", n), func() bool { return e.fresh.Load() >= n })
}

// stillWorking are the session's tasks that have not ended: a watching agent's
// message is one for as long as it watches.
func stillWorking(sess *agent.Session) (ids []string) {
	for _, task := range sess.Agent().Tasks() {
		select {
		case <-task.Done():
		default:
			ids = append(ids, task.ID())
		}
	}
	return ids
}

// holds says the main conversation holds text.
func holds(sess *agent.Session, text string) bool {
	return slices.ContainsFunc(sess.State().Transcript, func(it openresponses.Item) bool {
		b, err := json.Marshal(it)
		return err == nil && strings.Contains(string(b), text)
	})
}

// agentReport is what an event of an agent's says, and whose it is.
type agentReport struct{ Agent, Text string }

// reports are the agents' events the main conversation holds.
func reports(t *testing.T, sess *agent.Session) (out []agentReport) {
	t.Helper()
	for _, it := range sess.Agent().State().Transcript {
		if ev, ok := agenttool.EventOf(it); ok {
			var r agentReport
			if err := json.Unmarshal(ev.Data, &r); err != nil {
				t.Fatal(err)
			}
			out = append(out, r)
		}
	}
	return out
}

// settled waits for the main conversation to hold each of texts and be
// idle with nothing queued.
func settled(t *testing.T, sess *agent.Session, texts ...string) {
	t.Helper()
	eventually(t, strings.Join(texts, " and "), func() bool {
		st := sess.State()
		if st.Running || st.Steering+st.FollowUps > 0 {
			return false
		}
		for _, text := range texts {
			if !holds(sess, text) {
				return false
			}
		}
		return true
	})
}

// watching has the main agent make the agent name, of role, and send it a
// message: what the message's call returned.
func watching(t *testing.T, sess *agent.Session, name, role string) string {
	t.Helper()
	if out := beginMain(t, sess, daxa2a.CreateTool, makes(name, role, watchingW)); !strings.Contains(out, "It will watch ci/deploy") {
		t.Fatalf("creating it answered %q", out)
	}
	return beginMain(t, sess, daxa2a.AgentSendTool, agentCall(name, "watch", ""))
}

// endWatch cancels the one task working and waits for agents to list the agent
// name as idle.
func endWatch(t *testing.T, sess *agent.Session, name string) {
	t.Helper()
	ids := stillWorking(sess)
	if len(ids) != 1 {
		t.Fatalf("tasks %q are working, want one", ids)
	}
	beginMain(t, sess, "task_cancel", `{"id":"`+ids[0]+`"}`)
	eventually(t, "the agent idle", func() bool {
		return strings.Contains(beginMain(t, sess, daxa2a.AgentsTool, `{}`), "you made it; idle")
	})
}

// quiet is what a watch that is over is given to show it is not: two of
// the polls' floor.
func quiet() { time.Sleep(2500 * time.Millisecond) }

const watchingW = `,"events":["ci/deploy"]`

// The call returns with the task open, an event's answer reaches the creator as a
// report, a later message goes into the open task, and task_cancel ends the
// watching.
//
// Serial: a wrong wake has two polls to come (quiet), which under load it might not do.
func TestAWatchingPeerIsWokenByAnEvent(t *testing.T) {
	es := newDeployServer(t)
	sess, _ := countedSession(t, &waking{}, es)
	out := watching(t, sess, "w", "A")
	if !strings.Contains(out, handedBack) || len(stillWorking(sess)) != 1 {
		t.Fatalf("the message = %q with the tasks %q working, want the agent watching and its task open", out, stillWorking(sess))
	}
	es.waitFresh(t, 2)
	es.emit(t, "dep-1")
	settled(t, sess, "woke dep-1")
	if got := beginMain(t, sess, daxa2a.AgentSendTool, agentCall("w", "also", `,"task":"`+taskOf(t, out)+`"`)); !strings.Contains(got, "The answer comes with the task already running.") {
		t.Errorf("a later message answered %q, want it in the open task", got)
	}
	eventually(t, "the message read", func() bool {
		return slices.ContainsFunc(reports(t, sess), func(r agentReport) bool { return r.Agent == "w" && r.Text == `A heard ["watch" "also"]` })
	})
	es.emit(t, "dep-2")
	settled(t, sess, "woke dep-2")
	endWatch(t, sess, "w")
	es.emit(t, "dep-3")
	settled(t, sess, "dep-3")
	quiet()
	if holds(sess, "woke dep-3") {
		t.Error("the agent was woken after its task was cancelled")
	}
}

// spentWords is what says an agent is not watching for the limit.
const spentWords = "the watching agents have been woken 32 times since the person last wrote"

// pingPong is a main agent that answers each "pong" reported to it by another
// message to the task of the agent w, which answers "pong": the two wake each
// other with no event and no person.
type pingPong struct {
	waking
	asked atomic.Int32
}

func (s *pingPong) CreateStream(ctx context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	if roleMark.MatchString(req.Instructions) {
		s.asked.Add(1)
		return agentSays(req, sink, "pong")
	}
	in := presented(req)
	if m, ok := in[len(in)-1].(*openresponses.Message); ok && strings.HasPrefix(m.Text(), "[Event from the agent") && strings.Contains(m.Text(), "pong") {
		for _, out := range callOutputs(req) {
			if f := taskID.FindStringSubmatch(out); f != nil {
				return scriptCall(req, sink, daxa2a.AgentSendTool, agentCall("w", "ping", `,"task":"`+f[1]+`"`))
			}
		}
	}
	return s.waking.CreateStream(ctx, req, sink)
}

// Messages into the watching task and the reports of their answers count as
// events do, and end at the limit with no person.
//
// Serial: a wrong wake has two polls to come (quiet), which under load it might not do.
func TestACreatorAndItsWatcherWakingEachOtherStopAtTheLimit(t *testing.T) {
	es := newDeployServer(t)
	model := &pingPong{}
	sess, w := countedSession(t, model, es)
	const left = 6
	w.Spend(daxa2a.MaxWatchRuns - left)
	watching(t, sess, "w", "A")
	eventually(t, "the limit", func() bool { return w.Runs() >= daxa2a.MaxWatchRuns })
	settled(t, sess, "no longer watches ci deploy: "+spentWords)
	rest(t, sess)
	settled(t, sess)
	asked := model.asked.Load()
	quiet()
	// Each counted run is one request of the agent's, beside the first and
	// what was queued when the limit was reached.
	if got := model.asked.Load(); got != asked || got < left || got > left+4 {
		t.Errorf("the agent was asked %d times, then %d", asked, got)
	}
}

// The count is the session's, so closing a watching agent and creating it again
// goes no further.
//
// Serial: a wrong wake has two polls to come (quiet), which under load it might not do.
func TestAWatcherMadeAgainIsNotGivenTheLimitAgain(t *testing.T) {
	es := newDeployServer(t)
	sess, w := countedSession(t, &waking{}, es)
	watching(t, sess, "w", "A")
	es.waitFresh(t, 2)
	w.Spend(daxa2a.MaxWatchRuns - 2)
	es.emit(t, "dep-1")
	settled(t, sess, "woke dep-1")
	again := func() string {
		t.Helper()
		beginMain(t, sess, daxa2a.CloseTool, `{"name":"w","drop_work":true}`)
		return watching(t, sess, "w", "A")
	}
	if got := again(); strings.Contains(got, "is not watching") || len(stillWorking(sess)) != 1 {
		t.Fatalf("below the limit the agent made again answered %q with the tasks %q working, want it watching", got, stillWorking(sess))
	}
	es.waitFresh(t, 3)
	es.emit(t, "dep-2")
	settled(t, sess, "woke dep-2", "no longer watches ci deploy: "+spentWords)
	if got := again(); !strings.Contains(got, "[w is not watching: "+spentWords) {
		t.Errorf("at the limit the agent made again answered %q", got)
	}
	rest(t, sess) // its answer ends its task
	es.emit(t, "dep-3")
	settled(t, sess, "dep-3")
	quiet()
	if holds(sess, "woke dep-3") {
		t.Error("an agent was woken past the limit")
	}
}

// Two agents and two contexts of one count together; a script's prompt and a
// remote caller's do not set the count back, and the person's does.
func TestTheLimitIsOverAllWatchersUntilThePersonWrites(t *testing.T) {
	t.Parallel()
	es := newDeployServer(t)
	sess, w := countedSession(t, &waking{}, es)
	watching(t, sess, "one", "A")
	send := func() string {
		t.Helper()
		return beginMain(t, sess, daxa2a.AgentSendTool, agentCall("one", "more", ""))
	}
	send()
	watching(t, sess, "two", "B")
	es.waitFresh(t, 4)
	if got := w.Runs(); got != 0 {
		t.Fatalf("each task's first run counted: %d", got)
	}
	es.emit(t, "dep-1")
	settled(t, sess, "woke dep-1")
	eventually(t, "a run of each task", func() bool { return w.Runs() == 3 })
	w.Spend(daxa2a.MaxWatchRuns - 4)
	es.emit(t, "dep-2")
	// One more run is the limit, and ends all three tasks.
	rest(t, sess)
	settled(t, sess, "no longer watches ci deploy: "+spentWords)
	if got := send(); !strings.Contains(got, "is not watching: "+spentWords) {
		t.Errorf("a script's message answered %q", got)
	}
	prompt := func(by agentturn.Trigger) {
		t.Helper()
		// A late result may have the agent in a run of its own.
		eventually(t, "the prompt's run", func() bool {
			_, err := agent.Drive(agentturn.ContextWithTrigger(t.Context(), by), sess, accepting(t), openresponses.UserText("hello"))
			if err != nil && !errors.Is(err, agentturn.ErrRunning) {
				t.Fatal(err)
			}
			return err == nil
		})
	}
	prompt(agentturn.Trigger{Kind: "control", Ref: "ci"})
	if got := w.Runs(); got < daxa2a.MaxWatchRuns {
		t.Errorf("a remote caller's prompt set the count back to %d", got)
	}
	prompt(agent.AtTerminal)
	if got := w.Runs(); got != 0 {
		t.Errorf("the count is %d after the person wrote", got)
	}
	rest(t, sess)
	if got := send(); strings.Contains(got, "is not watching") || len(stillWorking(sess)) != 1 {
		t.Fatalf("after the person wrote, the message answered %q with the tasks %q working, want it watching", got, stillWorking(sess))
	}
	es.waitFresh(t, 5)
	es.emit(t, "dep-3")
	settled(t, sess, "woke dep-3")
}

// asCaller has an A2A caller's conversation make a call, and is what it returned.
func asCaller(t *testing.T, sess *agent.Session, calls ...[2]string) []string {
	t.Helper()
	p, err := sess.OpenPeer(t.Context(), "")
	if err != nil {
		t.Fatal(err)
	}
	a := agentturn.New(sess.PeerConfig())
	ctx, detach, err := p.Attach(t.Context(), a, "A2A caller alice")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		done, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_, _ = a.CloseTasks(done)
		detach()
	})
	for _, c := range calls {
		if _, err := a.Prompt(ctx, openresponses.UserText(c[0]+" "+c[1])); err != nil {
			t.Fatal(err)
		}
	}
	var out []string
	for _, it := range a.State().Transcript {
		if o, ok := it.(*openresponses.FunctionCallOutput); ok {
			out = append(out, o.Output.Text)
		}
	}
	return out
}

// A loop gives an agent only the event types it holds: the main one all the
// session takes, an agent those it was given, and an A2A caller none.
func TestEventTypesAPeerIsGiven(t *testing.T) {
	t.Parallel()
	es := newDeployServer(t)
	model := &waking{}
	sess, _ := countedSession(t, model, es)
	if out := beginMain(t, sess, daxa2a.CreateTool, makes("other", "A", `,"events":["ci/other"]`)); !strings.Contains(out, `"ci/other" is not an event type you hold; you hold ci/deploy`) {
		t.Fatalf("an unknown type = %q, want it refused", out)
	}
	const types = "Event types you may give an agent: ci/deploy"
	inner := [2]string{daxa2a.CreateTool, makes("inner", "C", watchingW)}
	list := [2]string{daxa2a.AgentsTool, `{}`}
	nests := `,"tools":["agent_create","agent_send","agents","read"]`
	beginMain(t, sess, daxa2a.CreateTool, makes("outer", "A", nests))
	beginMain(t, sess, daxa2a.CreateTool, makes("holder", "B", nests+watchingW))
	for _, tc := range []struct {
		name, want string
		lists      bool
	}{{"outer", "you hold no event type", false}, {"holder", "It will watch ci/deploy", true}} {
		// The holder watches itself, so its answer is a report, not the end.
		var got []string
		for _, c := range [][2]string{inner, list} {
			sent := beginMain(t, sess, daxa2a.AgentSendTool, agentCall(tc.name, c[0]+" "+c[1], ""))
			task := taskOf(t, sent)
			eventually(t, tc.name+"'s answer", func() bool {
				read := beginMain(t, sess, daxa2a.AgentReadTool, `{"agent":"`+tc.name+`","task":"`+task+`"}`)
				got = append(got, read)
				return strings.Contains(read, " got ")
			})
		}
		if all := strings.Join(got, "\n"); !strings.Contains(all, tc.want) || strings.Contains(all, types) != tc.lists {
			t.Errorf("%s's calls came to %q, want %q", tc.name, all, tc.want)
		}
	}
	if got := asCaller(t, sess, inner, list); len(got) != 2 || !strings.Contains(got[0], "you hold no event type") || strings.Contains(got[1], "Event types") {
		t.Errorf("the caller's calls answered %q", got)
	}
	model.wmu.Lock()
	defer model.wmu.Unlock()
	for _, schema := range model.every {
		if strings.Contains(schema, "ci/deploy") {
			t.Fatalf("an agent is offered agent_create naming an event type: %s", schema)
		}
	}
}

// Where the session takes events agent_create has the events property, naming no
// type, agents lists the types, and a question about a create with them names
// them; else none of it is there.
func TestEventsInTheSchema(t *testing.T) {
	t.Parallel()
	for _, events := range []bool{true, false} {
		t.Run(fmt.Sprint(events), func(t *testing.T) {
			t.Parallel()
			model := &waking{}
			o := watchOptions(t, model, newDeployServer(t), agentsession.NewMemoryStore(), t.TempDir(), t.TempDir())
			o.Events = events
			o.Policy.User.Ask = []string{daxa2a.CreateTool}
			sess, err := agent.New(t.Context(), o)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { sess.Close() })
			var asked []string
			end, err := agent.Drive(t.Context(), sess, agent.Rules{Permit: func(_ *openresponses.FunctionCall, reason string) agent.PermitAnswer {
				asked = append(asked, reason)
				return agent.PermitAnswer{Allow: true}
			}}, openresponses.UserText(daxa2a.CreateTool+" "+makes("w", "A", watchingW)))
			if err != nil || end.Reason != agentturn.ReasonDone {
				t.Fatalf("%+v, %v", end, err)
			}
			model.wmu.Lock()
			params := model.params
			model.wmu.Unlock()
			if got := strings.Contains(params, `"events"`); got != events {
				t.Errorf("events in the schema = %v: %s", got, params)
			}
			if strings.Contains(params, "ci/deploy") || events && !strings.Contains(params, "by name as the agents tool lists them") {
				t.Errorf("the schema = %s", params)
			}
			want := map[bool]string{true: "It will watch ci/deploy", false: `there is no argument "events"`}[events]
			if out := cameOf(sess); len(out) != 1 || !strings.Contains(out[0], want) {
				t.Fatalf("the create answered %q, want %q", out, want)
			}
			if out := beginMain(t, sess, daxa2a.AgentsTool, `{}`); strings.Contains(out, "Event types you may give an agent: ci/deploy") != events {
				t.Errorf("agents = %q", out)
			}
			if events && !strings.Contains(strings.Join(asked, "\n"), `create an agent woken by the events ["ci/deploy"]`) {
				t.Errorf("the question = %q, want it to name the events", asked)
			}
		})
	}
}

// One that watches is working, and once its task is cancelled it is idle and
// closed.
func TestClosingAWatchingPeer(t *testing.T) {
	t.Parallel()
	es := newDeployServer(t)
	sess, _ := countedSession(t, &waking{}, es)
	watching(t, sess, "w", "A")
	es.waitFresh(t, 2)
	if got := beginMain(t, sess, daxa2a.CloseTool, `{"name":"w"}`); !strings.Contains(got, "is still working") {
		t.Fatalf("closing a watching agent answered %q", got)
	}
	endWatch(t, sess, "w")
	if got := beginMain(t, sess, daxa2a.CloseTool, `{"name":"w"}`); !strings.Contains(got, "Closed the agent w.") {
		t.Errorf("closing it after its task was cancelled answered %q", got)
	}
}

// The context keeps its cursor, so what arrived while no task of it watched is
// not lost.
func TestAnEventBetweenTwoTasksIsReadByTheNext(t *testing.T) {
	t.Parallel()
	es := newDeployServer(t)
	sess, _ := countedSession(t, &waking{}, es)
	first := watching(t, sess, "w", "A")
	es.waitFresh(t, 2)
	es.emit(t, "dep-1")
	settled(t, sess, "woke dep-1")
	endWatch(t, sess, "w")
	es.emit(t, "dep-between")
	settled(t, sess, "dep-between")
	beginMain(t, sess, daxa2a.AgentSendTool, agentCall("w", "watch again", `,"context":"`+contextOf(t, first)+`"`))
	settled(t, sess, "woke dep-between")
}

// The definition keeps the events, and a message to the agent watches again. A
// session that no longer takes the type builds it without.
func TestAResumedSessionsWatchingPeer(t *testing.T) {
	t.Parallel()
	for _, taken := range []bool{true, false} {
		t.Run(fmt.Sprint(taken), func(t *testing.T) {
			t.Parallel()
			es := newDeployServer(t)
			store, dir, userDir := agentsession.NewMemoryStore(), t.TempDir(), t.TempDir()
			sess, err := agent.New(t.Context(), watchOptions(t, &waking{}, es, store, dir, userDir))
			if err != nil {
				t.Fatal(err)
			}
			beginMain(t, sess, daxa2a.CreateTool, makes("w", "A", watchingW))
			id := sess.ID()
			if err := sess.Close(); err != nil {
				t.Fatal(err)
			}
			o := watchOptions(t, &waking{}, es, store, dir, userDir)
			o.Events = taken
			resumed, err := agent.Resume(t.Context(), o, id)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { resumed.Close() })
			out := beginMain(t, resumed, daxa2a.AgentSendTool, agentCall("w", "go", ""))
			if !taken {
				rest(t, resumed) // its answer ends its task
				return
			}
			// Watching, the message's task stays open and an event wakes the
			// agent. A watch with no cursor starts at what comes after its first
			// poll, and the resumed session's own may have one, so the polls do not
			// say when the agent's is up: events are sent until one wakes it.
			n := 0
			eventually(t, "the agent woken by an event", func() bool {
				if holds(resumed, "woke dep-") {
					return true
				}
				n++
				es.emit(t, fmt.Sprintf("dep-%d", n))
				time.Sleep(200 * time.Millisecond)
				return false
			})
			if len(stillWorking(resumed)) != 1 {
				t.Errorf("the tasks %q are working, want the message's: it answered %q", stillWorking(resumed), out)
			}
		})
	}
}

// A server that is down, or offers no events, does not stop the message. What
// could be watched is, and the answer says what could not and why, in dax's
// words.
func TestAWatchThatCannotBeSetUp(t *testing.T) {
	t.Parallel()
	es := newDeployServer(t)
	o := watchOptions(t, &waking{}, es, agentsession.NewMemoryStore(), t.TempDir(), t.TempDir())
	mute := mcp.NewServer(&mcp.Implementation{Name: "mute", Version: "1"}, nil)
	served := httptest.NewServer(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return mute }, nil))
	t.Cleanup(served.Close)
	o.MCP = append(o.MCP,
		agent.MCPServer{Name: "jira", URL: unanswered(t), Events: &agent.MCPEvents{Types: []agent.MCPEventType{{Name: "issue"}}}},
		agent.MCPServer{Name: "mute", URL: served.URL, Events: &agent.MCPEvents{Types: []agent.MCPEventType{{Name: "thing"}}}})
	sess, err := agent.New(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sess.Close() })
	es.waitFresh(t, 1)
	const why = "jira/issue: the server jira is not connected"
	for _, tc := range []struct{ name, role, events, want string }{
		{"neither", "B", `["jira/issue","mute/thing"]`, "[neither is not watching " + why + "; mute/thing: the server mute offers no events]"},
		{"both", "A", `["ci/deploy","jira/issue"]`, "[both is not watching " + why + "]"},
	} {
		beginMain(t, sess, daxa2a.CreateTool, makes(tc.name, tc.role, `,"events":`+tc.events))
		if out := beginMain(t, sess, daxa2a.AgentSendTool, agentCall(tc.name, "watch", "")); !strings.Contains(out, tc.want) {
			t.Errorf("%s answered %q, want %q", tc.name, out, tc.want)
		}
	}
	// One that can watch nothing ends with its answer; the other watches what it can.
	es.waitFresh(t, 2)
	eventually(t, "one task alone to work on", func() bool { return len(stillWorking(sess)) == 1 })
	es.emit(t, "dep-1")
	settled(t, sess, "woke dep-1")
}
