package a2a_test

// An agent a session made is the session's, not the process's.

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/agent"
	daxa2a "github.com/ChristopherDavenport/dax/ext/a2a"
	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/policy"
)

// A session resumed from its record goes on with an agent an earlier process made,
// which has the instructions and tools it was made with and the conversation as the
// record holds it, and the conversation goes on in the one child session under the
// one link.
func TestACreatedPeerSurvivesAResume(t *testing.T) {
	t.Parallel()
	create := makesWith("reviewer", "R", "read")
	model := script(map[string][][2]string{"main": {create, sendAgent("reviewer", "one")}})
	readsAll("R", model)
	s, o, _ := rolesSession(t, model)
	at := contextOf(t, answered(t, s, agent.Rules{})[1])
	before := model.of("R")
	model.then(map[string][][2]string{"main": {goOn("reviewer", "two"), create}})
	resumed := reopened(t, s, o, model)
	out := answered(t, resumed, agent.Rules{})
	if len(out) != 2 {
		t.Fatalf("the resumed run has %d call outputs, want 2: %q", len(out), out)
	}
	if !strings.Contains(out[0], "R read one | two.") || contextOf(t, out[0]) != at {
		t.Errorf("the message after the resume = %q, want the agent to have read one and two in %s", out[0], at)
	}
	if !strings.Contains(out[1], "an agent named reviewer exists") {
		t.Errorf("agent_create of the recorded name = %q, want it refused as taken", out[1])
	}
	after := model.of("R")
	// The task tools and agent_send come with being an agent, beside its grant.
	if want := []string{"read", "tasks", "task_output", "task_cancel", daxa2a.AgentSendTool}; !slices.Equal(after.tools, want) || !slices.Equal(before.tools, want) {
		t.Errorf("the agent was offered %v, and %v after the resume, want %v", before.tools, after.tools, want)
	}
	if after.instructions != before.instructions || !strings.Contains(after.instructions, "You are ROLE-R.") {
		t.Errorf("the resumed agent's instructions = %q, want those it was made with, %q", after.instructions, before.instructions)
	}

	main, err := o.Store.Open(t.Context(), resumed.ID())
	if err != nil {
		t.Fatal(err)
	}
	if ids := spawnIDsOf(t, resumed); !slices.Equal(ids, []string{at}) {
		t.Errorf("the main session links %q, want %s once", ids, at)
	}
	if defs := definitionsOf(t, main); !slices.Equal(defs, []string{"reviewer"}) {
		t.Errorf("the main session defines %q, want reviewer once", defs)
	}
	child := childOf(t, o.Store, resumed.ID(), at)
	verifies(t, "main", main, o.Store)
	verifies(t, "child", child, o.Store)
	if r, l := len(child.Roots()), len(child.Leaves()); r != 1 || l != 1 {
		t.Errorf("the child session has %d roots and %d leaves, want one chain", r, l)
	}
	users := func(entries []agentsession.Entry) (out []string) {
		for _, e := range entries {
			if it, ok := e.(*agentsession.ItemEntry); ok {
				if m, ok := it.Item.(*openresponses.Message); ok && m.Role == openresponses.RoleUser {
					out = append(out, m.Text())
				}
			}
		}
		return out
	}
	if want := []string{"one", "two"}; !slices.Equal(users(child.Path(child.Leaf())), want) || !slices.Equal(users(child.Entries()), want) {
		t.Errorf("the child's user messages = %q, want each once", users(child.Entries()))
	}
}

// An agent that this dax cannot run as the older one that made it did, here one with a
// copy of the place to work in, is refused with that reason, which the person reads too, keeps its name until it is closed, which does not build it, and is gone from
// the session once it is.
func TestAnEarlierClonePeerIsRefusedAndClosed(t *testing.T) {
	t.Parallel()
	model := script(map[string][][2]string{})
	s, o, _ := rolesSession(t, model)
	answered(t, s, agent.Rules{})
	// The definition as v0.0.105 wrote it.
	if _, err := s.Kit.Recorder().Annotate(t.Context(), daxa2a.PeerNS, json.RawMessage(`{"name":"old","description":"copies","model":"","resolved_model":"echo","place":"clone","place_handle":"0123456789ab"}`)); err != nil {
		t.Fatal(err)
	}
	model.then(map[string][][2]string{"main": {sendAgent("old", "one"), made("old", "O", ""), closeCall("old")}})
	log := &logged{}
	o.Log = log.log
	resumed := reopened(t, s, o, model)
	out := answered(t, resumed, agent.Rules{})
	if n := strings.Count(log.String(), "agent old: it was made by an older dax"); n != 1 {
		t.Errorf("the person is told %d times, want once:\n%s", n, log)
	}
	if len(out) != 3 {
		t.Fatalf("outputs %q", out)
	}
	for i, want := range []string{"it was made by an older dax", "Close it with agent_close first", "Closed the agent old."} {
		if !strings.Contains(out[i], want) {
			t.Errorf("output %d = %q, want %q", i, out[i], want)
		}
	}
	model.then(map[string][][2]string{"main": {listThem, made("old", "O", "")}})
	out = answered(t, reopened(t, resumed, o, model), agent.Rules{})
	if len(out) != 2 || strings.Contains(out[0], "old") || !strings.Contains(out[1], "Made the agent old") {
		t.Errorf("after a second resume: %q", out)
	}
}

// An agent's conversation cut in a tool call goes on when it is read from the record,
// also where the agent no longer has that tool: a resume with a changed tool set.
func TestACutCallOnTheRecordDoesNotStopTheConversation(t *testing.T) {
	t.Parallel()
	started := make(chan struct{}, 1)
	hold := extension.Extension{Name: "hold", Policy: policy.Rules{Allow: []string{"hold"}},
		Tools: func(extension.ToolEnv) []agenttool.Tool {
			return []agenttool.Tool{agenttool.NewFunc("hold", "Waits.", json.RawMessage(`{"type":"object"}`), func(ctx context.Context, _ agenttool.Call) (agenttool.Result, error) {
				started <- struct{}{}
				<-ctx.Done()
				return agenttool.Result{}, ctx.Err()
			})}
		}}
	model := script(map[string][][2]string{
		"main": {made("reader", "A", ""), sendAgent("reader", "wait")},
		"A":    {{"hold", `{}`}},
	})
	s, o, _ := rolesSession(t, model, func(o *agent.Options) { o.Extensions = append(o.Extensions, hold) })
	begun(t, s)
	next(t, started, "call of the agent's")
	model.then(map[string][][2]string{"main": {{daxa2a.AgentCancelTool, `{"agent":"reader","task":"$TASK"}`}}, "A": {}})
	answered(t, s, agent.Rules{})
	model.then(map[string][][2]string{"main": {goOn("reader", "again")}})
	if out := answered(t, reopened(t, s, o, model), agent.Rules{}); len(out) != 1 || !strings.Contains(out[0], "A says:") {
		t.Errorf("the resumed agent's next message answered %q", out)
	}
}
