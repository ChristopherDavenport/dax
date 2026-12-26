package a2a_test

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/openresponses"
	"github.com/a2aproject/a2a-go/a2a"
	"github.com/a2aproject/a2a-go/a2asrv"
	"github.com/a2aproject/a2a-go/a2asrv/eventqueue"

	"github.com/ChristopherDavenport/dax/agent"
	daxa2a "github.com/ChristopherDavenport/dax/ext/a2a"
	"github.com/ChristopherDavenport/dax/ext/coding"
	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/policy"
)

// remembering completes each task with every message its context has
// had, this one last: an agent that keeps its conversations by the
// context ID it assigned.
type remembering struct {
	mu   sync.Mutex
	seen map[string][]string
}

func (r *remembering) Execute(ctx context.Context, reqCtx *a2asrv.RequestContext, q eventqueue.Queue) error {
	r.mu.Lock()
	if r.seen == nil {
		r.seen = map[string][]string{}
	}
	r.seen[reqCtx.ContextID] = append(r.seen[reqCtx.ContextID], text(reqCtx.Message))
	said := strings.Join(r.seen[reqCtx.ContextID], " | ")
	r.mu.Unlock()
	ev := a2a.NewStatusUpdateEvent(reqCtx, a2a.TaskStateCompleted, a2a.NewMessageForTask(a2a.MessageRoleAgent, reqCtx, a2a.TextPart{Text: "remote saw: " + said}))
	ev.Final = true
	return q.Write(ctx, ev)
}

func (*remembering) Cancel(context.Context, *a2asrv.RequestContext, eventqueue.Queue) error {
	return nil
}

// recordedConversations are the contexts the session's path records for
// its configured peers' conversations, in order.
func recordedConversations(t *testing.T, s *agent.Session) []daxa2a.Conversation {
	t.Helper()
	rd := s.Recorder().Store().(agentsession.Reader)
	sess, err := rd.Read(t.Context(), s.ID())
	if err != nil {
		t.Fatal(err)
	}
	var out []daxa2a.Conversation
	for _, e := range sess.Path(sess.Leaf()) {
		ce, ok := e.(*agentsession.CustomEntry)
		if !ok || ce.NS != daxa2a.ConversationNS {
			continue
		}
		t.Logf("recorded: ns %s data %s", ce.NS, ce.Data)
		var k daxa2a.Conversation
		if err := json.Unmarshal(ce.Data, &k); err != nil {
			t.Fatal(err)
		}
		out = append(out, k)
	}
	return out
}

// A configured peer's conversation is kept by its label: the context ID
// the peer assigned in its first answer is sent with the label's later
// messages, so two messages of one label see each other and a new label
// starts another conversation; the context is on the session's record,
// and a resumed session goes on in it.
func TestAConfiguredPeerKeepsItsConversation(t *testing.T) {
	up := serve(t, &remembering{})
	store := agentsession.NewMemoryStore()
	dir, userDir := t.TempDir(), t.TempDir()
	options := func(model openresponses.Streamer) agent.Options {
		return agent.Options{
			Model: "scripted", Streamer: waiting{Streamer: model}, Dir: dir, UserDir: userDir, Store: store,
			Policy:     &policy.Settings{Builtin: true, Fallback: "ask", User: policy.Rules{Allow: []string{"peer(painter)"}}},
			Extensions: []extension.Extension{daxa2a.New(daxa2a.Options{Subagent: scriptedSub, Remotes: []daxa2a.Remote{{Name: "painter", URL: up.URL}}, CardTimeout: 2 * time.Second})},
		}
	}
	calls := [][2]string{
		{daxa2a.SendTool, `{"peer":"painter","input":"one"}`},
		{daxa2a.SendTool, `{"peer":"painter","input":"two"}`},
		{daxa2a.SendTool, `{"peer":"painter","input":"three","conversation":"other"}`},
	}
	s, err := agent.New(t.Context(), options(&scripted{calls: calls}))
	if err != nil {
		t.Fatal(err)
	}
	end, err := driven(t, t.Context(), s, agent.Rules{}, openresponses.UserText("go"))
	if err != nil {
		t.Fatal(err)
	}
	if got, want := outputs(end), []string{"remote saw: one", "remote saw: one | two", "remote saw: three"}; !slices.Equal(got, want) {
		t.Fatalf("outputs %q, want %q", got, want)
	}
	recorded := recordedConversations(t, s)
	if len(recorded) != 2 || recorded[0].Peer != "painter" || recorded[0].Conversation != daxa2a.DefaultConversation || recorded[0].Context == "" || recorded[0].URL != up.URL ||
		recorded[1].Conversation != "other" || recorded[1].Context == "" || recorded[1].Context == recorded[0].Context {
		t.Fatalf("recorded %+v, want the context of main and another of other, each once", recorded)
	}
	id := s.ID()
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	// The model of the resumed session has three outputs behind it and
	// makes the fourth call.
	resumed, err := agent.Resume(t.Context(), options(&scripted{calls: append(slices.Clone(calls),
		[2]string{daxa2a.SendTool, `{"peer":"painter","input":"four"}`},
		[2]string{daxa2a.ListTool, `{}`})}), id)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { resumed.Close() })
	end, err = driven(t, t.Context(), resumed, agent.Rules{}, openresponses.UserText("again"))
	if err != nil {
		t.Fatal(err)
	}
	got := outputs(end)
	if len(got) != 2 || got[0] != "remote saw: one | two | four" {
		t.Fatalf("after the resume, outputs %q; want the message in the conversation the record names", got)
	}
	for _, want := range []string{"conversation main: idle", "conversation other: idle"} {
		if !strings.Contains(got[1], want) {
			t.Errorf("peers says %q, want %q", got[1], want)
		}
	}
	if again := recordedConversations(t, resumed); !slices.Equal(again, recorded) {
		t.Errorf("recorded %+v after the resume, want nothing new beside %+v", again, recorded)
	}
}

// A configured peer and a created one are listed by peers and addressed
// by the same tool; a created peer may not take a configured peer's
// name.
func TestConfiguredAndCreatedPeersAreListedAndAddressedAlike(t *testing.T) {
	up := serve(t, echoing{})
	model := &peerScript{calls: [][2]string{
		{daxa2a.CreateTool, `{"name":"scout","description":"looks things up","instructions":"You are the ` + peerMarker + ` scout."}`},
		{daxa2a.SendTool, `{"peer":"painter","input":"paint"}`},
		{daxa2a.SendTool, `{"peer":"scout","input":"look"}`},
		{daxa2a.ListTool, `{}`},
		{daxa2a.CreateTool, `{"name":"painter","description":"another"}`},
		{daxa2a.SendTool, `{"peer":"nobody","input":"hello"}`},
	}}
	s, err := agent.New(t.Context(), agent.Options{
		Model: "scripted", Streamer: waiting{Streamer: model}, Dir: t.TempDir(), UserDir: t.TempDir(), Store: agentsession.NewMemoryStore(),
		Policy: &policy.Settings{Builtin: true, Fallback: "ask", User: policy.Rules{Allow: []string{"peer(painter)"}}},
		Extensions: []extension.Extension{coding.New(0), daxa2a.New(daxa2a.Options{Subagent: scriptedSub,
			Remotes: []daxa2a.Remote{{Name: "painter", URL: up.URL}}, CardTimeout: 2 * time.Second})},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	end, err := driven(t, t.Context(), s, agent.Rules{}, openresponses.UserText("go"))
	if err != nil {
		t.Fatal(err)
	}
	got := outputs(end)
	if len(got) != 6 {
		t.Fatalf("outputs %q", got)
	}
	if got[1] != "echo: paint" || !strings.Contains(got[2], "peer saw 1 user messages: [look]") {
		t.Errorf("the configured peer answered %q and the created one %q", got[1], got[2])
	}
	t.Logf("peers:\n%s", got[3])
	for _, want := range []string{
		"2 peers. Send one a message with peer_send.\n\n",
		"painter: configured, at " + up.URL + "\n  | Paints things.\n  relation subsession: its task is stopped if a call is abandoned\n  conversation main: idle\n\n",
		"scout: created, in this session\n  looks things up\n  model scripted; tools ",
	} {
		if !strings.Contains(got[3], want) {
			t.Errorf("peers says %q, want %q in it", got[3], want)
		}
	}
	if !strings.HasSuffix(got[3], "\n  conversation main: idle") {
		t.Errorf("peers says %q, want the created peer's conversation last", got[3])
	}
	if !strings.Contains(got[4], "the name painter is a peer the user configured") {
		t.Errorf("peer_create of a configured peer's name: %q", got[4])
	}
	if !strings.Contains(got[5], `no peer named "nobody": the peers are painter, scout`) {
		t.Errorf("a message to an unknown peer: %q", got[5])
	}
}

// The policy of a message. A message to a configured peer leaves the
// session, so it claims the peer (peer, by name) and asks unless the
// user allowed that peer; the shipped allow of peer_send does not carry
// it, and neither does a rule of the project's. A message to a created
// peer claims nothing more: the peer acts under this session's policy.
func TestAMessageToAConfiguredPeerAsks(t *testing.T) {
	up := serve(t, echoing{})
	remotes := []daxa2a.Remote{{Name: "painter", URL: up.URL}, {Name: "staging", URL: up.URL}}
	send := func(peer string) [2]string {
		return [2]string{daxa2a.SendTool, `{"peer":"` + peer + `","input":"hi"}`}
	}
	for _, tc := range []struct {
		name          string
		user, project []string
		calls         [][2]string
		asked         int
		reason        string // in the question, when asked
		output        string // in the last call's output
	}{
		{"a configured peer asks", nil, nil, [][2]string{send("staging")}, 1, "send a message to the peer staging (" + up.URL + ")", ""},
		{"allowed by name", []string{"peer(staging)"}, nil, [][2]string{send("staging")}, 0, "", "echo: hi"},
		{"another peer still asks", []string{"peer(staging)"}, nil, [][2]string{send("painter")}, 1, "send a message to the peer painter", ""},
		{"allowed by a glob", []string{"peer(*)"}, nil, [][2]string{send("painter")}, 0, "", "echo: hi"},
		{"the user's allow of peer_send does not carry it", []string{daxa2a.SendTool}, nil, [][2]string{send("staging")}, 1, "the peer staging", ""},
		{"the project's rule does not lift it", nil, []string{"peer(staging)"}, [][2]string{send("staging")}, 1, "the peer staging", ""},
		{"a created peer does not ask", nil, nil, [][2]string{
			{daxa2a.CreateTool, `{"name":"scout","description":"looks","instructions":"You are the ` + peerMarker + ` scout."}`},
			send("scout"),
		}, 0, "", "peer saw 1 user messages: [hi]"},
		{"an unknown peer is refused by the tool", nil, nil, [][2]string{send("nobody")}, 0, "", `no peer named "nobody"`},
		{"peer in another case is refused", []string{"peer(*)"}, nil, [][2]string{{daxa2a.SendTool, `{"Peer":"staging","input":"hi"}`}}, 0, "", "in another case"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before := up.requests()
			s, err := agent.New(t.Context(), agent.Options{
				Model: "scripted", Streamer: waiting{Streamer: &peerScript{calls: tc.calls}}, Dir: t.TempDir(), UserDir: t.TempDir(), Store: agentsession.NewMemoryStore(),
				Policy:     &policy.Settings{Builtin: true, Fallback: "ask", User: policy.Rules{Allow: tc.user}, Project: policy.Rules{Allow: tc.project}},
				Extensions: []extension.Extension{coding.New(0), daxa2a.New(daxa2a.Options{Subagent: scriptedSub, Remotes: remotes, CardTimeout: 2 * time.Second})},
			})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { s.Close() })
			carded := up.requests()
			var reasons []string
			end, err := driven(t, t.Context(), s, agent.Rules{Permit: func(c *openresponses.FunctionCall, reason string) agent.PermitAnswer {
				t.Logf("asked about %s %s: %s", c.Name, c.Arguments, reason)
				reasons = append(reasons, c.Name+": "+reason)
				return agent.PermitAnswer{}
			}}, openresponses.UserText("go"))
			if err != nil {
				t.Fatal(err)
			}
			if len(reasons) != tc.asked {
				t.Fatalf("asked %q, want %d questions", reasons, tc.asked)
			}
			if tc.asked > 0 {
				if !strings.HasPrefix(reasons[0], daxa2a.SendTool+": ") || !strings.Contains(reasons[0], tc.reason) {
					t.Errorf("asked %q, want %s asked about with %q", reasons[0], daxa2a.SendTool, tc.reason)
				}
				if up.requests() != carded {
					t.Errorf("a message was sent before the answer (%d requests at start, %d since the cards)", before, up.requests()-carded)
				}
				return
			}
			got := outputs(end)
			if len(got) == 0 || !strings.Contains(got[len(got)-1], tc.output) {
				t.Errorf("outputs %q, want %q in the last", got, tc.output)
			}
		})
	}
}
