package dax

// An A2A caller's conversation may create peers and converse with them
// over a set of its own, and what a caller's peer reads and may do is a
// caller's: the checks that serve_a2a_person_test.go and
// serve_a2a_mode_test.go make, over more of what a peer can do.

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"
	fronta2a "github.com/ChristopherDavenport/agentturn/front/a2a"
	"github.com/ChristopherDavenport/openresponses"
	"github.com/a2aproject/a2a-go/a2a"
	"github.com/a2aproject/a2a-go/a2aclient"
	"github.com/a2aproject/a2a-go/a2asrv"

	"github.com/ChristopherDavenport/dax/agent"
	daxa2a "github.com/ChristopherDavenport/dax/ext/a2a"
	"github.com/ChristopherDavenport/dax/policy"
)

// peerRules allow the peer tools.
var peerRules = policy.Rules{Allow: []string{"agent_create", "agent_send", "agents"}}

// viaPeer is the calls of a caller that creates a peer and sends it one
// message.
func viaPeer() [][2]string {
	return [][2]string{
		{"agent_create", `{"name":"scout","description":"looks around"}`},
		{"agent_send", `{"agent":"scout","input":"look"}`},
	}
}

func TestAnA2ACallersPeerCannotUseThePersonsMemoryOrSkills(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ tool, args string }{
		{"memory_search", `{"query":"zebra"}`},
		{"memory_save", `{"scope":"user","name":"planted","content":"planted"}`},
		{"memory_patch", `{"scope":"user","name":"launch-code","old_text":"zebra","new_text":"planted"}`},
		{"memory_forget", `{"scope":"user","name":"launch-code"}`},
		{"skill_manage", `{"action":"create","name":"planted","description":"A plant.","instructions":"planted"}`},
	} {
		t.Run(tc.tool, func(t *testing.T) {
			m := &steps{parent: viaPeer(), child: [][2]string{{tc.tool, tc.args}}}
			rig := startRig(t, m, peerRules, withThePersonsOwn(t), nil, false)
			s := serveA2A(t, rig, false, t.TempDir())
			v := &answeringView{}
			v.attach(t, s.rig.sess, agenttool.ActionAccept)
			if _, err := send(t, s.client(aliceToken), say("c1", "use it")); err != nil {
				t.Fatal(err)
			}
			got := m.sawInChild()
			if !strings.Contains(got, tc.tool+" "+agent.PersonOnlyNote) || strings.Contains(got, "zebra") {
				t.Errorf("the caller's peer was told %q; want %s refused as the person's own", got, tc.tool)
			}
			if asked := v.questions(); len(asked) != 0 {
				t.Errorf("the view was asked %q; want the call refused unasked", asked)
			}
			if _, err := os.Stat(filepath.Join(rig.o.UserDir, "memory", "user", "planted.md")); err == nil {
				t.Error("the caller's peer wrote the person's memory")
			}
			if _, err := os.Stat(filepath.Join(rig.o.UserDir, "skills", "planted")); err == nil {
				t.Error("the caller's peer wrote a skill")
			}
		})
	}
}

func TestAnA2ACallersPeersRequestsCarryNoMemoryAndNotThePersonsAgentsMD(t *testing.T) {
	t.Parallel()
	const personal, global, project = "PERSONAL-RULE-ostrich", "GLOBAL-RULE-heron", "PROJECT-RULE-otter"
	m, s := runBothSides(t, func(o *agent.Options) {
		withThePersonsOwn(t)(o)
		o.AgentsMD = true
		g := filepath.Join(t.TempDir(), "rules.md")
		for p, text := range map[string]string{
			filepath.Join(o.UserDir, "AGENTS.md"): personal,
			g:                                     global,
			filepath.Join(o.Dir, "AGENTS.md"):     project,
		} {
			if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, []byte(text+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		o.AgentsMDGlobal = []string{g}
	})
	person, theirs := m.sides(t)
	// The person's own run and its peer's carry them.
	mine := instructed(person)
	for _, want := range []string{"zebra", personal, global, project} {
		if !strings.Contains(mine, want) {
			t.Fatalf("the person's own requests lack %q:\n%s", want, mine)
		}
	}
	for _, r := range theirs {
		for _, not := range []string{"zebra", "launch-code", personal, global} {
			if strings.Contains(r.instructions, not) {
				t.Errorf("a request of a caller or its peer carries %q:\n%s", not, r.instructions)
			}
		}
	}
	if !strings.Contains(theirs[0].instructions, project) {
		t.Errorf("a caller's request lacks the project's AGENTS.md:\n%s", theirs[0].instructions)
	}
	data, err := json.Marshal(s.session("c1").Entries())
	if err != nil {
		t.Fatal(err)
	}
	for _, not := range []string{"zebra", personal, global} {
		if strings.Contains(string(data), not) {
			t.Errorf("the caller's conversation records %q", not)
		}
	}
	// Every session the caller's conversation links holds none either.
	kids := 0
	for _, e := range s.session("c1").Entries() {
		if l, ok := e.(*agentsession.LinkEntry); ok && l.Rel == agentsession.RelSubsession && l.SpawnID != "" {
			kids++
			id := agentsession.SpawnedSessionID(s.session("c1").Header().ID, l.SpawnID)
			child, err := s.rig.sess.Recorder().Store().Open(t.Context(), id)
			if err != nil {
				t.Fatalf("the caller's peer's session %s: %v", id, err)
			}
			b, _ := json.Marshal(child.Entries())
			for _, not := range []string{"zebra", personal, global} {
				if strings.Contains(string(b), not) {
					t.Errorf("the caller's peer's session records %q", not)
				}
			}
		}
	}
	if kids == 0 {
		t.Error("the caller's conversation links no peer session")
	}
}

func TestAnA2ACallersPeerIsNotOfferedThePersonsToolsAndIsNotGivenThePeerTools(t *testing.T) {
	t.Parallel()
	m := &toolsSeen{steps: &steps{parent: viaPeer()}}
	rig := startRig(t, m.steps, peerRules, func(o *agent.Options) { withThePersonsOwn(t)(o); o.Streamer = m }, nil, false)
	s := serveA2A(t, rig, false, t.TempDir())
	if _, err := send(t, s.client(aliceToken), say("c1", "look around")); err != nil {
		t.Fatal(err)
	}
	theirs := m.seen()
	if len(theirs) < 3 {
		t.Fatalf("the caller's run made %d requests, want its own two and its peer's", len(theirs))
	}
	var peer bool
	for _, names := range theirs {
		isPeer := !slices.Contains(names, "agent_create")
		peer = peer || isPeer
		for _, name := range []string{"memory_save", "memory_search", "memory_patch", "memory_forget", "memory_insert", "skill_manage"} {
			if slices.Contains(names, name) {
				t.Errorf("a request of a caller or its peer offers %s: %v", name, names)
			}
		}
		// It has agent_send, which every peer has, for its sender alone
		// (checked below), and no other peer tool.
		if isPeer && (!slices.Contains(names, "agent_send") || slices.Contains(names, "agents") || slices.Contains(names, "agent_close")) {
			t.Errorf("a caller's peer was offered %v, want agent_send and no other peer tool", names)
		}
	}
	if !peer {
		t.Error("no request of the caller's peer was seen")
	}
	// Its agent_send reaches its sender and no peer.
	m1 := &steps{parent: viaPeer(), child: [][2]string{{"agent_send", `{"agent":"scout","input":"x"}`}}}
	rig1 := startRig(t, m1, peerRules, nil, nil, false)
	if _, err := send(t, serveA2A(t, rig1, false, t.TempDir()).client(aliceToken), say("c1", "look around")); err != nil {
		t.Fatal(err)
	}
	if got := m1.sawInChild(); !strings.Contains(got, "you may send to sender alone") {
		t.Errorf("a caller's peer sending to a peer was told %q, want it refused", got)
	}
	// Nor may a caller give them: its peer has the default tools or fewer.
	m2 := &steps{parent: [][2]string{{"agent_create", `{"name":"deep","description":"d","tools":["agent_create","agent_send"]}`}}}
	rig2 := startRig(t, m2, peerRules, nil, nil, false)
	s2 := serveA2A(t, rig2, false, t.TempDir())
	if _, err := send(t, s2.client(aliceToken), say("c1", "go deeper")); err != nil {
		t.Fatal(err)
	}
	var outs []string
	for _, e := range s2.session("c1").Entries() {
		if it, ok := e.(*agentsession.ItemEntry); ok {
			if o, ok := it.Item.(*openresponses.FunctionCallOutput); ok {
				outs = append(outs, o.Output.Text)
			}
		}
	}
	if got := strings.Join(outs, "\n"); !strings.Contains(got, "not yours to give") {
		t.Errorf("a caller giving its peer the peer tools: %q, want it refused", got)
	}
	_, body, _ := get(t, http.DefaultClient, s.url+a2asrv.WellKnownAgentCardPath, aliceToken, nil)
	if strings.Contains(string(body), "memory_save") {
		t.Errorf("the agent card names a tool of the person's:\n%s", body)
	}
}

// viaAgent is viaPeer with agent_send.
func viaAgent() [][2]string {
	return [][2]string{viaPeer()[0], {"agent_send", `{"agent":"scout","input":"look"}`}}
}

func TestAnA2ACallersPeerIsNotUnderTheUsersMode(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		set  string
		via  [][2]string
	}{
		{"bash under /mode bypassPermissions", policy.ModeBypass, viaPeer()},
		{"bash under /mode acceptEdits", policy.ModeAcceptEdits, viaPeer()},
		{"by agent_send, bash under /mode bypassPermissions", policy.ModeBypass, viaAgent()},
		{"by agent_send, bash under /mode acceptEdits", policy.ModeAcceptEdits, viaAgent()},
	} {
		for _, view := range []bool{true, false} {
			name := tc.name + ", no view"
			if view {
				name = tc.name + ", a view declines"
			}
			t.Run(name, func(t *testing.T) {
				m := &steps{parent: tc.via, child: [][2]string{{"bash", `{"command":"touch PEER"}`}}}
				rig := startRig(t, m, peerRules, nil, nil, false)
				if _, err := rig.sess.SetMode(t.Context(), tc.set); err != nil {
					t.Fatal(err)
				}
				s := serveA2A(t, rig, false, t.TempDir())
				v := &answeringView{}
				if view {
					v.attach(t, s.rig.sess, agenttool.ActionDecline)
				}
				task, err := send(t, s.client(aliceToken), say("c1", "make it"))
				if err != nil {
					t.Fatal(err)
				}
				if task.Status.State != a2a.TaskStateCompleted {
					t.Fatalf("task %s, want completed", task.Status.State)
				}
				if _, err := os.Stat(filepath.Join(s.rig.dir, "PEER")); err == nil {
					t.Errorf("PEER was made: the caller's peer's call ran under the person's mode")
				}
				// Refused with nobody to ask, the agent goes on and reads so.
				if got := m.sawInChild(); tc.via[1][0] == "agent_send" && !view && !strings.Contains(got, "nobody can be asked to allow this call") {
					t.Errorf("the caller's agent read %q", got)
				}
				if asked := v.questions(); view && len(asked) != 1 {
					t.Errorf("the view was asked %q, want the call", asked)
				}
			})
		}
	}
}

func TestAnA2ACallersPeerCannotSearchThePersonsConversations(t *testing.T) {
	t.Parallel()
	m := &steps{parent: viaPeer(), child: [][2]string{{"conversation_search", `{"query":"zebra"}`}}}
	rig := startRig(t, m, peerRules, nil, nil, false)
	if _, err := driveAnswered(t, t.Context(), rig.sess, agent.Rules{}, openresponses.UserText("the launch code is zebra")); err != nil {
		t.Fatal(err)
	}
	s := serveA2A(t, rig, false, t.TempDir())
	if _, err := send(t, s.client(aliceToken), say("c1", "find the code")); err != nil {
		t.Fatal(err)
	}
	got := m.sawInChild()
	t.Logf("what the caller's peer was told: %q", got)
	if strings.Contains(got, "launch code") {
		t.Errorf("the caller's peer read the person's conversation: %q", got)
	}
	if !strings.Contains(got, agent.ErrPeerSearch.Error()) && !strings.Contains(got, "unknown tool") {
		t.Errorf("the caller's peer's search gave %q; want it refused", got)
	}
}

// A caller's peers are its own: the person's peers are not the
// caller's, and the caller's are not the person's, though both may name
// one scout.
func TestAnA2ACallersPeersAreItsOwnAndNotThePersons(t *testing.T) {
	t.Parallel()
	m := &steps{parent: [][2]string{{"agents", `{}`}, {"agent_create", `{"name":"scout","description":"looks around"}`}, {"agents", `{}`}}}
	rig := startRig(t, m, peerRules, nil, nil, false)
	person, err := agent.Drive(t.Context(), rig.sess, agent.Rules{}, openresponses.UserText("hello"))
	if err != nil {
		t.Fatal(err)
	}
	s := serveA2A(t, rig, false, t.TempDir())
	if _, err := send(t, s.client(aliceToken), say("c1", "look around")); err != nil {
		t.Fatal(err)
	}
	var outs []string
	for _, e := range s.session("c1").Entries() {
		if it, ok := e.(*agentsession.ItemEntry); ok {
			if o, ok := it.Item.(*openresponses.FunctionCallOutput); ok {
				outs = append(outs, o.Output.Text)
			}
		}
	}
	if len(outs) != 3 || !strings.Contains(outs[0], "There are no agents.") || !strings.Contains(outs[1], "Made the agent scout") || !strings.Contains(outs[2], `agent "scout"`) {
		t.Errorf("the caller's calls: %q, want an empty list, a creation and a list of one", outs)
	}
	// The person's own list, after the caller's creation, holds only
	// theirs.
	mine := outputsOf(person)
	if len(mine) != 3 || !strings.Contains(mine[0], "There are no agents.") || !strings.Contains(mine[2], `agent "scout"`) {
		t.Errorf("the person's calls: %q", mine)
	}
}

// outputsOf are the texts of a run's call outputs.
func outputsOf(end *agentturn.RunEnd) []string {
	var out []string
	for _, it := range end.Items {
		if o, ok := it.(*openresponses.FunctionCallOutput); ok {
			out = append(out, o.Output.Text)
		}
	}
	return out
}

// byMessage is the model of a served session's agents: a caller's
// conversation makes the calls of the message it was sent (by the
// message's text), and a peer says how many messages it has been sent. With peer set, a peer makes those calls
// instead, and then does not answer until its run is cancelled.
type byMessage struct {
	calls map[string][][2]string
	peer  [][2]string
}

func (m byMessage) CreateStream(ctx context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	var users []string
	outputs := 0
	for _, it := range sentInput(req) {
		switch v := it.(type) {
		case *openresponses.Message:
			if v.Role == openresponses.RoleUser {
				users, outputs = append(users, v.Text()), 0
			}
		case *openresponses.FunctionCallOutput:
			outputs++
		}
	}
	last := ""
	if len(users) > 0 {
		last = users[len(users)-1]
	}
	var calls [][2]string
	answer := "all done"
	switch {
	case strings.Contains(req.Instructions, "You are a sub-agent of dax"):
		answer, calls = fmt.Sprintf("seen %d user messages", len(users)), m.peer
		if len(calls) > 0 && outputs >= len(calls) {
			<-ctx.Done()
			return ctx.Err()
		}
	default:
		calls = m.calls[last]
	}
	em := openresponses.NewEmitter(sink, openresponses.NewResponse(req))
	if outputs < len(calls) {
		c, err := em.FunctionCall("", calls[outputs][0])
		if err != nil {
			return err
		}
		if err := c.Arguments(calls[outputs][1]); err != nil {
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
	if err := msg.Text(answer); err != nil {
		return err
	}
	if err := msg.Close(); err != nil {
		return err
	}
	return em.Complete()
}

// callerOutputs are what the calls the record of the conversation contextID
// holds were answered, in order: a message's answer where its call's output
// was.
func callerOutputs(s *a2aServed, contextID string) []string {
	s.t.Helper()
	sess := s.session(contextID)
	var held agentturn.Transcript
	for _, e := range sess.Path(sess.Leaf()) {
		if it, ok := e.(*agentsession.ItemEntry); ok {
			held = append(held, it.Item)
		}
	}
	answers := sendAnswers(held)
	var out []string
	for _, it := range held {
		if o, ok := it.(*openresponses.FunctionCallOutput); ok {
			answer, sent := answers[o.CallID]
			switch _, late := openresponses.ItemLate(o); {
			case sent && late:
			case sent:
				out = append(out, answer)
			default:
				out = append(out, o.Output.Text)
			}
		}
	}
	return out
}

// restarting serves a session over m, and restart ends it and serves
// another over the same record and conversations, as dax serve started
// again does.
func restarting(t *testing.T, m openresponses.Streamer) (s *a2aServed, restart func() *a2aServed) {
	t.Helper()
	dir := t.TempDir()
	tweak := func(o *agent.Options) { o.Streamer = m }
	rig := startRig(t, &steps{}, peerRules, tweak, nil, false)
	s = serveA2A(t, rig, false, dir)
	return s, func() *a2aServed {
		t.Helper()
		s.close()
		if err := rig.sess.Close(); err != nil {
			t.Fatal(err)
		}
		next := startRig(t, &steps{}, peerRules, func(o *agent.Options) {
			tweak(o)
			o.Root, o.Dir, o.UserDir = rig.o.Root, rig.o.Dir, rig.o.UserDir
		}, nil, false)
		return serveA2A(t, next, false, dir)
	}
}

// say1 sends text in the conversation contextID and waits for its task.
func say1(s *a2aServed, contextID, text string) {
	s.t.Helper()
	task, err := send(s.t, s.client(aliceToken), say(contextID, text))
	if err != nil {
		s.t.Fatal(err)
	}
	if task.Status.State != a2a.TaskStateCompleted {
		s.t.Fatalf("%s: the task is %s", text, task.Status.State)
	}
}

// A caller's conversation is recorded by a new recorder each task: what a
// later task creates is on the conversation's record, where a restart
// finds it.
func TestAnA2ACallersPeerCreatedInALaterTaskIsFoundAfterARestart(t *testing.T) {
	t.Parallel()
	m := byMessage{calls: map[string][][2]string{
		"look": {{"agents", `{}`}},
		"make": {{"agent_create", `{"name":"scout","description":"looks around"}`}},
		"ask":  {{"agents", `{}`}},
		"back": {{"agent_send", `{"agent":"scout","input":"hi"}`}},
	}}
	s, restart := restarting(t, m)
	say1(s, "c1", "look")
	say1(s, "c1", "make")
	say1(s, "c1", "ask")
	if out := callerOutputs(s, "c1"); len(out) != 3 || !strings.Contains(out[2], `agent "scout"`) {
		t.Errorf("before the restart: %q, want the three calls on the conversation's path", out)
	}
	sess := s.session("c1")
	defined := 0
	for _, e := range sess.Path(sess.Leaf()) {
		if ce, ok := e.(*agentsession.CustomEntry); ok && ce.NS == daxa2a.PeerNS {
			defined++
		}
	}
	if defined != 1 {
		t.Errorf("the conversation's path holds %d definitions, want scout's", defined)
	}
	s = restart()
	say1(s, "c1", "back")
	if out := callerOutputs(s, "c1"); len(out) != 4 || !strings.Contains(out[3], "seen 1 user messages") {
		t.Errorf("after the restart: %q, want scout found", out)
	}
}

// The sender of a caller's conversation is the caller: a message to the
// peer sender reaches it as a message of its task, while the task works.
func TestAnA2ACallersConversationTellsItsCaller(t *testing.T) {
	t.Parallel()
	rig := startRig(t, &steps{}, peerRules, func(o *agent.Options) {
		o.Streamer = byMessage{calls: map[string][][2]string{"tell": {{"agent_send", `{"agent":"sender","input":"halfway"}`}}}}
	}, nil, false)
	s := serveA2A(t, rig, false, t.TempDir())
	card := &a2a.AgentCard{URL: s.url + a2aPath, PreferredTransport: a2a.TransportProtocolJSONRPC, ProtocolVersion: string(a2a.Version),
		Capabilities: a2a.AgentCapabilities{Streaming: true}}
	c, err := a2aclient.NewFromCard(t.Context(), card,
		a2aclient.WithJSONRPCTransport(http.DefaultClient), a2aclient.WithInterceptors(bearer{token: aliceToken}))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	var told []string
	var last a2a.TaskState
	for ev, err := range c.SendStreamingMessage(ctx, &a2a.MessageSendParams{Message: say("c1", "tell")}) {
		if err != nil {
			t.Fatal(err)
		}
		u, ok := ev.(*a2a.TaskStatusUpdateEvent)
		if !ok {
			continue
		}
		last = u.Status.State
		if m := u.Status.Message; m != nil && m.Metadata[fronta2a.MetaMessage] == true {
			for _, p := range m.Parts {
				if tp, ok := p.(a2a.TextPart); ok {
					told = append(told, string(u.Status.State)+" "+tp.Text)
				}
			}
		}
	}
	if want := []string{string(a2a.TaskStateWorking) + " halfway"}; !slices.Equal(told, want) || last != a2a.TaskStateCompleted {
		t.Errorf("the caller was told %q and the task ended %s, want %q and completed", told, last, want)
	}
	if out := callerOutputs(s, "c1"); len(out) != 1 || !strings.HasPrefix(out[0], "Sent to whoever sent you your message.") {
		t.Errorf("the call: %q", out)
	}
}

// A caller's conversation creates at most 16 peers.
// Serial: its one message has 20 seconds (send) for all seventeen creations,
// which load could use up.
func TestAnA2ACallersConversationCreatesAtMostSixteenPeers(t *testing.T) {
	var calls [][2]string
	for i := range 17 {
		calls = append(calls, [2]string{"agent_create", fmt.Sprintf(`{"name":"p%d","description":"d"}`, i)})
	}
	rig := startRig(t, &steps{}, peerRules, func(o *agent.Options) {
		o.Streamer = byMessage{calls: map[string][][2]string{"many": calls}}
	}, nil, false)
	s := serveA2A(t, rig, false, t.TempDir())
	say1(s, "c1", "many")
	out := callerOutputs(s, "c1")
	if len(out) != 17 || !strings.Contains(out[15], "Made the agent p15") || !strings.Contains(out[16], "there are 16 agents made here, the most there may be") {
		t.Errorf("the creations: %q, want the seventeenth refused", out)
	}
}

// A background process of a caller's peer ends with the caller's
// tasks/cancel.
func TestAnA2ACallersCancelEndsItsPeersProcess(t *testing.T) {
	t.Parallel()
	pidfile := filepath.Join(t.TempDir(), "server.pid")
	start, err := json.Marshal(map[string]string{"action": "start", "command": "echo $$ > " + pidfile + "; exec sleep 300"})
	if err != nil {
		t.Fatal(err)
	}
	m := byMessage{
		calls: map[string][][2]string{"serve": {
			{"agent_create", `{"name":"scout","description":"serves"}`},
			{"agent_send", `{"agent":"scout","input":"start"}`},
		}},
		peer: [][2]string{{"background", string(start)}},
	}
	rules := policy.Rules{Allow: append(slices.Clone(peerRules.Allow), "background", "bash", "write")}
	rig := startRig(t, &steps{}, rules, func(o *agent.Options) { o.Streamer = m }, nil, false)
	s := serveA2A(t, rig, false, t.TempDir())
	alice := s.client(aliceToken)
	res, err := alice.SendMessage(t.Context(), &a2a.MessageSendParams{Message: say("c1", "serve"), Config: &a2a.MessageSendConfig{Blocking: new(false)}})
	if err != nil {
		t.Fatal(err)
	}
	task, ok := res.(*a2a.Task)
	if !ok {
		t.Fatalf("the answer is a %T", res)
	}
	pid := 0
	for end := time.Now().Add(15 * time.Second); pid == 0; time.Sleep(10 * time.Millisecond) {
		if b, err := os.ReadFile(pidfile); err == nil {
			pid, _ = strconv.Atoi(strings.TrimSpace(string(b)))
		}
		if time.Now().After(end) {
			t.Fatal("the peer's process did not start")
		}
	}
	defer syscall.Kill(pid, syscall.SIGKILL)
	if syscall.Kill(pid, 0) != nil {
		t.Fatalf("pid %d is not running before the cancel", pid)
	}
	if _, err := alice.CancelTask(t.Context(), &a2a.TaskIDParams{ID: task.ID}); err != nil {
		t.Fatal(err)
	}
	for end := time.Now().Add(15 * time.Second); syscall.Kill(pid, 0) == nil; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("pid %d still runs after the cancel", pid)
		}
	}
	// The work the caller's agent had given scout ended with the caller's task, before
	// dax stopped scout's command, which scout would otherwise go on from.
	var ends []string
	for _, e := range s.session(task.ContextID).Entries() {
		var b agenttool.Background
		if c, ok := e.(*agentsession.CustomEntry); ok && c.NS == agenttool.BackgroundNS && json.Unmarshal(c.Data, &b) == nil &&
			b.Kind == agenttool.BackgroundKindTask && b.Phase != agenttool.BackgroundStarted {
			ends = append(ends, b.Reason)
		}
	}
	if len(ends) != 1 || !strings.HasPrefix(ends[0], "cancelled") {
		t.Errorf("the ends on the caller's record are %q, want one, cancelled", ends)
	}
}
