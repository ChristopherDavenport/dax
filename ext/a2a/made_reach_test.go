package a2a_test

// Which agents a loop reaches, and what an earlier dax's record gives it.

import (
	"strings"
	"testing"

	"github.com/ChristopherDavenport/agentsession"

	"github.com/ChristopherDavenport/dax/agent"
	daxa2a "github.com/ChristopherDavenport/dax/ext/a2a"
	"github.com/ChristopherDavenport/dax/ext/coding"
	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/policy"
)

// reaching is a session over told whose config names the agent painter.
func reaching(url string, store agentsession.Store, dir, userDir string) agent.Options {
	o := peerOptions(&told{}, store, dir, userDir)
	o.Policy.User.Allow = append(o.Policy.User.Allow, "peer(painter)", daxa2a.AgentsTool)
	o.Extensions = []extension.Extension{coding.New(0), daxa2a.New(daxa2a.Options{Subagent: scriptedSub, CardTimeout: patience,
		Remotes: []daxa2a.Remote{{Name: "painter", URL: url}}})}
	return o
}

// A made agent reaches a configured one it was handed, also after a resume, and
// agent_send among its tools brings none.
func TestWhichConfiguredAgentsAMadeOneReaches(t *testing.T) {
	t.Parallel()
	up := serve(t, echoing{})
	store, dir, userDir := agentsession.NewMemoryStore(), t.TempDir(), t.TempDir()
	s, err := agent.New(t.Context(), reaching(up.URL, store, dir, userDir))
	if err != nil {
		t.Fatal(err)
	}
	toPainter := daxa2a.AgentSendTool + " " + agentCall("painter", "hi", "")
	for _, tc := range []struct{ name, more, want string }{
		{"handed", `,"tools":["read"],"agents":["painter"]`, "echo: hi"},
		{"holding", `,"tools":["read","agent_send"]`, `there is no agent`},
		{"neither", `,"tools":["read"]`, "you may send to sender alone"},
	} {
		beginMain(t, s, daxa2a.CreateTool, makes(tc.name, "A", tc.more))
		if _, out := tellMain(t, s, daxa2a.AgentSendTool, agentCall(tc.name, toPainter, "")); !strings.Contains(out, tc.want) {
			t.Errorf("%s: %q, want %q", tc.name, out, tc.want)
		}
	}
	// One that was handed it may hand it on.
	beginMain(t, s, daxa2a.CreateTool, makes("creator", "A", `,"tools":["read","agent_create","agent_send"],"agents":["painter"]`))
	_, out := tellMain(t, s, daxa2a.AgentSendTool, agentCall("creator", daxa2a.CreateTool+" "+makes("bee", "B", `,"tools":["read"],"agents":["painter"]`), ""))
	if !strings.Contains(out, "It may talk to painter.") {
		t.Errorf("handed on = %q", out)
	}
	beginMain(t, s, daxa2a.CreateTool, makes("plain", "A", `,"tools":["read","agent_create","agent_send"]`))
	_, out = tellMain(t, s, daxa2a.AgentSendTool, agentCall("plain", daxa2a.CreateTool+" "+makes("bee", "B", `,"tools":["read"],"agents":["painter"]`), ""))
	if !strings.Contains(out, `is not an agent you reach`) {
		t.Errorf("handed on by one that does not reach it = %q", out)
	}
	id := s.ID()
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	again, err := agent.Resume(t.Context(), reaching(up.URL, store, dir, userDir), id)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { again.Close() })
	if _, out := tellMain(t, again, daxa2a.AgentSendTool, agentCall("handed", toPainter, "")); !strings.Contains(out, "echo: hi") {
		t.Errorf("after a resume: %q", out)
	}
}

// A record of a dax with peer_send opens: the peer has the tools by their new
// names, and its conversation is offered and gone on with.
func TestAnOlderRecordsPeerIsReached(t *testing.T) {
	t.Parallel()
	store, dir, userDir := agentsession.NewMemoryStore(), t.TempDir(), t.TempDir()
	s, err := agent.New(t.Context(), peerOptions(&told{}, store, dir, userDir))
	if err != nil {
		t.Fatal(err)
	}
	beginMain(t, s, daxa2a.AgentsTool, `{}`)
	if _, err := s.Kit.Recorder().Annotate(t.Context(), daxa2a.PeerNS, daxa2a.Definition{Name: "scout", Description: "looks",
		Instructions: "You are ROLE-S.", ResolvedModel: "scripted", Tools: []string{"read", "peer_create", "peer_close", "peer_send", "peers"}}); err != nil {
		t.Fatal(err)
	}
	const old = "peer_scout_main"
	if _, err := s.Kit.StartChild(s.RunContext(t.Context()), old); err != nil {
		t.Fatal(err)
	}
	id := s.ID()
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	again, err := agent.Resume(t.Context(), peerOptions(&told{}, store, dir, userDir), id)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { again.Close() })
	if out := beginMain(t, again, daxa2a.AgentsTool, `{}`); !strings.Contains(out, old) || !strings.Contains(out, "tools read, agent_create, agent_close, agent_send, agents") {
		t.Errorf("agents before it is built = %q", out)
	}
	if first, out := tellMain(t, again, daxa2a.AgentSendTool, agentCall("scout", "hello", `,"context":"`+old+`"`)); !strings.Contains(out, `S heard ["hello"]`) || contextOf(t, first) != old {
		t.Errorf("the old conversation gone on with = %q, then %q", first, out)
	}
	if out := beginMain(t, again, daxa2a.AgentsTool, `{}`); !strings.Contains(out, "idle; contexts \""+old+"\"") {
		t.Errorf("agents once it is built = %q", out)
	}
}

// A rule on a tool of before decides the one that has its work now, and no note
// says that it matches nothing.
func TestARuleOnAToolThatHasAnotherName(t *testing.T) {
	t.Parallel()
	const denied, asked = "Error: denied by", "the user denied this call"
	for _, tc := range []struct {
		name          string
		user, project policy.Rules
		sent, listed  string
	}{
		{name: "none", sent: "A heard", listed: "you made it; idle"},
		{name: "the user's deny", user: policy.Rules{Deny: []string{"peer_send", "peers"}}, sent: denied, listed: denied},
		{name: "the project's deny", project: policy.Rules{Deny: []string{"peer_send", "peers"}}, sent: denied, listed: denied},
		{name: "the user's ask", user: policy.Rules{Ask: []string{"peer_send", "peers"}}, sent: asked, listed: asked},
		{name: "the user's allow", user: policy.Rules{Allow: []string{"peer_send", "peers"}}, sent: "A heard", listed: "you made it; idle"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			log := &logged{}
			o := peerOptions(&told{}, agentsession.NewMemoryStore(), t.TempDir(), t.TempDir())
			o.Log = log.log
			tc.user.Allow = append(tc.user.Allow, daxa2a.CreateTool)
			o.Policy.User, o.Policy.Project = tc.user, tc.project
			s, err := agent.New(t.Context(), o)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { s.Close() })
			beginMain(t, s, daxa2a.CreateTool, makes("bee", "A", `,"tools":["read"]`))
			if _, out := tellMain(t, s, daxa2a.AgentSendTool, agentCall("bee", "hi", "")); !strings.Contains(out, tc.sent) {
				t.Errorf("%s = %q, want %q", daxa2a.AgentSendTool, out, tc.sent)
			}
			if out := beginMain(t, s, daxa2a.AgentsTool, `{}`); !strings.Contains(out, tc.listed) {
				t.Errorf("%s = %q, want %q", daxa2a.AgentsTool, out, tc.listed)
			}
			if strings.Contains(log.String(), "matches nothing") {
				t.Errorf("the notes = %s", log)
			}
		})
	}
}
