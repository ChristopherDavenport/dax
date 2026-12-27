package a2a_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"runtime/pprof"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/dax/agent"
	daxa2a "github.com/ChristopherDavenport/dax/ext/a2a"
	"github.com/ChristopherDavenport/dax/ext/agents"
	"github.com/ChristopherDavenport/dax/ext/coding"
	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/policy"
	"github.com/ChristopherDavenport/openresponses"
)

// What the tests of the package share.

// patience is how long a test waits for what it knows will come. It is there
// to end a test that hangs, and says nothing of how long anything takes.
const patience = 2 * time.Minute

// The tokens the configured agents of the tests name are the process's, set
// before any test, so that those tests run beside each other.
func TestMain(m *testing.M) {
	for name, value := range map[string]string{"PEER_TOKEN": "s3cret-token", "UNSET_TOKEN": ""} {
		if err := os.Setenv(name, value); err != nil {
			panic(err)
		}
	}
	os.Exit(m.Run())
}

// accepting answers every question put to the person with yes, and logs
// it: the tests' rules should leave none.
func accepting(t *testing.T) agent.Rules {
	return agent.Rules{Reply: func(q agentturn.Question) agenttool.Answer {
		t.Logf("QUESTION put to the person: %q", q.Elicitation.Message)
		return agenttool.Answer{Action: agenttool.ActionAccept}
	}}
}

// came is the transcript held from items on, each call's output its late
// result where it has one, the late items themselves left out.
func came(transcript agentturn.Transcript, from int) openresponses.Items {
	late := map[string]*openresponses.FunctionCallOutput{}
	for _, it := range transcript {
		if o, ok := it.(*openresponses.FunctionCallOutput); ok {
			if _, is := openresponses.ItemLate(o); is {
				late[o.CallID] = o
			}
		}
	}
	var out openresponses.Items
	for _, it := range transcript[from:] {
		if o, ok := it.(*openresponses.FunctionCallOutput); ok {
			if _, is := openresponses.ItemLate(o); is {
				continue
			}
			if l, ok := late[o.CallID]; ok {
				answered := *o
				answered.Output = l.Output
				it = &answered
			}
		}
		out = append(out, it)
	}
	return out
}

func closeCall(name string) [2]string {
	return [2]string{daxa2a.CloseTool, fmt.Sprintf(`{"name":%q}`, name)}
}

func createCall(args string) [2]string { return [2]string{daxa2a.CreateTool, args} }

// driven is agent.Drive, waiting then for the tasks the messages to peers
// started and for the runs their late results start, with r's answers to what
// is asked meanwhile. The end's items are all that came of it, each call's
// output its late result where it has one (came).
func driven(t *testing.T, ctx context.Context, sess *agent.Session, r agent.Rules, items ...openresponses.Item) (*agentturn.RunEnd, error) {
	t.Helper()
	if r.Reply != nil {
		defer replying(ctx, sess, r.Reply)()
		r.Reply = nil
	}
	from := len(sess.Agent().State().Transcript)
	end, err := agent.Drive(ctx, sess, r, items...)
	for err == nil && end.Reason == agentturn.ReasonDone {
		if err = sess.Agent().WaitForIdle(ctx); err != nil {
			break
		}
		if len(sess.Agent().State().Pending) > 0 {
			// A run the agent started itself stopped on a call to approve.
			end, err = agent.Drive(ctx, sess, r)
			continue
		}
		short, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
		werr := sess.Agent().WaitForTasks(short)
		cancel()
		if err = ctx.Err(); err != nil || werr != nil {
			continue
		}
		if err = sess.Agent().WaitForIdle(ctx); err == nil && len(sess.Agent().State().Pending) == 0 {
			break
		}
	}
	if end == nil {
		return end, err
	}
	out := *end
	out.Items = came(sess.Agent().State().Transcript, from)
	return &out, err
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(patience); !ok(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
	}
}

// firstSaid is a report of text alone, as its frame holds it.
func firstSaid(text string) string { return "<<<event-data\n" + text + "\nevent-data>>>" }

// ownGoroutines labels the test's goroutine, and so every one started from it
// after, a session's it opens among them, for inElicit to tell them from those
// of a test beside it.
func ownGoroutines(t *testing.T) {
	pprof.SetGoroutineLabels(pprof.WithLabels(t.Context(), pprof.Labels(testLabel, t.Name())))
}

const testLabel = "test"

// inElicit is how many goroutines of the test's (ownGoroutines) are in a
// session's elicitor: a question shown to somebody, or waiting for somebody.
func inElicit(t *testing.T) int {
	t.Helper()
	var all strings.Builder
	if err := pprof.Lookup("goroutine").WriteTo(&all, 1); err != nil {
		t.Fatal(err)
	}
	// A record is of the goroutines with one stack and the same labels: how
	// many, their labels and their frames, up to an empty line.
	labels, n := fmt.Sprintf("# labels: {%q:%q}\n", testLabel, t.Name()), 0
	for record := range strings.SplitSeq(all.String(), "\n\n") {
		if !strings.Contains(record, labels) || !strings.Contains(record, "dax/agent.(*Session).elicit+") {
			continue
		}
		for line := range strings.SplitSeq(record, "\n") {
			if many, _, ok := strings.Cut(line, " @ "); ok {
				k, err := strconv.Atoi(many)
				if err != nil {
					t.Fatalf("the goroutine profile has the line %q", line)
				}
				n += k
			}
		}
	}
	return n
}

func made(name, role string, more string) [2]string {
	return [2]string{daxa2a.CreateTool, fmt.Sprintf(`{"name":%q,"description":"d","instructions":"You are ROLE-%s."%s}`, name, role, more)}
}

// onceScript makes each role's calls once, in turn, and keeps all it was
// sent. The role is the "ROLE-x" of the instructions, else main.
type onceScript struct {
	calls map[string][][2]string
	mu    sync.Mutex
	sent  []string
}

func (s *onceScript) CreateStream(_ context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	role := "main"
	if m := roleMark.FindStringSubmatch(fmt.Sprint(req.Instructions)); m != nil {
		role = m[1]
	}
	made := 0
	for _, it := range req.Input {
		if _, ok := it.(*openresponses.FunctionCall); ok {
			made++
		}
	}
	b, err := json.Marshal([]any{sentInput(req), req.Instructions, req.Tools})
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.sent = append(s.sent, string(b))
	s.mu.Unlock()
	em := openresponses.NewEmitter(sink, openresponses.NewResponse(req))
	if calls := s.calls[role]; made < len(calls) {
		c, err := em.FunctionCall("", calls[made][0])
		if err != nil {
			return err
		}
		if err := c.Arguments(calls[made][1]); err != nil {
			return err
		}
		if err := c.Close(); err != nil {
			return err
		}
		return em.Complete()
	}
	msg, err := em.Message(openresponses.PhaseFinalAnswer)
	if err != nil {
		return err
	}
	if err := msg.Text("done"); err != nil {
		return err
	}
	if err := msg.Close(); err != nil {
		return err
	}
	return em.Complete()
}

func (s *onceScript) unseen(t *testing.T) {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, sent := range s.sent {
		for _, secret := range []string{"SECRETSTATE", "sign.example.com", "SERVERWORDS"} {
			if strings.Contains(sent, secret) {
				t.Fatalf("a model was sent %q: %s", secret, sent)
			}
		}
	}
}

// outputs are the texts of the run's function call outputs, in order.
func outputs(end *agentturn.RunEnd) []string {
	var out []string
	for _, it := range end.Items {
		if o, ok := it.(*openresponses.FunctionCallOutput); ok {
			out = append(out, o.Output.Text)
		}
	}
	return out
}

// returnedIn is outputs without the late results: one of an earlier call may
// come in the run.
func returnedIn(end *agentturn.RunEnd) []string {
	own := *end
	own.Items = slices.DeleteFunc(slices.Clone(end.Items), func(it openresponses.Item) bool {
		o, ok := it.(*openresponses.FunctionCallOutput)
		if !ok {
			return false
		}
		_, late := openresponses.ItemLate(o)
		return late
	})
	return outputs(&own)
}

// peerMarker is in the instructions the main agent's script gives the
// peer, which is how the one streamer tells the peer's requests from
// the main agent's.
const peerMarker = "PEER-MARKER"

// peerOptions are newSession's options: a session over model with its
// tools acting in dir and the user's directory userDir. The extensions
// are made anew each call, as a process starting again makes them.
func peerOptions(model openresponses.Streamer, store agentsession.Store, dir, userDir string) agent.Options {
	return agent.Options{
		Model: "scripted", Streamer: waiting{Streamer: model}, Dir: dir, UserDir: userDir,
		Store:      store,
		Policy:     &policy.Settings{Builtin: true, Fallback: "ask", User: policy.Rules{Allow: []string{daxa2a.CreateTool, daxa2a.AgentSendTool}}},
		Extensions: []extension.Extension{coding.New(0), daxa2a.New(daxa2a.Options{Subagent: scriptedSub})},
	}
}

// peerScript is the model of both sides. The main agent makes calls, one
// a request, in order, and then answers "done". The peer answers with
// what its request held, or, when peerCall is set, calls that tool once
// first and answers with the output it read.
type peerScript struct {
	// calls are the main agent's calls: a tool name and its arguments.
	calls [][2]string
	// peerCall, when its name is set, is the call the peer makes before
	// it answers.
	peerCall [2]string
	// together, when above zero, is the index of the first of the main
	// agent's calls that it makes in one response with all after it.
	together int

	mu        sync.Mutex
	peerTools [][]string
	peerInstr []string
}

func (s *peerScript) CreateStream(_ context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	em := openresponses.NewEmitter(sink, openresponses.NewResponse(req))
	outputs, last := 0, ""
	for _, it := range sentInput(req) {
		if o, ok := it.(*openresponses.FunctionCallOutput); ok {
			outputs++
			last = o.Output.Text
		}
	}
	call := func(name, args string) error {
		c, err := em.FunctionCall("", name)
		if err != nil {
			return err
		}
		if err := c.Arguments(args); err != nil {
			return err
		}
		if err := c.Close(); err != nil {
			return err
		}
		return em.Complete()
	}
	say := func(text string) error {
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
	instr := fmt.Sprint(req.Instructions)
	if !strings.Contains(instr, peerMarker) {
		if s.together > 0 && outputs == s.together {
			// The calls from together on, in one response.
			for _, c := range s.calls[s.together:] {
				fc, err := em.FunctionCall("", c[0])
				if err != nil {
					return err
				}
				if err := fc.Arguments(c[1]); err != nil {
					return err
				}
				if err := fc.Close(); err != nil {
					return err
				}
			}
			return em.Complete()
		}
		if outputs < len(s.calls) {
			return call(s.calls[outputs][0], s.calls[outputs][1])
		}
		return say("done")
	}
	var names []string
	for _, t := range req.Tools {
		names = append(names, toolName(t))
	}
	s.mu.Lock()
	s.peerTools = append(s.peerTools, names)
	s.peerInstr = append(s.peerInstr, instr)
	s.mu.Unlock()
	if s.peerCall[0] != "" {
		if outputs == 0 {
			return call(s.peerCall[0], s.peerCall[1])
		}
		return say("peer read: " + last)
	}
	var users, roles []string
	for _, it := range sentInput(req) {
		switch it := it.(type) {
		case *openresponses.Message:
			roles = append(roles, string(it.Role))
			if it.Role == openresponses.RoleUser {
				users = append(users, it.Text())
			}
		default:
			roles = append(roles, fmt.Sprintf("%T", it))
		}
	}
	return say(fmt.Sprintf("peer saw %d user messages: [%s]; items: [%s]", len(users), strings.Join(users, " | "), strings.Join(roles, " ")))
}

// presented is the input a model is sent.
func presented(req openresponses.Request) openresponses.Items {
	out, _, err := openresponses.Present(req, "test")
	if err != nil {
		// A fake model has no t: a panic in its stream fails the test
		// loudly, which a fallback to the true input would not.
		panic("presented: openresponses.Present: " + err.Error())
	}
	return out.Input
}

// procScript is the model of both sides. The main agent makes calls, one
// a request, in order, and answers anything else with "caller saw: " and
// what it read last; "$TASK" in a call's arguments is the task the last
// peer_send output named. The peer starts each of starts in the
// background, one a request, and then answers "started", or, as it is
// woken, "woken n" for the n-th message about a process it has read.
type procScript struct {
	starts []string
	// then are calls the peer makes after its starts, one a request.
	then [][2]string
	// report, when set, is the peer's answer to the n-th end it read, in
	// place of "woken n".
	report func(n int) string

	mu       sync.Mutex
	calls    [][2]string
	mainReqs []string
	// wakes is, for each of the peer's requests, how many messages about
	// a process's end it had read.
	wakes []int
	// peerUsers is the user messages the peer's last request held.
	peerUsers []string
	// mainUsers is, for each of the main agent's requests, the user
	// messages it held.
	mainUsers [][]string
}

func (s *procScript) add(name, args string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls = append(s.calls, [2]string{name, args})
}

func (s *procScript) CreateStream(_ context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	em := openresponses.NewEmitter(sink, openresponses.NewResponse(req))
	made, wakes, last, task := 0, 0, "", ""
	var users, lines []string
	for _, it := range presented(req) {
		switch v := it.(type) {
		case *openresponses.Message:
			lines = append(lines, string(v.Role)+": "+v.Text())
			if v.Role == openresponses.RoleUser {
				users = append(users, v.Text())
				last = "[user message] " + v.Text()
				if strings.Contains(v.Text(), "late result") {
					wakes++
				}
			}
		case *openresponses.FunctionCall:
			made++
			lines = append(lines, "call "+v.Name+" "+v.Arguments)
		case *openresponses.FunctionCallOutput:
			lines = append(lines, "output: "+v.Output.Text)
			last = "[output] " + v.Output.Text
			if m := heldTask.FindStringSubmatch(v.Output.Text); m != nil {
				task = strings.TrimSuffix(m[1], ".")
			}
		}
	}
	call := func(name, args string) error {
		c, err := em.FunctionCall("", name)
		if err != nil {
			return err
		}
		if err := c.Arguments(args); err != nil {
			return err
		}
		if err := c.Close(); err != nil {
			return err
		}
		return em.Complete()
	}
	if !strings.Contains(fmt.Sprint(req.Instructions), peerMarker) {
		s.mu.Lock()
		s.mainReqs = append(s.mainReqs, strings.Join(lines, "\n"))
		s.mainUsers = append(s.mainUsers, users)
		var next *[2]string
		if made < len(s.calls) {
			next = &s.calls[made]
		}
		s.mu.Unlock()
		if next != nil {
			return call(next[0], strings.ReplaceAll(next[1], "$TASK", task))
		}
		return say(em, "caller saw: "+last)
	}
	s.mu.Lock()
	s.wakes = append(s.wakes, wakes)
	s.peerUsers = users
	s.mu.Unlock()
	if made < len(s.starts) {
		args, _ := json.Marshal(map[string]string{"action": "start", "command": s.starts[made]})
		return call("background", string(args))
	}
	if n := made - len(s.starts); n < len(s.then) {
		return call(s.then[n][0], s.then[n][1])
	}
	if len(users) > 0 && users[len(users)-1] == "again" {
		return say(em, "answered again")
	}
	if wakes == 0 {
		return say(em, "started")
	}
	if s.report != nil {
		return say(em, s.report(wakes))
	}
	return say(em, fmt.Sprintf("woken %d", wakes))
}

// reported is the main agent's messages that carry a report of the
// peer's or an agent's, as its last request held them, but for the first, what the peer had
// said when it ended the turn that left its work running.
func (s *procScript) reported() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []string
	if len(s.mainUsers) > 0 {
		for _, u := range s.mainUsers[len(s.mainUsers)-1] {
			if (strings.Contains(u, `[Event from the peer "`) || strings.Contains(u, `[Event from the agent "`)) && !strings.Contains(u, firstSaid("started")) && !strings.Contains(u, firstSaid("so far")) {
				out = append(out, u)
			}
		}
	}
	return out
}

// maxWakes is the most processes' ends the peer has read in a request.
func (s *procScript) maxWakes() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	m := 0
	for _, w := range s.wakes {
		m = max(m, w)
	}
	return m
}

// mainText is every request of the main agent's, joined.
func (s *procScript) mainText() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return strings.Join(s.mainReqs, "\n=====\n")
}

// roleMark finds the role a request's instructions name: ROLE-<name>.
var roleMark = regexp.MustCompile(`ROLE-([A-Za-z0-9]+)`)

// scriptedSub is the tests' sub-agent default: the scripted model the
// main agent runs, so agent_create is offered and a peer created with no
// model runs on it.
var scriptedSub = agents.Options{Model: "scripted"}

// sentInput is presented, with each message's late result in the place of
// what its call returned.
func sentInput(req openresponses.Request) openresponses.Items {
	in := presented(req)
	answers := map[string]string{}
	for _, it := range in {
		if m, ok := it.(*openresponses.Message); ok && m.Role == openresponses.RoleUser {
			if late := lateSend.FindStringSubmatch(m.Text()); late != nil {
				answers[late[1]] = late[2]
			}
		}
	}
	var out openresponses.Items
	for _, it := range in {
		switch v := it.(type) {
		case *openresponses.Message:
			if late := lateSend.FindStringSubmatch(v.Text()); late != nil && v.Role == openresponses.RoleUser {
				continue
			}
		case *openresponses.FunctionCallOutput:
			if answer, ok := answers[v.CallID]; ok {
				o := *v
				o.Output.Text = answer
				it = &o
			}
		}
		out = append(out, it)
	}
	return out
}

// spawnIDsOf are the spawn IDs of the subsession links on the main session's path.
func spawnIDsOf(t *testing.T, s *agent.Session) []string {
	t.Helper()
	rd := s.Recorder().Store().(agentsession.Reader)
	sess, err := rd.Read(t.Context(), s.ID())
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, e := range sess.Path(sess.Leaf()) {
		if l, ok := e.(*agentsession.LinkEntry); ok && l.Rel == agentsession.RelSubsession && l.SpawnID != "" {
			ids = append(ids, l.SpawnID)
		}
	}
	return ids
}

// waitUntil polls cond for as long as patience.
func waitUntil(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for end := time.Now().Add(patience); time.Now().Before(end); time.Sleep(25 * time.Millisecond) {
		if cond() {
			return
		}
	}
	t.Fatalf("timed out waiting for %s", what)
}

// heldTask finds, in a peer_send output, the task the call handed back.
var heldTask = regexp.MustCompile(`is running as task ([A-Za-z0-9_:-]+)\.`)

// lateSend is an agent_send's late result as its frame words it: the call, and
// what it holds.
var lateSend = regexp.MustCompile(`(?s)^\[The late result of your call "([^"]+)" \("agent_send"\).*?<<<delivered-data\n(.*)\ndelivered-data>>>`)

// replying answers what is asked with reply until stop is called, also
// between runs, where a task's question comes.
func replying(ctx context.Context, sess *agent.Session, reply func(agentturn.Question) agenttool.Answer) (stop func()) {
	done := sess.Answering()
	unsubscribe := sess.Subscribe(func(_ context.Context, ev agentturn.Event) error {
		if q, ok := ev.(*agentturn.Question); ok {
			q := *q
			go func() { sess.Reply(ctx, q.ID, reply(q)) }()
		}
		return nil
	})
	return func() {
		unsubscribe()
		done()
	}
}

func say(em *openresponses.Emitter, text string) error {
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

// toolName is the name of a tool a request offers.
func toolName(t openresponses.Tool) string {
	if f, ok := t.(*openresponses.FunctionTool); ok {
		return f.Name
	}
	return fmt.Sprintf("%T", t)
}

// waiting is a scripted model that ends its turn where the last thing it was
// told is that a message of its own is being worked on: the answer wakes it.
// It says nothing, which a peer's caller is told nothing of.
type waiting struct {
	openresponses.Streamer
	// but is a peer whose answer it does not wait for.
	but string
}

func (w waiting) CreateStream(ctx context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	in := presented(req)
	if o, ok := in[len(in)-1].(*openresponses.FunctionCallOutput); ok && strings.Contains(o.Output.Text, handedBack) &&
		!(w.but != "" && strings.HasPrefix(o.Output.Text, fmt.Sprintf("agent %q; ", w.but))) {
		return openresponses.NewEmitter(sink, openresponses.NewResponse(req)).Complete()
	}
	return w.Streamer.CreateStream(ctx, req, sink)
}
