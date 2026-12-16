package agent

import (
	"os"
	"strings"
	"testing"

	"github.com/ChristopherDavenport/agentpolicy"
	workspace "github.com/ChristopherDavenport/agentworkspace"
	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/policy"
)

// A grant for the session, too, is its server's alone: /mcp remove and
// /mcp add of the name with another command does not inherit it, and the
// same server added back has it again. A bash grant is untouched.
func TestASessionGrantIsItsServersAlone(t *testing.T) {
	t.Setenv("DAX_TEST_MCP_SERVER", "1")
	ctx := t.Context()
	command := os.Args[0]
	calls := [][2]string{{"bash", `{"command":"echo hello"}`}, {"mcp__p__ping", `{}`}}
	model := &scripted{calls: calls}
	o := options(t, model)
	o.Policy = confirmPolicy(t)
	s, err := New(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	label, err := s.AddMCP(ctx, "p", command)
	if err != nil {
		t.Fatal(err)
	}
	again := func(command string) {
		t.Helper()
		if err := s.RemoveMCP(label); err != nil {
			t.Fatal(err)
		}
		if label, err = s.AddMCP(ctx, "p", command); err != nil {
			t.Fatal(err)
		}
	}
	run := func(grant GrantKind) []string {
		t.Helper()
		var asked, offered []string
		if _, err := Drive(ctx, s, grantPermit(s, grant, &asked, &offered), openresponses.UserText("go")); err != nil {
			t.Fatal(err)
		}
		return asked
	}
	if asked := run(GrantSession); len(asked) != 2 {
		t.Fatalf("the first calls: asked %v", asked)
	}
	if asked := run(GrantOnce); len(asked) != 0 {
		t.Fatalf("granted, asked %v", asked)
	}
	again(command + " v2")
	if asked := run(GrantOnce); len(asked) != 1 || asked[0] != "{}" {
		t.Errorf("another server of the name: asked %v, want its call alone", asked)
	}
	again(command)
	if asked := run(GrantOnce); len(asked) != 0 {
		t.Errorf("the server granted, added again: asked %v", asked)
	}
}

// A resume gives a session grant back to the server it was granted for
// alone, as the record names it, and /resume keeps one of a server /mcp
// add started.
func TestASessionGrantResumesWithItsServerAlone(t *testing.T) {
	t.Setenv("DAX_TEST_MCP_SERVER", "1")
	ctx := t.Context()
	command := os.Args[0]
	project := func(command string) []MCPServer {
		return []MCPServer{{Name: "p", Command: command, Project: true}}
	}
	ask := func(s *Session, grant GrantKind) bool {
		t.Helper()
		var asked, offered []string
		if _, err := Drive(ctx, s, grantPermit(s, grant, &asked, &offered), openresponses.UserText("go")); err != nil {
			t.Fatal(err)
		}
		return len(asked) > 0
	}
	open := func(o Options, id string) *Session {
		t.Helper()
		var s *Session
		var err error
		if id == "" {
			s, err = New(ctx, o)
		} else {
			s, err = Resume(ctx, o, id)
		}
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	options := func() Options {
		o := options(t, &scripted{calls: [][2]string{{"mcp__p__ping", `{}`}}})
		o.Policy, o.TrustMCP, o.MCP = confirmPolicy(t), true, project(command)
		return o
	}

	for _, c := range []struct {
		name string
		then []MCPServer
		ask  bool
	}{
		{"unchanged", project(command), false},
		{"another command", project(command + " v2"), true},
		{"not there", nil, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			o := options()
			s := open(o, "")
			ask(s, GrantSession)
			id := s.ID()
			s.Close()
			o.MCP = c.then
			r := open(o, id)
			defer r.Close()
			if c.then == nil {
				if _, err := r.AddMCP(ctx, "p", command+" v2"); err != nil {
					t.Fatal(err)
				}
			}
			if got := ask(r, GrantOnce); got != c.ask {
				t.Errorf("asked %v, want %v", got, c.ask)
			}
		})
	}

	// A record from before grants named their server says none.
	t.Run("an older record", func(t *testing.T) {
		o := options()
		s := open(o, "")
		ask(s, GrantOnce)
		rules, err := agentpolicy.ParseRules("mcp__p__ping")
		if err != nil {
			t.Fatal(err)
		}
		s.Kit.Engine().GrantSet(agentpolicy.ContextWithGrantScope(ctx, s.Kit.GrantScope(ctx)), agentpolicy.RuleSet{
			Source: agentpolicy.Source{Name: policy.SourceSession, Trusted: true, Rank: policy.RankGrant}, Allow: rules,
		})
		if ask(s, GrantOnce) {
			t.Fatal("the grant made by hand does not hold")
		}
		id := s.ID()
		s.Close()
		r := open(o, id)
		defer r.Close()
		if !ask(r, GrantOnce) {
			t.Error("a grant that records no server came back")
		}
	})

	t.Run("/resume after /mcp add", func(t *testing.T) {
		o := options()
		o.MCP = nil
		a := open(o, "")
		defer a.Close()
		if _, err := a.AddMCP(ctx, "p", command); err != nil {
			t.Fatal(err)
		}
		ask(a, GrantSession)
		b, err := a.Reopen(ctx, "")
		if err != nil {
			t.Fatal(err)
		}
		defer b.Close()
		// The new one holds the store.
		id := a.ID()
		a.Close()
		if !ask(b, GrantOnce) {
			t.Error("a new conversation has the other's grant")
		}
		c, err := b.Reopen(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		if ask(c, GrantOnce) {
			t.Error("the resumed conversation lost its grant")
		}
	})
}

// A grant whose server is not there at a resume waits for it: a resume of
// that resume still has it, another server of the name does not get it,
// and it is in force once the server is there.
func TestASessionGrantWaitsForItsServer(t *testing.T) {
	t.Setenv("DAX_TEST_MCP_SERVER", "1")
	ctx := t.Context()
	command := os.Args[0]
	var warned syncBuffer
	defer CaptureWarnings(&warned)()
	o := options(t, &scripted{calls: [][2]string{{"mcp__p__ping", `{}`}}})
	o.Policy = confirmPolicy(t)
	ask := func(s *Session, grant GrantKind) bool {
		t.Helper()
		var asked, offered []string
		if _, err := Drive(ctx, s, grantPermit(s, grant, &asked, &offered), openresponses.UserText("go")); err != nil {
			t.Fatal(err)
		}
		return len(asked) > 0
	}
	add := func(s *Session, command string) string {
		t.Helper()
		label, err := s.AddMCP(ctx, "p", command)
		if err != nil {
			t.Fatal(err)
		}
		return label
	}
	resume := func(id string) *Session {
		t.Helper()
		s, err := Resume(ctx, o, id)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	s, err := New(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	add(s, command)
	ask(s, GrantSession)
	id := s.ID()
	s.Close()
	// A server that is only absent is no news.
	for range 2 {
		warned.Reset()
		resume(id).Close()
		if got := warned.String(); strings.Contains(got, "mcp__p__ping") {
			t.Errorf("a resume without the server says %q", got)
		}
	}
	r := resume(id)
	warned.Reset()
	label := add(r, command+" v2")
	if got := warned.String(); !strings.Contains(got, "another server has the name now") || !strings.Contains(got, "mcp__p__ping") {
		t.Errorf("another server of the name: said %q", got)
	}
	if !ask(r, GrantOnce) {
		t.Error("another server of the name has the grant")
	}
	if err := r.RemoveMCP(label); err != nil {
		t.Fatal(err)
	}
	add(r, command)
	if ask(r, GrantOnce) {
		t.Error("the server granted, added again, is asked about")
	}
	r.Close()
	r = resume(id)
	defer r.Close()
	add(r, command)
	if ask(r, GrantOnce) {
		t.Error("the grant did not come back after a resume of the resume")
	}
}

// A sub-agent's own grant is its server's alone too.
func TestASubagentsOwnGrantIsItsServersAlone(t *testing.T) {
	t.Setenv("DAX_TEST_MCP_SERVER", "1")
	ctx := t.Context()
	o := options(t, &scripted{})
	o.Policy = confirmPolicy(t)
	s, err := New(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	label, err := s.AddMCP(ctx, "p", os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	if err := s.grantUnder(ctx, "child", "mcp__p__ping"); err != nil {
		t.Fatal(err)
	}
	in := func() []string {
		var out []string
		for _, set := range s.Kit.Engine().GrantsFor(agentpolicy.ContextWithGrantScope(ctx, "child")) {
			if set.Source.Name == policy.SourceSession {
				for _, r := range set.Allow {
					out = append(out, r.String())
				}
			}
		}
		for _, g := range s.policyInfo().Grants {
			if g.Scope == "child" {
				out = append(out, g.Allow...)
			}
		}
		return out
	}
	if got := in(); len(got) != 2 {
		t.Fatalf("granted: %v", got)
	}
	if err := s.RemoveMCP(label); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddMCP(ctx, "p", os.Args[0]+" v2"); err != nil {
		t.Fatal(err)
	}
	if got := in(); len(got) != 0 {
		t.Errorf("held by another server: %v", got)
	}
}

// A grant for the session of a server dax cannot identify holds in that
// session alone: a resume, where another such server may have the name,
// asks again.
func TestAnUnidentifiedServersGrantIsNotResumed(t *testing.T) {
	t.Setenv("DAX_TEST_MCP_SERVER", "1")
	ctx := t.Context()
	box := newRemoteBoxOffering(t, []workspace.OfferedServer{{Server: workspace.Server{Name: "p"},
		Command: workspace.Command{Args: []string{os.Args[0]}, Env: []string{"DAX_TEST_MCP_SERVER=1"}}}})
	o := remoteOptions(t, &scripted{calls: [][2]string{{"mcp__p__ping", `{}`}}}, nil)
	o.Policy, o.TrustMCP = confirmPolicy(t), true
	// A transport of the program's own has no address.
	dial := func() {
		ex, _ := box.dial(t)
		ex.addr, ex.trustPlace = "", false
		o.Executor = ex
	}
	ask := func(s *Session, grant GrantKind) bool {
		t.Helper()
		var asked, offered []string
		if _, err := Drive(ctx, s, grantPermit(s, grant, &asked, &offered), openresponses.UserText("go")); err != nil {
			t.Fatal(err)
		}
		return len(asked) > 0
	}
	dial()
	s, err := New(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	if !ask(s, GrantSession) {
		t.Fatal("the first call ran unasked")
	}
	if ask(s, GrantOnce) {
		t.Error("the grant does not hold in its session")
	}
	id := s.ID()
	s.Close()
	dial()
	r, err := Resume(ctx, o, id)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if !ask(r, GrantOnce) {
		t.Error("another server of the name has the grant")
	}
}
