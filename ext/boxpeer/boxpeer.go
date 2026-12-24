// Package boxpeer is dax-peer: bring and derived, over the places a session's
// peers have (extension.Env.Places, in a box). A created peer with place clone
// works in a copy of the session's place that the session cannot read; its work
// reaches the session's place only when the model brings it, which writes it as
// branches brought/<handle>/<branch> and merges nothing, and derived lists the
// places. A session with no places has neither tool.
//
// Both are allowed unasked. derived reads the list of handles. bring moves no
// trust: it writes branches in the session's repositories under a name that
// holds the handle alone and changes no other branch, the work it brings is the
// peer's own commits, run under the policy that was in force when the peer made
// them, and merging them is the model's own git, decided as any other command.
//
// Before it brings, bring hands over the peer whose work it names when that
// peer still has its place and is idle: the peer's own session returns, which
// holds its work, and the result says that this happened. A peer in the middle
// of a run is not handed over: the call is refused, saying so.
package boxpeer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/ChristopherDavenport/agentconsole/toolview"
	"github.com/ChristopherDavenport/agentkit"
	"github.com/ChristopherDavenport/agenttool"
	workspace "github.com/ChristopherDavenport/agentworkspace"

	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/policy"
	"github.com/ChristopherDavenport/dax/tool"
)

// Name is the extension's name, and so its rules' source: extension:dax-peer.
const Name = "dax-peer"

// Tools are the extension's tools.
var Tools = []string{"bring", "derived"}

// Rules are the rules the extension ships: both tools run unasked.
func Rules() policy.Rules { return policy.Rules{Allow: append([]string(nil), Tools...)} }

// Clone is a created peer in a place of its own, as bring sees it.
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

// Registry is the clone peers of the sessions, by session, which bring reads
// and dax-a2a fills.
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
		Name:      Name,
		Owns:      Tools,
		PeerTools: Tools,
		Policy:    Rules(),
		Origins:   origins,
		Kit: func(env extension.Env) ([]agentkit.Option, error) {
			places := env.Places()
			if places == nil {
				return nil, nil
			}
			return []agentkit.Option{agentkit.WithTools(newTools(places, r, env.ToolEnv().Files)...)}, nil
		},
	}
}

type bringArgs struct {
	Handle string `json:"handle" desc:"The handle of a peer's place: its id, as derived lists it"`
}

// newTools are bring and derived over places, for the session whose files are f.
func newTools(places extension.Places, r *Registry, f *tool.Files) []agenttool.Tool {
	// own refuses a call made by a peer in a place of its own.
	own := func(ctx context.Context) error {
		if extension.PlaceCellFrom(ctx) != nil {
			return errors.New("bring and derived are for the agent that created the peers: you work in a place of your own")
		}
		return nil
	}
	bring := func(ctx context.Context, a bringArgs) (string, error) {
		if err := own(ctx); err != nil {
			return "", err
		}
		handle, note := strings.TrimSpace(a.Handle), ""
		if r != nil {
			// A peer that has moved on to another place is not handed over for
			// an earlier one.
			if c := r.find(f, handle); c != nil && c.HasPlace() && c.Handle() == handle {
				if c.Busy() {
					return "", errors.New("the peer is still working; wait for its answer")
				}
				if err := c.Handover(ctx); err != nil {
					return "", err
				}
				note = fmt.Sprintf("[%s was idle with its place still open, so its own session returned first: its work, and what it left uncommitted, is held, and is brought below. The peer has no place now; its next message starts it in a fresh copy.]\n", handle)
			}
		}
		// Only a place derived from the session's has a state other than gone,
		// so this also keeps bring to the session's own places.
		var brought workspace.Brought
		state, err := places.State(ctx, handle)
		switch {
		case err != nil:
		case state == extension.PlaceStateHeld:
			brought, err = places.Bring(ctx, handle)
		default:
			if state == extension.PlaceStateGone {
				state = "over, or not one of this session's"
			}
			err = fmt.Errorf("the place %s is %s, not held, so nothing is brought: derived lists your peers' places", handle, state)
		}
		if err != nil {
			// A hand-over made is said even where nothing is brought.
			return "", fmt.Errorf("%s%w", note, err)
		}
		b, err := json.Marshal(brought)
		return note + string(b), err
	}
	derived := func(ctx context.Context, _ struct{}) (map[string][]workspace.DerivedChild, error) {
		if err := own(ctx); err != nil {
			return nil, err
		}
		list, err := places.Derived(ctx)
		if list == nil {
			list = []workspace.DerivedChild{}
		}
		return map[string][]workspace.DerivedChild{"derived": list}, err
	}
	return []agenttool.Tool{
		agenttool.New("bring", "Bring the work a peer's place holds into your place: it is written as the branches brought/<handle>/<branch> in your repositories, and the answer lists them with their oids. "+
			"A place's id is its handle. An idle peer that still has its place is handed over first. Merging them is yours, with git. Nothing else of the peer's place is readable from here, and the place is over once brought.", bring),
		agenttool.New("derived", "List your peers' places: each one's id, which is its handle, its state (working, resting, held or gone, with why) and, for a held one, the heads it holds.", derived,
			agenttool.WithAnnotations(agenttool.Annotations{ReadOnly: true})),
	}
}
