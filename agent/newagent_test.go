package agent

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/ChristopherDavenport/agentkit"
	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agentturn/compact"
	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/internal/config"
)

// asked is main for the main agent and child for one it makes, whose requests
// it keeps, folds apart.
type asked struct {
	main  perPrompt
	child openresponses.Streamer

	mu    sync.Mutex
	sent  []openresponses.Request
	folds int
}

func (m *asked) CreateStream(ctx context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	if compact.IsFold(ctx) {
		m.mu.Lock()
		m.folds++
		m.mu.Unlock()
		return (&scripted{}).CreateStream(ctx, req, sink)
	}
	if !strings.Contains(req.Instructions, "You are a sub-agent of dax") {
		return m.main.CreateStream(ctx, req, sink)
	}
	m.mu.Lock()
	m.sent = append(m.sent, req)
	m.mu.Unlock()
	return m.child.CreateStream(ctx, req, sink)
}

// steps makes its calls one a request, whatever of them the request still holds.
type steps struct {
	calls [][2]string
	next  int
}

func (m *steps) CreateStream(ctx context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	if m.next == len(m.calls) {
		return (&scripted{}).CreateStream(ctx, req, sink)
	}
	m.next++
	return (&batched{calls: m.calls[m.next-1 : m.next]}).CreateStream(ctx, openresponses.Request{Model: req.Model}, sink)
}

// An agent the session makes folds its conversation at the session's budget, on
// its own record and naming it to the person, where it never did.
func TestAMadeAgentCompacts(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	var calls [][2]string
	for i := range 8 {
		calls = append(calls, bashCall(fmt.Sprintf("printf '%%04000d' %d", i)))
	}
	model := &asked{main: perPrompt{"go": askPeer("work")}, child: &steps{calls: calls}}
	o := withAgents(options(t, model), "")
	o.Compact = 4000
	var logs logLines
	o.Log = logs.log
	s := newSession(t, o)
	if _, err := drivePeers(ctx, s, Rules{}, openresponses.UserText("go")); err != nil {
		t.Fatal(err)
	}
	if model.folds == 0 || !strings.Contains(logs.all(), "[agent worker: compacted: ") {
		t.Errorf("%d folds; the person was told:\n%s", model.folds, logs.all())
	}
	count := func(id string) (n int) {
		sess, err := s.Kit.Recorder().Store().Open(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range sess.Entries() {
			if _, ok := e.(*agentsession.CompactionEntry); ok {
				n++
			}
		}
		return n
	}
	var spawn string
	for _, e := range s.Kit.Session().Entries() {
		if l, ok := e.(*agentsession.LinkEntry); ok && l.SpawnID != "" {
			spawn = l.SpawnID
		}
	}
	if got, main := count(agentsession.SpawnedSessionID(s.ID(), spawn)), count(s.ID()); got != model.folds || main != 0 {
		t.Errorf("%d folds on the agent's record and %d on the session's, want %d and none", got, main, model.folds)
	}
}

// Of the AGENTS.md files an agent the session makes reads the project's, those
// above the workspace's directory among them, and the user's own. The files
// agents_md_global names are the main agent's. A caller's agent reads the
// project's alone, and has neither the person's memory nor its tools.
func TestTheFilesAMadeAgentReads(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	model := &asked{main: perPrompt{"go": askPeer("work")}, child: &scripted{}}
	o := withAgents(options(t, model), "")
	repo := t.TempDir()
	o.Dir = filepath.Join(repo, "sub")
	setup := filepath.Join(o.UserDir, "setups", "lead.md")
	o.AgentsMDGlobal = []string{setup}
	for p, text := range map[string]string{
		filepath.Join(repo, ".git", "HEAD"):   "ref: refs/heads/main\n",
		filepath.Join(repo, "AGENTS.md"):      "REPO-RULE-otter\n",
		filepath.Join(o.Dir, "AGENTS.md"):     "SUB-RULE-badger\n",
		filepath.Join(o.UserDir, "AGENTS.md"): "PERSONAL-RULE-ostrich\n",
		setup:                                 "SETUP-RULE-heron\n",
	} {
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	var env extension.Env
	o.Extensions = append(slices.Clone(o.Extensions), extension.Extension{Name: "env",
		Kit: func(e extension.Env) ([]agentkit.Option, error) { env = e; return nil, nil }})
	s := newSession(t, o)
	if _, err := drivePeers(ctx, s, Rules{}, openresponses.UserText("go")); err != nil {
		t.Fatal(err)
	}
	if len(model.sent) == 0 {
		t.Fatal("the agent was asked nothing")
	}
	caller := env.AgentDefault(context.WithValue(ctx, peerKey{}, "A2A caller alice"))
	caller.Model = "echo"
	kit, err := env.NewAgent(ctx, caller, env.Tools())
	if err != nil {
		t.Fatal(err)
	}
	defer kit.Close()
	for _, tc := range []struct {
		who, text string
		not       []string
	}{
		{"the main agent", s.Agent().Config().Instructions, nil},
		{"a made agent", model.sent[0].Instructions, []string{"SETUP-RULE-heron"}},
		{"a caller's made agent", kit.Config().Instructions, []string{"SETUP-RULE-heron", "PERSONAL-RULE-ostrich"}},
	} {
		for _, rule := range []string{"SETUP-RULE-heron", "PERSONAL-RULE-ostrich", "REPO-RULE-otter", "SUB-RULE-badger"} {
			if got, want := strings.Count(tc.text, rule), 1; slices.Contains(tc.not, rule) && got != 0 || !slices.Contains(tc.not, rule) && got != want {
				t.Errorf("%s is told %s %d times", tc.who, rule, got)
			}
		}
	}
	if len(caller.Memory)+len(caller.MemoryRead) != 0 || slices.Contains(caller.Tools, "memory_search") {
		t.Errorf("a caller's agent has of the person's memory: %+v", caller)
	}
}

// A server is lent to a made agent under the name its tools are prefixed with,
// for every name the config takes, those with a dash or an underscore in it, and
// a made workspace's. A name whose prefix could be another server's is not one.
func TestAServerIsLentUnderTheNameOfItsTools(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	o := options(t, &scripted{})
	names := []string{"p", "a-b", "a_b", "A1", "a-", "a_b_c", "a--b"}
	for _, n := range names {
		o.MCP = append(o.MCP, MCPServer{Name: n, Command: testServer(), Host: true})
	}
	var env extension.Env
	o.Extensions = append(slices.Clone(o.Extensions), extension.Extension{Name: "env",
		Kit: func(e extension.Env) ([]agentkit.Option, error) { env = e; return nil, nil }})
	newSession(t, o)
	for _, n := range names {
		tool := "mcp__" + n + "__ping"
		tl, ok := env.Tool(tool)
		if !ok {
			t.Fatalf("the session has no %s", tool)
		}
		kit, err := env.NewAgent(ctx, agentkit.Definition{Name: "a", Model: "echo", Tools: []string{tool}}, append(env.Tools(), tl))
		if err != nil {
			t.Errorf("%s: %v", n, err)
			continue
		}
		var has []string
		for _, h := range kit.Tools() {
			has = append(has, h.Name+" of "+h.Source)
		}
		if !slices.Equal(has, []string{tool + " of mcp:" + n}) {
			t.Errorf("%s: the agent has %q, want its ping alone, of the server", n, has)
		}
		kit.Close()
		if _, ok := env.Tool(tool); !ok {
			t.Errorf("%s: closing the agent's kit closed the session's server", n)
		}
	}
	for _, n := range []string{"a__b", "_a", "a_", "a__"} {
		if config.CheckMCPName(n) == nil {
			t.Errorf("the config takes a server called %s, whose tools no agent can be given", n)
		}
	}
}
