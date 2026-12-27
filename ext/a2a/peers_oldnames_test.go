package a2a_test

import (
	"strings"
	"testing"

	"github.com/ChristopherDavenport/agentsession"

	"github.com/ChristopherDavenport/dax/agent"
	daxa2a "github.com/ChristopherDavenport/dax/ext/a2a"
	"github.com/ChristopherDavenport/dax/policy"
)

// A rule on peer_create or peer_close decides agent_create or agent_close, with
// the specifier of a close too, and no note says that it matches nothing.
func TestARuleOnTheOldNamesOfTheMakingTools(t *testing.T) {
	const denied, asked, made, closed = "Error: denied by", "the user denied this call", "Created the agent bee", "Closed the agent bee."
	for _, tc := range []struct {
		name                    string
		user, project           policy.Rules
		created, plain, dropped string
	}{
		{name: "none", created: made, plain: closed, dropped: asked},
		{name: "the user's deny", user: policy.Rules{Deny: []string{"peer_close"}}, created: made, plain: denied, dropped: denied},
		{name: "the project's deny", project: policy.Rules{Deny: []string{"peer_close"}}, created: made, plain: denied, dropped: denied},
		{name: "a deny of the making", user: policy.Rules{Deny: []string{"peer_create"}}, created: denied},
		{name: "an ask of the making", user: policy.Rules{Ask: []string{"peer_create"}}, created: asked},
		{name: "the user's ask", user: policy.Rules{Ask: []string{"peer_close"}}, created: made, plain: asked, dropped: asked},
		{name: "a deny of a drop", user: policy.Rules{Deny: []string{"peer_close(peer:drop:*)"}}, created: made, plain: closed, dropped: denied},
		{name: "a deny of one agent's drop", user: policy.Rules{Deny: []string{"peer_close(peer:drop:bee)"}}, created: made, plain: closed, dropped: denied},
		{name: "an ask of a close", user: policy.Rules{Ask: []string{"peer_close(peer:close:*)"}}, created: made, plain: asked, dropped: asked},
		{name: "an allow of a drop", user: policy.Rules{Allow: []string{"peer_close(peer:drop:*)"}}, created: made, plain: closed, dropped: closed},
		{name: "an allow of another's drop", user: policy.Rules{Allow: []string{"peer_close(peer:drop:cat)"}}, created: made, plain: closed, dropped: asked},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			for args, want := range map[string]string{`{"name":"bee"}`: tc.plain, `{"name":"bee","drop_work":true}`: tc.dropped} {
				log := &logged{}
				o := peerOptions(&told{}, agentsession.NewMemoryStore(), t.TempDir(), t.TempDir())
				o.Log = log.log
				o.Policy.User, o.Policy.Project = tc.user, tc.project
				s, err := agent.New(t.Context(), o)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { s.Close() })
				if out := beginMain(t, s, daxa2a.CreateTool, makes("bee", "A", `,"tools":["read"]`)); !strings.Contains(out, tc.created) {
					t.Errorf("%s = %q, want %q", daxa2a.CreateTool, out, tc.created)
				}
				if want != "" {
					if out := beginMain(t, s, daxa2a.CloseTool, args); !strings.Contains(out, want) {
						t.Errorf("%s %s = %q, want %q", daxa2a.CloseTool, args, out, want)
					}
				}
				if strings.Contains(log.String(), "matches nothing") {
					t.Errorf("the notes = %s", log)
				}
			}
		})
	}
}
