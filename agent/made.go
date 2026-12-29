package agent

// The workspaces made in the session (extension.Env.Workspaces): MCP servers joined over
// the one connection that made each one's place, never started again.

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"regexp"
	"slices"
	"sync"

	"github.com/ChristopherDavenport/agenttool"
	mcpclient "github.com/ChristopherDavenport/agenttool/mcpclient"
	workspace "github.com/ChristopherDavenport/agentworkspace"
	"github.com/ChristopherDavenport/agentworkspace/mcpworkspace"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/policy"
	"github.com/ChristopherDavenport/dax/tool"
	"github.com/ChristopherDavenport/workspace-mcp/connect"
)

// madeName keeps a name fit for a tool's name and a rule.
var madeName = regexp.MustCompile(`^[a-z][a-z0-9-]{0,19}$`)

// madeNote refuses an A2A caller's call, behind the tool's name.
const madeNote = "is a tool of a workspace made in the person's own session: a caller from outside cannot use it. " + policy.NoWorkAround

// madeWorkspaces are the session's, by name.
type madeWorkspaces struct {
	mu     sync.Mutex
	byName map[string]*madeWorkspace
}

// madeWorkspace is one: the kit's label of its server, what it was made as, once it
// was, and the agents made to work in it.
type madeWorkspace struct {
	label   string
	as      extension.Joined
	agents  []occupant
	closing bool
}

type occupant struct {
	name    string
	working func() bool
}

func (t *madeWorkspaces) put(name, label string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.byName == nil {
		t.byName = map[string]*madeWorkspace{}
	}
	if w := t.byName[name]; w != nil {
		w.label = label
		return
	}
	t.byName[name] = &madeWorkspace{label: label}
}

func (t *madeWorkspaces) remove(name string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.byName, name)
}

func (t *madeWorkspaces) get(name string) (label string, ok bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if w := t.byName[name]; w != nil {
		return w.label, true
	}
	return "", false
}

// labelled is the name of the workspace the kit holds under label.
func (t *madeWorkspaces) labelled(label string) (string, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for name, w := range t.byName {
		if label != "" && w.label == label {
			return name, true
		}
	}
	return "", false
}

func (t *madeWorkspaces) any() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return len(t.byName) > 0
}

// hasTool says the tool called name is a made workspace's.
func (t *madeWorkspaces) hasTool(name string) bool {
	server, _ := serverOfTool(name)
	_, ok := t.get(server)
	return ok
}

// madeOptions are a server's (mcpOptions) without starting it again, after its own.
func (s *Session) madeOptions(name string, its []mcpclient.Option) []mcpclient.Option {
	opts := append(slices.Clone(its), mcpclient.WithPrefix("mcp__"+name), mcpclient.WithEnded(func(err error) {
		fmt.Fprintf(warnings{}, "dax: workspace %s's connection ended (%v); its tools no longer work\n", name, err)
	}))
	return append(opts, s.mcpCallOptions(name)...)
}

// ConnectMCP implements extension.Env.
func (e *sessionEnv) ConnectMCP(ctx context.Context, name string, t mcp.Transport, opts ...mcpclient.Option) (*mcpclient.Remote, error) {
	return mcpclient.Connect(ctx, t, append(e.s.mcpCallOptions(name), opts...)...)
}

// sessionWorkspaces is extension.Env.Workspaces.
type sessionWorkspaces struct{ s *Session }

// Workspaces implements extension.Env.
func (e *sessionEnv) Workspaces() extension.Workspaces { return sessionWorkspaces{e.s} }

// Join implements extension.Workspaces.
func (m sessionWorkspaces) Join(ctx context.Context, w extension.NewWorkspace) error {
	s := m.s
	switch {
	case !madeName.MatchString(w.Name):
		return fmt.Errorf("workspace name %q: use lowercase letters, digits and hyphens, a letter first, at most 20", w.Name)
	case w.Transport == nil || w.Make == nil:
		return fmt.Errorf("workspace %s: no connection, or no way to make its place", w.Name)
	}
	_, err := s.joinMCP(ctx, w.Name,
		func() (mcp.Transport, []mcpclient.Option, MCPServerInfo, error) {
			// Before the kit holds the server, so no A2A caller is ever offered a tool
			// of it.
			s.made.put(w.Name, "")
			info := MCPServerInfo{Placement: PlacedMade}
			if s.servesCallers() {
				// The listing of held tools is every conversation's, a caller's too.
				info.deferSet = new(bool)
			}
			return w.Transport, s.madeOptions(w.Name, w.Options), info, nil
		},
		func(label string, _ *MCPServerInfo) (*grantServer, error) {
			s.made.put(w.Name, label)
			r, ok := s.Kit.MCP(label)
			if !ok {
				return nil, fmt.Errorf("workspace %s: its connection is gone", w.Name)
			}
			made, err := w.Make(ctx, r)
			switch {
			case err != nil:
			case made.ID == "":
				err = fmt.Errorf("workspace %s: its place has no id", w.Name)
			case ctx.Err() != nil:
				err = ctx.Err()
			case s.shut.Load():
				err = errors.New("the session has closed")
			}
			if err == nil {
				s.made.note(w.Name, made)
			}
			// A maker's place id is never used twice, so no later workspace has this
			// identity.
			return &grantServer{Origin: originWorkspace, Name: w.Name, Place: made.ID}, err
		})
	if err != nil || s.Kit.Engine() == nil {
		return err
	}
	// Not under ctx's grant scope, which may be a peer's.
	if err := s.grantUnder(context.Background(), "", "mcp__"+w.Name+"__*"); err != nil {
		fmt.Fprintf(warnings{}, "dax: workspace %s: %v\n", w.Name, err)
	}
	return nil
}

// Leave implements extension.Workspaces.
func (m sessionWorkspaces) Leave(name string) error {
	label, ok := m.s.made.get(name)
	if !ok {
		return fmt.Errorf("no workspace %q", name)
	}
	return m.s.removeMCP(name, label)
}

// note keeps what the workspace name was made as.
func (t *madeWorkspaces) note(name string, as extension.Joined) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if w := t.byName[name]; w != nil {
		w.as = as
	}
}

// Find implements extension.Workspaces.
func (m sessionWorkspaces) Find(name string) (extension.Joined, bool) {
	t := &m.s.made
	t.mu.Lock()
	defer t.mu.Unlock()
	if w := t.byName[name]; w != nil && w.as.ID != "" && !w.closing {
		return w.as, true
	}
	return extension.Joined{}, false
}

// Tool implements extension.Workspaces.
func (m sessionWorkspaces) Tool(name string) (agenttool.Tool, bool) {
	server, _ := serverOfTool(name)
	label, ok := m.s.made.get(server)
	if !ok {
		return nil, false
	}
	r, ok := m.s.Kit.MCP(label)
	if !ok {
		return nil, false
	}
	for _, t := range r.Tools() {
		if t.Name() == name {
			return m.s.wrapTool(t), true
		}
	}
	return nil, false
}

// Files implements extension.Workspaces: the files its server serves as resources
// (mcpworkspace.ServeFiles), over the connection the session holds.
func (m sessionWorkspaces) Files(name string) (*tool.Files, bool) {
	if _, ok := m.Find(name); !ok {
		return nil, false
	}
	label, _ := m.s.made.get(name)
	r, ok := m.s.Kit.MCP(label)
	if !ok || r.Session() == nil {
		return nil, false
	}
	return tool.NewFiles(&madeFiles{mcpworkspace.NewFS(mcpworkspace.SessionSource(r.Session()))}), true
}

// madeFiles is a made workspace as tool.Files reads one: its files, with no root and
// nothing written or run.
type madeFiles struct{ fsys fs.FS }

func (f *madeFiles) FS() fs.FS                        { return f.fsys }
func (f *madeFiles) Root() string                     { return "" }
func (f *madeFiles) Env() []string                    { return nil }
func (f *madeFiles) Descriptor() workspace.Descriptor { return workspace.Descriptor{} }
func (f *madeFiles) Close() error                     { return nil }

func (f *madeFiles) WriteFile(context.Context, string, []byte, fs.FileMode) error {
	return connect.ErrReadOnly
}
func (f *madeFiles) Remove(context.Context, string) error { return connect.ErrReadOnly }
func (f *madeFiles) Exec(context.Context, workspace.Command) (*workspace.Output, error) {
	return nil, connect.ErrReadOnly
}

// Occupy implements extension.Workspaces.
func (m sessionWorkspaces) Occupy(name, agent string, working func() bool) {
	t := &m.s.made
	t.mu.Lock()
	defer t.mu.Unlock()
	if w := t.byName[name]; w != nil {
		w.agents = append(w.agents, occupant{agent, working})
	}
}

// Closing implements extension.Workspaces.
func (m sessionWorkspaces) Closing(name string) ([]string, func()) {
	t := &m.s.made
	t.mu.Lock()
	var agents []occupant
	w := t.byName[name]
	if w != nil {
		w.closing = true
		agents = slices.Clone(w.agents)
	}
	t.mu.Unlock()
	reopen := func() {
		t.mu.Lock()
		defer t.mu.Unlock()
		if w != nil {
			w.closing = false
		}
	}
	var out []string
	for _, a := range agents {
		// Agents may go by one name, the peers of peers among them.
		if a.working() && !slices.Contains(out, a.name) {
			out = append(out, a.name)
		}
	}
	return out, reopen
}
