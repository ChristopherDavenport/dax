// Package memory is dax-memory, the extension that gives the model a
// memory between sessions: a store with the user's scope and one for
// each project, the workspace the tools act in, the memory tools, and
// the memory block in the system prompt. The store is reached as any harness
// reaches one, through agentmemory's MCP server, here in memory; what is dax's
// is where it is, who has it, what asks, and when the background pass runs. It
// is built only from what package extension offers any extension, and dax's
// private-directory check.
package memory

import (
	"context"
	"encoding/json"
	"fmt"
	"path"
	"path/filepath"
	"slices"
	"sync"

	"github.com/ChristopherDavenport/agentconsole/toolview"
	"github.com/ChristopherDavenport/agentkit"
	"github.com/ChristopherDavenport/agentmemory"
	"github.com/ChristopherDavenport/agentmemory/filestore"
	"github.com/ChristopherDavenport/agentmemory/server"
	"github.com/ChristopherDavenport/agenttool/mcpclient"
	workspace "github.com/ChristopherDavenport/agentworkspace"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/internal/private"
	"github.com/ChristopherDavenport/dax/policy"
	"github.com/ChristopherDavenport/dax/toolrender"
)

// Name is the extension's name, and so its rules' source:
// extension:dax-memory.
const Name = "dax-memory"

// New is dax-memory over the store in dir, which is made private (0700)
// when the session starts, with a warning if it was not. The model
// reads and writes a user scope and the scope of the project the tools
// act in (WorkspaceScope), and an archive beside each,
// which it adds passages to with memory_insert and finds with
// memory_search, and which the block never shows. It owns the memory
// tools and conversation_search, which finds what an earlier session
// of this project said (Env.SearchScope: none for an A2A caller), and
// ships one rule: the searches run unasked, while a save, a patch, a
// forget and an insert ask. The sub-agents take memory_search
// over the same scopes (SubagentTools), and see the block the kit
// renders as its parts; they are offered no writer. WithBackground
// adds the background pass after a run (#160).
func New(dir string, opts ...Option) extension.Extension {
	var o options
	for _, opt := range opts {
		opt(&o)
	}
	var after func(extension.Env) (func(context.Context, extension.Run), error)
	var before func(extension.Env) (func(context.Context), error)
	if m := o.background.Mode; m == BackgroundAuto || m == BackgroundPropose {
		// One pass per session, which both hooks share: the session
		// builds AfterRun, then BeforePrompt, over the same Env.
		var mu sync.Mutex
		built := map[extension.Env]*passer{}
		after = func(env extension.Env) (func(context.Context, extension.Run), error) {
			p := &passer{dir: dir, env: env, b: o.background}
			mu.Lock()
			built[env] = p
			mu.Unlock()
			return p.after, nil
		}
		before = func(env extension.Env) (func(context.Context), error) {
			mu.Lock()
			p := built[env]
			delete(built, env)
			mu.Unlock()
			if p == nil {
				return nil, nil
			}
			return p.beforePrompt, nil
		}
	}
	return extension.Extension{
		AfterRun:     after,
		BeforePrompt: before,
		Name:         Name,
		Owns:         []string{agentmemory.SaveTool, agentmemory.PatchTool, agentmemory.ForgetTool, agentmemory.SearchTool, agentmemory.ReadTool, agentmemory.InsertTool, agentkit.ConversationSearchTool},
		// The store is on the machine dax runs on, wherever the tools act.
		MachineTools: []string{agentmemory.SaveTool, agentmemory.PatchTool, agentmemory.ForgetTool, agentmemory.SearchTool, agentmemory.ReadTool, agentmemory.InsertTool, agentkit.ConversationSearchTool},
		// A peer may be given any of them by name, each call decided by the
		// session's policy.
		PeerTools: []string{agentmemory.SaveTool, agentmemory.PatchTool, agentmemory.ForgetTool, agentmemory.SearchTool, agentmemory.ReadTool, agentmemory.InsertTool, agentkit.ConversationSearchTool},
		Policy:    policy.Rules{Allow: []string{agentmemory.SearchTool, agentmemory.ReadTool, agentkit.ConversationSearchTool}},
		// The memory tools' rows: a write as its entry, a search as its query.
		Renderers: func(string) toolview.Renderers { return toolrender.Memory() },
		Origins:   extension.Harness(agentmemory.SaveTool, agentmemory.PatchTool, agentmemory.ForgetTool, agentmemory.SearchTool, agentmemory.ReadTool, agentmemory.InsertTool, agentkit.ConversationSearchTool),
		// The memory is the person's: an A2A caller is refused every
		// memory tool outright (conversation_search refuses it through
		// Env.SearchScope), and the kit shows it none (WithMemoryFilter).
		PersonOnly: []string{agentmemory.SaveTool, agentmemory.PatchTool, agentmemory.ForgetTool, agentmemory.SearchTool, agentmemory.ReadTool, agentmemory.InsertTool},
		// An agent the session makes reads the memory the main agent does, and
		// writes it only when it is given a tool that does.
		Agent: func(env extension.Env) ([]agentkit.Option, agentkit.Definition, error) {
			opts, scopes, err := o.kit(dir, env)
			return opts, agentkit.Definition{Tools: []string{agentmemory.SearchTool, agentmemory.ReadTool}, MemoryRead: append(scopes, archives(scopes)...)}, err
		},
		Kit: func(env extension.Env) ([]agentkit.Option, error) {
			opts, _, err := o.kit(dir, env)
			// conversation_search, over this project's earlier sessions
			// and what compaction folded out of this one, scoped by the
			// caller: never an A2A caller's.
			return append(opts, agentkit.WithSessionSearch(agentkit.SearchScope(env.SearchScope), agentkit.SearchOwnSession())), err
		},
	}
}

// kit are the options that give an agent of the session env is the memory in
// dir, and the scopes its block shows.
func (o options) kit(dir string, env extension.Env) ([]agentkit.Option, []agentmemory.Scope, error) {
	mem, scopes, err := open(dir, env)
	if err != nil {
		return nil, nil, err
	}
	arch := archives(scopes)
	t := served{store: mem}
	for i, sc := range scopes {
		t.scopes = append(t.scopes, server.Scope{Name: sc, Access: agentmemory.ReadWrite}, server.Scope{Name: arch[i], Access: agentmemory.ReadWrite, Archive: true})
	}
	return []agentkit.Option{
		// dax's own server, whose word on its tools is dax's.
		agentkit.WithMemoryServer(t, scopes, mcpclient.WithClaims()),
		agentkit.WithMemoryArchive(arch...),
		agentkit.WithMemoryRender(o.renderOptions(scopes)...),
		// The memory is the person's: an A2A caller's requests carry none of
		// it, nor do its agents'.
		agentkit.WithMemoryFilter(func(ctx context.Context) bool { _, caller := env.Caller(ctx); return !caller }),
	}, scopes, nil
}

// served is the memory server as each kit dials it: one of its own, in this
// process, which ends with the kit's connection.
type served struct {
	store  agentmemory.Store
	scopes []server.Scope
}

// Connect implements mcp.Transport.
func (s served) Connect(ctx context.Context) (mcp.Connection, error) {
	srv, err := server.New(Name, "", s.store, s.scopes...)
	if err != nil {
		return nil, err
	}
	ours, theirs := mcp.NewInMemoryTransports()
	if _, err := srv.Connect(ctx, theirs, nil); err != nil {
		return nil, err
	}
	return ours.Connect(ctx)
}

// Option is a choice New makes beyond the store's directory.
type Option func(*options)

type options struct {
	background Background
	index      []string
}

// WithIndex renders the named scopes of the memory block, "user" and
// "project" (the project the tools act in), as an index: each entry's
// heading and description alone, its content read whole with
// memory_read (agentmemory's WithScopeIndex): the person's own setting
// (memory.index_scopes). Another name is ignored.
func WithIndex(scopes ...string) Option {
	return func(o *options) { o.index = slices.Clone(scopes) }
}

// renderOptions has the session's scopes (the user's, then the project's, as
// open returns them) that are to render as an index do so.
func (o options) renderOptions(scopes []agentmemory.Scope) []agentmemory.RenderOption {
	var out []agentmemory.RenderOption
	for i, name := range []string{"user", "project"} {
		if slices.Contains(o.index, name) {
			out = append(out, agentmemory.WithScopeIndex(scopes[i]))
		}
	}
	return out
}

// WithBackground runs the background pass b after the person's runs:
// the person's own setting (memory.background), which a project cannot
// make.
func WithBackground(b Background) Option {
	return func(o *options) { o.background = b }
}

// archives are the archive scopes beside scopes, in order.
func archives(scopes []agentmemory.Scope) []agentmemory.Scope {
	out := make([]agentmemory.Scope, len(scopes))
	for i, sc := range scopes {
		out[i] = agentmemory.ArchiveScope(sc)
	}
	return out
}

// open is the store in dir, made private, and the session's scopes:
// the user's and the project's the tools act in.
func open(dir string, env extension.Env) (agentmemory.Store, []agentmemory.Scope, error) {
	if err := private.SecureDir(dir); err != nil {
		return nil, nil, fmt.Errorf("memory: %w", err)
	}
	fs, err := filestore.Open(dir)
	if err != nil {
		return nil, nil, fmt.Errorf("memory: %w", err)
	}
	project := ProjectScope(env.Dir())
	if ws := env.ToolEnv().Workspace; ws != nil {
		project = WorkspaceScope(ws.Descriptor(), env.Dir())
	}
	return fs, []agentmemory.Scope{"user", project}, nil
}

// ProjectScope is the memory scope of a working directory. One store
// holds every project's memory beside the user's, so each project gets
// a scope of its own, named for its directory and a hash of its path.
func ProjectScope(dir string) agentmemory.Scope {
	return agentmemory.ProjectScope(filepath.Base(dir), dir)
}

// WorkspaceScope is the memory scope of the project a session's tools
// act in, d, for a session started in dir on this machine. It is
// exported so that a program built on dax that reads the store finds
// a session's project where dax-memory keeps it.
//
// This machine's workspace (kind local and no ref, which is what
// workspace.Local says) is ProjectScope(dir), the scope a project had
// before the workspace decided, so the memory kept then is still the
// project's. Any other, a container or a host an executor runs on, is
// named for the base of its root with a hash of its kind, ref and root:
// two sandboxes started from one directory here are two projects, and
// one sandbox is one project from wherever dax was started.
func WorkspaceScope(d workspace.Descriptor, dir string) agentmemory.Scope {
	if d.Kind == workspace.KindLocal && d.Ref == "" {
		return ProjectScope(dir)
	}
	// A JSON array, so no kind, ref or root can be read as another's.
	key, _ := json.Marshal([]string{d.Kind, d.Ref, d.Root})
	return agentmemory.ProjectScope(path.Base(filepath.ToSlash(d.Root)), string(key))
}
