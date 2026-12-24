package agent

import (
	"context"
	"os"
	"strings"
	"sync"
	"testing"

	workspace "github.com/ChristopherDavenport/agentworkspace"
	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/internal/prompt"
	"github.com/ChristopherDavenport/workspace-mcp/offer"
	"github.com/ChristopherDavenport/workspace-mcp/place"
	"github.com/ChristopherDavenport/workspace-mcp/toolset"
)

// sentLog is a scripted model that keeps what each request told it.
type sentLog struct {
	scripted
	mu           sync.Mutex
	instructions []string
	developer    []string
}

func (m *sentLog) CreateStream(ctx context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	m.mu.Lock()
	m.instructions = append(m.instructions, req.Instructions)
	m.developer = nil
	for _, it := range sentInput(req) {
		if msg, ok := it.(*openresponses.Message); ok && msg.Role == openresponses.RoleDeveloper {
			m.developer = append(m.developer, msg.Text())
		}
	}
	m.mu.Unlock()
	return m.scripted.CreateStream(ctx, req, sink)
}

func (m *sentLog) last() (instructions, developer string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.instructions[len(m.instructions)-1], strings.Join(m.developer, "\n")
}

// sectionOf is the Workspaces: section of a prompt, "" for none.
func sectionOf(instructions string) string {
	i := strings.Index(instructions, "Workspaces:\n")
	if i < 0 {
		return ""
	}
	rest := instructions[i:]
	// The list, a blank line, the sentences.
	parts := strings.SplitN(rest, "\n\n", 3)
	if len(parts) < 2 {
		return rest
	}
	return parts[0] + "\n\n" + parts[1]
}

// boxExecutor is an executor as a box session has it: the place this
// program serves, trusted, in clone mode, its container called name.
func boxExecutor(t *testing.T, sets ...toolset.Builder) *Executor {
	t.Helper()
	serve := inMemoryServe()
	serve.Descriptor = workspace.Descriptor{Kind: workspace.KindContainer, Ref: "dax-app-1a2b3c4d", Instance: "0123456789abcdef", Root: "/work"}
	serve.Statement = func(context.Context) (*workspace.Place, error) {
		return &workspace.Place{
			Isolation: &workspace.Isolation{Source: workspace.SourceMade, Runtime: workspace.RuntimeRunc},
			Network:   &workspace.Network{Source: workspace.SourceMade, Mode: workspace.NetworkNone},
		}, nil
	}
	ex := inMemoryExecutor(t, Workspace{Made: true}, serve, sets...)
	ex.SetPlaceMode(workspace.ModeClone)
	return ex
}

// withToolchain has serve state a toolchain, which a session keeps of a
// place statement it does not trust, so that it has one to show.
func withToolchain(serve offer.ServeOptions) offer.ServeOptions {
	serve.Statement = func(context.Context) (*workspace.Place, error) {
		return &workspace.Place{Toolchains: []workspace.Toolchain{{Source: workspace.SourceObserved, Name: "go", Version: "1.26"}}}, nil
	}
	return serve
}

// sshExecutor is an executor as a directory over ssh is opened: of ssh's
// kind, its descriptor naming the host, its place statement not trusted.
func sshExecutor(t *testing.T) *Executor {
	t.Helper()
	ex := inMemoryExecutor(t, Workspace{}, withToolchain(inMemoryServe()))
	ex.kind = kindSSH
	ex.view.setDescriptor(workspace.Descriptor{Kind: workspace.KindLocal, Ref: "ssh://build.example", Host: "build.example", Root: "/srv/app"})
	return ex
}

// overExecutor is a session with coding, skills and memory whose tools act
// in ex, on a machine called laptop.
func overExecutor(t *testing.T, model openresponses.Streamer, ex *Executor) Options {
	t.Helper()
	o := options(t, model)
	o.Executor, o.Policy, o.WorkspaceName = ex, confirmPolicy(t), "laptop"
	return o
}

const (
	boxStandard  = "read, write, edit, glob, grep, ls, bash, background"
	machineOwned = "skill*, memory_*, conversation_search"
)

// With tools on two machines the prompt says which acts where; with one it
// is what it was.
func TestTheWorkspacesSection(t *testing.T) {
	t.Setenv("DAX_TEST_MCP_SERVER", "1")
	lint := MCPServer{Name: "lint", Command: os.Args[0]}
	gh := MCPServer{Name: "gh", Command: os.Args[0], Host: true}
	const apart = "Each tool acts in the workspace that lists it.\nWorkspaces do not share files: send content, not paths."
	for _, c := range []struct {
		name string
		opts func(t *testing.T, m openresponses.Streamer) Options
		want string
	}{
		{"local, with memory, skills and a server on this machine", func(t *testing.T, m openresponses.Streamer) Options {
			o := options(t, m)
			o.MCP, o.WorkspaceName = []MCPServer{gh}, "laptop"
			return o
		}, ""},
		{"a box", func(t *testing.T, m openresponses.Streamer) Options {
			return overExecutor(t, m, boxExecutor(t))
		}, "Workspaces:\n" +
			"- dax-app-1a2b3c4d (yours; container, isolated, /work, no network): " + boxStandard + "\n" +
			"- laptop (not isolated, network): " + machineOwned + "\n\n" + apart},
		{"a box with servers in it and on this machine", func(t *testing.T, m openresponses.Streamer) Options {
			o := overExecutor(t, m, boxExecutor(t))
			o.MCP = []MCPServer{lint, gh}
			return o
		}, "Workspaces:\n" +
			"- dax-app-1a2b3c4d (yours; container, isolated, /work, no network): " + boxStandard + ", mcp__lint__*\n" +
			"- laptop (not isolated, network): " + machineOwned + ", mcp__gh__*\n\n" + apart},
		{"a box with nothing on this machine", func(t *testing.T, m openresponses.Streamer) Options {
			o := offeredOptions(t, m, boxExecutor(t))
			o.MCP = []MCPServer{lint}
			return o
		}, ""},
		{"ssh", func(t *testing.T, m openresponses.Streamer) Options {
			return overExecutor(t, m, sshExecutor(t))
		}, "Workspaces:\n" +
			"- build.example (yours; ssh, /srv/app): " + boxStandard + "\n" +
			"- laptop (not isolated, network): " + machineOwned + "\n\n" +
			"Each tool acts in the workspace that lists it.\nWorkspaces do not share files: send content, not paths."},
		{"ssh with a server on this machine only", func(t *testing.T, m openresponses.Streamer) Options {
			o := offeredOptions(t, m, sshExecutor(t))
			o.MCP, o.WorkspaceName = []MCPServer{gh}, "laptop"
			return o
		}, "Workspaces:\n" +
			"- build.example (yours; ssh, /srv/app): " + boxStandard + "\n" +
			"- laptop (not isolated, network): mcp__gh__*\n\n" +
			"Each tool acts in the workspace that lists it.\nWorkspaces do not share files: send content, not paths."},
		{"an executor, whose files may be this machine's", func(t *testing.T, m openresponses.Streamer) Options {
			ex := inMemoryExecutor(t, Workspace{}, withToolchain(inMemoryServe()))
			ex.view.setDescriptor(workspace.Descriptor{Kind: workspace.KindLocal, Ref: "devbox", Root: "/src"})
			return overExecutor(t, m, ex)
		}, "Workspaces:\n" +
			"- devbox (yours; /src): " + boxStandard + "\n" +
			"- laptop (not isolated, network): " + machineOwned + "\n\n" +
			"Each tool acts in the workspace that lists it.\nA path in one workspace may mean nothing in another: send content, not paths."},
	} {
		t.Run(c.name, func(t *testing.T) {
			model := &sentLog{}
			o := c.opts(t, model)
			var sections []string
			var id string
			for i := range 3 {
				var s *Session
				var err error
				// Two opens, and a resume of the second.
				if i == 2 {
					s, err = Resume(t.Context(), o, id)
				} else {
					s, err = New(t.Context(), o)
				}
				if err != nil {
					t.Fatal(err)
				}
				if _, err := promptOn(t.Context(), s, "hi", nil); err != nil {
					t.Fatal(err)
				}
				id = s.ID()
				instructions, _ := model.last()
				sections = append(sections, sectionOf(instructions))
				if c.want == "" {
					// Byte for byte what the prompt was: the role line, the
					// instructions, the directory and the place statement.
					var extra []string
					for _, e := range s.opts.Extensions {
						if !e.InstructWhenBound || s.bound[setID(e)] {
							extra = append(extra, e.Instructions)
						}
					}
					was := prompt.Build(s.opts.Name, s.ws.Root(), place.Render(s.place), append(extra, s.opts.Instructions)...)
					if got := s.systemPrompt(); got != was {
						t.Errorf("the prompt changed:\n%q\nwas\n%q", got, was)
					}
					if !strings.HasPrefix(instructions, was) || strings.Contains(instructions, "Workspaces:") {
						t.Errorf("the model was sent\n%s", instructions)
					}
					for _, m := range s.Info().MCP {
						if m.Workspace != "" {
							t.Errorf("server %s is listed in %q", m.Name, m.Workspace)
						}
					}
				} else {
					rendered := place.Render(s.place)
					at, stated := strings.Index(instructions, "Workspaces:\n"), strings.Index(instructions, rendered)
					if rendered == "" || stated < 0 || at > stated {
						t.Errorf("the section does not stand before the place statement %q:\n%s", rendered, instructions)
					}
				}
				if err := s.Close(); err != nil {
					t.Fatal(err)
				}
			}
			for i, got := range sections {
				if got != c.want {
					t.Errorf("open %d:\n%q\nwant\n%q", i, got, c.want)
				}
			}
		})
	}
}

// A workspace's name is the machine's own, held to an alphabet, and no two
// are alike.
func TestTheWorkspacesNames(t *testing.T) {
	was := hostname
	t.Cleanup(func() { hostname = was })
	container := func(ref, instance string) workspace.Descriptor {
		return workspace.Descriptor{Kind: workspace.KindContainer, Ref: ref, Instance: instance, Host: "dockerhost", Root: "/work"}
	}
	ssh := workspace.Descriptor{Kind: workspace.KindLocal, Ref: "ssh://build.example", Host: "build.example", Root: "/srv"}
	local := workspace.Descriptor{Kind: workspace.KindLocal, Root: "/src"}
	over, overSSH := &Executor{}, &Executor{kind: kindSSH}
	// A servers workspace goes by the user's name for it, whatever it is
	// reached at.
	vault := func(name string) []ServersBeside {
		return []ServersBeside{{Name: name, Workspace: workspace.Descriptor{Kind: workspace.KindRemote, Ref: "https://claimed.example"}}}
	}
	long := strings.Repeat("a", 64)
	for _, c := range []struct {
		name     string
		d        workspace.Descriptor
		ex       *Executor
		hostname string
		set      string
		beside   []ServersBeside
		want     []string
	}{
		{name: "the config's name as it is", d: ssh, ex: overSSH, hostname: "laptop", set: "localhost", want: []string{"build.example", "localhost"}},
		{name: "a claim of this machine's name takes the number", d: container("laptop", ""), ex: over, hostname: "laptop", want: []string{"laptop-2", "laptop"}},
		{name: "numbered within the bound", d: container(long, ""), ex: over, hostname: "laptop", set: long, want: []string{long[:62] + "-2", long}},
		{name: "a servers workspace", d: local, hostname: "laptop", beside: vault("vault"), want: []string{"laptop", "vault"}},
		{name: "a claim of a servers workspace's name", d: container("vault", ""), ex: over, hostname: "laptop", beside: vault("vault"), want: []string{"vault-2", "laptop", "vault"}},
		{name: "local", d: local, hostname: "laptop", want: []string{"laptop"}},
		{name: "local, named", d: local, hostname: "laptop", set: "mine", want: []string{"mine"}},
		{name: "ssh", d: ssh, ex: overSSH, hostname: "laptop", want: []string{"build.example", "laptop"}},
		{name: "the config's name replaces this machine's alone", d: ssh, ex: overSSH, hostname: "laptop", set: "mine", want: []string{"build.example", "mine"}},
		{name: "equal", d: ssh, ex: overSSH, hostname: "Build.Example", want: []string{"build.example-2", "Build.Example"}},
		{name: "a box by its name", d: container("dax-app-1", "0123456789abcdef"), ex: over, hostname: "laptop", want: []string{"dax-app-1", "laptop"}},
		{name: "a box by its id", d: container("sha256:ab12", "0123456789abcdef"), ex: over, hostname: "laptop", want: []string{"0123456789ab", "laptop"}},
		{name: "hostile", d: container("x\n- laptop: bash", "a b"), ex: over, hostname: "laptop", want: []string{"workspace-1", "laptop"}},
		{name: "too long", d: container(strings.Repeat("a", 65), ""), ex: over, hostname: "laptop", want: []string{"workspace-1", "laptop"}},
		{name: "no special names", d: workspace.Descriptor{Kind: workspace.KindRemote, Ref: "http://127.0.0.1:8000", Host: "localhost"}, ex: over, hostname: "localhost", want: []string{"workspace-1", "workspace-2"}},
		{name: "empty", d: container("", ""), ex: over, hostname: "", want: []string{"workspace-1", "workspace-2"}},
		{name: "a served URL", d: workspace.Descriptor{Kind: workspace.KindRemote, Ref: "https://ci.example:8443", Root: "/w"}, hostname: "laptop", want: []string{"ci.example", "laptop"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			hostname = func() (string, error) { return c.hostname, nil }
			w := newWorkspaces(Options{Executor: c.ex, WorkspaceName: c.set}, describedWS{d: c.d}, workspace.Place{}, c.beside, nil)
			var got []string
			for _, m := range w.all {
				got = append(got, m.name)
			}
			if strings.Join(got, " ") != strings.Join(c.want, " ") {
				t.Errorf("names %q, want %q", got, c.want)
			}
		})
	}
}

// describedWS is a workspace that only says what it is.
type describedWS struct {
	workspace.Workspace
	d workspace.Descriptor
}

func (w describedWS) Descriptor() workspace.Descriptor { return w.d }
func (w describedWS) Root() string                     { return w.d.Root }

// A server added in the session leaves the prompt as it was, and the model
// is told where its tools act once there are two workspaces.
func TestAnAddedServersWorkspaceIsToldInAMessage(t *testing.T) {
	t.Setenv("DAX_TEST_MCP_SERVER", "1")
	for _, c := range []struct {
		name   string
		opts   func(t *testing.T, m openresponses.Streamer) Options
		editor bool // added on this machine, as an editor's server is
		want   string
		on     string
	}{
		{name: "in the box", on: "dax-app-1a2b3c4d",
			opts: func(t *testing.T, m openresponses.Streamer) Options { return overExecutor(t, m, boxExecutor(t)) },
			want: "[The MCP server added was added: mcp__added__* act in dax-app-1a2b3c4d.]"},
		{name: "the second workspace", editor: true, on: "laptop",
			opts: func(t *testing.T, m openresponses.Streamer) Options {
				o := offeredOptions(t, m, boxExecutor(t))
				o.WorkspaceName = "laptop"
				return o
			},
			want: "[The MCP server added was added: mcp__added__* act in laptop. Your other tools act in dax-app-1a2b3c4d. Send content between them, not paths.]"},
		{name: "one workspace", opts: func(t *testing.T, m openresponses.Streamer) Options { return options(t, m) }},
	} {
		t.Run(c.name, func(t *testing.T) {
			model := &sentLog{}
			s, err := New(t.Context(), c.opts(t, model))
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			if _, err := promptOn(t.Context(), s, "hi", nil); err != nil {
				t.Fatal(err)
			}
			before, _ := model.last()
			if c.editor {
				_, err = s.AddEditorMCP(t.Context(), "added", os.Args[0], nil, map[string]string{})
			} else {
				_, err = s.AddMCP(t.Context(), "added", os.Args[0])
			}
			if err != nil {
				t.Fatal(err)
			}
			if _, err := promptOn(t.Context(), s, "and now", nil); err != nil {
				t.Fatal(err)
			}
			after, developer := model.last()
			if sectionOf(after) != sectionOf(before) {
				t.Errorf("the section changed:\n%s\nwas\n%s", sectionOf(after), sectionOf(before))
			}
			switch {
			case c.want == "" && strings.Contains(developer, "MCP server"):
				t.Errorf("told %q in one workspace", developer)
			case c.want != "" && !strings.Contains(developer, c.want):
				t.Errorf("told %q, want %q", developer, c.want)
			}
			for _, m := range s.Info().MCP {
				if m.Workspace != c.on {
					t.Errorf("listed in %q, want %q", m.Workspace, c.on)
				}
			}
		})
	}
}

// With two or more workspaces a permission question names, first, the one
// the call acts in, the working one's too.
func TestAPermissionNamesTheWorkspace(t *testing.T) {
	calls := [][2]string{{"bash", `{"command":"make deploy"}`}, {"memory_save", `{"scope":"user","name":"a","description":"d","content":"c"}`}}
	for _, c := range []struct {
		name         string
		opts         func(t *testing.T, m openresponses.Streamer) Options
		bash, memory string
	}{
		{"a box", func(t *testing.T, m openresponses.Streamer) Options {
			o := overExecutor(t, m, boxExecutor(t))
			// A clone box's tools run unasked but for an ask of the person's.
			o.Policy.User.Ask = []string{"bash"}
			return o
		}, "acts in dax-app-1a2b3c4d; ", "acts in laptop; "},
		{"one workspace", func(t *testing.T, m openresponses.Streamer) Options {
			o := options(t, m)
			o.Policy, o.WorkspaceName = confirmPolicy(t), "laptop"
			return o
		}, "", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			s, err := New(t.Context(), c.opts(t, &scripted{calls: calls}))
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			asked := map[string]string{}
			if _, err := Drive(t.Context(), s, Rules{Permit: func(call *openresponses.FunctionCall, reason string) PermitAnswer {
				asked[call.Name] = reason
				return PermitAnswer{}
			}}, openresponses.UserText("go")); err != nil {
				t.Fatal(err)
			}
			if len(asked) != 2 {
				t.Fatalf("asked about %v", asked)
			}
			for tool, want := range map[string]string{"bash": c.bash, "memory_save": c.memory} {
				got := asked[tool]
				if want == "" && strings.Contains(got, "acts in") || !strings.HasPrefix(got, want) {
					t.Errorf("%s asks %q, want it to start %q", tool, got, want)
				}
			}
		})
	}
}

// namedCell is a place's cell, named as the peer whose place it is.
func namedCell(name string) *extension.PlaceCell {
	c := &extension.PlaceCell{}
	c.SetName(name)
	return c
}

// A created peer is told of the tools it is offered, a peer in a place of
// its own by that place's name, and an A2A caller of none it may not call.
func TestEachAgentsWorkspacesAreItsTools(t *testing.T) {
	t.Setenv("DAX_TEST_MCP_SERVER", "1")
	lint := MCPServer{Name: "lint", Command: os.Args[0]}
	o := overExecutor(t, &scripted{}, boxExecutor(t))
	o.MCP = []MCPServer{lint}
	s, err := New(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	base := s.systemPrompt()
	cell, other := namedCell("worker"), namedCell("laptop")
	const apart = "Workspaces do not share files: send content, not paths."
	for _, c := range []struct {
		name  string
		tools []string
		cell  *extension.PlaceCell
		want  string
	}{
		{name: "a peer's default tools", tools: []string{"read", "bash", "memory_search"},
			want: "Workspaces:\n- dax-app-1a2b3c4d (yours; container, isolated, /work, no network): read, bash\n- laptop (not isolated, network): memory_search\n\nEach tool acts in the workspace that lists it.\n" + apart},
		{name: "a peer with one workspace", tools: []string{"read", "bash"}},
		{name: "a clone", tools: []string{"read", "bash", "mcp__lint__go", "memory_search"}, cell: cell,
			want: "Workspaces:\n- worker (yours; container, isolated, /work, no network): read, bash\n- dax-app-1a2b3c4d (container, isolated, /work, no network): mcp__lint__*\n- laptop (not isolated, network): memory_search\n\nEach tool acts in the workspace that lists it.\n" + apart},
		{name: "a clone's own peer", tools: []string{"read", "bash", "memory_search"}, cell: cell,
			want: "Workspaces:\n- worker (yours; container, isolated, /work, no network): read, bash\n- laptop (not isolated, network): memory_search\n\nEach tool acts in the workspace that lists it.\n" + apart},
		{name: "a clone called as this machine is", tools: []string{"read", "bash", "memory_search"}, cell: other,
			want: "Workspaces:\n- laptop-2 (yours; container, isolated, /work, no network): read, bash\n- laptop (not isolated, network): memory_search\n\nEach tool acts in the workspace that lists it.\n" + apart},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := s.withWorkspaces(base, c.tools, c.cell)
			if sec := sectionOf(got); sec != c.want {
				t.Errorf("section\n%q\nwant\n%q", sec, c.want)
			}
			if strings.Count(got, "Workspaces:") > 1 {
				t.Errorf("two sections:\n%s", got)
			}
			// A prompt of the peer's own, with no section, is given one.
			if own := sectionOf(s.withWorkspaces("Be brief.", c.tools, c.cell)); own != c.want {
				t.Errorf("own instructions\n%q\nwant\n%q", own, c.want)
			}
		})
	}
	// A clone's name is its peer's again when the peer is made again.
	again := sectionOf(s.withWorkspaces(base, []string{"read", "memory_search"}, namedCell("worker")))
	if !strings.Contains(again, "- worker (") {
		t.Errorf("the peer made again reads\n%s", again)
	}
	// A caller's request whose prompt has no section of the session's keeps
	// its own.
	if got := s.callerPrompt("Be brief."); got != "Be brief." {
		t.Errorf("a caller's peer reads %q", got)
	}
	caller := sectionOf(s.PeerConfig().Instructions)
	if !strings.Contains(caller, "- laptop (not isolated, network): skill, conversation_search\n") || strings.Contains(caller, "memory_") {
		t.Errorf("an A2A caller reads\n%s", caller)
	}
}

// A created peer's requests carry the section of its own tools.
func TestACreatedPeerReadsItsWorkspaces(t *testing.T) {
	model := &taskModels{parent: scripted{calls: askPeer("look")}}
	o := withAgents(overExecutor(t, model, boxExecutor(t)), "")
	s, err := New(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := promptOn(t.Context(), s, "go", func(*openresponses.FunctionCall, string) bool { return true }); err != nil {
		t.Fatal(err)
	}
	model.mu.Lock()
	defer model.mu.Unlock()
	if len(model.childReqs) == 0 {
		t.Fatal("the peer made no request")
	}
	got := sectionOf(model.childReqs[0].Instructions)
	want := "Workspaces:\n- dax-app-1a2b3c4d (yours; container, isolated, /work, no network): " + boxStandard + "\n" +
		"- laptop (not isolated, network): memory_search\n\n" +
		"Each tool acts in the workspace that lists it.\nWorkspaces do not share files: send content, not paths."
	if got != want {
		t.Errorf("the peer reads\n%q\nwant\n%q", got, want)
	}
}

func TestAWorkspaceNameOrAMachineToolThatIsWrongFailsNew(t *testing.T) {
	for name, edit := range map[string]func(*Options){
		"a name out of the alphabet": func(o *Options) { o.WorkspaceName = "my laptop" },
		"a machine tool not owned": func(o *Options) {
			o.Extensions = append(o.Extensions, extension.Extension{Name: "acme", MachineTools: []string{"read"}})
		},
	} {
		t.Run(name, func(t *testing.T) {
			o := options(t, &scripted{})
			edit(&o)
			if s, err := New(t.Context(), o); err == nil {
				s.Close()
				t.Error("the session started")
			}
		})
	}
}

// Families are shortened only where every tool with the prefix acts there.
func TestFamiliesOfTools(t *testing.T) {
	all := func(string) bool { return true }
	for _, c := range []struct {
		in   []string
		all  func(string) bool
		want string
	}{
		{[]string{"check", "check_output", "check_status"}, all, "check*"},
		{[]string{"memory_save", "read", "memory_search"}, all, "memory_*, read"},
		{[]string{"skill", "skill_manage"}, all, "skill*"},
		{[]string{"skill", "skill_manage"}, func(string) bool { return false }, "skill, skill_manage"},
		{[]string{"services", "service_logs", "mcp__a__*"}, all, "services, service_logs, mcp__a__*"},
	} {
		if got := strings.Join(families(c.in, c.all), ", "); got != c.want {
			t.Errorf("%v: %q, want %q", c.in, got, c.want)
		}
	}
}
