package a2a_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/openresponses"

	daxa2a "github.com/ChristopherDavenport/dax/ext/a2a"
)

// A folder let through on a made agent's question holds for the whole session:
// that agent, the main agent and an agent made later; nothing beside it.
func TestAFolderPassOnAMadeAgentsQuestion(t *testing.T) {
	t.Parallel()
	s, _, o := watched(t, &told{}, nil)
	for name, body := range map[string]string{
		"app/cfg/a-secret.txt": "alpha", "app/cfg/b-secret.txt": "bravo",
		"app/cfg/.env": "K=kilo", "app/c-secret.txt": "charlie",
	} {
		path := filepath.Join(o.Dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	asked, _ := asks(t, s)
	beginMain(t, s, daxa2a.CreateTool, makes("scout", "S", ""))
	first := beginMain(t, s, daxa2a.AgentSendTool, agentCall("scout", `bash {"command":"cat app/cfg/a-secret.txt"}`, ""))
	q := next(t, asked, "question")
	offer := s.QuestionOffer(t.Context(), q)
	if want := `reading files named "secret" in app/cfg/ and the folders under it`; offer.Words != want || offer.Saved {
		t.Fatalf("offered %+v, want %q", offer, want)
	}
	if err := s.GrantQuestion(t.Context(), q, offer.Rule); err != nil {
		t.Fatal(err)
	}
	if err := s.Reply(t.Context(), q.ID, agenttool.Answer{Action: agenttool.ActionAccept}); err != nil {
		t.Fatal(err)
	}
	if err := s.Agent().WaitForTasks(t.Context()); err != nil {
		t.Fatal(err)
	}
	if out := lateOf(s, first); !strings.Contains(out, "alpha") {
		t.Errorf("the call allowed = %q", out)
	}
	// None of these is asked about.
	quiet := func(what, out, want string) {
		t.Helper()
		if !strings.Contains(out, want) || len(asked) != 0 {
			t.Errorf("%s: %q, %d questions; want %q unasked", what, out, len(asked), want)
		}
	}
	_, out := tellMain(t, s, daxa2a.AgentSendTool, agentCall("scout", `bash {"command":"cat app/cfg/b-secret.txt"}`, ""))
	quiet("the agent that asked", out, "bravo")
	quiet("the main agent", beginMain(t, s, "read", `{"path":"app/cfg/b-secret.txt"}`), "bravo")
	beginMain(t, s, daxa2a.CreateTool, makes("later", "L", ""))
	_, out = tellMain(t, s, daxa2a.AgentSendTool, agentCall("later", `read {"path":"app/cfg/a-secret.txt"}`, ""))
	quiet("one made later", out, "alpha")

	// Beside it, and what another rule asks about there, is asked as before.
	for _, c := range []struct{ path, body string }{{"app/c-secret.txt", "charlie"}, {"app/cfg/.env", "kilo"}} {
		call := beginMain(t, s, daxa2a.AgentSendTool, agentCall("later", `read {"path":"`+c.path+`"}`, ""))
		q := next(t, asked, "question for "+c.path)
		if o := s.QuestionOffer(t.Context(), q); o.Words != "" && c.path == "app/cfg/.env" {
			t.Errorf("%s is offered %+v", c.path, o)
		}
		if err := s.Reply(t.Context(), q.ID, agenttool.Answer{Action: agenttool.ActionDecline}); err != nil {
			t.Fatal(err)
		}
		if err := s.Agent().WaitForTasks(t.Context()); err != nil {
			t.Fatal(err)
		}
		if out := lateOf(s, call); strings.Contains(out, c.body) {
			t.Errorf("%s was read: %q", c.path, out)
		}
		if out := beginMain(t, s, "read", `{"path":"`+c.path+`"}`); strings.Contains(out, c.body) {
			t.Errorf("the main agent read %s: %q", c.path, out)
		}
	}

	// A caller from outside has none of it.
	p, err := s.OpenPeer(t.Context(), "")
	if err != nil {
		t.Fatal(err)
	}
	a := agentturn.New(s.PeerConfig())
	ctx, detach, err := p.Attach(t.Context(), a, "A2A caller alice")
	if err != nil {
		t.Fatal(err)
	}
	defer detach()
	end, err := a.Prompt(ctx, openresponses.UserText(`read {"path":"app/cfg/a-secret.txt"}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(end.Pending) != 1 {
		t.Errorf("a caller's read of the folder passed: %d pending, want it asked", len(end.Pending))
	}
}

// One yes in a folder whose name has the word, a worktree's say, settles it:
// reads in three folders under it, by two made agents. A folder secrets are
// kept in below it asks on, as a .env does.
func TestOneYesSettlesAFolderNamedSo(t *testing.T) {
	t.Parallel()
	s, _, o := watched(t, &told{}, nil)
	const tree = ".worktrees/wsmcp-secrets"
	for name, body := range map[string]string{
		"a/x.yaml": "alpha", "b/c/y.json": "bravo", "d-secrets/e/z.txt": "charlie",
		"secrets/tok": "kilo", "a/.env": "K=lima",
	} {
		path := filepath.Join(o.Dir, filepath.FromSlash(tree+"/"+name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	read := func(name string) string { return `read {"path":"` + tree + "/" + name + `"}` }
	asked, _ := asks(t, s)
	beginMain(t, s, daxa2a.CreateTool, makes("scout", "S", ""))
	beginMain(t, s, daxa2a.CreateTool, makes("other", "O", ""))
	first := beginMain(t, s, daxa2a.AgentSendTool, agentCall("scout", read("a/x.yaml"), ""))
	q := next(t, asked, "question")
	offer := s.QuestionOffer(t.Context(), q)
	if want := "reading files in " + tree + "/ and the folders under it, except secrets/ folders"; offer.Words != want {
		t.Fatalf("offered %+v, want %q", offer, want)
	}
	if err := s.GrantQuestion(t.Context(), q, offer.Rule); err != nil {
		t.Fatal(err)
	}
	if err := s.Reply(t.Context(), q.ID, agenttool.Answer{Action: agenttool.ActionAccept}); err != nil {
		t.Fatal(err)
	}
	if err := s.Agent().WaitForTasks(t.Context()); err != nil {
		t.Fatal(err)
	}
	if out := lateOf(s, first); !strings.Contains(out, "alpha") {
		t.Errorf("the call allowed = %q", out)
	}
	for _, c := range []struct{ agent, name, body string }{
		{"scout", "b/c/y.json", "bravo"},
		{"other", "d-secrets/e/z.txt", "charlie"},
		{"other", "a/x.yaml", "alpha"},
	} {
		_, out := tellMain(t, s, daxa2a.AgentSendTool, agentCall(c.agent, read(c.name), ""))
		if !strings.Contains(out, c.body) || len(asked) != 0 {
			t.Errorf("%s reading %s: %q, %d questions; want it unasked", c.agent, c.name, out, len(asked))
		}
	}
	for _, c := range []struct{ name, body string }{{"secrets/tok", "kilo"}, {"a/.env", "lima"}} {
		call := beginMain(t, s, daxa2a.AgentSendTool, agentCall("other", read(c.name), ""))
		q := next(t, asked, "question for "+c.name)
		if err := s.Reply(t.Context(), q.ID, agenttool.Answer{Action: agenttool.ActionDecline}); err != nil {
			t.Fatal(err)
		}
		if err := s.Agent().WaitForTasks(t.Context()); err != nil {
			t.Fatal(err)
		}
		if out := lateOf(s, call); strings.Contains(out, c.body) {
			t.Errorf("%s was read: %q", c.name, out)
		}
	}
}
