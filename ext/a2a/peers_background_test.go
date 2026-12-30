package a2a_test

// The limits of agent_create, and rules that name tools which are gone.

import (
	"fmt"
	"strings"
	"testing"

	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/agent"
	"github.com/ChristopherDavenport/dax/ext/a2a"
	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/policy"
)

// agent_create's limits and its answer.
func TestPeerCreateRefusesPastItsLimits(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("x", 201)
	big := strings.Repeat("y", 32<<10+1)
	model := &peerScript{calls: [][2]string{
		{a2a.CreateTool, `{"name":"a","description":" "}`},
		{a2a.CreateTool, `{"name":"a","description":"one\ntwo"}`},
		{a2a.CreateTool, `{"name":"a","description":"` + long + `"}`},
		{a2a.CreateTool, `{"name":"a","description":"ok","instructions":"` + big + `"}`},
		{a2a.CreateTool, `{"name":"a","description":"ok","Model":"main"}`},
		{a2a.CreateTool, `{"name":"a","description":"ok","model":"some-other-model"}`},
		{a2a.CreateTool, `{"name":"a","description":"ok"}`},
	}}
	s, err := agent.New(t.Context(), peerOptions(model, agentsession.NewMemoryStore(), t.TempDir(), t.TempDir()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	// The model question is answered no: the call that asked is denied,
	// and the run goes on to the next call.
	var asked []string
	if _, err := agent.Drive(t.Context(), s, agent.Rules{Permit: func(_ *openresponses.FunctionCall, reason string) agent.PermitAnswer {
		asked = append(asked, reason)
		return agent.PermitAnswer{}
	}}, openresponses.UserText("go")); err != nil {
		t.Fatal(err)
	}
	// A denied question ends the run it was asked in, and Drive goes on
	// in another, so the outputs are read from the whole transcript.
	var got []string
	for _, it := range s.Agent().State().Transcript {
		if o, ok := it.(*openresponses.FunctionCallOutput); ok {
			got = append(got, o.Output.Text)
		}
	}
	if len(got) != 7 {
		t.Fatalf("outputs %q", got)
	}
	t.Logf("asked: %q", asked)
	if len(asked) != 1 || !strings.Contains(asked[0], "run an agent on model some-other-model") {
		t.Errorf("asked %q, want the one question about the model no rule allows", asked)
	}
	for i, want := range []string{
		"description is empty: say in a line what the agent is for",
		"description: want one line of at most 200 bytes",
		"description: want one line of at most 200 bytes",
		"instructions: 32769 bytes, at most 32768",
		`argument "Model" is "model" in another case`,
		"the user denied this call",
		"It also has tasks, task_output and task_cancel for its own background work.",
	} {
		t.Logf("output %d: %.300s", i, got[i])
		if !strings.Contains(got[i], want) {
			t.Errorf("output %d = %.300q, want %q in it", i, got[i], want)
		}
	}
}

// A rule on a tool that is gone, or by the name it had up to v0.0.112, would match
// nothing, a deny too: it stops the session with the name to write, unless the program
// has a tool of that name itself.
func TestARuleOnAnOldToolNameIsAnError(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		policy policy.Settings
		own    string // a tool of the program's
		want   string // "" for a session that starts
	}{
		{name: "the user's deny", policy: policy.Settings{UserPath: "/home/u/config.json", User: policy.Rules{Deny: []string{"peer_create"}}},
			want: `the deny rule "peer_create" (user, /home/u/config.json) names a tool that is gone: write agent_create`},
		{name: "one with a specifier", policy: policy.Settings{User: policy.Rules{Allow: []string{"bash", "peer_close(peer:drop:*)"}}},
			want: `the allow rule "peer_close(peer:drop:*)" (user) names a tool that is gone: write agent_close(peer:drop:*)`},
		{name: "the project's ask", policy: policy.Settings{ProjectPath: "/work/.dax/config.json", Project: policy.Rules{Ask: []string{"peers"}}},
			want: `the ask rule "peers" (project, /work/.dax/config.json) names a tool that is gone: write agents`},
		{name: "a deny of a tool that is gone", policy: policy.Settings{UserPath: "/home/u/config.json", User: policy.Rules{Deny: []string{"task"}}},
			want: `the deny rule "task" (user, /home/u/config.json) names a tool that is gone: write agent_create`},
		{name: "an ask of another", policy: policy.Settings{Project: policy.Rules{Ask: []string{"fork"}}},
			want: `the ask rule "fork" (project) names a tool that is gone: write agent_create`},
		{name: "one of a tool of the program's own", policy: policy.Settings{User: policy.Rules{Deny: []string{"task"}, Ask: []string{"peers"}}}, own: "task",
			want: `the ask rule "peers"`},
		{name: "a deny of the program's own alone", policy: policy.Settings{User: policy.Rules{Deny: []string{"task"}}}, own: "task"},
		// A rule's tool name is matched as written, so another spelling names no tool that was.
		{name: "another spelling is another name", policy: policy.Settings{User: policy.Rules{Deny: []string{"Task", "Peers"}}}},
		{name: "the claim a model was once asked about by", policy: policy.Settings{UserPath: "/home/u/config.json", User: policy.Rules{Deny: []string{"task_model(gpt-*)"}}},
			want: `the deny rule "task_model(gpt-*)" (user, /home/u/config.json) names a tool that is gone: write peer_model(gpt-*)`},
		{name: "every one in the one error", policy: policy.Settings{
			UserPath: "/home/u/config.json", User: policy.Rules{Deny: []string{"task"}},
			ProjectPath: "/work/.dax/config.json", Project: policy.Rules{Ask: []string{"peers"}}},
			want: "the deny rule \"task\" (user, /home/u/config.json) names a tool that is gone: write agent_create\n" +
				`the ask rule "peers" (project, /work/.dax/config.json) names a tool that is gone: write agents`},
		{name: "one that was saved", policy: policy.Settings{Saved: []string{"peer_send", "peer_close(peer:drop:*)", "task_model(opus-9)"}}},
		{name: "the claims, which keep their names", policy: policy.Settings{User: policy.Rules{Allow: []string{"peer(staging)", "peer_model(opus-*)", "peer_files(staging:*)"}}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			o := peerOptions(&told{}, agentsession.NewMemoryStore(), t.TempDir(), t.TempDir())
			tc.policy.Builtin, tc.policy.Fallback = true, "ask"
			o.Policy = &tc.policy
			if tc.own != "" {
				o.Extensions = append(o.Extensions, extension.Extension{Name: "own", Owns: []string{tc.own}})
			}
			s, err := agent.New(t.Context(), o)
			if err == nil {
				s.Close()
			}
			if got := fmt.Sprint(err); tc.want == "" && err != nil || !strings.Contains(got, tc.want) {
				t.Errorf("the session = %v, want %q", err, tc.want)
			}
		})
	}
}
