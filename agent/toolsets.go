package agent

// This file is the extensions' tools as workspace-mcp's tool sets: each
// extension with Tools is one toolset.Builder, built through toolSets,
// so the session binds, serves and pairs them by set ID as the library
// does (docs/design.md, "In dax, after the switch"). The tools of a
// session that is given no executor are served in this process and
// reached over an MCP connection in memory (inProcess).

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"

	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/agentturn/session"
	workspace "github.com/ChristopherDavenport/agentworkspace"
	"github.com/ChristopherDavenport/workspace-mcp/connect"
	"github.com/ChristopherDavenport/workspace-mcp/offer"
	"github.com/ChristopherDavenport/workspace-mcp/toolset"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/tool"
)

// setID is the ID of the tool set an extension's tools are: the one its
// Set names, or "dax/" and its name when it names none.
func setID(e extension.Extension) string {
	if e.Set.ID != "" {
		return e.Set.ID
	}
	return "dax/" + e.Name
}

// setVersionOf is the version of the tool set an extension's tools are:
// the one its Set names, and "1" when it names none.
func setVersionOf(e extension.Extension) string {
	if e.Set.Version != "" {
		return e.Set.Version
	}
	return "1"
}

// inMemory is the executor of the extensions' tools in this process:
// workspace-mcp's server over the session's workspace, made for this one
// session, and connect's client of it over an MCP connection in memory, so
// that a tool here is reached as a box's is. It is no workspace and no
// provider of the session's: the session reads its own workspace for
// everything but the tools. The session closes it.
type inMemory struct {
	*connect.Remote
	ws     workspace.Workspace
	server *offer.Server
	served *mcp.ServerSession

	once sync.Once
	err  error
}

var (
	_ connect.Executor    = (*inMemory)(nil)
	_ connect.Batcher     = (*inMemory)(nil)
	_ connect.TaskResumer = (*inMemory)(nil)
)

// inProcess serves the tools of exts over ws in this process and connects
// to them: each extension with Tools is built once, at the read limit
// maxRead, on files, whose write lock what writes in this process shares.
// On an error nothing is left running and what was built is closed.
func inProcess(ctx context.Context, exts []extension.Extension, ws workspace.Workspace, maxRead int64, files *tool.Files) (connect.Executor, error) {
	builders, err := toolSets(func(int64) ([]extension.Extension, error) { return exts, nil }, files)
	if err != nil {
		return nil, err
	}
	held := make([]*heldSet, len(builders))
	for i, b := range builders {
		held[i] = &heldSet{build: b}
		builders[i] = held[i].builder
	}
	release := func() {
		for _, h := range slices.Backward(held) {
			h.release()
		}
	}
	maxRead = max(maxRead, 0)
	server, err := offer.NewServer(offer.ServeOptions{
		Name:         "dax",
		Version:      Version,
		MaxReadBytes: maxRead,
		// The client takes no offering without a kind and a root, and
		// nothing reads this one: Descriptor is the workspace's own.
		Descriptor: workspace.Descriptor{Kind: workspace.KindLocal, Root: cmp.Or(ws.Root(), "/")},
	}, toolset.Env{Workspace: ws, Files: files, MaxReadBytes: maxRead}, builders...)
	if err != nil {
		release()
		return nil, err
	}
	// The connection lasts until the session closes it, not as long as the
	// context it was opened under, and carries none of that context's values
	// to a tool.
	st, ct := mcp.NewInMemoryTransports()
	served, err := server.Connect(context.Background(), st, nil)
	if err != nil {
		err = errors.Join(err, server.Close())
		release()
		return nil, err
	}
	remote, err := connect.Connect(context.WithoutCancel(ctx), ct, connect.ConnectOptions{Name: "dax", Version: Version, MaxReadBytes: maxRead})
	if err != nil {
		_ = served.Close()
		_ = served.Wait()
		err = errors.Join(err, server.Close())
		release()
		return nil, err
	}
	return &inMemory{Remote: remote, ws: ws, server: server, served: served}, nil
}

// Descriptor is the workspace's, read at each call: a workspace reached
// over a connection may say another instance than the one it started as.
func (x *inMemory) Descriptor() workspace.Descriptor { return x.ws.Descriptor() }

// Facts is the tool's claim for the call, with a claim's error in the
// tool's own words.
func (x *inMemory) Facts(ctx context.Context, c connect.Call) (agenttool.Facts, error) {
	if err := argsError(c.Args); err != nil {
		return agenttool.Facts{}, err
	}
	f, err := x.Remote.Facts(ctx, c)
	return f, ownWords(err)
}

// BatchFacts is Facts of several calls in one request. A call whose
// arguments are not JSON cannot be sent: it has its own error, and the
// rest are read.
func (x *inMemory) BatchFacts(ctx context.Context, calls []connect.Call) ([]agenttool.Facts, []error, error) {
	facts, errs := make([]agenttool.Facts, len(calls)), make([]error, len(calls))
	var ask []connect.Call
	var at []int
	for i, c := range calls {
		if errs[i] = argsError(c.Args); errs[i] == nil {
			ask, at = append(ask, c), append(at, i)
		}
	}
	if len(ask) == 0 {
		return facts, errs, nil
	}
	got, gotErrs, err := x.Remote.BatchFacts(ctx, ask)
	if err != nil {
		return nil, nil, ownWords(err)
	}
	for j, i := range at {
		facts[i], errs[i] = got[j], ownWords(gotErrs[j])
	}
	return facts, errs, nil
}

// argsError is why args cannot be sent as a call's arguments, nil when
// they can.
func argsError(args json.RawMessage) error {
	if len(args) == 0 || json.Valid(args) {
		return nil
	}
	var v any
	return json.Unmarshal(args, &v)
}

// ownWords is err without the "executor: " connect puts before what a
// server says: the tools are in this process.
func ownWords(err error) error {
	if u := errors.Unwrap(err); u != nil && err.Error() == "executor: "+u.Error() {
		return u
	}
	return err
}

// Close ends the calls in flight and the connection, then the server's
// session, then the server, whose tools it closes, and waits for all of
// it. It may be called more than once.
func (x *inMemory) Close() error {
	x.once.Do(func() {
		// Both ends are closed by our hand: what they say of ending is no
		// error of Close.
		_ = x.Remote.Close()
		_ = x.served.Close()
		_ = x.served.Wait()
		x.err = x.server.Close()
	})
	return x.err
}

// endServedTasks records the end of the tasks of the tools served in this
// process that the agent let go of at its close. To agentturn a task of a
// server's is another owner's, which it leaves open for a resumed session
// to find; these end with the server, which the close ends. A task that
// ended by itself as the session closed has its end already: one is written
// only where the record still has the task open, on the path or on a branch
// the person left.
func (s *Session) endServedTasks(ctx context.Context, kept []agentturn.KeptTask) {
	x, ok := s.x.(*inMemory)
	if !ok || len(kept) == 0 || s.Kit == nil || s.Kit.Recorder() == nil {
		return
	}
	served, err := x.Tools(ctx)
	if err != nil {
		return
	}
	rec := s.Kit.Recorder()
	open, err := openTasksOf(ctx, rec)
	if err != nil {
		s.opts.log("reading the tasks the record has open: %v", err)
		return
	}
	for _, t := range kept {
		if !slices.ContainsFunc(served, func(st connect.Tool) bool { return st.Name() == t.Tool }) ||
			!slices.ContainsFunc(open, func(o session.OpenTask) bool { return o.CallID == t.CallID && o.Started.ID == t.TaskID }) {
			continue
		}
		wctx := agenttool.ContextWithRecorder(agenttool.WithCall(ctx, agenttool.Call{ID: t.CallID}), rec.RecordFunc())
		if err := agenttool.BackgroundEnd(wctx, agenttool.BackgroundKindTask, t.TaskID, "cancelled: "+agentturn.CancelReasonSessionClosed); err != nil {
			s.opts.log("recording the end of the task %s: %v", t.TaskID, err)
		}
	}
}

// openTasksOf are the tasks the session rec records has open, read from its
// store as it stands.
func openTasksOf(ctx context.Context, rec *session.Recorder) ([]session.OpenTask, error) {
	sess, err := rec.Store().Open(ctx, rec.SessionID())
	if err != nil {
		return nil, err
	}
	on, err := session.OpenTasks(sess, rec.ReadOptions()...)
	if err != nil {
		return nil, err
	}
	off, err := session.OpenOffPath(sess, rec.ReadOptions()...)
	return append(on, off...), err
}

// heldSet builds an extension's set once for the two times the server asks:
// offer.NewServer builds every set to check the tools' names and closes
// them, and builds them again for the session. The first time it is given
// stand-ins of the names, so that the extension's Tools is called once and
// its tools are closed once, with the session.
type heldSet struct {
	build  toolset.Builder
	set    toolset.Set
	built  bool
	served bool // the session's tools are the server's to close
}

// builder is build as the server calls it.
func (h *heldSet) builder(env toolset.Env) (toolset.Set, error) {
	if h.built {
		h.served = true
		return h.set, nil
	}
	// The set is built for the session that takes it, which takes tasks,
	// not for the check, which has no client yet.
	env.NoTasks = false
	set, err := h.build(env)
	if err != nil {
		return set, err
	}
	h.set, h.built = set, true
	check := set
	check.Close = nil
	check.Tools = make([]agenttool.Tool, len(set.Tools))
	for i, t := range set.Tools {
		if t != nil {
			check.Tools[i] = agenttool.NewFunc(t.Name(), t.Description(), t.Parameters(), func(context.Context, agenttool.Call) (agenttool.Result, error) {
				return agenttool.Result{}, errors.New("not the session's tool")
			})
		}
	}
	return check, nil
}

// release closes the tools built that the server never took, after an
// error.
func (h *heldSet) release() {
	if !h.built || h.served {
		return
	}
	h.served = true
	var tools []agenttool.Tool
	for _, t := range h.set.Tools {
		if t != nil {
			tools = append(tools, t)
		}
	}
	_ = agenttool.Set(tools).Close()
}

// distinctNames is an error naming the first extension in list whose
// name an earlier one has, or whose tool set an earlier one has. A set
// is named for its extension unless the extension names one, so two
// extensions of one name, or two naming one set, would be two sets of one
// ID, which an offering may not name twice.
func distinctNames(list []extension.Extension) error {
	seen := map[string]bool{}
	sets := map[string]bool{}
	for _, e := range list {
		if seen[e.Name] {
			return fmt.Errorf("two extensions named %s", e.Name)
		}
		seen[e.Name] = true
		id := setID(e)
		if sets[id] {
			return fmt.Errorf("two extensions name the tool set %s", id)
		}
		sets[id] = true
	}
	return nil
}

// toolSets are the builders of the extensions with Tools in exts, one
// for each, in order. A session's sets are built over the environment
// the library gives, its workspace and its read limit, and over files,
// the session's own. exts is called with that read limit, so a served
// session's extensions are built at the limit it asked for; an in-process
// session's is the same list whatever the limit.
func toolSets(exts func(maxRead int64) ([]extension.Extension, error), files *tool.Files) ([]toolset.Builder, error) {
	list, err := exts(tool.DefaultMaxRead)
	if err != nil {
		return nil, err
	}
	if err := distinctNames(list); err != nil {
		return nil, err
	}
	var out []toolset.Builder
	for _, e := range list {
		if e.Tools == nil {
			continue
		}
		name := e.Name
		out = append(out, func(env toolset.Env) (toolset.Set, error) {
			list, err := exts(env.MaxReadBytes)
			if err != nil {
				return toolset.Set{}, err
			}
			i := slices.IndexFunc(list, func(x extension.Extension) bool { return x.Name == name })
			if i < 0 || list[i].Tools == nil {
				return toolset.Set{}, fmt.Errorf("extension %s is not one of the session's", name)
			}
			return setOf(list[i], files, env), nil
		})
	}
	return out, nil
}

// setOf is extension e's set, its tools built over env: env's workspace,
// read limit and task setting, and files. Each tool stops the task of a
// call its caller gave up on (stopAbandoned).
func setOf(e extension.Extension, files *tool.Files, env toolset.Env) toolset.Set {
	if files == nil {
		// No session files (ServedSets with nil): the set's tools act over
		// the environment's own workspace, as a served session's do.
		files = tool.NewFiles(env.Workspace)
	}
	te := extension.ToolEnv{
		Workspace:    env.Workspace,
		Files:        files,
		MaxReadBytes: env.MaxReadBytes,
		NoTasks:      env.NoTasks,
	}
	tools := slices.Clone(e.Tools(te))
	for i, t := range tools {
		if t != nil {
			tools[i] = stopAbandoned(t)
		}
	}
	return toolset.Set{
		ID:       setID(e),
		Version:  setVersionOf(e),
		Tools:    tools,
		ReadOnly: slices.Clone(e.ReadOnly),
	}
}

// stopAbandoned is t with the task of a call its caller gave up on
// cancelled. A cancelled call's answer reaches no one, so a task it hands
// back would run where no agent could see or stop it: a background command
// cancelled in its first second, say, before the call has answered. It can
// go when dax takes the agenttool release after v0.0.46, whose mcpserver
// does the same for every tool of every server.
func stopAbandoned(t agenttool.Tool) agenttool.Tool {
	return agenttool.Wrap(t, func(ctx context.Context, call agenttool.Call) (agenttool.Result, error) {
		res, err := t.Execute(ctx, call)
		if res.Task != nil && ctx.Err() != nil {
			_ = res.Task.Cancel(context.WithoutCancel(ctx))
		}
		return res, err
	})
}

// ServedSets are the builders of the extensions' tools that `dax
// execute` and `dax workspace-mcp` serve: exts builds the extensions at a session's read limit,
// and files is the one tool.Files every served session shares, so their
// writes share one lock. It is exported
// for package dax's execute and workspace-mcp (execute.go,
// workspacemcp.go), which serve them.
//
// With files nil, each set's Files is built over the workspace its
// environment gives it. That is for the box's relay (workspace-mcp's box
// server), which builds the sets over its own throwaway workspace only to
// read their definitions, and the place's offering then serves them over
// the place's workspace.
func ServedSets(exts func(maxRead int64) ([]extension.Extension, error), files *tool.Files) ([]toolset.Builder, error) {
	return toolSets(exts, files)
}
