package agent

// This file is the extensions' tools as workspace-mcp's tool sets: each
// extension with Tools is one toolset.Builder, built through toolSets,
// so the session binds, serves and pairs them by set ID as the library
// does (docs/design.md, "In dax, after the switch").

import (
	"fmt"
	"slices"

	workspace "github.com/ChristopherDavenport/agentworkspace"
	"github.com/ChristopherDavenport/workspace-mcp/connect"
	"github.com/ChristopherDavenport/workspace-mcp/toolset"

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

// sessionTools are the parts of a tool environment a session owns and
// gives its tools, which a served set does not have: its files, the one
// lock its writes share, and the hooks a tool reports to. A served set
// (`dax execute`) has no hooks, the session that runs its tools being
// another process, so both are nil there.
type sessionTools struct {
	files    *tool.Files
	deliver  func(extension.Delivery) error
	inMotion func(list func() []extension.Moving)
}

// inProcess is the executor of exts' tools in this process: each
// extension with Tools is built over ws at the read limit maxRead, with
// the session's own parts t, and its calls run here with no wire.
func inProcess(exts []extension.Extension, ws workspace.Workspace, maxRead int64, t sessionTools) (connect.Executor, error) {
	builders, err := toolSets(func(int64) ([]extension.Extension, error) { return exts, nil }, t)
	if err != nil {
		return nil, err
	}
	return connect.InProcess(toolset.Env{Workspace: ws, MaxReadBytes: maxRead}, builders...)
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
// the library gives: its workspace, its read limit and whether it is
// served. exts is called with that read limit, so a served session's
// extensions are built at the limit it asked for; an in-process
// session's is the same list whatever the limit.
func toolSets(exts func(maxRead int64) ([]extension.Extension, error), t sessionTools) ([]toolset.Builder, error) {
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
			return setOf(list[i], t, env), nil
		})
	}
	return out, nil
}

// setOf is extension e's set, its tools built over env as the session
// gives them: the session's files and hooks, and env's workspace, read
// limit and served and task settings.
func setOf(e extension.Extension, t sessionTools, env toolset.Env) toolset.Set {
	files := t.files
	if files == nil {
		// No session files (ServedSets with nil): the set's tools act over
		// the environment's own workspace, as a served session's do.
		files = tool.NewFiles(env.Workspace)
	}
	te := extension.ToolEnv{
		Workspace:    env.Workspace,
		Files:        files,
		MaxReadBytes: env.MaxReadBytes,
		Served:       env.Served,
		NoTasks:      env.NoTasks,
		Deliver:      t.deliver,
		InMotion:     t.inMotion,
	}
	return toolset.Set{
		ID:       setID(e),
		Version:  setVersionOf(e),
		Tools:    e.Tools(te),
		ReadOnly: slices.Clone(e.ReadOnly),
	}
}

// ServedSets are the builders of the extensions' tools that `dax
// execute` and `dax workspace-mcp` serve: exts builds the extensions at a session's read limit,
// and files is the one tool.Files every served session shares, so their
// writes share one lock. The served sets have no hooks to the session
// (toolSets), and the caller serves them with Served set. It is exported
// for package dax's execute and workspace-mcp (execute.go,
// workspacemcp.go), which serve them.
//
// With files nil, each set's Files is built over the workspace its
// environment gives it. That is for the box's relay (workspace-mcp's box
// server), which builds the sets over its own throwaway workspace only to
// read their definitions, and the place's offering then serves them over
// the place's workspace.
func ServedSets(exts func(maxRead int64) ([]extension.Extension, error), files *tool.Files) ([]toolset.Builder, error) {
	return toolSets(exts, sessionTools{files: files})
}
