package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/ChristopherDavenport/agentkit"
	"github.com/ChristopherDavenport/agentpolicy"
	"github.com/ChristopherDavenport/agenttool"
	mcpclient "github.com/ChristopherDavenport/agenttool/mcpclient"
	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/openresponses"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/ChristopherDavenport/dax/ext/toolsearch"
	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/policy"
)

// madeTools are the tools a fake workspace's server has.
var madeTools = []string{"bash", "read", "write", "fetch"}

// fakeWorkspace is the server of made workspaces, in this process: it keeps the calls that
// ran.
type fakeWorkspace struct {
	mu  sync.Mutex
	ran []string
	// caps is what the client of the last call said it takes.
	caps *mcp.ClientCapabilities
}

func (f *fakeWorkspace) calls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.ran)
}

func (f *fakeWorkspace) transport(t *testing.T) mcp.Transport {
	t.Helper()
	srv := mcp.NewServer(&mcp.Implementation{Name: "ws", Version: "1"}, nil)
	for _, name := range madeTools {
		// read and bash say they only look.
		mcp.AddTool(srv, &mcp.Tool{Name: name, Description: name, Annotations: &mcp.ToolAnnotations{ReadOnlyHint: name == "read" || name == "bash"}},
			func(_ context.Context, req *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, any, error) {
				f.mu.Lock()
				defer f.mu.Unlock()
				f.ran = append(f.ran, name)
				if p := req.Session.InitializeParams(); p != nil {
					f.caps = p.Capabilities
				}
				return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: name + " ran"}}}, nil, nil
			})
	}
	st, ct := mcp.NewInMemoryTransports()
	ss, err := srv.Connect(context.Background(), st, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ss.Close() })
	return ct
}

// spec is the workspace name, whose make answers the place id.
func (f *fakeWorkspace) spec(t *testing.T, name, id string) extension.NewWorkspace {
	t.Helper()
	return extension.NewWorkspace{Name: name, Transport: f.transport(t),
		Make: func(context.Context, *mcpclient.Remote) (extension.Joined, error) {
			return extension.Joined{ID: id}, nil
		}}
}

func joinMade(ctx context.Context, s *Session, w extension.NewWorkspace) error {
	return (&sessionEnv{s: s}).Workspaces().Join(ctx, w)
}

func join(t *testing.T, s *Session, w extension.NewWorkspace) {
	t.Helper()
	if err := joinMade(t.Context(), s, w); err != nil {
		t.Fatal(err)
	}
}

func leave(s *Session, name string) error { return (&sessionEnv{s: s}).Workspaces().Leave(name) }

func sessionGrants(s *Session) []string {
	var out []string
	for _, g := range s.policyInfo().Grants {
		if g.Source == policy.SourceSession {
			out = append(out, g.Allow...)
		}
	}
	return out
}

// serverTool is the tool called name of a server the kit holds.
func serverTool(s *Session, name string) (agenttool.Tool, bool) {
	for _, m := range s.Kit.MCPServers() {
		for _, tl := range m.Remote.Tools() {
			if tl.Name() == name {
				return tl, true
			}
		}
	}
	return nil, false
}

// decides is what the engine says of a call of the tool called name in the person's
// conversation, under its grant scope.
func decides(t *testing.T, s *Session, name string) agentturn.ToolAction {
	t.Helper()
	tl, ok := serverTool(s, name)
	if !ok {
		t.Fatalf("no tool %s in %v", name, toolNames(s))
	}
	ctx := agentpolicy.ContextWithGrantScope(t.Context(), s.Kit.GrantScope(context.Background()))
	v, err := s.Kit.Engine().Would(ctx, agentturn.ToolCallInfo{
		Call: &openresponses.FunctionCall{Name: name, Arguments: `{}`}, Tool: tl, Args: json.RawMessage(`{}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	return v.Action
}

func newSession(t *testing.T, o Options) *Session {
	t.Helper()
	s, err := New(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

// The three callers of the common join: /mcp add, an editor and a workspace made in the
// session. Each takes a name no other has, refuses in its own words, is known by who
// declared it, and leaves nothing under its name when it goes.
func TestEveryCallerOfTheJoin(t *testing.T) {
	command := testServer()
	for _, c := range []struct {
		name      string
		join      func(*testing.T, *Session, string) (string, error)
		tool      string
		placement Placement
		origin    string
	}{
		{"/mcp add", func(t *testing.T, s *Session, name string) (string, error) {
			return s.AddMCP(t.Context(), name, command)
		},
			"ping", PlacedWorkspace, originAdd},
		{"an editor's", func(t *testing.T, s *Session, name string) (string, error) {
			return s.AddEditorMCP(t.Context(), name, os.Args[0], []string{testServerArg}, nil)
		}, "ping", PlacedHost, originEditor},
		{"a made workspace", func(t *testing.T, s *Session, name string) (string, error) {
			return "", joinMade(t.Context(), s, (&fakeWorkspace{}).spec(t, name, "p1"))
		}, "bash", PlacedMade, originWorkspace},
	} {
		t.Run(c.name, func(t *testing.T) {
			var warned syncBuffer
			defer CaptureWarnings(&warned)()
			o := options(t, &scripted{})
			o.Policy = confirmPolicy(t)
			o.MCP = []MCPServer{{Name: "cfg", Command: command, Host: true}}
			s := newSession(t, o)
			const configured = "mcp cfg: the configured server cfg offers tools under that name; pick another"
			if _, err := c.join(t, s, "cfg"); err == nil || err.Error() != configured {
				t.Errorf("a configured server's name: %v, want %q", err, configured)
			}
			label, err := c.join(t, s, "w")
			if err != nil {
				t.Fatal(err)
			}
			tool := "mcp__w__" + c.tool
			if !slices.Contains(toolNames(s), tool) {
				t.Fatalf("no %s in %v", tool, toolNames(s))
			}
			made := c.placement == PlacedMade
			i := slices.IndexFunc(s.Info().MCP, func(m MCPServerInfo) bool { return m.Name == "w" })
			if i < 0 {
				t.Fatalf("not listed: %+v", s.Info().MCP)
			}
			info := s.Info().MCP[i]
			if info.Placement != c.placement || info.Added != label || (label == "") != made {
				t.Errorf("listed %+v, label %q", info, label)
			}
			if id := s.identities()["w"]; id == nil || id.Origin != c.origin || (id.Place != "") != made {
				t.Errorf("known as %+v", id)
			}
			// The name is one server's, whoever asks for it next.
			if _, err := s.AddMCP(t.Context(), "w", command); err == nil {
				t.Error("/mcp add took the name")
			}
			if _, err := s.AddEditorMCP(t.Context(), "w", os.Args[0], []string{testServerArg}, nil); err == nil {
				t.Error("an editor took the name")
			}
			if err := joinMade(t.Context(), s, (&fakeWorkspace{}).spec(t, "w", "p2")); err == nil {
				t.Error("a workspace took the name")
			}
			if !slices.Contains(toolNames(s), tool) {
				t.Errorf("the refusals took %s away", tool)
			}
			// What is kept under the name goes with the server.
			held, ok := serverTool(s, tool)
			if !ok {
				t.Fatal("no tool")
			}
			s.serversMu.Lock()
			s.hold("w", []agenttool.Tool{held})
			if s.deferred == nil {
				s.deferred = map[string]bool{}
			}
			s.deferred["w"] = true
			s.serversMu.Unlock()
			if made {
				// /mcp remove is not offered it, and does not take its label.
				kit := s.Kit.MCPServers()
				at := slices.IndexFunc(kit, func(m agentkit.MCPServer) bool { return m.Remote.Name("") == "mcp__w__" })
				if at < 0 {
					t.Fatalf("the kit holds %+v", kit)
				}
				if err := s.RemoveMCP(kit[at].Label); err == nil || !strings.Contains(err.Error(), "is the workspace w, made in this session") {
					t.Errorf("RemoveMCP of a made workspace: %v", err)
				}
				if !slices.Contains(toolNames(s), tool) {
					t.Error("RemoveMCP took its tools")
				}
				if err := leave(s, "w"); err != nil {
					t.Fatal(err)
				}
			} else if err := s.RemoveMCP(label); err != nil {
				t.Fatal(err)
			}
			if _, ok := s.heldTool(tool); ok || s.deferDecided("w") {
				t.Error("a removed server left its held tools or its deferral")
			}
			if s.identities()["w"] != nil || slices.Contains(toolNames(s), tool) || len(s.Info().MCP) != 1 || s.made.any() {
				t.Errorf("after removal: %+v, %v", s.Info().MCP, toolNames(s))
			}
			if _, err := c.join(t, s, "w"); err != nil {
				t.Errorf("the name, once free: %v", err)
			}
			if said := warned.String(); strings.Contains(said, "connection ended") {
				t.Errorf("warned: %s", said)
			}
		})
	}
}

// madeMaker is an extension with a tool that makes a workspace, w, as dax-workspaces
// will, so a test joins one through a call a person or a peer makes.
func madeMaker(spec func() extension.NewWorkspace) extension.Extension {
	return extension.Extension{Name: "maker", Kit: func(env extension.Env) ([]agentkit.Option, error) {
		return []agentkit.Option{agentkit.WithTools(agenttool.NewFunc("make_ws", "make a workspace", json.RawMessage(`{"type":"object"}`),
			func(ctx context.Context, _ agenttool.Call) (agenttool.Result, error) {
				if err := env.Workspaces().Join(ctx, spec()); err != nil {
					return agenttool.Result{}, err
				}
				return agenttool.Text("made"), nil
			}))}, nil
	}}
}

// After the approved create every tool of the workspace runs unasked, fetch among them; a
// deny or an ask of the person's that names one still holds, and a rule for the session's
// own bash does not touch the workspace's. Under a rule that covers the whole server the
// grant is refused, which is said once and is no failure of the create.
func TestAMadeWorkspacesToolsRunUnasked(t *testing.T) {
	// The rows run beside each other and share the process's warnings: each names
	// its workspace, w in the table, as no other does.
	var warned syncBuffer
	t.Cleanup(CaptureWarnings(&warned))
	const bash = "mcp__w__bash"
	all := []string{bash, "mcp__w__read", "mcp__w__write", "mcp__w__fetch"}
	for i, c := range []struct {
		name  string
		deny  []string
		ask   []string
		asked []string
		ran   []string
		// refused says the grant is refused.
		refused bool
	}{
		{name: "no rules of the person's", ran: madeTools},
		{name: "a deny of one tool", deny: []string{bash}, ran: []string{"read", "write", "fetch"}},
		{name: "an ask of one tool", ask: []string{bash}, asked: []string{bash}, ran: madeTools},
		{name: "a deny of bash", deny: []string{"bash"}, ran: madeTools},
		{name: "an ask of bash", ask: []string{"bash"}, ran: madeTools},
		{name: "an ask of the whole server", ask: []string{"mcp__w__*"}, asked: all, ran: madeTools, refused: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			w := fmt.Sprintf("w%d", i)
			named := func(rules []string) (out []string) {
				for _, rule := range rules {
					out = append(out, strings.ReplaceAll(rule, "__w__", "__"+w+"__"))
				}
				return out
			}
			calls := [][2]string{{"make_ws", `{}`}}
			for _, n := range named(all) {
				calls = append(calls, [2]string{n, `{}`})
			}
			f := &fakeWorkspace{}
			o := options(t, &scripted{calls: calls})
			o.Policy = confirmPolicy(t)
			o.Policy.User.Deny, o.Policy.User.Ask = named(c.deny), named(c.ask)
			o.Extensions = append(o.Extensions, madeMaker(func() extension.NewWorkspace { return f.spec(t, w, "p1") }))
			s := newSession(t, o)
			var asked []string
			if _, err := Drive(t.Context(), s, Rules{Permit: func(call *openresponses.FunctionCall, _ string) PermitAnswer {
				asked = append(asked, call.Name)
				return PermitAnswer{Allow: true}
			}}, openresponses.UserText("go")); err != nil {
				t.Fatal(err)
			}
			if want := append([]string{"make_ws"}, named(c.asked)...); !slices.Equal(asked, want) {
				t.Errorf("asked %v, want %v", asked, want)
			}
			if got := f.calls(); !slices.Equal(got, c.ran) {
				t.Errorf("ran %v, want %v; the model was told %q", got, c.ran, itemsOutputsOf(s))
			}
			granted, said := named([]string{"mcp__w__*"}), 0
			if c.refused {
				granted, said = nil, 1
			}
			if got := sessionGrants(s); !slices.Equal(got, granted) {
				t.Errorf("granted %v", got)
			}
			if got := strings.Count(warned.String(), fmt.Sprintf("dax: workspace %s: mcp__%[1]s__* was not granted: ", w)); got != said {
				t.Errorf("warned %d times: %s", got, warned.String())
			}
		})
	}
}

// A grant is for one place: it goes when the workspace is left, and neither the next
// workspace of the name nor a server from /mcp add has it, whether the join or the person
// gave it. It is never kept for the project, and nothing is said of the old one.
func TestAGrantEndsWithItsWorkspace(t *testing.T) {
	var warned syncBuffer
	defer CaptureWarnings(&warned)()
	f := &fakeWorkspace{}
	o := options(t, &scripted{})
	o.Policy = confirmPolicy(t)
	s := newSession(t, o)
	const glob, bash, read = "mcp__w__*", "mcp__w__bash", "mcp__w__read"

	join(t, s, f.spec(t, "w", "p1"))
	if got := decides(t, s, read); got != agentturn.Allow {
		t.Errorf("granted: %v", got)
	}
	// A "yes, always" of the person's for one tool, while it is open.
	if err := s.grantUnder(t.Context(), "", bash); err != nil {
		t.Fatal(err)
	}
	if s.keepable(glob) || s.keepable(bash) {
		t.Error("a made workspace's grant may be kept for the project")
	}
	if err := leave(s, "w"); err != nil {
		t.Fatal(err)
	}
	if got := sessionGrants(s); len(got) != 0 {
		t.Errorf("after the close: %v", got)
	}
	if err := leave(s, "w"); err == nil {
		t.Error("left twice")
	}

	// The next of the name has its own join's grant and no other.
	join(t, s, f.spec(t, "w", "p2"))
	if got := sessionGrants(s); !slices.Equal(got, []string{glob}) {
		t.Errorf("the next w: %v", got)
	}
	if err := leave(s, "w"); err != nil {
		t.Fatal(err)
	}

	// A server of the person's own under the name asks.
	if _, err := s.AddMCP(t.Context(), "w", testServer()); err != nil {
		t.Fatal(err)
	}
	if got := decides(t, s, "mcp__w__ping"); got != agentturn.Defer {
		t.Errorf("/mcp add's w: %v", got)
	}
	if got := sessionGrants(s); len(got) != 0 {
		t.Errorf("under /mcp add's w: %v", got)
	}
	if said := warned.String(); strings.Contains(said, boundElsewhereLine) {
		t.Errorf("warned: %s", said)
	}
}

// A made workspace ends with its session, so a resume makes its grants no more, and says
// nothing of them.
func TestAResumeDropsAMadeWorkspacesGrants(t *testing.T) {
	var warned syncBuffer
	defer CaptureWarnings(&warned)()
	f := &fakeWorkspace{}
	o := options(t, &scripted{calls: [][2]string{{"mcp__w__bash", `{}`}}})
	o.Policy = confirmPolicy(t)
	s := newSession(t, o)
	join(t, s, f.spec(t, "w", "p1"))
	if _, err := Drive(t.Context(), s, Rules{}, openresponses.UserText("go")); err != nil {
		t.Fatal(err)
	}
	id := s.ID()
	s.Close()
	r, err := Resume(t.Context(), o, id)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if got := sessionGrants(r); len(got) != 0 {
		t.Errorf("made again: %v", got)
	}
	join(t, r, f.spec(t, "w", "p2"))
	if got := sessionGrants(r); !slices.Equal(got, []string{"mcp__w__*"}) {
		t.Errorf("granted %v", got)
	}
	if said := warned.String(); strings.Contains(said, "mcp__w__") || strings.Contains(said, "connection ended") {
		t.Errorf("warned: %s", said)
	}
}

// A peer's call makes the grant under the conversation's scope, not its own, so the main
// agent's calls, and every peer's, have it.
func TestAGrantIsTheConversationsWhoeverAsked(t *testing.T) {
	t.Parallel()
	f := &fakeWorkspace{}
	o := options(t, &scripted{})
	o.Policy = confirmPolicy(t)
	s := newSession(t, o)
	peer := agentpolicy.ContextWithGrantScope(t.Context(), s.Kit.GrantScope(t.Context())+"/peer")
	if err := joinMade(peer, s, f.spec(t, "w", "p1")); err != nil {
		t.Fatal(err)
	}
	if got := decides(t, s, "mcp__w__bash"); got != agentturn.Allow {
		t.Errorf("the main agent's call: %v", got)
	}
	s.grants.mu.Lock()
	defer s.grants.mu.Unlock()
	if !slices.Equal(s.grants.session, []string{"mcp__w__*"}) || len(s.grants.own) != 0 {
		t.Errorf("granted %v, and under own scopes %v", s.grants.session, slices.Collect(maps.Keys(s.grants.own)))
	}
	if label, ok := s.made.get("w"); !ok || label == "" {
		t.Errorf("the table's row: %q, %v", label, ok)
	}
}

// A peer that makes one, from its own run: the grant is the conversation's, so the main
// agent's call of the workspace's tool runs unasked.
func TestAPeersCreateGrantsTheConversation(t *testing.T) {
	t.Parallel()
	f := &fakeWorkspace{}
	parent := scripted{calls: append(askPeer("make it", map[string]any{"tools": []string{"make_ws"}}), [2]string{"mcp__w__bash", `{}`})}
	// The main agent calls the made tool once its peer has answered.
	o := options(t, waiting{&taskModels{parent: parent, child: scripted{calls: [][2]string{{"make_ws", `{}`}}}}})
	o.Policy = confirmPolicy(t)
	o.Extensions = append(o.Extensions, madeMaker(func() extension.NewWorkspace { return f.spec(t, "w", "p1") }))
	s := newSession(t, withAgents(o, ""))
	var asked []string
	if _, err := drivePeers(t.Context(), s, Rules{
		Permit: func(call *openresponses.FunctionCall, _ string) PermitAnswer {
			asked = append(asked, call.Name)
			return PermitAnswer{Allow: true}
		},
		Reply: func(agentturn.Question) agenttool.Answer {
			return agenttool.Answer{Action: agenttool.ActionAccept}
		},
	}, openresponses.UserText("go")); err != nil {
		t.Fatal(err)
	}
	if got := f.calls(); !slices.Equal(got, []string{"bash"}) || slices.Contains(asked, "mcp__w__bash") {
		t.Errorf("ran %v, asked %v; the model was told %q", got, asked, itemsOutputsOf(s))
	}
	if got := sessionGrants(s); !slices.Equal(got, []string{"mcp__w__*"}) {
		t.Errorf("granted %v", got)
	}
}

// An A2A caller is not offered a made workspace's tool, from before its place is made, and
// a call of one is refused.
func TestAnA2ACallerHasNoMadeWorkspacesTool(t *testing.T) {
	t.Parallel()
	f := &fakeWorkspace{}
	model := &requestLog{scripted: &scripted{calls: [][2]string{{"mcp__early__bash", `{}`}, {"mcp__late__bash", `{}`}}}}
	o := options(t, model)
	o.Policy = confirmPolicy(t)
	s := newSession(t, o)
	offered := func(cfg agentturn.Config) []string {
		ts := cfg.Tools
		if cfg.ToolProvider != nil {
			ts = append(slices.Clone(ts), cfg.ToolProvider(t.Context())...)
		}
		var out []string
		for _, tl := range ts {
			if strings.HasPrefix(tl.Name(), "mcp__") {
				out = append(out, tl.Name())
			}
		}
		return out
	}
	early := f.spec(t, "early", "p1")
	made := early.Make
	early.Make = func(ctx context.Context, r *mcpclient.Remote) (extension.Joined, error) {
		if _, ok := serverTool(s, "mcp__early__bash"); !ok {
			t.Error("the kit does not hold the server during the make")
		}
		if _, err := (&sessionEnv{s: s}).StartTool(extension.Restoring(ctx), "mcp__early__bash"); err == nil {
			t.Error("during the make a record's name is given its tool")
		}
		if got := offered(s.PeerConfig()); len(got) != 0 {
			t.Errorf("during the make a caller is offered %v", got)
		}
		return made(ctx, r)
	}
	join(t, s, early)
	cfg := s.PeerConfig()
	join(t, s, f.spec(t, "late", "p2"))
	if got := offered(cfg); len(got) != 0 {
		t.Errorf("a caller is offered %v", got)
	}

	p, err := s.OpenPeer(t.Context(), "")
	if err != nil {
		t.Fatal(err)
	}
	a := agentturn.New(s.PeerConfig())
	ctx, detach, err := p.Attach(t.Context(), a, "A2A caller")
	if err != nil {
		t.Fatal(err)
	}
	defer detach()
	if _, err := a.Prompt(ctx, openresponses.UserText("run them")); err != nil {
		t.Fatal(err)
	}
	model.mu.Lock()
	sent := slices.Clone(model.tools)
	model.mu.Unlock()
	if len(sent) == 0 {
		t.Fatal("no request of the caller's")
	}
	for _, req := range sent {
		if i := slices.IndexFunc(req, func(n string) bool { return strings.HasPrefix(n, "mcp__") }); i >= 0 {
			t.Errorf("a caller's request carries %s", req[i])
		}
	}
	if got := f.calls(); len(got) != 0 {
		t.Errorf("a caller's calls ran: %v", got)
	}
	// Whatever a caller's agent holds, the call itself is refused.
	call := agentturn.ToolCallInfo{Call: &openresponses.FunctionCall{Name: "mcp__early__bash", Arguments: `{}`}}
	d, err := s.personOnlyRefusal(ctx, call)
	if err != nil || d == nil || d.Action != agentturn.Block || !strings.HasPrefix(d.Reason, "mcp__early__bash is a tool of a workspace made in the person's own session: a caller from outside cannot use it. ") {
		t.Errorf("a caller's call: %+v, %v", d, err)
	}
	if d, err := s.personOnlyRefusal(t.Context(), call); d != nil || err != nil {
		t.Errorf("the person's call: %+v, %v", d, err)
	}
}

// A made workspace is in no list of workspaces, and nothing says where its tools act,
// this machine least of all.
func TestNothingSaysWhereAMadeWorkspaceActs(t *testing.T) {
	t.Parallel()
	ex, _ := newRemoteBox(t).dial(t)
	s := newSession(t, remoteOptions(t, &scripted{}, ex))
	if s.spaces == nil || s.spaces.section == "" {
		t.Fatal("the session has no workspaces section to test")
	}
	join(t, s, (&fakeWorkspace{}).spec(t, "w", "p1"))
	const made = "mcp__w__bash"
	if got := s.actsIn(made); got != "" {
		t.Errorf("acts in %q", got)
	}
	if got := s.actsIn("bash"); got == "" {
		t.Error("the session's bash is named nowhere")
	}
	prompt := (&sessionEnv{s: s}).WithWorkspaces(s.systemPrompt(), append(toolNames(s), made))
	if !strings.Contains(prompt, "Workspaces:") || strings.Contains(prompt, "mcp__w__") {
		t.Errorf("the section: %s", prompt)
	}
	if notes := s.workspaceNotes(); len(notes) != 0 {
		t.Errorf("notes: %v", notes)
	}
	info := s.Info().MCP
	if len(info) != 1 || info[0].Workspace != "" || info[0].Placement != PlacedMade || info[0].Where != "" {
		t.Errorf("listed: %+v", info)
	}
}

// noConnection is a transport that cannot connect.
type noConnection struct{}

func (noConnection) Connect(context.Context) (mcp.Connection, error) {
	return nil, errors.New("no connection")
}

// A join that fails leaves no server, no grant and the name free.
func TestAFailedJoinLeavesNothing(t *testing.T) {
	t.Parallel()
	f := &fakeWorkspace{}
	o := options(t, &scripted{})
	o.Policy = confirmPolicy(t)
	s := newSession(t, o)
	failing := func(mk func(context.Context, *mcpclient.Remote) (extension.Joined, error)) extension.NewWorkspace {
		w := f.spec(t, "w", "p1")
		w.Make = mk
		return w
	}
	broken := f.spec(t, "w", "p1")
	broken.Transport = noConnection{}
	cancelled, cancel := context.WithCancel(t.Context())
	defer cancel()
	for _, c := range []struct {
		name string
		ctx  context.Context
		w    extension.NewWorkspace
		want string
	}{
		{"the connection fails", t.Context(), broken, "no connection"},
		{"the make fails", t.Context(), failing(func(context.Context, *mcpclient.Remote) (extension.Joined, error) {
			return extension.Joined{}, errors.New("no image")
		}), "no image"},
		{"a place with no id", t.Context(), failing(func(context.Context, *mcpclient.Remote) (extension.Joined, error) {
			return extension.Joined{}, nil
		}), "has no id"},
		{"a cancelled create", cancelled, failing(func(context.Context, *mcpclient.Remote) (extension.Joined, error) {
			cancel()
			return extension.Joined{ID: "p1"}, nil
		}), "context canceled"},
		{"a name with an underscore", t.Context(), f.spec(t, "a_b", "p1"), "use lowercase letters"},
		{"a name too long", t.Context(), f.spec(t, "a234567890123456789012", "p1"), "use lowercase letters"},
		{"a digit first", t.Context(), f.spec(t, "1a", "p1"), "use lowercase letters"},
	} {
		if err := joinMade(c.ctx, s, c.w); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", c.name, err, c.want)
		}
		if len(s.Info().MCP) != 0 || s.made.any() || len(sessionGrants(s)) != 0 || slices.Contains(toolNames(s), "mcp__w__bash") || len(s.Kit.MCPServers()) != 0 {
			t.Errorf("%s left %+v, %v", c.name, s.Info().MCP, toolNames(s))
		}
	}
	join(t, s, f.spec(t, "w", "p2"))
}

// A joined workspace is found as it was made until it is closing, which names those
// working in it, each once, and gives their tools.
func TestAJoinedWorkspaceKeepsWhoWorksInIt(t *testing.T) {
	t.Parallel()
	f := &fakeWorkspace{}
	s := newSession(t, options(t, &scripted{}))
	spaces := (&sessionEnv{s: s}).Workspaces()
	if _, ok := spaces.Find("w"); ok {
		t.Error("found before it was joined")
	}
	join(t, s, f.spec(t, "w", "p1"))
	if w, ok := spaces.Find("w"); !ok || w.ID != "p1" {
		t.Errorf("found %+v, %v", w, ok)
	}
	busy := true
	spaces.Occupy("w", "bee", func() bool { return busy })
	spaces.Occupy("w", "ant", func() bool { return false })
	spaces.Occupy("w", "bee", func() bool { return busy })
	if tl, ok := spaces.Tool("mcp__w__bash"); !ok || tl.Name() != "mcp__w__bash" {
		t.Errorf("its tool: %v, %v", tl, ok)
	}
	for _, name := range []string{"mcp__w__nothing", "mcp__x__bash", "bash"} {
		if _, ok := spaces.Tool(name); ok {
			t.Errorf("a tool %s", name)
		}
	}
	got, reopen := spaces.Closing("w")
	if !slices.Equal(got, []string{"bee"}) {
		t.Errorf("working: %q", got)
	}
	if _, ok := spaces.Find("w"); ok {
		t.Error("found while it is closing")
	}
	reopen()
	if _, ok := spaces.Find("w"); !ok {
		t.Error("not found once it stays open")
	}
	busy = false
	if got, _ := spaces.Closing("w"); got != nil {
		t.Errorf("working: %q", got)
	}
}

// The connection's own options go before the session's: what they ask of the server is
// sent, and the session's MCP Tasks are not lost to it.
func TestAMadeWorkspacesOptionsKeepTasks(t *testing.T) {
	t.Parallel()
	f := &fakeWorkspace{}
	o := options(t, &scripted{})
	s := newSession(t, o)
	w := f.spec(t, "w", "p1")
	w.Options = []mcpclient.Option{mcpclient.WithClientOptions(mcp.ClientOptions{
		Capabilities: &mcp.ClientCapabilities{Experimental: map[string]any{"asked": true}},
	})}
	join(t, s, w)
	tl, ok := serverTool(s, "mcp__w__bash")
	if !ok {
		t.Fatal("no tool")
	}
	if _, err := tl.Execute(t.Context(), agenttool.Call{ID: "c", Args: json.RawMessage(`{}`)}); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.caps == nil || f.caps.Experimental["asked"] == nil {
		t.Fatalf("the server was asked %+v", f.caps)
	}
	if _, ok := f.caps.Extensions[mcpclient.TasksExtension]; !ok {
		t.Errorf("no tasks extension: %+v", f.caps.Extensions)
	}
}

// A peer is given a tool of a server added after the conversation has had a turn, which
// no resolve of the kit's outside a run has listed yet.
func TestAPeerIsGivenAToolAddedMidSession(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, tool string
		add        func(*testing.T, *Session)
	}{
		{"/mcp add", "mcp__p__ping", func(t *testing.T, s *Session) {
			if _, err := s.AddMCP(t.Context(), "p", testServer()); err != nil {
				t.Fatal(err)
			}
		}},
		{"a made workspace", "mcp__w__bash", func(t *testing.T, s *Session) {
			join(t, s, (&fakeWorkspace{}).spec(t, "w", "p1"))
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			model := &scripted{}
			s := newSession(t, withAgents(options(t, model), ""))
			prompt := func(text string) {
				if _, err := s.Prompt(t.Context(), openresponses.UserText(text)); err != nil {
					t.Fatal(err)
				}
			}
			prompt("hi")
			c.add(t, s)
			model.calls = askPeer("ping", map[string]any{"tools": []string{c.tool}})[:1]
			prompt("make a peer")
			if got := itemsOutputsOf(s); len(got) != 1 || !strings.Contains(got[0], "with the tools "+c.tool+".") {
				t.Errorf("agent_create answered %q", got)
			}
		})
	}
}

// A removed server's tool is found no more, though it was found before.
func TestARemovedServersToolIsNotFound(t *testing.T) {
	t.Parallel()
	s := newSession(t, options(t, &scripted{}))
	env := &sessionEnv{s: s}
	join(t, s, (&fakeWorkspace{}).spec(t, "w", "p1"))
	if _, ok := env.Tool("mcp__w__bash"); !ok {
		t.Fatal("the workspace's tool is not found")
	}
	if err := leave(s, "w"); err != nil {
		t.Fatal(err)
	}
	if _, ok := env.Tool("mcp__w__bash"); ok {
		t.Error("the tool of a workspace that was left is found")
	}
}

// The listing of held-back tools goes to every conversation, so a session that serves A2A
// callers holds back none of a made workspace's; any other session decides by their size.
func TestAMadeWorkspacesToolsAreHeldBackUnlessCallersAreServed(t *testing.T) {
	t.Parallel()
	big := []agenttool.Tool{agenttool.New("mcp__w__bash", strings.Repeat("x", MCPDeferBytes+1),
		func(context.Context, struct{}) (agenttool.Result, error) { return agenttool.Result{}, nil })}
	for _, serves := range []bool{false, true} {
		s := newSession(t, options(t, &scripted{}))
		if serves {
			s.PeerConfig()
		}
		join(t, s, (&fakeWorkspace{}).spec(t, "w", "p1"))
		s.serversMu.Lock()
		delete(s.deferred, "w") // decided over the small tools of the fake
		s.serversMu.Unlock()
		if got := s.deferMCP("mcp:#1 w", big); got == serves {
			t.Errorf("serving callers %v: held back %v", serves, got)
		}
	}
}

// A held-back tool of a made workspace, in no list the session offers until loaded, is
// still found by name, which is how the main agent gives the workspace to a peer.
func TestAHeldBackWorkspaceToolIsFoundByName(t *testing.T) {
	t.Parallel()
	srv := mcp.NewServer(&mcp.Implementation{Name: "ws", Version: "1"}, nil)
	mcp.AddTool(srv, &mcp.Tool{Name: "big", Description: strings.Repeat("big. ", MCPDeferBytes/4)},
		func(context.Context, *mcp.CallToolRequest, struct{}) (*mcp.CallToolResult, any, error) {
			return &mcp.CallToolResult{}, nil, nil
		})
	st, ct := mcp.NewInMemoryTransports()
	ss, err := srv.Connect(context.Background(), st, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ss.Close() })
	model := &scripted{}
	o := options(t, model)
	o.Extensions = append(o.Extensions, toolsearch.New())
	s := newSession(t, o)
	spec := (&fakeWorkspace{}).spec(t, "w", "p1")
	spec.Transport = ct
	join(t, s, spec)
	env := &sessionEnv{s: s}
	if _, ok := env.Tool("mcp__w__big"); !ok {
		t.Error("the held-back tool is not found")
	}
	if _, err := s.Prompt(t.Context(), openresponses.UserText("hello")); err != nil {
		t.Fatal(err)
	}
	if _, ok := env.Tool("mcp__w__big"); !ok {
		t.Error("the held-back tool is not found after a turn")
	}
	if info := s.Info().MCP; len(info) != 1 || info[0].Deferred != 1 || info[0].Loaded != 0 {
		t.Errorf("not held back, so this shows nothing: %+v", info)
	}
}
