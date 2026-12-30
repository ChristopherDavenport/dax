package workspaces_test

// The three tools over a fake maker: each connection is an in-memory MCP server, and the
// calls on its place are recorded. The session is a real one.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agentkit"
	"github.com/ChristopherDavenport/agenttool"
	mcpclient "github.com/ChristopherDavenport/agenttool/mcpclient"
	workspace "github.com/ChristopherDavenport/agentworkspace"
	"github.com/ChristopherDavenport/openresponses/echo"
	wsbox "github.com/ChristopherDavenport/workspace-mcp/box"
	"github.com/ChristopherDavenport/workspace-mcp/connect"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/ChristopherDavenport/dax/agent"
	"github.com/ChristopherDavenport/dax/ext/toolsearch"
	"github.com/ChristopherDavenport/dax/ext/workspaces"
	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/policy"
)

type fakeMaker struct {
	mu    sync.Mutex
	n     int
	calls []string
	// fail is the error of the next call of a verb, and during runs inside it.
	fail   map[string]error
	during map[string]func()
	// kind is the descriptor's of a place made, "" for a container.
	kind string
	most int
	// noGroups is a host config that allows none.
	noGroups bool
	// ended are the places whose connection the server saw end.
	ended []string
}

func (m *fakeMaker) do(verb, call string) error {
	m.mu.Lock()
	m.calls = append(m.calls, call)
	err, during := m.fail[verb], m.during[verb]
	delete(m.fail, verb)
	delete(m.during, verb)
	m.mu.Unlock()
	if during != nil {
		during()
	}
	return err
}

func (m *fakeMaker) said() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.calls)
}

func (m *fakeMaker) Own() (workspaces.Place, string) { return nil, "" }

func (m *fakeMaker) Limits() (int, string, bool) {
	if m.most == 0 {
		return 8, "with no network", !m.noGroups
	}
	return m.most, "with no network", !m.noGroups
}

func (m *fakeMaker) Open(ctx context.Context) (workspaces.Link, error) {
	m.mu.Lock()
	m.n++
	p := &fakePlace{m: m, id: fmt.Sprintf("p%d", m.n)}
	m.mu.Unlock()
	srv := mcp.NewServer(&mcp.Implementation{Name: "box", Version: "1"}, nil)
	for _, name := range []string{"bash", "make", "return"} {
		mcp.AddTool(srv, &mcp.Tool{Name: name, Description: name}, func(context.Context, *mcp.CallToolRequest, struct{}) (*mcp.CallToolResult, any, error) {
			return &mcp.CallToolResult{}, nil, nil
		})
	}
	st, ct := mcp.NewInMemoryTransports()
	ss, err := srv.Connect(context.WithoutCancel(ctx), st, nil)
	if err != nil {
		return workspaces.Link{}, err
	}
	go func() {
		_ = ss.Wait()
		m.mu.Lock()
		defer m.mu.Unlock()
		m.ended = append(m.ended, p.id)
	}()
	return workspaces.Link{Transport: ct, Bind: func(context.Context, *mcpclient.Remote) workspaces.Place { return p }}, nil
}

type fakePlace struct {
	m  *fakeMaker
	id string
	// copied says it was derived, so that its return holds its work.
	copied bool
}

func (p *fakePlace) made() connect.BoxPlace {
	kind := p.m.kind
	if kind == "" {
		kind = workspace.KindContainer
	}
	return connect.BoxPlace{Made: workspace.Made{ID: p.id, Descriptor: workspace.Descriptor{Kind: kind},
		Repos: []workspace.Repo{{Path: ".", Head: "abcdef0123456789", Branch: "main"}},
		Notes: append([]string{".env is not in the place: it looks like a secret"}, make([]string, 20)...),
		Place: workspace.Place{Network: &workspace.Network{Source: workspace.SourceMade, Mode: workspace.NetworkNone}}}}
}

// in is a group a place was asked for, in words, "" for none.
func in(group, member string) string {
	if group == "" && member == "" {
		return ""
	}
	return " in " + group + " as " + member
}

func (p *fakePlace) Make(_ context.Context, o connect.BoxMake) (connect.BoxPlace, error) {
	if err := p.m.do("make", "make "+p.id+in(o.Group, o.Member)); err != nil {
		return connect.BoxPlace{}, err
	}
	return p.made(), nil
}

func (p *fakePlace) Derive(_ context.Context, o connect.BoxDerive) (connect.BoxPlace, error) {
	p.copied = true
	if err := p.m.do("derive", "derive "+p.id+" from "+o.From+in(o.Group, o.Member)); err != nil {
		return connect.BoxPlace{}, err
	}
	return p.made(), nil
}

func (p *fakePlace) returned() connect.BoxReturned {
	repo := workspace.ReturnedRepo{Path: ".", Branch: "workspace/" + p.id + "/main", Head: "0123456789abcdef", Commits: 1}
	if p.copied {
		repo = workspace.ReturnedRepo{Path: ".", Head: "0123456789abcdef", Held: true}
	}
	return connect.BoxReturned{Returned: workspace.Returned{Repos: []workspace.ReturnedRepo{repo}}}
}

func (p *fakePlace) Return(context.Context) (connect.BoxReturned, error) {
	if err := p.m.do("return", "return "+p.id); err != nil {
		return connect.BoxReturned{}, err
	}
	return p.returned(), nil
}

func (p *fakePlace) Abandon(context.Context) (connect.BoxReturned, error) {
	kept := connect.BoxReturned{Returned: workspace.Returned{Repos: []workspace.ReturnedRepo{{Path: ".", Err: "dropped", Bundle: "/kept/" + p.id}}}}
	return kept, p.m.do("abandon", "abandon "+p.id)
}

func (p *fakePlace) Bring(_ context.Context, from, as string) (workspace.Brought, error) {
	if err := p.m.do("bring", "bring into "+p.id+" from "+from+" as "+as); err != nil {
		return workspace.Brought{}, err
	}
	return workspace.Brought{Repos: []workspace.BroughtRepo{{Path: ".", Refs: []workspace.BroughtRef{{Name: "refs/heads/brought/" + as + "/main", OID: "fedcba9876543210"}}}}}, nil
}

func (p *fakePlace) Land(_ context.Context, id string) (connect.BoxReturned, error) {
	if err := p.m.do("land", "land "+id); err != nil {
		return connect.BoxReturned{Returned: workspace.Returned{Repos: []workspace.ReturnedRepo{{Path: ".", Err: "conflict"}}}}, err
	}
	return connect.BoxReturned{Returned: workspace.Returned{Repos: []workspace.ReturnedRepo{{Path: ".", Branch: "workspace/" + id + "/main", Head: "0123456789abcdef", Commits: 1}}}}, nil
}

func (p *fakePlace) Drop(_ context.Context, id string) (workspace.Dropped, error) {
	return workspace.Dropped{}, p.m.do("drop", "drop "+id)
}

// coded is a refusal of the box's with its code.
type coded struct{ code string }

func (c coded) Error() string  { return "the box says " + c.code }
func (c coded) Reason() string { return c.code }

func session(t *testing.T, m *fakeMaker, log func(string, ...any), more ...extension.Extension) *agent.Session {
	t.Helper()
	base := t.TempDir()
	s, err := agent.New(t.Context(), agent.Options{
		Model: "echo", Streamer: &echo.Adapter{}, Dir: base, WorkspaceName: "here",
		Root: filepath.Join(base, "sessions"), UserDir: filepath.Join(base, "user"),
		MCPTrustFile: filepath.Join(base, "user", "mcp-trust.json"), Log: log,
		Policy:     &policy.Settings{Builtin: true, Fallback: "ask"},
		Extensions: append([]extension.Extension{workspaces.New(m)}, more...),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

// call runs one of the three tools as the main agent's call would once allowed.
func call(t *testing.T, ctx context.Context, s *agent.Session, tool, args string) (string, error) {
	tl, ok := s.Kit.LookupTool(tool)
	if !ok {
		t.Errorf("no tool %s", tool)
		return "", errors.New("no tool")
	}
	res, err := tl.Execute(ctx, agenttool.Call{ID: "c", Args: json.RawMessage(args)})
	return res.Output.Text, err
}

func has(s *agent.Session, prefix string) bool {
	return slices.ContainsFunc(s.Kit.MCPServers(), func(m agentkit.MCPServer) bool { return strings.HasPrefix(m.Remote.Name(""), prefix) })
}

// Each case is what the main agent calls, in order, and what the maker is asked for.
func TestWorkspaces(t *testing.T) {
	t.Parallel()
	type step struct {
		tool, args string
		// fail has the maker's next call of verb fail with err.
		verb string
		err  error
		// want are parts of the answer, or of the error when the call fails.
		want   []string
		absent string
		fails  bool
	}
	create := func(args string, want ...string) step {
		return step{tool: "workspace_create", args: args, want: want}
	}
	closing := func(args string, want ...string) step {
		return step{tool: "workspace_close", args: args, want: want}
	}
	refused := func(s step) step { s.fails = true; return s }
	failing := func(verb string, err error, s step) step { s.verb, s.err, s.fails = verb, err, true; return s }
	list := func(absent string, want ...string) step {
		return step{tool: "workspaces", args: `{}`, want: want, absent: absent}
	}
	boom := errors.New("boom")
	for _, c := range []struct {
		name  string
		most  int
		steps []step
		calls []string
	}{
		{name: "made from the directory and closed, the branch named", steps: []step{
			create(`{"name":"w"}`, "Workspace w is made, a copy of the directory dax was started in, on here", ". at abcdef012345 main", "- .env is not in the place: it looks like a secret", "- and 1 more notes", "mcp__w__bash", "ignored files too, but for those whose names look like a secret's. Ignored files do not come back", "workspace_close brings the work back", "Network [made]: none"),
			list("", "- here: the session's own", "- w: a copy of the directory dax was started in, on here; its tools are mcp__w__*; no network"),
			closing(`{"name":"w"}`, "Workspace w is closed", "landed on workspace/p1/main"),
			list("- w:", "- here"),
		}, calls: []string{"make p1", "return p1"}},
		{name: "this machine by its name is the directory", steps: []step{
			create(`{"name":"w","from":"here"}`, "a copy of the directory"),
		}, calls: []string{"make p1"}},
		{name: "a copy is brought into its source", steps: []step{
			create(`{"name":"a"}`),
			create(`{"name":"b","from":"a"}`, "a copy of the workspace a", "not its ignored files"),
			closing(`{"name":"b"}`, ".: held at 0123456789ab", "brought into the workspace a", "refs/heads/brought/b/main at fedcba987654"),
			list("- b:", "- a:"),
		}, calls: []string{"make p1", "derive p2 from p1", "return p2", "bring into p1 from p2 as b"}},
		{name: "the source closed first, so the copy lands in the directory", steps: []step{
			create(`{"name":"a"}`),
			create(`{"name":"b","from":"a"}`),
			closing(`{"name":"a"}`),
			closing(`{"name":"b"}`, "the workspace a is closed, so its work went to the directory", "landed on"),
		}, calls: []string{"make p1", "derive p2 from p1", "return p1", "return p2", "land p2"}},
		{name: "a failed make leaves nothing", steps: []step{
			failing("make", boom, create(`{"name":"w"}`, "no workspace could be made of the directory", "boom")),
			list("- w:", "- here"),
			refused(closing(`{"name":"w"}`, `no workspace "w"`)),
			create(`{"name":"w"}`, "is made"),
		}, calls: []string{"make p1", "make p2"}},
		{name: "a return that fails is closed again", steps: []step{
			create(`{"name":"w"}`),
			failing("return", boom, closing(`{"name":"w"}`, "w is not closed: boom\nIts tools have ended and its work is held: close it again")),
			list("returned", "- w:"),
			closing(`{"name":"w"}`, "is closed"),
		}, calls: []string{"make p1", "return p1", "return p1"}},
		{name: "only the bring fails: the work is held and brought by the next close, with no second return", steps: []step{
			create(`{"name":"a"}`),
			create(`{"name":"b","from":"a"}`),
			failing("bring", boom, closing(`{"name":"b"}`, "b is returned and its work is held", "boom", "a branch brought/b/... is already in the workspace a, merge, rename or delete it there first, or close a and this work lands in the directory instead")),
			list("", "- b:", "returned, its work not yet brought back: workspace_close it again"),
			refused(create(`{"name":"c","from":"b"}`, `no workspace "b"`)),
			closing(`{"name":"b"}`, "brought into the workspace a"),
		}, calls: []string{"make p1", "derive p2 from p1", "return p2", "bring into p1 from p2 as b", "bring into p1 from p2 as b"}},
		{name: "a name is used once", steps: []step{
			create(`{"name":"w"}`),
			closing(`{"name":"w"}`, "is closed"),
			refused(create(`{"name":"w"}`, "the name w cannot be used: choose another")),
		}, calls: []string{"make p1", "return p1"}},
		{name: "drop_work abandons", steps: []step{
			create(`{"name":"w"}`),
			closing(`{"name":"w","drop_work":true}`, "its work is dropped", "bundle kept at /kept/p1"),
			list("- w:", "- here"),
		}, calls: []string{"make p1", "abandon p1"}},
		{name: "drop_work of one already returned drops the held place", steps: []step{
			create(`{"name":"a"}`),
			create(`{"name":"b","from":"a"}`),
			failing("bring", boom, closing(`{"name":"b"}`)),
			closing(`{"name":"b","drop_work":true}`, "dropped"),
		}, calls: []string{"make p1", "derive p2 from p1", "return p2", "bring into p1 from p2 as b", "drop p2"}},
		{name: "a landing that fails says what it did", steps: []step{
			create(`{"name":"a"}`),
			create(`{"name":"b","from":"a"}`),
			closing(`{"name":"a"}`),
			failing("land", boom, closing(`{"name":"b"}`, "boom", "not landed: conflict")),
		}, calls: []string{"make p1", "derive p2 from p1", "return p1", "return p2", "land p2"}},
		{name: "a held place that is gone was ended by an earlier call, so the next close closes it", steps: []step{
			create(`{"name":"a"}`),
			create(`{"name":"b","from":"a"}`),
			create(`{"name":"c","from":"a"}`),
			failing("bring", boom, closing(`{"name":"b"}`)),
			func() step {
				s := closing(`{"name":"b"}`, "b is closed: the box holds its place no more")
				s.verb, s.err = "bring", coded{wsbox.ReasonGone}
				return s
			}(),
			failing("bring", boom, closing(`{"name":"c"}`)),
			func() step {
				s := closing(`{"name":"c","drop_work":true}`, "c is closed: the box holds its place no more")
				s.verb, s.err = "drop", coded{wsbox.ReasonGone}
				return s
			}(),
			list("- b:", "- a:"),
		}, calls: []string{"make p1", "derive p2 from p1", "derive p3 from p1",
			"return p2", "bring into p1 from p2 as b", "bring into p1 from p2 as b",
			"return p3", "bring into p1 from p3 as c", "drop p3"}},
		{name: "at most as many as the box allows", most: 1, steps: []step{
			create(`{"name":"a"}`),
			refused(create(`{"name":"b"}`, "at most 1 workspaces may be open at once: one has to be closed first")),
			closing(`{"name":"a"}`),
			create(`{"name":"b"}`),
		}, calls: []string{"make p1", "return p1", "make p2"}},
		{name: "a group is joined under the workspace's name, by one made and one copied", steps: []step{
			create(`{"name":"web","group":"site"}`),
			create(`{"name":"client","from":"web","group":"site"}`),
			create(`{"name":"alone","from":"web"}`),
			list("alone.internal", "web.internal in the group site", "client.internal in the group site"),
			failing("make", errors.New("the group \"site\" already has a member"), create(`{"name":"x","group":"site"}`, "already has a member")),
		}, calls: []string{"make p1 in site as web", "derive p2 from p1 in site as client", "derive p3 from p1", "make p4 in site as x"}},
		{name: "names", steps: []step{
			refused(create(`{"name":"here"}`, "the name here cannot be used: choose another")),
			create(`{"name":"a"}`),
			refused(create(`{"name":"a"}`, "the name a cannot be used: choose another")),
			refused(create(`{"name":"b","from":"nothing"}`, `no workspace "nothing": workspaces lists those there are`)),
			refused(closing(`{"name":"nothing"}`, `no workspace "nothing"`)),
			refused(create(`{"name":"B_2"}`, "use lowercase letters")),
			list("- B_2:", "- a:"),
		}, calls: []string{"make p1"}},
		{name: "refusals in plain words", steps: []step{
			failing("make", coded{wsbox.ReasonCap}, create(`{"name":"a"}`, "as many places are in use as may be")),
			create(`{"name":"a"}`),
			failing("derive", coded{wsbox.ReasonNotDerivable}, create(`{"name":"b","from":"a"}`, "submodules or nested repositories, in mode rw")),
			failing("make", errors.New("vendor/x: a submodule"), create(`{"name":"b"}`, "submodules or nested repositories cannot be copied", "vendor/x")),
		}, calls: []string{"make p1", "make p2", "derive p3 from p2", "make p4"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			m := &fakeMaker{most: c.most, fail: map[string]error{}}
			s := session(t, m, nil)
			for i, st := range c.steps {
				if st.verb != "" {
					m.fail[st.verb] = st.err
				}
				out, err := call(t, t.Context(), s, st.tool, st.args)
				if (err != nil) != st.fails {
					t.Fatalf("step %d, %s %s: %q, %v", i, st.tool, st.args, out, err)
				}
				if err != nil {
					out = err.Error()
				}
				for _, w := range st.want {
					if !strings.Contains(out, w) {
						t.Errorf("step %d, %s %s: no %q in %q", i, st.tool, st.args, w, out)
					}
				}
				if st.absent != "" && strings.Contains(out, st.absent) {
					t.Errorf("step %d, %s: %q in %q", i, st.tool, st.absent, out)
				}
				if st.tool == "workspace_create" && !st.fails && (strings.Contains(out, "mcp__w__make") || strings.Contains(out, "mcp__a__return")) {
					t.Errorf("step %d names a harness tool: %q", i, out)
				}
			}
			if got := m.said(); !slices.Equal(got, c.calls) {
				t.Errorf("the maker was asked %q, want %q", got, c.calls)
			}
		})
	}
}

// With dax-toolsearch, a workspace's tools may be held back, and the answer says how
// to load them.
func TestTheAnswerSaysHowToLoadHeldTools(t *testing.T) {
	t.Parallel()
	for _, search := range []bool{false, true} {
		var more []extension.Extension
		if search {
			more = append(more, toolsearch.New())
		}
		s := session(t, &fakeMaker{}, nil, more...)
		out, err := call(t, t.Context(), s, "workspace_create", `{"name":"w"}`)
		if err != nil || strings.Contains(out, "load with tool_search any that are not offered") != search {
			t.Errorf("with tool_search %v: %q, %v", search, out, err)
		}
	}
}

// What the maker made that is no container is not used, and nothing stays joined: its
// tools would have run unasked.
func TestAPlaceThatIsNoContainerIsNotJoined(t *testing.T) {
	t.Parallel()
	m := &fakeMaker{kind: workspace.KindLocal}
	s := session(t, m, nil)
	_, err := call(t, t.Context(), s, "workspace_create", `{"name":"w"}`)
	if err == nil || !strings.Contains(err.Error(), "not a container") {
		t.Fatalf("create: %v", err)
	}
	if has(s, "mcp__w__") || len(s.Info().MCP) != 0 || len(s.Info().Policy.Grants) != 0 {
		t.Errorf("left joined: %+v, %+v", s.Info().MCP, s.Info().Policy.Grants)
	}
	if out, err := call(t, t.Context(), s, "workspaces", `{}`); err != nil || strings.Contains(out, "- w:") {
		t.Errorf("listed: %q, %v", out, err)
	}
}

// waits fails t when done closes within a moment, as it would with no lock in the way.
func waits(t *testing.T, done <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-done:
		t.Errorf("%s did not wait", what)
	case <-time.After(100 * time.Millisecond):
	}
}

// Two closes of one workspace: the second waits for the first, then finds it gone.
func TestTwoClosesAtOnce(t *testing.T) {
	t.Parallel()
	m := &fakeMaker{during: map[string]func(){}}
	s := session(t, m, nil)
	if _, err := call(t, t.Context(), s, "workspace_create", `{"name":"w"}`); err != nil {
		t.Fatal(err)
	}
	inside, release, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
	m.during["return"] = func() { close(inside); <-release }
	var first, second error
	var wg sync.WaitGroup
	wg.Go(func() { _, first = call(t, t.Context(), s, "workspace_close", `{"name":"w"}`) })
	<-inside
	wg.Go(func() {
		defer close(done)
		_, second = call(t, t.Context(), s, "workspace_close", `{"name":"w"}`)
	})
	waits(t, done, "the second close")
	close(release)
	wg.Wait()
	if first != nil || second == nil || !strings.Contains(second.Error(), `no workspace "w"`) {
		t.Errorf("the closes: %v, %v", first, second)
	}
	if got := m.said(); !slices.Equal(got, []string{"make p1", "return p1"}) {
		t.Errorf("asked %q", got)
	}
}

// A source is not closed while its copy is being brought into it.
func TestASourceClosedWhileItsCopyIsBrought(t *testing.T) {
	t.Parallel()
	m := &fakeMaker{during: map[string]func(){}}
	s := session(t, m, nil)
	for _, args := range []string{`{"name":"a"}`, `{"name":"b","from":"a"}`} {
		if _, err := call(t, t.Context(), s, "workspace_create", args); err != nil {
			t.Fatal(err)
		}
	}
	inside, release, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
	m.during["bring"] = func() { close(inside); <-release }
	var copyErr, sourceErr error
	var wg sync.WaitGroup
	wg.Go(func() { _, copyErr = call(t, t.Context(), s, "workspace_close", `{"name":"b"}`) })
	<-inside
	wg.Go(func() {
		defer close(done)
		_, sourceErr = call(t, t.Context(), s, "workspace_close", `{"name":"a"}`)
	})
	waits(t, done, "the source's close")
	close(release)
	wg.Wait()
	if copyErr != nil || sourceErr != nil {
		t.Errorf("the closes: %v, %v", copyErr, sourceErr)
	}
	if got, want := m.said(), []string{"make p1", "derive p2 from p1", "return p2", "bring into p1 from p2 as b", "return p1"}; !slices.Equal(got, want) {
		t.Errorf("asked %q, want %q", got, want)
	}
}

// /new with one open: the old session's close ends its connection and no more, and says
// what is left; the new session has none.
func TestANewSessionLeavesAWorkspaceOpen(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	var logged []string
	m := &fakeMaker{}
	s := session(t, m, func(format string, args ...any) {
		mu.Lock()
		defer mu.Unlock()
		logged = append(logged, fmt.Sprintf(format, args...))
	})
	if _, err := call(t, t.Context(), s, "workspace_create", `{"name":"w"}`); err != nil {
		t.Fatal(err)
	}
	n, err := s.Reopen(t.Context(), "")
	if err != nil {
		t.Fatal(err)
	}
	defer n.Close()
	s.Close()
	if out, err := call(t, t.Context(), n, "workspaces", `{}`); err != nil || strings.Contains(out, "- w:") {
		t.Errorf("the new session lists %q, %v", out, err)
	}
	ended := func() []string {
		m.mu.Lock()
		defer m.mu.Unlock()
		return slices.Clone(m.ended)
	}
	for deadline := time.Now().Add(time.Minute); len(ended()) == 0 && time.Now().Before(deadline); {
		time.Sleep(10 * time.Millisecond)
	}
	if got := ended(); !slices.Equal(got, []string{"p1"}) {
		t.Errorf("connections ended: %v", got)
	}
	if got := m.said(); !slices.Equal(got, []string{"make p1"}) {
		t.Errorf("the close asked for %q", got)
	}
	mu.Lock()
	defer mu.Unlock()
	if said := strings.Join(logged, "\n"); !strings.Contains(said, "workspaces left open: w.") {
		t.Errorf("said %q", said)
	}
}

// A name is used once in a session, and /new and /resume each start one that has used
// none.
func TestANameIsFreeInANewSession(t *testing.T) {
	t.Parallel()
	s := session(t, &fakeMaker{}, nil)
	once := func(s *agent.Session) {
		t.Helper()
		if _, err := call(t, t.Context(), s, "workspace_create", `{"name":"w"}`); err != nil {
			t.Fatal(err)
		}
		if _, err := call(t, t.Context(), s, "workspace_close", `{"name":"w"}`); err != nil {
			t.Fatal(err)
		}
		if out, err := call(t, t.Context(), s, "workspace_create", `{"name":"w"}`); err == nil {
			t.Errorf("a second w was made: %q", out)
		}
	}
	once(s)
	first := s.ID()
	for _, id := range []string{"", first} {
		n, err := s.Reopen(t.Context(), id)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { n.Close() })
		s.Close()
		s = n
		once(s)
	}
}
