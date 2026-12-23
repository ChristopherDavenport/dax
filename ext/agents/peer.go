package agents

// What dax-a2a's created peers need of this package: a peer's
// instructions, model and tools are resolved here (base, pick, grant).

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/extension"
)

// PeerSpec is what the main agent says of a peer it creates
// (dax-a2a's peer_create): its name, what it is for, and how it is to
// work, on which model and with which tools.
type PeerSpec struct {
	// Name is the peer's name, which its policy questions name.
	Name string
	// Description says what the peer is for.
	Description string
	// Instructions, when given, are the peer's own prompt, in place of
	// the sub-agent preamble and dax's prompt: the line that holds it to
	// its own tools still follows.
	Instructions string
	// Model is an entry of the user's catalogue by name or a model id as
	// the provider spells it, "" for the sub-agent default.
	Model string
	// Tools are the names of the tools the peer is given, any of the
	// creator's; none is the default set.
	Tools []string
	// Workdir is the directory the peer works from, inside the workspace
	// and relative to its root, "" for the session's own. It is focus and
	// not isolation: the peer shares the workspace and the policy.
	Workdir string
	// Cell, when set, makes the peer one in a place of its own (peer_create's
	// place clone): its calls, and the policy's claims of them, are made in the
	// place the cell names (extension.WithPlaceCell), and its instructions say
	// what such a place is.
	Cell *extension.PlaceCell
	// OwnPlace says the peer's cell is its own place (a copy), where a cell
	// without it is its creator's, which a peer that shares the creator's
	// workspace works in.
	OwnPlace bool
}

// PeerConfig is the configuration of a created peer: base, under the
// peer's name and description, on the model the spec names (pick) with
// the tools it names (grant), each of its calls decided as a sub-agent's
// of that name (extension.Env.ChildPolicy). Instructions the spec gives
// are its own prompt (ownInstructions); the caller adds the kit's parts
// (the memory block, the AGENTS.md chain). ctx is the context of the
// call that creates the peer, which says whose call it is (grant).
//
// A model id the user did not choose is run as named: the tool that
// creates the peer claims it (dax-a2a's peer_model, read with ModelOf and
// Configured), and it is priced here.
func (o Options) PeerConfig(ctx context.Context, env extension.Env, p PeerSpec) (agentturn.Config, error) {
	return o.peerConfig(ctx, env, p)
}

// Configured reports whether id names a model the user chose, "" among
// them for the default: a call naming any other claims it to the policy.
func (o Options) Configured(env extension.Env, id string) bool { return o.configured(env, id) }

// ModelOf is the model a call's arguments name in their model field, ""
// for none, as peer_create's claim and run read it: a key that is model
// in another case is refused.
func ModelOf(args json.RawMessage) (string, error) { return modelOf(args) }

// peerConfig is PeerConfig.
func (o Options) peerConfig(ctx context.Context, env extension.Env, p PeerSpec) (agentturn.Config, error) {
	cfg := o.base(env)
	cfg.Name, cfg.Description = p.Name, p.Description
	cfg.Instructions = ownInstructions(env, p.Instructions)
	// A model id the user did not choose is the caller's to have claimed
	// first; pick refuses one with no price under a cost limit.
	cfg, err := o.pick(ctx, env, cfg, p.Model)
	if err != nil {
		return cfg, err
	}
	tools, changed, err := o.grant(ctx, env, cfg.Tools, p.Tools)
	if err != nil {
		return cfg, err
	}
	if changed {
		cfg.Tools, cfg.ToolProvider = tools, nil
	}
	cfg.BeforeToolCall = env.ChildPolicy(p.Name)
	// Where the peer's own tools act, which is not where its creator's do
	// when it has fewer or a place of its own.
	names := make([]string, len(cfg.Tools))
	for i, t := range cfg.Tools {
		names[i] = t.Name()
	}
	if p.OwnPlace && p.Cell != nil {
		p.Cell.SetName(p.Name)
	}
	cfg.Instructions = env.WithWorkspaces(cfg.Instructions, names, p.Cell)
	dir := p.Workdir
	if dir == "." {
		dir = ""
	}
	if dir != "" || p.Cell != nil {
		cfg = inWorkdir(cfg, dir, p.Cell, p.OwnPlace)
	}
	return cfg, nil
}

// clonePlace is what a peer in a place of its own is told, once, in its instructions:
// the place's own words, with the time it was taken said in the message that
// opens it.
const clonePlace = "You work in a copy of the main agent's files, a place of your own. The main agent cannot read it, and you cannot reach its files. " +
	"Commit your work on the current branch as you go. What you leave uncommitted is committed for you when your work is handed over, and you hand nothing over yourself: " +
	"the main agent brings your commits into its own place and merges them, and a later message may find you in a fresh copy."

// inWorkdir is cfg for a peer that works from dir (in the workspace, relative to its
// root; "" for the session's own) and, with a cell, in a place of its own: its prompt
// says so, every call it makes and every decision about one is made with dir and the
// cell on the context (extension.WithWorkdir, WithPlaceCell), where the session
// carries them out from dir in the place, and its tools run so. It is the session's
// own policy and extensions, as the main agent's: a workdir is focus, and a place of
// its own is a copy.
func inWorkdir(cfg agentturn.Config, dir string, cell *extension.PlaceCell, own bool) agentturn.Config {
	var told []string
	if own {
		told = append(told, clonePlace)
	}
	if dir != "" {
		told = append(told, "Your working directory is "+dir+", inside the shared workspace: "+
			"relative paths and the commands you run start there. The rest of the workspace is the same files the main agent sees, under the same policy.")
		if own {
			told[len(told)-1] = "Your working directory is " + dir + ": relative paths and the commands you run start there."
		}
	}
	cfg.Instructions = strings.TrimSpace(cfg.Instructions) + "\n\n" + strings.Join(told, "\n\n")
	with := func(ctx context.Context) context.Context {
		if dir != "" {
			ctx = extension.WithWorkdir(ctx, dir)
		}
		if cell != nil {
			ctx = extension.WithPlaceCell(ctx, cell)
		}
		return ctx
	}
	if hook := cfg.BeforeToolCall; hook != nil {
		cfg.BeforeToolCall = func(ctx context.Context, info agentturn.ToolCallInfo) (*agentturn.ToolDecision, error) {
			return hook(with(ctx), info)
		}
	}
	// The hook that lists a call's task reads the place it runs in.
	if hook := cfg.AfterToolCall; hook != nil && cell != nil {
		cfg.AfterToolCall = func(ctx context.Context, info agentturn.ToolResultInfo) (*agentturn.ToolOverride, error) {
			return hook(extension.WithPlaceCell(ctx, cell), info)
		}
	}
	if turn := cfg.BeforeTurn; turn != nil {
		cfg.BeforeTurn = func(ctx context.Context, info agentturn.TurnStartInfo) (openresponses.Items, error) {
			return turn(with(ctx), info)
		}
	}
	root := func(tools []agenttool.Tool) []agenttool.Tool {
		out := make([]agenttool.Tool, len(tools))
		for i, t := range tools {
			t := t
			out[i] = agenttool.Wrap(t, func(ctx context.Context, call agenttool.Call) (agenttool.Result, error) {
				return t.Execute(with(ctx), call)
			})
		}
		return out
	}
	cfg.Tools = root(cfg.Tools)
	if p := cfg.ToolProvider; p != nil {
		cfg.ToolProvider = func(ctx context.Context) []agenttool.Tool { return root(p(ctx)) }
	}
	return cfg
}
