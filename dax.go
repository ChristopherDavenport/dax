// Package dax is a coding agent: a terminal client, a REPL, or one
// prompt with -p, over an Open Responses model, under a policy,
// recording every session. Command dax (./cmd/dax) is Main with no
// options.
//
// dax is a minimal core meant to be extended. The session (the model,
// the store, the policy, the workspace, AGENTS.md, MCP servers,
// compaction) knows no tool. Everything the model can do comes from an
// extension.Extension, and dax's own are extensions like any other:
// dax-coding (package ext/coding) has the file tools and bash,
// dax-skills skills, dax-memory memory, dax-a2a the user's A2A peers and
// those the model creates, dax-toolsearch the large MCP servers' tools
// held back until the model loads them. A program built on dax adds its own with
// WithExtension, on the same terms, and may leave one of dax's out with
// WithoutExtension; it keeps the flags, the config files, the
// providers, the session store and the fronts.
//
//	func main() {
//		os.Exit(dax.Main(context.Background(), os.Args[1:],
//			dax.WithName("acme", ""),
//			dax.WithExtension(extension.Extension{
//				Name:      "acme-deploy",
//				Tools:     func(e extension.ToolEnv) []agenttool.Tool { return []agenttool.Tool{deploy.New(e.Workspace)} },
//				Matchers:  extension.FixedMatchers(map[string]agentpolicy.ToolMatcher{"deploy": {Match: agentpolicy.GlobMatcher("env")}}),
//				Policy:    policy.Rules{Allow: []string{"deploy(staging)"}},
//				Renderers: func(string) toolview.Renderers { return toolview.Renderers{"deploy": deploy.Renderer{}} },
//			})))
//	}
//
// A program that wants a front of its own builds the session with
// agent.New and the same extensions.
//
// dax is pre-1.0: the exported API of this package, agent, extension,
// policy, tool, toolrender and the ext packages may change in a minor
// version, and the CHANGELOG says when.
package dax

import (
	"context"
	"errors"
	"fmt"
	"log"
	"log/slog"
	"os"
	"slices"

	"github.com/ChristopherDavenport/dax/agent"
	"github.com/ChristopherDavenport/dax/ext/a2a"
	"github.com/ChristopherDavenport/dax/ext/agents"
	"github.com/ChristopherDavenport/dax/ext/boxcheck"
	"github.com/ChristopherDavenport/dax/ext/boxfetch"
	"github.com/ChristopherDavenport/dax/ext/boxservice"
	"github.com/ChristopherDavenport/dax/ext/coding"
	"github.com/ChristopherDavenport/dax/ext/hooks"
	"github.com/ChristopherDavenport/dax/ext/language"
	"github.com/ChristopherDavenport/dax/ext/memory"
	"github.com/ChristopherDavenport/dax/ext/plan"
	"github.com/ChristopherDavenport/dax/ext/shadow"
	"github.com/ChristopherDavenport/dax/ext/skills"
	"github.com/ChristopherDavenport/dax/ext/tasks"
	"github.com/ChristopherDavenport/dax/ext/toolsearch"
	"github.com/ChristopherDavenport/dax/ext/workspaces"
	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/internal/boxplace"
	"github.com/ChristopherDavenport/dax/internal/render"
)

// Option configures Main.
type Option func(*program)

// WithName names the program, for the usage line, the banner, the
// resume command, the client header and the session header, and for
// the agent in the system prompt. An empty version is the main
// module's, as `go install` stamps it, or devel for a build that has
// none; never dax's, which would put dax's version under another name. The config files and the session store are still dax's:
// ~/.config/dax, .dax and ~/.dax.
func WithName(name, version string) Option {
	return func(p *program) {
		p.name, p.named = name, true
		if version == "" {
			version = buildVersion("devel")
		}
		p.version = version
	}
}

// WithExtension adds e after dax's extensions, in the order given.
// Two extensions that claim one name, a tool's, an alias or their own,
// are an error at start.
func WithExtension(e extension.Extension) Option {
	return func(p *program) { p.ext = append(p.ext, e) }
}

// WithoutExtension leaves out the dax extension called name (dax-coding,
// dax-skills, dax-memory or dax-a2a), whatever the settings say. A name
// that is none of them is an error at start, except dax-agents, an
// extension dax had, which leaves nothing out. dax-a2a also draws the
// calls of tools dax no longer has (task, explore, fork), so without it
// an old record's are drawn as raw text.
func WithoutExtension(name string) Option {
	return func(p *program) { p.without = append(p.without, name) }
}

// program is what the options configure.
type program struct {
	name, version string
	// named is set by WithName; without it the session is dax's.
	named   bool
	ext     []extension.Extension
	without []string
	// args is the command line after the program's name, which the
	// command that resumes a session in a herdr pane repeats.
	args []string
	// boxServer makes a --box session's box server; nil is
	// boxplace.NewServer. A test sets it to see the options the command
	// line gives a box, with no docker.
	boxServer func(context.Context, boxplace.Options, boxplace.ServerSettings) (*boxplace.Server, error)
}

// Main runs dax with args, the command line after the program's name,
// and returns the process's exit status: 0, or 1 after printing the
// error; after -p, 3 for a run that stopped, 4 for one that requires
// input and 5 for one aborted (README, "Exit status").
func Main(ctx context.Context, args []string, opts ...Option) int {
	p := program{name: "dax", version: buildVersion(agent.Version)}
	for _, o := range opts {
		o(&p)
	}
	holdLogs()
	if err := run(ctx, args, p); err != nil {
		// A -p run that ended other than done has said how; its status
		// says it again for the caller.
		var ended *runEnded
		if errors.As(err, &ended) {
			return ended.status
		}
		var said *commandExit
		if errors.As(err, &said) {
			return said.status
		}
		// The program has ended, so no /compact is offered.
		if s, ok := render.Explain(err, false); ok {
			// The provider's raw JSON is the record's, not the user's.
			fmt.Fprintf(os.Stderr, "%s: %s\n", p.name, s)
		} else {
			fmt.Fprintf(os.Stderr, "%s: %v\n", p.name, err)
		}
		if h := hint(err); h != "" {
			fmt.Fprintf(os.Stderr, "%s: %s\n", p.name, h)
		}
		return 1
	}
	return 0
}

// holdLogs sends what the libraries write to Go's own loggers, a2a-go's and
// net/http's among them, where dax warns: a line on standard error while the
// terminal client has the screen is drawn over it and stays there. Below a
// warning they say what the call's own result says, so that is dropped.
func holdLogs() {
	log.SetOutput(render.CleanWriter(agent.LabelledWarnings("dax")))
	slog.SetLogLoggerLevel(slog.LevelWarn)
}

// daxExtensions are dax's extensions WithoutExtension leaves out, and
// goneExtensions those dax had, which it still takes.
var (
	daxExtensions  = []string{coding.Name, skills.Name, memory.Name, a2a.Name}
	goneExtensions = []string{agents.Name}
)

// extensions are defaults, dax's as the settings chose them, less those
// the program left out, then the program's.
func (p program) extensions(defaults []extension.Extension) ([]extension.Extension, error) {
	for _, n := range p.without {
		if !slices.Contains(daxExtensions, n) && !slices.Contains(goneExtensions, n) {
			return nil, fmt.Errorf("WithoutExtension(%q): dax's extensions are %v", n, daxExtensions)
		}
	}
	var out []extension.Extension
	for _, e := range defaults {
		if !slices.Contains(p.without, e.Name) {
			out = append(out, e)
		}
	}
	return append(out, p.ext...), nil
}

// choice is what the settings choose of dax's own extensions.
// dax-coding is always built; the zero value is it alone.
type choice struct {
	// MaxReadBytes is dax-coding's read limit; zero is the default.
	MaxReadBytes int64
	// Agents lets dax-a2a create peers, which run on SubagentModel.
	Agents        bool
	SubagentModel string
	// Models is the user's model catalogue, the entries a sub-agent or
	// peer call names by name, sorted by name.
	Models []agents.ModelEntry
	// Skills builds dax-skills over SkillsDirs, trusting their
	// allowed-tools when TrustSkills.
	Skills      bool
	SkillsDirs  []string
	TrustSkills bool
	// MemoryDir builds dax-memory over it when not empty, with
	// MemoryBackground's pass after a run.
	MemoryDir        string
	MemoryBackground memory.Background
	// MemoryIndex are the memory scopes ("user", "project") the block
	// renders as an index (memory.index_scopes).
	MemoryIndex []string
	// Peers are dax-a2a's remote agents. dax-a2a is always built, and
	// offers nothing without them.
	Peers []a2a.Remote
	// Hooks are the user's hooks: dax-hooks is built when there is one.
	Hooks hooks.Options
	// LanguageServers are the ecosystems whose language servers dax-language
	// may start: it is built when there is one. A served command never has
	// them (the library's own --language-servers serves the set there).
	LanguageServers []string
	// LanguageServersMax is the most that run at once; 0 is the library's.
	LanguageServersMax int
	// ExecutorSession says the tools run in an executor's workspace (a box, an
	// executor command or URL, or a directory over ssh), not in process: dax-language
	// builds no tool of its own and claims the set where it is offered, and dax-check
	// and dax-service are claimed where it serves them. What the workspace
	// serves is read when the session binds its tools, not guessed here.
	ExecutorSession bool
	// Checks, when set, has dax-check build the check set in process, in place.
	Checks *boxcheck.Local
	// Shadow, when set, has dax-shadow judge the session's calls; its
	// Extensions are filled here.
	Shadow *shadow.Options
	// Workspaces, when set, has dax-workspaces over it: a --box session's, or one on
	// this machine whose config turns workspaces on.
	Workspaces *boxWorkspaces
}

// selected are dax's extensions as c chooses them, less those the
// program left out, then the program's: what a session offers the
// model, and, of those with Tools, what `execute` serves.
func (p program) selected(c choice) ([]extension.Extension, error) {
	defaults := []extension.Extension{coding.New(c.MaxReadBytes)}
	if c.Skills {
		defaults = append(defaults, skills.New(skills.Options{Dirs: c.SkillsDirs, Trust: c.TrustSkills}))
	}
	if c.MemoryDir != "" {
		defaults = append(defaults, memory.New(c.MemoryDir, memory.WithBackground(c.MemoryBackground), memory.WithIndex(c.MemoryIndex...)))
	}
	defaults = append(defaults, a2a.New(a2a.Options{Remotes: c.Peers, Subagent: agents.Options{Model: c.SubagentModel, Models: c.Models}, NoCreate: !c.Agents}), plan.New(), toolsearch.New(), tasks.New(), boxfetch.New())
	if c.ExecutorSession || c.Checks != nil {
		defaults = append(defaults, boxcheck.New(boxcheck.Options{Local: c.Checks}))
	}
	if c.ExecutorSession {
		defaults = append(defaults, boxservice.New(boxservice.Options{}))
	}
	if c.Workspaces != nil {
		defaults = append(defaults, workspaces.New(c.Workspaces))
	}
	if len(c.LanguageServers) > 0 {
		defaults = append(defaults, language.New(language.Options{Servers: c.LanguageServers, MaxRunning: c.LanguageServersMax, Served: c.ExecutorSession}))
	}
	if len(c.Hooks.PreToolUse) > 0 || len(c.Hooks.PostToolUse) > 0 {
		defaults = append(defaults, hooks.New(c.Hooks))
	}
	exts, err := p.extensions(defaults)
	if err == nil && c.Shadow != nil {
		// Last, since it reads what the others allow, the program's among them.
		o := *c.Shadow
		o.Extensions = exts
		for _, e := range exts {
			if e.Name == a2a.Name {
				o.Delegation = e.Owns
			}
		}
		exts = append(slices.Clone(exts), shadow.New(o))
	}
	return exts, err
}

// hasExtension reports whether exts holds the one called name.
func hasExtension(exts []extension.Extension, name string) bool {
	return slices.ContainsFunc(exts, func(e extension.Extension) bool { return e.Name == name })
}
