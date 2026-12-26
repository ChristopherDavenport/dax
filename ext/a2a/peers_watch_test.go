package a2a_test

// A watching peer, seen from a whole session: an MCP server's events wake
// it, what it answers reaches its creator, and the watching ends.

import (
	"bytes"
	"context"
	"encoding/json"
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

// watchScript is teamScript with watching peers: a peer whose last input
// is a deploy's event answers "woke" and its id.
type watchScript struct {
	teamScript

	wmu sync.Mutex
	// params are the parameters of peer_create the main agent was last
	// offered, and every those any agent was.
	params string
	every  []string
}

var deployID = regexp.MustCompile(`dep-[a-z0-9]+`)

func (s *watchScript) CreateStream(ctx context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	instr := fmt.Sprint(req.Instructions)
	peer := ""
	for _, m := range []string{"AAA-MARKER", "BBB-MARKER"} {
		if strings.Contains(instr, m) {
			peer = m[:3]
		}
	}
	in := sentInput(req)
	s.wmu.Lock()
	for _, t := range req.Tools {
		if f, ok := t.(*openresponses.FunctionTool); ok && f.Name == daxa2a.CreateTool {
			s.every = append(s.every, f.Description+string(f.Parameters))
			if peer == "" {
				s.params = string(f.Parameters)
			}
		}
	}
	s.wmu.Unlock()
	if m, ok := in[len(in)-1].(*openresponses.Message); ok && peer != "" {
		if id := deployID.FindString(m.Text()); id != "" {
			return saying(req, sink, "woke "+id)
		}
	}
	return s.teamScript.CreateStream(ctx, req, sink)
}

// saying answers req with text.
func saying(req openresponses.Request, sink openresponses.EventSink, text string) error {
	em := openresponses.NewEmitter(sink, openresponses.NewResponse(req))
	msg, err := em.Message(openresponses.PhaseFinalAnswer)
	if err != nil {
		return err
	}
	if err := msg.Text(text); err != nil {
		return err
	}
	if err := msg.Close(); err != nil {
		return err
	}
	return em.Complete()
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

// watchSession is a session of watchOptions, its own watch up.
func watchSession(t *testing.T, model *watchScript, es *deployServer) *agent.Session {
	t.Helper()
	sess, err := agent.New(t.Context(), watchOptions(t, model, es, agentsession.NewMemoryStore(), t.TempDir(), t.TempDir()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sess.Close() })
	es.waitFresh(t, 1)
	return sess
}

// countedSession is a watchSession whose peers' count the Watch reads.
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

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(20 * time.Second); !ok(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
	}
}

func (e *deployServer) waitFresh(t *testing.T, n int32) {
	t.Helper()
	eventually(t, fmt.Sprintf("%d watches polling", n), func() bool { return e.fresh.Load() >= n })
}

// returned is what the transcript's last call itself returned, whatever came
// of it later.
func returned(sess *agent.Session) string {
	out := ""
	for _, it := range sess.State().Transcript {
		if o, ok := it.(*openresponses.FunctionCallOutput); ok {
			if _, late := openresponses.ItemLate(o); !late {
				out = o.Output.Text
			}
		}
	}
	return out
}

// stillWorking is how many of the session's tasks have not ended: a watching
// peer's message is one for as long as it watches.
func stillWorking(sess *agent.Session) int {
	n := 0
	for _, task := range sess.Agent().Tasks() {
		select {
		case <-task.Done():
		default:
			n++
		}
	}
	return n
}

// holds says the main conversation holds text.
func holds(sess *agent.Session, text string) bool {
	return slices.ContainsFunc(sess.State().Transcript, func(it openresponses.Item) bool {
		b, err := json.Marshal(it)
		return err == nil && strings.Contains(string(b), text)
	})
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

// waitIdle waits for peers to list the conversation main as idle.
func waitIdle(t *testing.T, sess *agent.Session, model *watchScript) {
	t.Helper()
	eventually(t, "the conversation landed", func() bool {
		return strings.Contains(peersNow(t, sess, model), "conversation main: idle")
	})
}

// quiet is what a watch that is over is given to show it is not: two of
// the polls' floor.
func quiet() { time.Sleep(2500 * time.Millisecond) }

func peersNow(t *testing.T, sess *agent.Session, model *watchScript) string {
	t.Helper()
	return mainCall(t, sess, &model.teamScript, daxa2a.ListTool, `{}`)
}

var peerTaskLine = regexp.MustCompile(`\[([^\]\s]+)\] peer_send \(call `)

func cancelPeerTask(t *testing.T, sess *agent.Session, model *watchScript) {
	t.Helper()
	list := mainCall(t, sess, &model.teamScript, "tasks", `{}`)
	m := peerTaskLine.FindStringSubmatch(list)
	if m == nil {
		t.Fatalf("no task of the peer's in %q", list)
	}
	mainCall(t, sess, &model.teamScript, "task_cancel", `{"id":"`+m[1]+`"}`)
}

const watchingW = `,"events":["ci/deploy"]`

// TestAWatchingPeerIsWokenByAnEvent: the call returns with the task open,
// an event's answer reaches the creator as a report, a later message goes
// into the open task, and task_cancel ends the watching.
func TestAWatchingPeerIsWokenByAnEvent(t *testing.T) {
	es := newDeployServer(t)
	model := &watchScript{}
	model.add("main", daxa2a.CreateTool, createPeer("w", "AAA-MARKER", watchingW))
	model.add("main", daxa2a.SendTool, `{"peer":"w","input":"watch"}`)
	sess := watchSession(t, model, es)
	out := drive(t, sess, "go")
	if len(out) != 2 || !strings.Contains(out[0], "It will watch ci/deploy") || !strings.HasPrefix(out[1], "The message to the peer w, conversation main is running as task ") || stillWorking(sess) != 1 {
		t.Fatalf("outputs = %q with %d tasks working, want the peer watching and its task open", out, stillWorking(sess))
	}
	es.waitFresh(t, 2)
	es.emit(t, "dep-1")
	settled(t, sess, "woke dep-1")
	if got := peersNow(t, sess, model); !strings.Contains(got, "  woken by ci/deploy while a message's task is open\n") {
		t.Errorf("peers = %q, want what the peer watches", got)
	}
	if got := mainCall(t, sess, &model.teamScript, daxa2a.SendTool, `{"peer":"w","input":"also"}`); !strings.Contains(got, "delivered to agent") {
		t.Errorf("a later message answered %q, want it delivered into the open task", got)
	}
	eventually(t, "the message read", func() bool { return slices.Contains(model.lastInput("AAA"), "also") })
	es.emit(t, "dep-2")
	settled(t, sess, "woke dep-2")
	cancelPeerTask(t, sess, model)
	waitIdle(t, sess, model)
	es.emit(t, "dep-3")
	settled(t, sess, "dep-3")
	quiet()
	if holds(sess, "woke dep-3") {
		t.Error("the peer was woken after its task was cancelled")
	}
}

// spentWords is what says a peer is not watching for the limit.
const spentWords = "the watching peers have been woken 32 times since the person last wrote"

// pingPong is a main agent that answers each "pong" it is woken with by
// another message to the peer w, which answers "pong": the two wake each
// other with no event and no person.
type pingPong struct {
	watchScript
	asked atomic.Int32
}

func (s *pingPong) CreateStream(ctx context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	if strings.Contains(fmt.Sprint(req.Instructions), "AAA-MARKER") {
		s.asked.Add(1)
		return saying(req, sink, "pong")
	}
	in := sentInput(req)
	if m, ok := in[len(in)-1].(*openresponses.Message); ok && strings.Contains(m.Text(), "pong") {
		em := openresponses.NewEmitter(sink, openresponses.NewResponse(req))
		c, err := em.FunctionCall("", daxa2a.SendTool)
		if err != nil {
			return err
		}
		if err := c.Arguments(`{"peer":"w","input":"ping"}`); err != nil {
			return err
		}
		if err := c.Close(); err != nil {
			return err
		}
		return em.Complete()
	}
	return s.watchScript.CreateStream(ctx, req, sink)
}

// TestACreatorAndItsWatcherWakingEachOtherStopAtTheLimit: messages into the
// watching task and the reports of their answers count as events do, and end
// at the limit with no person.
func TestACreatorAndItsWatcherWakingEachOtherStopAtTheLimit(t *testing.T) {
	es := newDeployServer(t)
	model := &pingPong{}
	model.add("main", daxa2a.CreateTool, createPeer("w", "AAA-MARKER", watchingW))
	model.add("main", daxa2a.SendTool, `{"peer":"w","input":"ping"}`)
	model.add("main", daxa2a.SendTool, `{"peer":"w","input":"ping"}`)
	sess, w := countedSession(t, model, es)
	drive(t, sess, "go")
	eventually(t, "the limit", func() bool { return w.Runs() >= daxa2a.MaxWatchRuns })
	settled(t, sess, "no longer watches ci deploy: "+spentWords)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	if err := sess.Agent().WaitForTasks(ctx); err != nil {
		t.Fatal(err)
	}
	settled(t, sess)
	asked := model.asked.Load()
	quiet()
	// Each counted run is one request of the peer's, beside the first and
	// what was queued when the limit was reached.
	if got := model.asked.Load(); got != asked || got > daxa2a.MaxWatchRuns+4 {
		t.Errorf("the peer was asked %d times, then %d", asked, got)
	}
}

// TestAWatcherMadeAgainIsNotGivenTheLimitAgain: the count is the session's,
// so closing a watching peer and creating it again goes no further.
func TestAWatcherMadeAgainIsNotGivenTheLimitAgain(t *testing.T) {
	es := newDeployServer(t)
	model := &watchScript{}
	model.add("main", daxa2a.CreateTool, createPeer("w", "AAA-MARKER", watchingW))
	model.add("main", daxa2a.SendTool, `{"peer":"w","input":"watch"}`)
	sess, w := countedSession(t, model, es)
	drive(t, sess, "go")
	es.waitFresh(t, 2)
	w.Spend(daxa2a.MaxWatchRuns - 2)
	es.emit(t, "dep-1")
	settled(t, sess, "woke dep-1")
	call := func(name, args string) string {
		t.Helper()
		return mainCall(t, sess, &model.teamScript, name, args)
	}
	again := func() string {
		t.Helper()
		call(daxa2a.CloseTool, `{"name":"w","drop_work":true}`)
		call(daxa2a.CreateTool, createPeer("w", "AAA-MARKER", watchingW))
		call(daxa2a.SendTool, `{"peer":"w","input":"watch"}`)
		return returned(sess)
	}
	if got := again(); strings.Contains(got, "is not watching") || stillWorking(sess) != 1 {
		t.Fatalf("below the limit the peer made again answered %q with %d tasks working, want it watching", got, stillWorking(sess))
	}
	es.waitFresh(t, 3)
	es.emit(t, "dep-2")
	settled(t, sess, "woke dep-2", "no longer watches ci deploy: "+spentWords)
	if got := again(); !strings.Contains(got, "[w is not watching: "+spentWords) || stillWorking(sess) != 0 {
		t.Errorf("at the limit the peer made again answered %q with %d tasks working", got, stillWorking(sess))
	}
	es.emit(t, "dep-3")
	settled(t, sess, "dep-3")
	quiet()
	if holds(sess, "woke dep-3") {
		t.Error("a peer was woken past the limit")
	}
}

// TestTheLimitIsOverAllWatchersUntilThePersonWrites: two peers and two
// conversations of one count together; a script's prompt and a remote
// caller's do not set the count back, and the person's does.
func TestTheLimitIsOverAllWatchersUntilThePersonWrites(t *testing.T) {
	es := newDeployServer(t)
	model := &watchScript{}
	model.add("main", daxa2a.CreateTool, createPeer("one", "AAA-MARKER", watchingW))
	model.add("main", daxa2a.CreateTool, createPeer("two", "BBB-MARKER", watchingW))
	model.add("main", daxa2a.SendTool, `{"peer":"one","input":"watch"}`)
	model.add("main", daxa2a.SendTool, `{"peer":"one","input":"watch","conversation":"other"}`)
	model.add("main", daxa2a.SendTool, `{"peer":"two","input":"watch"}`)
	sess, w := countedSession(t, model, es)
	drive(t, sess, "go")
	es.waitFresh(t, 4)
	if got := w.Runs(); got != 0 {
		t.Fatalf("each task's first run counted: %d", got)
	}
	es.emit(t, "dep-1")
	settled(t, sess, "woke dep-1")
	eventually(t, "a run of each task", func() bool { return w.Runs() == 3 })
	w.Spend(daxa2a.MaxWatchRuns - 4)
	es.emit(t, "dep-2")
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	// One more run is the limit, and ends all three tasks.
	if err := sess.Agent().WaitForTasks(ctx); err != nil {
		t.Fatal(err)
	}
	settled(t, sess, "no longer watches ci deploy: "+spentWords)
	send := func() string {
		t.Helper()
		mainCall(t, sess, &model.teamScript, daxa2a.SendTool, `{"peer":"one","input":"more"}`)
		return returned(sess)
	}
	if got := send(); !strings.Contains(got, "is not watching: "+spentWords) {
		t.Errorf("a script's message answered %q", got)
	}
	prompt := func(by agentturn.Trigger) {
		t.Helper()
		if _, err := agent.Drive(agentturn.ContextWithTrigger(ctx, by), sess, accepting(t), openresponses.UserText("hello")); err != nil {
			t.Fatal(err)
		}
	}
	prompt(agentturn.Trigger{Kind: "control", Ref: "ci"})
	if got := w.Runs(); got < daxa2a.MaxWatchRuns {
		t.Errorf("a remote caller's prompt set the count back to %d", got)
	}
	prompt(agent.AtTerminal)
	if got := w.Runs(); got != 0 {
		t.Errorf("the count is %d after the person wrote", got)
	}
	if got := send(); strings.Contains(got, "is not watching") || stillWorking(sess) != 1 {
		t.Fatalf("after the person wrote, the message answered %q with %d tasks working, want it watching", got, stillWorking(sess))
	}
	es.emit(t, "dep-3")
	settled(t, sess, "woke dep-3")
}

// TestEventTypesAPeerIsGiven: a loop gives a peer only the event types it
// holds, the main one all the session takes, a peer those it was given,
// and an A2A caller none.
func TestEventTypesAPeerIsGiven(t *testing.T) {
	es := newDeployServer(t)
	model := &watchScript{}
	nests := `,"tools":["peer_create","peer_send","peers","read"]`
	model.add("main", daxa2a.CreateTool, createPeer("other", "AAA-MARKER", `,"events":["ci/other"]`))
	model.add("main", daxa2a.CreateTool, createPeer("outer", "AAA-MARKER", nests))
	model.add("main", daxa2a.SendTool, `{"peer":"outer","input":"go"}`)
	model.add("main", daxa2a.CreateTool, createPeer("holder", "BBB-MARKER", nests+watchingW))
	model.add("main", daxa2a.SendTool, `{"peer":"holder","input":"go"}`)
	model.add("AAA", daxa2a.CreateTool, createPeer("inner", "CCC-MARKER", watchingW))
	model.add("BBB", daxa2a.CreateTool, createPeer("inner", "CCC-MARKER", watchingW))
	model.add("ALICE", daxa2a.CreateTool, createPeer("hers", "CCC-MARKER", watchingW))
	for _, who := range []string{"AAA", "BBB", "ALICE"} {
		model.add(who, daxa2a.ListTool, `{}`)
	}
	sess := watchSession(t, model, es)
	out := drive(t, sess, "go")
	if len(out) != 5 || !strings.Contains(out[0], `"ci/other" is not an event type you hold; you hold ci/deploy`) {
		t.Fatalf("outputs = %q, want the unknown type refused", out)
	}
	for who, want := range map[string]string{"AAA": "you hold no event type", "BBB": "It will watch ci/deploy"} {
		got := model.outputsOf(who)
		if len(got) != 2 || !strings.Contains(got[0], want) {
			t.Errorf("%s's create answered %q, want %q", who, got, want)
			continue
		}
		if listed := strings.Contains(got[1], "Event types you may give a peer: ci/deploy"); listed != (who == "BBB") {
			t.Errorf("%s's peers = %q", who, got[1])
		}
	}
	callerRuns(t, sess, "ALICE go")
	if got := model.outputsOf("ALICE"); len(got) != 2 || !strings.Contains(got[0], "you hold no event type") || strings.Contains(got[1], "Event types") {
		t.Errorf("the caller's calls answered %q", got)
	}
	model.wmu.Lock()
	defer model.wmu.Unlock()
	for _, schema := range model.every {
		if strings.Contains(schema, "ci/deploy") {
			t.Fatalf("an agent is offered peer_create naming an event type: %s", schema)
		}
	}
}

// TestEventsInTheSchema: where the session takes events peer_create has the
// events property, naming no type, peers lists the types, and a question
// about a create with them names them; else none of it is there.
func TestEventsInTheSchema(t *testing.T) {
	for _, events := range []bool{true, false} {
		t.Run(fmt.Sprint(events), func(t *testing.T) {
			es := newDeployServer(t)
			model := &watchScript{}
			model.add("main", daxa2a.CreateTool, createPeer("w", "AAA-MARKER", watchingW))
			model.add("main", daxa2a.ListTool, `{}`)
			o := watchOptions(t, model, es, agentsession.NewMemoryStore(), t.TempDir(), t.TempDir())
			o.Events = events
			o.Policy.User.Ask = []string{daxa2a.CreateTool}
			sess, err := agent.New(t.Context(), o)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { sess.Close() })
			var asked []string
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			end, err := agent.Drive(ctx, sess, agent.Rules{Permit: func(_ *openresponses.FunctionCall, reason string) agent.PermitAnswer {
				asked = append(asked, reason)
				return agent.PermitAnswer{Allow: true}
			}}, openresponses.UserText("go"))
			if err != nil || end.Reason != agentturn.ReasonDone {
				t.Fatalf("%+v, %v", end, err)
			}
			model.wmu.Lock()
			params := model.params
			model.wmu.Unlock()
			if got := strings.Contains(params, `"events"`); got != events {
				t.Errorf("events in the schema = %v: %s", got, params)
			}
			if strings.Contains(params, "ci/deploy") || events && !strings.Contains(params, "by name as peers lists them") {
				t.Errorf("the schema = %s", params)
			}
			out := model.outputsOf("main")
			want := map[bool]string{true: "It will watch ci/deploy", false: "you hold no event type"}[events]
			if len(out) != 2 || !strings.Contains(out[0], want) {
				t.Fatalf("the create answered %q, want %q", out, want)
			}
			if listed := strings.Contains(out[1], "Event types you may give a peer: ci/deploy"); listed != events {
				t.Errorf("peers = %q", out[1])
			}
			if events && !strings.Contains(strings.Join(asked, "\n"), `create a peer woken by the events ["ci/deploy"]`) {
				t.Errorf("the question = %q, want it to name the events", asked)
			}
		})
	}
}

// TestClosingAWatchingPeer: one that watches is working, and once its task
// is cancelled it is idle and closed.
func TestClosingAWatchingPeer(t *testing.T) {
	es := newDeployServer(t)
	model := &watchScript{}
	model.add("main", daxa2a.CreateTool, createPeer("w", "AAA-MARKER", watchingW))
	model.add("main", daxa2a.SendTool, `{"peer":"w","input":"watch"}`)
	sess := watchSession(t, model, es)
	drive(t, sess, "go")
	es.waitFresh(t, 2)
	closing := func() string {
		t.Helper()
		return mainCall(t, sess, &model.teamScript, daxa2a.CloseTool, `{"name":"w"}`)
	}
	if got := closing(); !strings.Contains(got, "is still working") {
		t.Fatalf("closing a watching peer answered %q", got)
	}
	cancelPeerTask(t, sess, model)
	waitIdle(t, sess, model)
	if got := closing(); !strings.Contains(got, "Closed the peer w.") {
		t.Errorf("closing it after its task was cancelled answered %q", got)
	}
}

// TestAnEventBetweenTwoTasksIsReadByTheNext: the conversation keeps its
// cursor, so what arrived while no task watched is not lost.
func TestAnEventBetweenTwoTasksIsReadByTheNext(t *testing.T) {
	es := newDeployServer(t)
	model := &watchScript{}
	model.add("main", daxa2a.CreateTool, createPeer("w", "AAA-MARKER", watchingW))
	model.add("main", daxa2a.SendTool, `{"peer":"w","input":"watch"}`)
	sess := watchSession(t, model, es)
	drive(t, sess, "go")
	es.waitFresh(t, 2)
	es.emit(t, "dep-1")
	settled(t, sess, "woke dep-1")
	cancelPeerTask(t, sess, model)
	waitIdle(t, sess, model)
	es.emit(t, "dep-between")
	settled(t, sess, "dep-between")
	mainCall(t, sess, &model.teamScript, daxa2a.SendTool, `{"peer":"w","input":"watch again"}`)
	settled(t, sess, "woke dep-between")
}

// TestAResumedSessionsWatchingPeer: the definition keeps the events, and a
// message to the peer watches again; peers says nothing of watching before
// the peer is built. A session that no longer takes the type builds it
// without.
func TestAResumedSessionsWatchingPeer(t *testing.T) {
	for _, taken := range []bool{true, false} {
		t.Run(fmt.Sprint(taken), func(t *testing.T) {
			es := newDeployServer(t)
			store := agentsession.NewMemoryStore()
			dir, userDir := t.TempDir(), t.TempDir()
			first := &watchScript{}
			first.add("main", daxa2a.CreateTool, createPeer("w", "AAA-MARKER", watchingW))
			sess, err := agent.New(t.Context(), watchOptions(t, first, es, store, dir, userDir))
			if err != nil {
				t.Fatal(err)
			}
			drive(t, sess, "go")
			id := sess.ID()
			if err := sess.Close(); err != nil {
				t.Fatal(err)
			}

			model := &watchScript{}
			model.add("main", daxa2a.CreateTool, createPeer("w", "AAA-MARKER", watchingW))
			o := watchOptions(t, model, es, store, dir, userDir)
			o.Events = taken
			resumed, err := agent.Resume(t.Context(), o, id)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { resumed.Close() })
			if got := peersNow(t, resumed, model); strings.Contains(got, "woken by ci/deploy") {
				t.Errorf("peers, before the peer is built = %q", got)
			}
			mainCall(t, resumed, &model.teamScript, daxa2a.SendTool, `{"peer":"w","input":"go"}`)
			// Watching, the message's task stays open and an event wakes
			// the peer.
			if n, want := stillWorking(resumed), map[bool]int{true: 1, false: 0}[taken]; n != want {
				t.Fatalf("%d tasks working, want %d: the message answered %q", n, want, returned(resumed))
			}
			if taken {
				// A watch with no cursor starts at what comes after its
				// first poll, and the resumed session's own may have one, so
				// the polls do not say when the peer's is up: events are
				// sent until one wakes it.
				n := 0
				eventually(t, "the peer woken by an event", func() bool {
					if holds(resumed, "woke dep-") {
						return true
					}
					n++
					es.emit(t, fmt.Sprintf("dep-%d", n))
					time.Sleep(200 * time.Millisecond)
					return false
				})
			}
		})
	}
}

// TestAWatchThatCannotBeSetUp: a server that is down, or offers no events,
// does not stop the message. What could be watched is, and the answer says
// what could not and why, in dax's words.
func TestAWatchThatCannotBeSetUp(t *testing.T) {
	es := newDeployServer(t)
	dead := httptest.NewServer(http.NotFoundHandler())
	dead.Close()
	model := &watchScript{}
	model.add("main", daxa2a.CreateTool, createPeer("both", "AAA-MARKER", `,"events":["ci/deploy","jira/issue"]`))
	model.add("main", daxa2a.SendTool, `{"peer":"both","input":"watch"}`)
	model.add("main", daxa2a.CreateTool, createPeer("neither", "BBB-MARKER", `,"events":["jira/issue","mute/thing"]`))
	model.add("main", daxa2a.SendTool, `{"peer":"neither","input":"watch"}`)
	o := watchOptions(t, model, es, agentsession.NewMemoryStore(), t.TempDir(), t.TempDir())
	mute := mcp.NewServer(&mcp.Implementation{Name: "mute", Version: "1"}, nil)
	served := httptest.NewServer(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return mute }, nil))
	t.Cleanup(served.Close)
	o.MCP = append(o.MCP,
		agent.MCPServer{Name: "jira", URL: dead.URL, Events: &agent.MCPEvents{Types: []agent.MCPEventType{{Name: "issue"}}}},
		agent.MCPServer{Name: "mute", URL: served.URL, Events: &agent.MCPEvents{Types: []agent.MCPEventType{{Name: "thing"}}}})
	sess, err := agent.New(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sess.Close() })
	es.waitFresh(t, 1)
	const why = "jira/issue: the server jira is not connected"
	out := drive(t, sess, "go")
	if len(out) != 4 || !strings.HasPrefix(out[1], "The message to the peer both, ") || !strings.Contains(out[1], "[both is not watching "+why+"]") || stillWorking(sess) != 1 {
		t.Fatalf("outputs = %q with %d tasks working, want the peer watching what it can", out, stillWorking(sess))
	}
	const none = "[neither is not watching " + why + "; mute/thing: the server mute offers no events]"
	if own := returned(sess); out[3] != "ok" || !strings.Contains(own, none) {
		t.Errorf("a peer that can watch nothing answered %q, its call %q", out[3], own)
	}
	es.waitFresh(t, 2)
	es.emit(t, "dep-1")
	settled(t, sess, "woke dep-1")
	if got := peersNow(t, sess, model); !strings.Contains(got, "  woken by ci/deploy, jira/issue while a message's task is open\n") {
		t.Errorf("peers = %q, want what wakes each peer", got)
	}
}
