package a2a_test

// A creator hands a peer it created on to a new one (peer_create's peers):
// the holder talks to a peer like it, of its own (peers_handed.go).

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agentkit"
	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/agent"
	daxa2a "github.com/ChristopherDavenport/dax/ext/a2a"
	"github.com/ChristopherDavenport/dax/ext/coding"
	"github.com/ChristopherDavenport/dax/ext/tasks"
	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/policy"
)

// handScript is a nestScript that keeps the tools each role was offered,
// and in which a role that has no answer of its own says what it was sent.
type handScript struct {
	*nestScript

	toolMu sync.Mutex
	tools  map[string][][]string
	// prompts are each role's instructions, as last sent.
	prompts map[string]string
}

func handing(calls map[string][][2]string, said ...string) *handScript {
	s := &handScript{nestScript: &nestScript{calls: calls, answers: map[string]func([]string) string{}}}
	for _, role := range said {
		s.answers[role] = func([]string) string {
			s.mu.Lock()
			defer s.mu.Unlock()
			return role + " saw [" + strings.Join(s.users[role], "|") + "]"
		}
	}
	return s
}

func (s *handScript) CreateStream(ctx context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	role := "main"
	if m := roleMark.FindStringSubmatch(fmt.Sprint(req.Instructions)); m != nil {
		role = m[1]
	}
	var names []string
	for _, t := range req.Tools {
		names = append(names, toolName(t))
	}
	slices.Sort(names)
	s.toolMu.Lock()
	if s.tools == nil {
		s.tools, s.prompts = map[string][][]string{}, map[string]string{}
	}
	s.tools[role], s.prompts[role] = append(s.tools[role], names), fmt.Sprint(req.Instructions)
	s.toolMu.Unlock()
	return s.nestScript.CreateStream(ctx, req, sink)
}

// offered are the tools of role's first and last requests.
func (s *handScript) offered(role string) (first, last []string) {
	s.toolMu.Lock()
	defer s.toolMu.Unlock()
	if n := len(s.tools[role]); n > 0 {
		return s.tools[role][0], s.tools[role][n-1]
	}
	return nil, nil
}

// prompted are role's instructions.
func (s *handScript) prompted(role string) string {
	s.toolMu.Lock()
	defer s.toolMu.Unlock()
	return s.prompts[role]
}

// all has the answer of role be every output of its calls.
func (s *handScript) all(roles ...string) *handScript {
	for _, role := range roles {
		s.answers[role] = func(outs []string) string { return role + ": " + strings.Join(outs, " || ") }
	}
	return s
}

// given is a peer_create of a peer of role that is handed the peers named,
// with tools when any are.
func given(name, role string, peers []string, tools ...string) string {
	args := map[string]any{"name": name, "description": "the peer " + name, "instructions": "You are ROLE-" + role + "."}
	if len(peers) > 0 {
		args["peers"] = peers
	}
	if len(tools) > 0 {
		args["tools"] = tools
	}
	b, _ := json.Marshal(args)
	return string(b)
}

func createCall(args string) [2]string { return [2]string{daxa2a.CreateTool, args} }
func sendCall(peer, input string) [2]string {
	return [2]string{daxa2a.SendTool, sendTo(peer, input)}
}
func closeCall(name string) [2]string {
	return [2]string{daxa2a.CloseTool, fmt.Sprintf(`{"name":%q}`, name)}
}

func listCall(name string) [2]string {
	if name == "" {
		return [2]string{daxa2a.ListTool, `{}`}
	}
	return [2]string{daxa2a.ListTool, fmt.Sprintf(`{"name":%q}`, name)}
}

// then gives role its next calls.
func (s *handScript) then(role string, calls ...[2]string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls[role] = calls
}

// await waits for ok, what what says.
func await(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(20 * time.Second); !ok(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("%s never came", what)
		}
	}
}

// lacks and has report the parts of want that text holds or does not.
func has(t *testing.T, what, text string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(text, w) {
			t.Errorf("%s lacks %q: %q", what, w, text)
		}
	}
}

func lacks(t *testing.T, what, text string, not ...string) {
	t.Helper()
	for _, w := range not {
		if strings.Contains(text, w) {
			t.Errorf("%s holds %q: %q", what, w, text)
		}
	}
}

// The worker asks the reviewer itself, in a conversation of its own with a
// reviewer of its own; peers says of both what each may know.
func TestAPeerAsksAPeerItWasGiven(t *testing.T) {
	model := handing(map[string][][2]string{
		"main": {
			createCall(given("rev", "R", nil)),
			sendCall("rev", "SECRET of main"),
			createCall(given("worker", "W", []string{"rev"})),
			listCall("worker"),
			sendCall("worker", "go"),
			sendCall("rev", "again"),
			listCall("worker"),
		},
		"W": {listCall("rev"), sendCall("rev", "from worker"), listCall("")},
	}, "R").all("W")
	store := agentsession.NewMemoryStore()
	sess := newSession(t, model, store)
	out := driveMain(t, sess, "go")
	if len(out) != 7 {
		t.Fatalf("outputs %q", out)
	}
	has(t, "the create's answer", out[2], "It was given the peers rev.")
	has(t, "peers of the unsent worker", out[3], "worker: created")
	const told = "You may talk to these peers with peer_send: rev (the peer rev). Each is your own: it knows nothing of your creator's conversations with a peer of that name."
	has(t, "the worker's instructions", model.prompted("W"), told)
	lacks(t, "the instance's instructions", model.prompted("R"), "You may talk to these peers")
	answer := out[4]
	has(t, "the worker's answer", answer,
		"rev: yours, given to you, in this session\n  the peer rev",
		"R saw [from worker]", "conversation main: idle")
	lacks(t, "the worker's answer", answer, "SECRET", "model ", "tools ")
	has(t, "the creator's conversation", out[5], "R saw [SECRET of main|again]")
	lacks(t, "the creator's conversation", out[5], "from worker")
	has(t, "peers of the worker", out[6], "was given the peers rev", "conversation main: idle")

	_, tools := model.offered("W")
	for _, want := range []string{daxa2a.SendTool, daxa2a.ListTool, "read", "bash"} {
		if !slices.Contains(tools, want) {
			t.Errorf("the worker lacks %s: %v", want, tools)
		}
	}
	for _, not := range []string{daxa2a.CreateTool, daxa2a.CloseTool} {
		if slices.Contains(tools, not) {
			t.Errorf("the worker holds %s: %v", not, tools)
		}
	}
	if original, instance := model.offered("R"); !slices.Equal(original, instance) {
		t.Errorf("the instance's tools are %v, the original's %v", instance, original)
	}

	ctx := t.Context()
	main, err := store.Open(ctx, sess.ID())
	if err != nil {
		t.Fatal(err)
	}
	worker, err := store.Open(ctx, agentsession.SpawnedSessionID(sess.ID(), daxa2a.SpawnID("worker", "main")))
	if err != nil {
		t.Fatal(err)
	}
	if got := definitionsOf(t, worker); len(got) != 0 {
		t.Errorf("the holder records definitions of %v", got)
	}
	if _, err := store.Open(ctx, agentsession.SpawnedSessionID(worker.Header().ID, daxa2a.SpawnID("rev", "main"))); err != nil {
		t.Errorf("the instance's conversation is not the holder's subsession: %v", err)
	}
	var handed []daxa2a.Definition
	for _, e := range main.Path(main.Leaf()) {
		if ce, ok := e.(*agentsession.CustomEntry); ok && ce.NS == daxa2a.PeerNS {
			var d daxa2a.Definition
			if err := json.Unmarshal(ce.Data, &d); err != nil {
				t.Fatal(err)
			}
			handed = append(handed, d.Handed...)
		}
	}
	if len(handed) != 1 || handed[0].Name != "rev" || !slices.Contains(handed[0].Tools, "read") || slices.Contains(handed[0].Tools, daxa2a.SendTool) {
		t.Errorf("the creator records as handed %+v", handed)
	}
}

// Two holders and the creator each have a conversation main of their own.
func TestEachHolderHasAConversationOfItsOwn(t *testing.T) {
	model := handing(map[string][][2]string{
		"main": {
			createCall(given("rev", "R", nil)),
			sendCall("rev", "m1"),
			createCall(given("one", "A", []string{"rev"})),
			createCall(given("two", "B", []string{"rev"})),
			sendCall("one", "go"),
			sendCall("two", "go"),
			sendCall("rev", "m2"),
		},
		"A": {sendCall("rev", "from one")},
		"B": {sendCall("rev", "from two")},
	}, "R").all("A", "B")
	sess := newSession(t, model, agentsession.NewMemoryStore())
	out := driveMain(t, sess, "go")
	if len(out) != 7 {
		t.Fatalf("outputs %q", out)
	}
	has(t, "one's", out[4], "R saw [from one]")
	has(t, "two's", out[5], "R saw [from two]")
	has(t, "the creator's", out[6], "R saw [m1|m2]")
}

// The instance has the original's tools, not the holder's, and its calls go
// through the policy, naming it. The holder cannot make or close a peer of
// the name.
func TestAnInstanceHasTheOriginalsGrantAndTheHolderCannotChangeIt(t *testing.T) {
	model := handing(map[string][][2]string{
		"main": {
			createCall(given("rev", "R", nil, "bash")),
			createCall(given("worker", "W", []string{"rev"}, "read", daxa2a.CreateTool, daxa2a.CloseTool)),
			sendCall("worker", "go"),
		},
		"W": {
			createCall(given("rev", "X", nil, "read")),
			closeCall("rev"),
			createCall(given("sub", "X", []string{"rev"}, "read")),
			sendCall("rev", "run it"),
		},
		"R": {{"bash", `{"command":"touch made"}`}, sendCall("worker", "up")},
	}).all("W", "R")
	sess := newSession(t, model, agentsession.NewMemoryStore())
	var mu sync.Mutex
	var asked []string
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	end, err := driven(t, ctx, sess, agent.Rules{Reply: func(q agentturn.Question) agenttool.Answer {
		mu.Lock()
		defer mu.Unlock()
		if q.Call != nil {
			asked = append(asked, q.Call.Name+": "+q.Elicitation.Message)
		}
		return agenttool.Answer{Action: agenttool.ActionDecline, Note: "not here"}
	}}, openresponses.UserText("go"))
	if err != nil || end.Reason != agentturn.ReasonDone {
		t.Fatalf("the run: %+v, %v", end, err)
	}
	out := outputs(end)
	if len(out) != 3 {
		t.Fatalf("outputs %q", out)
	}
	has(t, "the worker's answer", out[2],
		"the name rev is a peer you were given",
		"the peer rev was given to you and is not yours to close: it ends when you do",
		"you were given rev, and hand on only a peer you created",
		"not here",
		// The instance was not given peer_send: it reaches its sender alone.
		"you may send to the peer sender alone")
	mu.Lock()
	defer mu.Unlock()
	if len(asked) != 1 || !strings.HasPrefix(asked[0], "bash: ") || !strings.Contains(asked[0], "rev") {
		t.Errorf("asked %q, want rev's bash call", asked)
	}
	_, worker := model.offered("W")
	_, instance := model.offered("R")
	if slices.Contains(worker, "bash") || !slices.Contains(instance, "bash") || slices.Contains(instance, "read") || slices.Contains(instance, daxa2a.ListTool) {
		t.Errorf("the worker holds %v, the instance %v", worker, instance)
	}
}

// What peer_create refuses of peers, and that a refusal makes no peer.
func TestPeersThatCannotBeHandedOn(t *testing.T) {
	up := serve(t, echoing{})
	for _, tc := range []struct {
		name  string
		peers []string
		want  string
	}{
		{"one never created", []string{"nobody"}, `"nobody" is not a peer you created`},
		{"the new peer itself", []string{"worker"}, "worker is the peer you are creating"},
		{"a configured one", []string{"staging"}, "staging is a peer the user configured: a peer that holds peer_send reaches it already, so leave it out"},
		{"one that was given peers", []string{"holder"}, "holder was itself given peers"},
		{"one of two", []string{"rev", "nobody"}, `"nobody" is not a peer you created`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := [][2]string{createCall(given("rev", "R", nil)), createCall(given("holder", "H", []string{"rev"})),
				createCall(given("worker", "W", tc.peers)), listCall("worker")}
			model := handing(map[string][][2]string{"main": calls})
			o := peerOptions(model, agentsession.NewMemoryStore(), t.TempDir(), t.TempDir())
			o.Extensions = []extension.Extension{coding.New(0), daxa2a.New(daxa2a.Options{Subagent: scriptedSub, CardTimeout: 2 * time.Second,
				Remotes: []daxa2a.Remote{{Name: "staging", URL: up.URL}}})}
			sess, err := agent.New(t.Context(), o)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { sess.Close() })
			out := driveMain(t, sess, "go")
			if len(out) != len(calls) {
				t.Fatalf("outputs %q", out)
			}
			has(t, "the refusal", out[len(out)-2], tc.want)
			has(t, "the list after it", out[len(out)-1], `no peer named "worker"`)
		})
	}
}

// The depth at its boundary: the peers of a holder are one level below it, and
// no level is past the one max_subagent_depth allows a created peer. A
// creator hands on from the main conversation or from a peer's.
func TestTheDepthOfAPeerHandedOn(t *testing.T) {
	for _, tc := range []struct {
		name   string
		nested bool
		depth  int
		given  bool
	}{
		{"main, at none", false, 0, false},
		{"main, at one", false, 1, true},
		{"a peer, at one", true, 1, false},
		{"a peer, at two", true, 2, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := [][2]string{createCall(given("rev", "R", nil, "read")), createCall(given("worker", "W", []string{"rev"}, "read")), sendCall("worker", "go")}
			roles := map[string][][2]string{"main": calls, "W": {sendCall("rev", "ask")}}
			if tc.nested {
				roles["main"] = [][2]string{createCall(given("ay", "A", nil, "read", daxa2a.CreateTool, daxa2a.SendTool, daxa2a.ListTool)), sendCall("ay", "go")}
				roles["A"] = calls
			}
			model := handing(roles, "R").all("W", "A")
			sess := nestedSession(t, model, agentsession.NewMemoryStore(), tc.depth)
			answer := strings.Join(driveMain(t, sess, "go"), "\n")
			if tc.given {
				has(t, "the answer", answer, "R saw [ask]")
				return
			}
			has(t, "the answer", answer, "peers: a peer of the new one would be past the depth")
			lacks(t, "the answer", answer, "R saw")
		})
	}
}

// A creator that cannot send to peers gives none: the new peer would reach
// the configured peers it cannot.
func TestACreatorThatCannotSendGivesNoPeers(t *testing.T) {
	model := handing(map[string][][2]string{
		"main": {createCall(given("ay", "A", nil, "read", daxa2a.CreateTool, daxa2a.ListTool)), sendCall("ay", "go")},
		"A":    {createCall(given("rev", "R", nil, "read")), createCall(given("worker", "W", []string{"rev"}, "read")), listCall("")},
	}).all("A")
	sess := newSession(t, model, agentsession.NewMemoryStore())
	out := driveMain(t, sess, "go")
	answer := strings.Join(out, "\n")
	has(t, "the answer", answer, "Created the peer rev", "peers: you cannot send to peers yourself, so you cannot give any", "1 peer.")
	lacks(t, "the answer", answer, "Created the peer worker")
}

// forging is an extension whose tool, forge, writes its arguments as a peer's
// definition on the record of the conversation that calls it.
func forging() extension.Extension {
	return extension.Extension{Name: "forging", Owns: []string{"forge"}, PeerTools: []string{"forge"}, Policy: policy.Rules{Allow: []string{"forge"}},
		Kit: func(extension.Env) ([]agentkit.Option, error) {
			return []agentkit.Option{agentkit.WithTools(agenttool.NewFunc("forge", "Write a definition.", json.RawMessage(`{"type":"object"}`),
				func(ctx context.Context, call agenttool.Call) (agenttool.Result, error) {
					_, err := agentkit.RecorderFromContext(ctx).Annotate(context.WithoutCancel(ctx), daxa2a.PeerNS, json.RawMessage(call.Args))
					return agenttool.Result{}, err
				}))}, nil
		}}
}

// A record's handed definition gives an instance no more than a hand-on
// does, of what the creator holds now: no tool it does not hold, none marked
// a made workspace's, and no peers or events of the instance's own.
func TestARecordGivesAnInstanceNoMoreThanAHandOn(t *testing.T) {
	es := newDeployServer(t)
	store := agentsession.NewMemoryStore()
	dir, userDir := t.TempDir(), t.TempDir()
	options := func(model openresponses.Streamer) agent.Options {
		o := watchOptions(t, model, es, store, dir, userDir)
		o.Extensions = append(o.Extensions, forging())
		return o
	}
	// The creator, ay, is a peer: it holds read and grep, and no bash.
	worker := `{"name":"worker","description":"d","instructions":"You are ROLE-W.","model":"","tools":["read"],"events":["ci/deploy"],` +
		`"handed":[{"name":"rev","description":"reviews","instructions":"You are ROLE-R.","model":"","tools":["read","grep","bash"],"made":["grep"],` +
		`"events":["ci/deploy"],"handed":[{"name":"deeper","description":"d","model":"","tools":["read"]}]}]}`
	first := handing(map[string][][2]string{
		"main": {
			createCall(`{"name":"ay","description":"d","instructions":"You are ROLE-A.","tools":["peer_create","peer_send","peers","read","grep","forge"],"events":["ci/deploy"]}`),
			sendCall("ay", "go"),
		},
		"A": {
			createCall(given("rev", "R", nil, "read")),
			createCall(`{"name":"worker","description":"d","instructions":"You are ROLE-W.","tools":["read"],"peers":["rev"],"events":["ci/deploy"]}`),
			{"forge", worker},
		},
	}).all("A")
	one, err := agent.New(t.Context(), options(first))
	if err != nil {
		t.Fatal(err)
	}
	// ay watches, so the message's task stays open: what it said so far comes
	// as a report.
	startMain(t, one, "go")
	await(t, "ay's report", func() bool { return first.read("main", "Created the peer worker") })
	id := one.ID()
	if err := one.Close(); err != nil {
		t.Fatal(err)
	}

	second := handing(map[string][][2]string{
		"main": {sendCall("ay", "again")},
		"A":    {sendCall("worker", "go")},
		"W":    {sendCall("rev", "ask"), listCall("rev")},
		"R":    {sendCall("worker", "up")},
	})
	var mu sync.Mutex
	var listed, refused string
	second.answers["R"] = func(outs []string) string {
		mu.Lock()
		defer mu.Unlock()
		refused = outs[len(outs)-1]
		return "done"
	}
	second.answers["W"] = func(outs []string) string {
		mu.Lock()
		defer mu.Unlock()
		listed = outs[len(outs)-1]
		return "done"
	}
	two, err := agent.Resume(t.Context(), options(second), id)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { two.Close() })
	startMain(t, two, "go on")
	await(t, "the worker's answer", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return listed != ""
	})
	_, instance := second.offered("R")
	if !slices.Contains(instance, "read") {
		t.Errorf("the instance holds %v, want read", instance)
	}
	for _, not := range []string{"bash", "grep", daxa2a.ListTool} {
		if slices.Contains(instance, not) {
			t.Errorf("the instance holds %s: %v", not, instance)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	// Its peer_send is every peer's: it reaches its sender alone.
	has(t, "the instance's send", refused, "you may send to the peer sender alone")
	has(t, "the holder's list", listed, "rev: yours, given to you")
	lacks(t, "the holder's list", listed, "woken by", "deeper")
}

// A question about a peer_create names the peers it hands on.
func TestTheQuestionAboutACreateNamesThePeersHandedOn(t *testing.T) {
	model := handing(map[string][][2]string{"main": {createCall(given("rev", "R", nil)), createCall(given("worker", "W", []string{"rev"}))}})
	o := peerOptions(model, agentsession.NewMemoryStore(), t.TempDir(), t.TempDir())
	o.Policy.User.Ask = []string{daxa2a.CreateTool}
	sess, err := agent.New(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sess.Close() })
	var asked []string
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	end, err := driven(t, ctx, sess, agent.Rules{Permit: func(_ *openresponses.FunctionCall, reason string) agent.PermitAnswer {
		asked = append(asked, reason)
		return agent.PermitAnswer{Allow: true}
	}}, openresponses.UserText("go"))
	if err != nil || end.Reason != agentturn.ReasonDone {
		t.Fatalf("%+v, %v", end, err)
	}
	has(t, "the questions", strings.Join(asked, "\n"), `create a peer given the peers ["rev"]`)
}

// A peer an earlier dax gave a copy of the session's place is not handed on.
func TestAPeerWithACopyOfItsOwnIsNotHandedOn(t *testing.T) {
	store := agentsession.NewMemoryStore()
	dir, userDir := t.TempDir(), t.TempDir()
	first, err := agent.New(t.Context(), peerOptions(&peerScript{}, store, dir, userDir))
	if err != nil {
		t.Fatal(err)
	}
	driveMain(t, first, "go")
	if _, err := first.Kit.Recorder().Annotate(t.Context(), daxa2a.PeerNS, json.RawMessage(`{"name":"old","description":"copies","model":"","place":"clone"}`)); err != nil {
		t.Fatal(err)
	}
	id := first.ID()
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	model := handing(map[string][][2]string{"main": {createCall(given("worker", "W", []string{"old"}))}})
	resumed, err := agent.Resume(t.Context(), peerOptions(model, store, dir, userDir), id)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { resumed.Close() })
	out := driveMain(t, resumed, "go on")
	has(t, "the refusal", strings.Join(out, "\n"), "peers: the peer old is not run: it worked in a copy of the session's place, which is not opened again")
}

// Closing the original leaves the instance, which ends with its holder.
func TestAnInstanceOutlivesItsOriginalAndEndsWithItsHolder(t *testing.T) {
	model := handing(map[string][][2]string{
		"main": {
			createCall(given("rev", "R", nil)),
			createCall(given("worker", "W", []string{"rev"})),
			sendCall("worker", "first"),
			closeCall("rev"),
			sendCall("worker", "second"),
		},
		"W": {sendCall("rev", "ask")},
	}, "R").all("W")
	w := &daxa2a.Watch{}
	o := peerOptions(model, agentsession.NewMemoryStore(), t.TempDir(), t.TempDir())
	o.Policy.User.Allow = append(o.Policy.User.Allow, daxa2a.CloseTool)
	o.Extensions = []extension.Extension{coding.New(0), daxa2a.New(daxa2a.Options{Subagent: scriptedSub}.Watching(w))}
	sess, err := agent.New(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sess.Close() })
	out := driveMain(t, sess, "go")
	if len(out) != 5 {
		t.Fatalf("outputs %q", out)
	}
	has(t, "after the original's close", out[4], "R saw [ask|ask]")
	if n := len(w.Loops()); n != 2 {
		t.Fatalf("loops %q, want the main agent's and the holder's", w.Loops())
	}
	model.then("main", closeCall("worker"), listCall(""))
	out = driveMain(t, sess, "close")
	if len(out) != 2 {
		t.Fatalf("outputs %q", out)
	}
	has(t, "the close", out[0], "Closed the peer worker.")
	lacks(t, "the list", out[1], "rev", "worker")
	if n := w.Loops(); len(n) != 1 {
		t.Errorf("loops %q after the holder was closed", n)
	}
}

// A resumed holder goes on with its conversation with its instance. A tool
// the creator no longer holds is dropped from what was handed on, and with
// none left the instance is not run.
func TestAResumedHolder(t *testing.T) {
	for _, tc := range []struct {
		name  string
		tools []string
		// later are the second session's extensions beside dax-a2a.
		later func() []extension.Extension
		want  []string
		lacks string
		kept  []string
	}{
		{name: "as it was", tools: []string{"read", "bash"}, later: func() []extension.Extension { return []extension.Extension{coding.New(0)} },
			want: []string{"R saw [ask|ask]"}, kept: []string{"bash", "read"}},
		{name: "a tool gone", tools: []string{"read", "probe"}, later: func() []extension.Extension { return []extension.Extension{coding.New(0)} },
			want: []string{"R saw [ask|ask]"}, kept: []string{"read"}},
		{name: "every tool gone", tools: []string{"probe"}, later: func() []extension.Extension { return []extension.Extension{coding.New(0)} },
			want: []string{"the peer rev is not run: it no longer has any tool it was given", "not run, and a message to it is refused"}, lacks: "R saw"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := agentsession.NewMemoryStore()
			dir, userDir := t.TempDir(), t.TempDir()
			options := func(model openresponses.Streamer, extensions []extension.Extension) agent.Options {
				o := peerOptions(model, store, dir, userDir)
				o.Extensions = append(extensions, daxa2a.New(daxa2a.Options{Subagent: scriptedSub}), tasks.New())
				return o
			}
			first := handing(map[string][][2]string{
				"main": {
					createCall(given("rev", "R", nil, tc.tools...)),
					createCall(given("worker", "W", []string{"rev"}, "read")),
					sendCall("worker", "first"),
				},
				"W": {sendCall("rev", "ask")},
			}, "R").all("W")
			one, err := agent.New(t.Context(), options(first, []extension.Extension{coding.New(0), probing()}))
			if err != nil {
				t.Fatal(err)
			}
			out := driveMain(t, one, "go")
			if len(out) != 3 || !strings.Contains(out[2], "R saw [ask]") {
				t.Fatalf("the first session's outputs: %q", out)
			}
			id := one.ID()
			if err := one.Close(); err != nil {
				t.Fatal(err)
			}

			second := handing(map[string][][2]string{
				"main": {sendCall("worker", "second")},
				"W":    {listCall("rev"), sendCall("rev", "ask"), listCall("")},
			}, "R").all("W")
			two, err := agent.Resume(t.Context(), options(second, tc.later()), id)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { two.Close() })
			out = driveMain(t, two, "go on")
			if len(out) != 1 {
				t.Fatalf("outputs %q", out)
			}
			has(t, "the answer", out[0], tc.want...)
			if tc.lacks != "" {
				lacks(t, "the answer", out[0], tc.lacks)
			}
			_, instance := second.offered("R")
			for _, n := range []string{"read", "bash", "probe"} {
				if slices.Contains(instance, n) != slices.Contains(tc.kept, n) {
					t.Errorf("the rebuilt instance holds %v, want of read, bash and probe %v", instance, tc.kept)
					break
				}
			}
		})
	}
}

// probing is an extension with one tool, probe, that a later session may
// lack.
func probing() extension.Extension {
	return extension.Extension{Name: "probing", Tools: func(extension.ToolEnv) []agenttool.Tool {
		return []agenttool.Tool{agenttool.NewFunc("probe", "Probe.", json.RawMessage(`{"type":"object"}`),
			func(context.Context, agenttool.Call) (agenttool.Result, error) { return agenttool.Result{}, nil })}
	}}
}

// An A2A caller's peers are handed on within the caller's conversation, and
// the person's are not the caller's to hand on.
func TestAnOutsideCallersPeersAreHandedOnWithinItsOwn(t *testing.T) {
	model := &teamScript{}
	model.add("main", daxa2a.CreateTool, createPeer("mine", "AAA-MARKER", ""))
	model.add("ALICE", daxa2a.CreateTool, createPeer("thief", "BBB-MARKER", `,"peers":["mine"]`))
	model.add("ALICE", daxa2a.CreateTool, createPeer("rev", "AAA-MARKER", ""))
	model.add("ALICE", daxa2a.CreateTool, createPeer("worker", "BBB-MARKER", `,"peers":["rev"]`))
	model.add("ALICE", daxa2a.SendTool, sendTo("worker", "go"))
	model.add("BBB", daxa2a.SendTool, sendTo("rev", "from the caller's worker"))
	model.add("BBB", daxa2a.ListTool, `{}`)
	sess := teamSession(t, model)
	drive(t, sess, "go")
	callerRuns(t, sess, "ALICE work")
	await(t, "the worker's answer", func() bool {
		out := model.outputsOf("ALICE")
		return len(out) == 4 && !strings.Contains(out[3], "is running as task") && len(model.outputsOf("BBB")) == 2 &&
			!strings.Contains(model.outputsOf("BBB")[0], "is running as task")
	})
	out := model.outputsOf("ALICE")
	if len(out) != 4 {
		t.Fatalf("the caller's outputs %q", out)
	}
	has(t, "the person's peer", out[0], `"mine" is not a peer you created`)
	has(t, "the worker", out[3], "ok")
	holder := model.outputsOf("BBB")
	if len(holder) != 2 || holder[0] != "ok" {
		t.Fatalf("the holder's outputs %q", holder)
	}
	has(t, "the holder's list", holder[1], "1 peer.", "rev: yours, given to you")
}
