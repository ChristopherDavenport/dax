// Package boxpeer is dax-peer: it claims the peer set a workspace serves (a box does), workspace-mcp/peer: bring
// and derived. A created peer with place clone works in a copy of the session's
// place that the session cannot read; its work reaches the session's place only
// when the model brings it, which writes it as refs under refs/remotes/derived/<handle>/
// and merges nothing, and derived lists what is held. The extension builds no tool
// of its own.
//
// Both are allowed unasked, wherever the set is served (the set's contract; a tool of the
// same name from another set or an MCP server is not this set's, and these rules do not
// allow it). derived reads the list of handles. bring moves no trust:
// it writes refs in the session's repositories under a name that holds the handle
// alone and changes no branch, the work it brings is the peer's own commits, run
// under the policy that was in force when the peer made them, and merging them is
// the model's own git, decided as any other command.
//
// Before bring runs, the extension hands over the peer whose work it names when
// that peer still has its place and is idle (BeforeCall): the peer's own session
// returns, which holds its work, and the result of bring says that this happened. A
// peer in the middle of a run is not handed over: the call is refused, saying so.
package boxpeer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/ChristopherDavenport/agentconsole/toolview"

	"github.com/ChristopherDavenport/workspace-mcp/box"

	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/policy"
	"github.com/ChristopherDavenport/dax/tool"
)

// Name is the extension's name, and so its rules' source: extension:dax-peer.
const Name = "dax-peer"

// Tools are the peer set's tools, as the model is offered them.
var Tools = []string{"bring", "derived"}

// Rules are the rules the extension ships: both tools run unasked.
func Rules() policy.Rules { return policy.Rules{Allow: append([]string(nil), Tools...)} }

// Clone is a created peer in a place of its own, as the step before bring sees it.
type Clone interface {
	// Handle is the place's handle, the one bring names.
	Handle() string
	// HasPlace says the peer still has its place open: its work is not held yet.
	HasPlace() bool
	// Busy says a run of the peer is in flight.
	Busy() bool
	// Handover has the peer's own session return, so that its work is held for bring. It
	// is called only for an idle peer that has a place.
	Handover(ctx context.Context) error
}

// Registry is the clone peers of the sessions, by session, which the step before bring
// reads and dax-a2a fills.
type Registry struct {
	mu sync.Mutex
	by map[*tool.Files]map[string]Clone
}

// NewRegistry is an empty registry.
func NewRegistry() *Registry { return &Registry{by: map[*tool.Files]map[string]Clone{}} }

// Add registers c as a clone peer of the session whose files are f.
func (r *Registry) Add(f *tool.Files, handle string, c Clone) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.by[f] == nil {
		r.by[f] = map[string]Clone{}
	}
	r.by[f][handle] = c
}

// Remove forgets the clone with the handle.
func (r *Registry) Remove(f *tool.Files, handle string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.by[f], handle)
	if len(r.by[f]) == 0 {
		delete(r.by, f)
	}
}

func (r *Registry) find(f *tool.Files, handle string) Clone {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.by[f][handle]
}

// New is dax-peer over the registry r, which dax-a2a fills. A nil r hands nothing over.
func New(r *Registry) extension.Extension {
	origins := map[string]toolview.Origin{}
	for _, t := range Tools {
		origins[t] = toolview.Workspace
	}
	return extension.Extension{
		Name:     Name,
		Set:      extension.ToolSet{ID: box.PeerSetID, Version: box.PeerSetVersion},
		SetTools: Tools,
		ReadOnly: []string{"derived"},
		Policy:   Rules(),
		Origins:  origins,
		BeforeCall: func(te extension.ToolEnv) func(context.Context, string, json.RawMessage) (string, error) {
			return func(ctx context.Context, name string, args json.RawMessage) (string, error) {
				if r == nil || name != "bring" {
					return "", nil
				}
				var a struct {
					Handle string `json:"handle"`
				}
				if json.Unmarshal(args, &a) != nil {
					return "", nil
				}
				handle := strings.TrimSpace(a.Handle)
				c := r.find(te.Files, handle)
				// A peer that has moved on to another place is not handed over for an
				// earlier one.
				if c == nil || !c.HasPlace() || c.Handle() != handle {
					return "", nil
				}
				if c.Busy() {
					return "", errors.New("the peer is still working; wait for its answer")
				}
				if err := c.Handover(ctx); err != nil {
					return "", err
				}
				return fmt.Sprintf("[%s was idle with its place still open, so its own session returned first: its work, and what it left uncommitted, is held, and is brought below. The peer has no place now; its next message starts it in a fresh copy.]", c.Handle()), nil
			}
		},
	}
}
