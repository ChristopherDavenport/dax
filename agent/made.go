package agent

// The workspaces made in the session (extension.Env.Workspaces): MCP servers joined over
// the one connection that made each one's place, never started again.

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"sync"

	mcpclient "github.com/ChristopherDavenport/agenttool/mcpclient"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/policy"
)

// madeName keeps a name fit for a tool's name and a rule.
var madeName = regexp.MustCompile(`^[a-z][a-z0-9-]{0,19}$`)

// madeNote refuses an A2A caller's call, behind the tool's name.
const madeNote = "is a tool of a workspace made in the person's session: an A2A caller cannot use it. " + policy.NoWorkAround

// madeWorkspace is what the session itself needs of one.
type madeWorkspace struct {
	label string // the kit's for the server
	// hidden says a peer made it, so the main agent is not to be offered its tools.
	// Nothing reads it yet.
	hidden bool
}

// madeWorkspaces are by name.
type madeWorkspaces struct {
	mu     sync.Mutex
	byName map[string]madeWorkspace
}

func (t *madeWorkspaces) put(name string, w madeWorkspace) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.byName == nil {
		t.byName = map[string]madeWorkspace{}
	}
	t.byName[name] = w
}

func (t *madeWorkspaces) remove(name string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.byName, name)
}

func (t *madeWorkspaces) get(name string) (madeWorkspace, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	w, ok := t.byName[name]
	return w, ok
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
			s.made.put(w.Name, madeWorkspace{hidden: w.Hidden})
			info := MCPServerInfo{Placement: PlacedMade}
			if s.servesCallers() {
				// The listing of held tools is every conversation's, a caller's too.
				info.deferSet = new(bool)
			}
			return w.Transport, s.madeOptions(w.Name, w.Options), info, nil
		},
		func(label string, _ *MCPServerInfo) (*grantServer, error) {
			s.made.put(w.Name, madeWorkspace{label: label, hidden: w.Hidden})
			r, ok := s.Kit.MCP(label)
			if !ok {
				return nil, fmt.Errorf("workspace %s: its connection is gone", w.Name)
			}
			id, err := w.Make(ctx, r)
			switch {
			case err != nil:
			case id == "":
				err = fmt.Errorf("workspace %s: its place has no id", w.Name)
			case ctx.Err() != nil:
				err = ctx.Err()
			case s.shut.Load():
				err = errors.New("the session has closed")
			}
			return &grantServer{Origin: originWorkspace, Name: w.Name, Place: id}, err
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
	w, ok := m.s.made.get(name)
	if !ok {
		return fmt.Errorf("no workspace %q", name)
	}
	return m.s.removeMCP(name, w.label)
}
