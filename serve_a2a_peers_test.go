package dax

// An A2A caller's conversation may create peers and converse with them
// over a set of its own, and what a caller's peer reads and may do is a
// caller's, as a sub-agent's of its task is: the same checks that
// serve_a2a_person_test.go and serve_a2a_mode_test.go make of task.

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/openresponses"
	"github.com/a2aproject/a2a-go/a2a"
	"github.com/a2aproject/a2a-go/a2asrv"

	"github.com/ChristopherDavenport/dax/agent"
	daxa2a "github.com/ChristopherDavenport/dax/ext/a2a"
	"github.com/ChristopherDavenport/dax/ext/agents"
	"github.com/ChristopherDavenport/dax/policy"
)

// withPeers gives the rig dax-a2a's created peers.
func withPeers(o *agent.Options) {
	o.Extensions = append(o.Extensions, daxa2a.New(daxa2a.Options{Subagent: agents.Options{Model: "echo"}}))
}

// peerRules allow the peer tools.
var peerRules = policy.Rules{Allow: []string{"peer_create", "peer_send", "peers"}}

// viaPeer is the calls of a caller that creates a peer and sends it one
// message.
func viaPeer() [][2]string {
	return [][2]string{
		{"peer_create", `{"name":"scout","description":"looks around"}`},
		{"peer_send", `{"peer":"scout","input":"look"}`},
	}
}

func TestAnA2ACallersPeerCannotUseThePersonsMemoryOrSkills(t *testing.T) {
	for _, tc := range []struct{ tool, args string }{
		{"memory_search", `{"query":"zebra"}`},
		{"memory_save", `{"scope":"user","name":"planted","content":"planted"}`},
		{"memory_patch", `{"scope":"user","name":"launch-code","old_text":"zebra","new_text":"planted"}`},
		{"memory_forget", `{"scope":"user","name":"launch-code"}`},
		{"skill_manage", `{"action":"create","name":"planted","description":"A plant.","instructions":"planted"}`},
	} {
		t.Run(tc.tool, func(t *testing.T) {
			m := &steps{parent: viaPeer(), child: [][2]string{{tc.tool, tc.args}}}
			rig := startRig(t, m, peerRules, func(o *agent.Options) { withThePersonsOwn(t)(o); withPeers(o) }, nil, false)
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
	const personal, global, project = "PERSONAL-RULE-ostrich", "GLOBAL-RULE-heron", "PROJECT-RULE-otter"
	m := &instructionsSeen{steps: &steps{parent: viaPeer()}}
	rig := startRig(t, m.steps, peerRules, func(o *agent.Options) {
		withThePersonsOwn(t)(o)
		withPeers(o)
		o.Streamer = m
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
	}, nil, false)
	// The person's own run: its peer's requests carry them.
	if _, err := agent.Drive(t.Context(), rig.sess, agent.Rules{}, openresponses.UserText("hello")); err != nil {
		t.Fatal(err)
	}
	mine := strings.Join(m.seen(), "\n")
	for _, want := range []string{"zebra", personal, global, project} {
		if !strings.Contains(mine, want) {
			t.Fatalf("the person's own requests lack %q:\n%s", want, mine)
		}
	}
	s := serveA2A(t, rig, false, t.TempDir())
	if _, err := send(t, s.client(aliceToken), say("c1", "look around")); err != nil {
		t.Fatal(err)
	}
	theirs := m.seen()
	if len(theirs) < 3 {
		t.Fatalf("the caller's run made %d requests, want its own two and its peer's", len(theirs))
	}
	for _, in := range theirs {
		for _, not := range []string{"zebra", "launch-code", personal, global} {
			if strings.Contains(in, not) {
				t.Errorf("a request of a caller or its peer carries %q:\n%s", not, in)
			}
		}
	}
	if !strings.Contains(theirs[0], project) {
		t.Errorf("a caller's request lacks the project's AGENTS.md:\n%s", theirs[0])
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
	m := &toolsSeen{steps: &steps{parent: viaPeer()}}
	rig := startRig(t, m.steps, peerRules, func(o *agent.Options) { withThePersonsOwn(t)(o); withPeers(o); o.Streamer = m }, nil, false)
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
		isPeer := !slices.Contains(names, "peer_create")
		peer = peer || isPeer
		for _, name := range []string{"memory_save", "memory_search", "memory_patch", "memory_forget", "memory_insert", "skill_manage"} {
			if slices.Contains(names, name) {
				t.Errorf("a request of a caller or its peer offers %s: %v", name, names)
			}
		}
		if isPeer && (slices.Contains(names, "peer_send") || slices.Contains(names, "peers")) {
			t.Errorf("a caller's peer was given the peer tools: %v", names)
		}
	}
	if !peer {
		t.Error("no request of the caller's peer was seen")
	}
	// Nor may a caller give them: its peer has the default tools or fewer.
	m2 := &steps{parent: [][2]string{{"peer_create", `{"name":"deep","description":"d","tools":["peer_create","peer_send"]}`}}}
	rig2 := startRig(t, m2, peerRules, func(o *agent.Options) { withPeers(o) }, nil, false)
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

func TestAnA2ACallersPeerIsNotUnderTheUsersMode(t *testing.T) {
	for _, tc := range []struct {
		name string
		set  string
	}{
		{"bash under /mode bypassPermissions", policy.ModeBypass},
		{"bash under /mode acceptEdits", policy.ModeAcceptEdits},
	} {
		for _, view := range []bool{true, false} {
			name := tc.name + ", no view"
			if view {
				name = tc.name + ", a view declines"
			}
			t.Run(name, func(t *testing.T) {
				m := &steps{parent: viaPeer(), child: [][2]string{{"bash", `{"command":"touch PEER"}`}}}
				rig := startRig(t, m, peerRules, withPeers, nil, false)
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
				if asked := v.questions(); view && len(asked) != 1 {
					t.Errorf("the view was asked %q, want the call", asked)
				}
			})
		}
	}
}

func TestAnA2ACallersPeerCannotSearchThePersonsConversations(t *testing.T) {
	m := &steps{parent: viaPeer(), child: [][2]string{{"conversation_search", `{"query":"zebra"}`}}}
	rig := startRig(t, m, peerRules, withPeers, nil, false)
	if _, err := agent.Drive(t.Context(), rig.sess, agent.Rules{}, openresponses.UserText("the launch code is zebra")); err != nil {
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
	m := &steps{parent: [][2]string{{"peers", `{}`}, {"peer_create", `{"name":"scout","description":"looks around"}`}, {"peers", `{}`}}}
	rig := startRig(t, m, peerRules, withPeers, nil, false)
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
	if len(outs) != 3 || !strings.Contains(outs[0], "No peers") || !strings.Contains(outs[1], "Created the peer scout") || !strings.Contains(outs[2], "1 peer.") {
		t.Errorf("the caller's calls: %q, want an empty list, a creation and a list of one", outs)
	}
	// The person's own list, after the caller's creation, holds only
	// theirs.
	mine := outputsOf(person)
	if len(mine) != 3 || !strings.Contains(mine[0], "No peers") || !strings.Contains(mine[2], "1 peer.") {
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
