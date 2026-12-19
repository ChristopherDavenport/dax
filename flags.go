package dax

// This file is the session's flags as data: each flag one definition
// (its name, shorthand, default, usage and the setting it overrides when
// given), the rules between flags, and the guidance for a flag written
// as the old command line wrote it.

import (
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/ChristopherDavenport/dax/agent"
	"github.com/ChristopherDavenport/dax/internal/cmdline"
	"github.com/ChristopherDavenport/dax/internal/config"
)

// flagDef is one flag: its name, its one-letter shorthand if any, its
// usage, where its value is kept (holding the default), and land, which
// puts the value in the config.Flags field it overrides when the flag is
// given; nil land is a flag no setting takes.
type flagDef struct {
	name, shorthand, usage string
	add                    func(fs *pflag.FlagSet, d flagDef)
	land                   func(*config.Flags) error
}

// flagOf defines a flag whose value is kept in *p, def its default,
// which pflag puts in *p when the flag is defined.
func flagOf[T string | bool | int | int64 | float64 | time.Duration](p *T, name string, def T, usage string) flagDef {
	return flagDef{name: name, usage: usage, add: func(fs *pflag.FlagSet, d flagDef) {
		switch p := any(p).(type) {
		case *string:
			fs.StringVarP(p, d.name, d.shorthand, any(def).(string), d.usage)
		case *bool:
			fs.BoolVarP(p, d.name, d.shorthand, any(def).(bool), d.usage)
		case *int:
			fs.IntVarP(p, d.name, d.shorthand, any(def).(int), d.usage)
		case *int64:
			fs.Int64VarP(p, d.name, d.shorthand, any(def).(int64), d.usage)
		case *float64:
			fs.Float64VarP(p, d.name, d.shorthand, any(def).(float64), d.usage)
		case *time.Duration:
			fs.DurationVarP(p, d.name, d.shorthand, any(def).(time.Duration), d.usage)
		}
	}}
}

// short gives the flag a one-letter shorthand.
func (d flagDef) short(s string) flagDef { d.shorthand = s; return d }

// to is where the flag lands in config.Flags when it is given.
func (d flagDef) to(land func(*config.Flags)) flagDef {
	d.land = func(f *config.Flags) error { land(f); return nil }
	return d
}

// toChecked is to for a value that can be refused on its way there.
func (d flagDef) toChecked(land func(*config.Flags) error) flagDef { d.land = land; return d }

// defineFlags adds defs to fs.
func defineFlags(fs *pflag.FlagSet, defs []flagDef) {
	for _, d := range defs {
		d.add(fs, d)
	}
}

// landFlags is config.Flags from the defs given on the command line:
// each field a flag fills is set when, and only when, it was given.
func landFlags(fs *pflag.FlagSet, defs []flagDef) (config.Flags, error) {
	var f config.Flags
	for _, d := range defs {
		if d.land != nil && fs.Changed(d.name) {
			if err := d.land(&f); err != nil {
				return config.Flags{}, err
			}
		}
	}
	return f, nil
}

// pick are the defs named, in defs' order.
func pick(defs []flagDef, names ...string) []flagDef {
	var out []flagDef
	for _, d := range defs {
		if slices.Contains(names, d.name) {
			out = append(out, d)
		}
	}
	return out
}

// sessionFlags are the flags dax and dax serve share: the settings, the
// store and where the tools act.
type sessionFlags struct {
	provider, model, subagentModel, baseURL                 string
	apiKeyEnv, apiKeyCommand, apiKeyLogin                   string
	sessionHeader, clientHeader, cacheTTL, subagentCacheTTL string
	config                                                  string
	think, showReasoning, coAuthor                          bool
	effort                                                  string
	instructionRefresh                                      string
	noPolicy                                                bool
	mode                                                    string
	sessions, resume, sync                                  string
	compact                                                 int
	mcp, executor, workspace, serversWorkspace              string
	box                                                     bool
	boxHost, boxProfile, boxConfine, boxInternet            string
	executorPassEnv                                         string
	languageServers                                         string
	checksFile                                              string
	ecosystemChecks                                         string
	languageServersMax                                      int
	agents, compactServer, agentsMD                         bool
	agentsMDGlobal                                          string
	skills, trustSkills, trustMCP                           bool
	memory, memoryBackground, pricingFile                   string
	contextWindow, maxTurns, maxTokens                      int
	maxCost                                                 float64
	bare                                                    bool
}

func (s *sessionFlags) defs() []flagDef {
	return []flagDef{
		flagOf(&s.provider, "provider", "", "model provider: ollama (default), openai, openrouter, openresponses, anthropic, gemini, vertex or claude-cli").
			to(func(f *config.Flags) { f.Provider = &s.provider }),
		flagOf(&s.model, "model", "", "model name; empty takes the provider's default").
			to(func(f *config.Flags) { f.Model = &s.model }),
		flagOf(&s.subagentModel, "subagent-model", "", "the sub-agents' model; empty takes the provider's default for them, else --model").
			to(func(f *config.Flags) { f.SubagentModel = &s.subagentModel }),
		flagOf(&s.baseURL, "base-url", "", "endpoint of an Open Responses server (ollama and openresponses providers), or of a Messages API server (anthropic)").
			to(func(f *config.Flags) { f.BaseURL = &s.baseURL }),
		flagOf(&s.apiKeyEnv, "api-key-env", "", "environment variable holding the openresponses provider's key").
			to(func(f *config.Flags) { f.APIKeyEnv = &s.apiKeyEnv }),
		flagOf(&s.apiKeyCommand, "api-key-command", "", "command line whose output is the provider's key, run again as the key ages or is refused; split as a shell splits words, nothing expanded").
			toChecked(func(f *config.Flags) error {
				argv, err := cmdline.Split(s.apiKeyCommand)
				if err != nil {
					return fmt.Errorf("--api-key-command: %w", err)
				}
				if argv == nil {
					argv = []string{}
				}
				f.APIKeyCommand = argv
				return nil
			}),
		flagOf(&s.apiKeyLogin, "api-key-login", "", "how to sign in again when the key command fails or its key is refused, a URL or a command; shown with the error").
			to(func(f *config.Flags) { f.APIKeyLogin = &s.apiKeyLogin }),
		flagOf(&s.sessionHeader, "session-header", "", "header that carries each model call's session ID, for a server that groups calls by session").
			to(func(f *config.Flags) { f.SessionHeader = &s.sessionHeader }),
		flagOf(&s.clientHeader, "client-header", "", "header that carries dax's name and version, for a server that records which client called").
			to(func(f *config.Flags) { f.ClientHeader = &s.clientHeader }),
		flagOf(&s.cacheTTL, "cache-ttl", "", "how long Claude's prompt cache keeps the main conversation: 1h (the default) or 5m (anthropic and vertex)").
			to(func(f *config.Flags) { f.CacheTTL = &s.cacheTTL }),
		flagOf(&s.subagentCacheTTL, "subagent-cache-ttl", "", "how long Claude's prompt cache keeps a sub-agent's requests: 5m (the default) or 1h (anthropic and vertex)").
			to(func(f *config.Flags) { f.SubagentCacheTTL = &s.subagentCacheTTL }),
		flagOf(&s.config, "config", "", "user config file; default ~/.config/dax/config.json"),
		flagOf(&s.think, "think", true, "request and show reasoning").
			to(func(f *config.Flags) { f.Think = &s.think }),
		flagOf(&s.showReasoning, "show-reasoning", false, "start the terminal client with reasoning expanded; ctrl+r still toggles").
			to(func(f *config.Flags) { f.ShowReasoning = &s.showReasoning }),
		flagOf(&s.coAuthor, "co-author", false, "tell the model to end each git commit message it writes with a Co-Authored-By trailer naming dax and the model").
			to(func(f *config.Flags) { f.CoAuthor = &s.coAuthor }),
		flagOf(&s.effort, "effort", "", "the reasoning effort --think asks for: minimal, low (default), medium, high or xhigh").
			to(func(f *config.Flags) { f.Effort = &s.effort }),
		flagOf(&s.instructionRefresh, "instruction-refresh", "", "when the instructions are rendered again: when_cold (the default; held while the prompt cache is warm), never or each_call").
			to(func(f *config.Flags) { f.InstructionRefresh = &s.instructionRefresh }),
		flagOf(&s.noPolicy, "no-policy", false, "the old name of --mode bypassPermissions: run every call no deny rule refuses, without asking").
			to(func(f *config.Flags) { f.NoPolicy = s.noPolicy }),
		flagOf(&s.mode, "mode", "", "the permission mode to start in: default, acceptEdits, plan, dontAsk or bypassPermissions (/mode changes it); default policy.default_mode").
			to(func(f *config.Flags) { f.Mode = &s.mode }),
		flagOf(&s.sessions, "sessions", agent.DefaultRoot(), "session store, a content-addressed store for every project; empty disables recording"),
		flagOf(&s.resume, "resume", "", "continue the session with this ID"),
		flagOf(&s.sync, "sync", "append", "when an append is durable: every append, on a response or output (response), or at exit (never)"),
		flagOf(&s.compact, "compact", 0, "fold the transcript through a local summary above this many estimated tokens; default three quarters of the model's context window when the vendor reports it, at most 250000, 0 disables"),
		flagOf(&s.mcp, "mcp", "", "command line of one more stdio MCP server, offered as mcp__cli__<tool>; split as a shell splits words, nothing expanded"),
		flagOf(&s.executor, "executor", "", "command line that starts dax execute where the tools are to act (docker exec -i box dax execute --root /work), split as a shell splits words with nothing expanded, or the http:// or https:// URL where dax execute --listen serves; the tools run there; \"\" clears the config's").
			to(func(f *config.Flags) { f.Executor = &s.executor }),
		flagOf(&s.workspace, "workspace", "", "the https:// URL, or http:// to loopback, where dax workspace serves: the tools and the policy run here and act in that workspace, its token from $"+config.WorkspaceTokenEnv+" or the config's workspace.token_env; or ssh://[user@]host[:port]/path (/~/ for the home there), a directory on another machine where ssh starts this dax to run the tools; \"\" clears the config's").
			to(func(f *config.Flags) { f.Workspace = &s.workspace }),
		flagOf(&s.serversWorkspace, "servers-workspace", "", "the https:// URL, or http:// to loopback, of a dax workspace granted servers alone (--scopes servers), whose offered MCP servers the session connects beside wherever its tools act, and nothing else: one holding a secret of that host's, say; its token from $"+config.ServersWorkspaceTokenEnv+" or the config's servers_workspace.token_env; \"\" clears the config's").
			to(func(f *config.Flags) { f.ServersWorkspace = &s.serversWorkspace }),
		flagOf(&s.box, "box", false, "run the tools in this project's box: a place made from the box host config's profile, ended with the session; --box=false runs here despite the config's box").
			to(func(f *config.Flags) { f.Box = &s.box }),
		flagOf(&s.boxHost, "box-host", "", "with --box, in place of box.host: local alone, this machine's docker (docker over ssh is gone: use --workspace ssh://)").
			to(func(f *config.Flags) { f.BoxHost = &s.boxHost }),
		flagOf(&s.boxProfile, "box-profile", "", "with --box, the box host config's profile, in place of box.profile").
			to(func(f *config.Flags) { f.BoxProfile = &s.boxProfile }),
		flagOf(&s.boxConfine, "box-confine", "", "with --box, which of the box's tools the policy takes as confined, so a bare ask rule for them does not ask: off, units (MCP units with no internet and no files of yours beyond a read-only project) or workspace (those and bash, write and edit in a box with no internet); see docs/sandbox.md").
			to(func(f *config.Flags) { f.BoxConfine = &s.boxConfine }),
		flagOf(&s.boxInternet, "box-internet", "", "with --box, narrow the profile's internet for this run: off, allow (its hosts, or box.tighten's) or on; HTTP and HTTPS through the box's proxy, for every session in the box").
			to(func(f *config.Flags) { f.BoxInternet = &s.boxInternet }),
		flagOf(&s.executorPassEnv, "executor-pass-env", "", "variables, separated by commas, that the --executor command alone is given, credentials included (SSH_AUTH_SOCK); overrides executor.pass_env, \"\" clears it").
			to(func(f *config.Flags) {
				f.ExecutorPassEnv = []string{}
				if strings.TrimSpace(s.executorPassEnv) != "" {
					for _, v := range strings.Split(s.executorPassEnv, ",") {
						f.ExecutorPassEnv = append(f.ExecutorPassEnv, strings.TrimSpace(v))
					}
				}
			}),
		flagOf(&s.languageServers, "language-servers", "", "turn on the language server tools for these ecosystems, separated by commas, or all (go, rust, ...): definition, references, hover, symbols, rename, diagnostics and language_server. A language server runs the project's code to analyse it, so each start asks you unless a rule allows it; overrides language_servers, \"\" turns them off").
			to(func(f *config.Flags) {
				f.LanguageServers = []string{}
				if strings.TrimSpace(s.languageServers) != "" {
					for _, v := range strings.Split(s.languageServers, ",") {
						f.LanguageServers = append(f.LanguageServers, strings.TrimSpace(v))
					}
				}
			}),
		flagOf(&s.languageServersMax, "language-servers-max", 0, "the most language servers that run at once (0 is the library's default, 4); overrides language_servers_max").
			to(func(f *config.Flags) { f.LanguageServersMax = &s.languageServersMax }),
		flagOf(&s.agents, "agents", true, "offer peer_create, for agents the main agent creates, and fork (default on)").
			to(func(f *config.Flags) { f.Agents = &s.agents }),
		flagOf(&s.compactServer, "compact-server", false, "with --compact, use the server's compaction endpoint instead of a local summary"),
		flagOf(&s.agentsMD, "agents-md", true, "put ~/.dax/AGENTS.md, the agents_md_global files and the AGENTS.md files from the repository's root down to this directory in the instructions"),
		flagOf(&s.agentsMDGlobal, "agents-md-global", "", "your own instruction files for every session, separated by "+string(filepath.ListSeparator)+" as in PATH; overrides agents_md_global, \"\" clears it").
			to(func(f *config.Flags) {
				// A list of paths, split as PATH is, so a path may hold a space.
				f.AgentsMDGlobal = filepath.SplitList(s.agentsMDGlobal)
				if f.AgentsMDGlobal == nil {
					f.AgentsMDGlobal = []string{}
				}
			}),
		flagOf(&s.skills, "skills", true, "offer the skills in .dax/skills, ~/.dax/skills and the config's skills_dirs through the skill tool"),
		flagOf(&s.trustSkills, "trust-skills", false, "let a skill's allowed-tools run unasked until the next message"),
		flagOf(&s.trustMCP, "trust-mcp", false, "start the MCP servers the project's config names and those a workspace offers, and trust these lists for the project from now on"),
		flagOf(&s.memory, "memory", "", "memory store directory (default ~/.dax/memory, or the config's); off or empty disables memory").
			to(func(f *config.Flags) {
				m := s.memory
				if m == "off" {
					m = ""
				}
				f.MemoryDir = &m
			}),
		flagOf(&s.memoryBackground, "memory-background", "", "the background memory pass after a run: off, propose (asks at your next prompt) or auto (writes unasked); overrides the config's memory.background").
			to(func(f *config.Flags) { f.MemoryBackground = &s.memoryBackground }),
		flagOf(&s.pricingFile, "pricing-file", "", "JSON file of model prices for the terminal client's session cost, and for --max-cost").
			to(func(f *config.Flags) { f.PricingFile = &s.pricingFile }),
		flagOf(&s.ecosystemChecks, "ecosystem-checks", "", "the ecosystems (go, rust, typescript, python, or all; a comma list) whose checks a session in a local directory derives from its project with no config: go-test and go-vet for a Go module, run in place as you, never definitive, and asked about before the first run. Default all; off turns them off; overrides ecosystem_checks").
			to(func(f *config.Flags) {
				f.EcosystemChecks = []string{}
				for _, v := range strings.Split(s.ecosystemChecks, ",") {
					if v = strings.TrimSpace(v); v != "" {
						f.EcosystemChecks = append(f.EcosystemChecks, v)
					}
				}
			}),
		flagOf(&s.checksFile, "checks", "", "a JSON file of checks (checks, check_kept_runs, check_clip_bytes, as the box host config has them) offered to the model as check, check_status and check_output, run in place on this machine as you; it must lie outside the project; overrides checks_file, \"\" turns them off. Where the tools run elsewhere (an executor, ssh, a box) the checks are that side's own").
			to(func(f *config.Flags) { f.ChecksFile = &s.checksFile }),
		flagOf(&s.contextWindow, "context-window", 0, "the context window, in tokens, the model is served at, which sizes the default compaction budget; overrides the config's context_window for the model and what the vendor says, 0 leaves them"),
		flagOf(&s.maxTurns, "max-turns", 0, "stop each run after this many turns (stopped, max_turns); overrides max_turns, 0 is no limit").
			to(func(f *config.Flags) { f.MaxTurns = &s.maxTurns }),
		flagOf(&s.maxTokens, "max-tokens", 0, "stop a run before its next model call once the session's model calls, the sub-agents' among them, have used this many tokens; 0 is no limit"),
		flagOf(&s.maxCost, "max-cost", 0, "stop a run before its next model call once the session's model calls, the sub-agents' among them, have cost this many US dollars by the pricing file, which must price the model; 0 is no limit"),
		flagOf(&s.bare, "bare", false, "leave out your own config, ~/.dax/AGENTS.md, agents_md_global, skills and memory, for a run that does not depend on your home directory; --config, --agents-md, --agents-md-global, --skills or --memory beside it brings that one back"),
	}
}

// frontFlags are the root's own: the front, and -p's.
type frontFlags struct {
	prompt, front, result, trajectory string
	timeout                           time.Duration
	snapshot, verbose                 bool
}

func (f *frontFlags) defs() []flagDef {
	return []flagDef{
		flagOf(&f.front, "front", "", "front end: tui, repl or acp (an editor over the Agent Client Protocol on standard input and output); default tui on a terminal, repl otherwise"),
		flagOf(&f.prompt, "prompt", "", "run one prompt and exit").short("p"),
		flagOf(&f.timeout, "timeout", 0, "with -p, abort the run after this long (12m, 90s), its cause the timeout; 0 is no limit"),
		flagOf(&f.trajectory, "trajectory", "", "with -p, write the session as an ATIF trajectory to this file once the run ends, each sub-agent's session embedded"),
		flagOf(&f.snapshot, "snapshot", true, "with -p, in a git work tree, record the workspace's change against the commit it started from when the run ends (git diff --binary, untracked files that are not ignored included), and the change already there at the start for a dirty tree; --result names the entries; --snapshot=false records none"),
		flagOf(&f.result, "result", "", "with -p, write how the run ended (reason, cause, error, pending calls, usage) to this file as JSON, and exit 0 however it ended"),
		flagOf(&f.verbose, "verbose", false, "terminal client: print the start lines before it and what dax noted during the run after it, not only the resume command").short("v"),
	}
}

// serveFlags are dax serve's own: where and how it serves.
type serveFlags struct {
	listen, tlsCert, tlsKey, a2aURL string
	a2a, a2aEscalate                bool
}

func (s *serveFlags) defs() []flagDef {
	return []flagDef{
		flagOf(&s.listen, "listen", "127.0.0.1:0", "the address to serve the session on, loopback unless --tls-cert and --tls-key are given; port 0 picks one"),
		flagOf(&s.tlsCert, "tls-cert", "", "serve HTTPS with this certificate (PEM), with --tls-key; then --listen may be any address"),
		flagOf(&s.tlsKey, "tls-key", "", "the private key (PEM) of --tls-cert"),
		flagOf(&s.a2a, "a2a", false, "also serve the session's agent over A2A (/a2a, its card at /.well-known/agent-card.json) behind a token of its own ($"+a2aTokenEnv+" or a file beside serve's); each A2A conversation is a session of its own"),
		flagOf(&s.a2aEscalate, "a2a-escalate", false, "with --a2a, put a call the policy asks about to the A2A caller, for a host nobody attaches to; without it a view attached to the served session answers, and with none attached it is refused"),
		flagOf(&s.a2aURL, "a2a-url", "", "with --a2a, the base URL callers reach serve at, which the agent card names (https, or http to loopback), as behind a proxy that ends TLS; without it the card names the origin each request reached"),
	}
}

// relations are the rules between one command's flags, and between
// its flags and its arguments, checked before it runs (preRun).
type relations struct {
	// goesWith refuses the flag a, given, unless b is on: given, and
	// not "" or false.
	goesWith []rule
	// exclusive refuses a and b given together.
	exclusive []rule
	// together are flags given all or none.
	together [][]string
	// withoutArgs refuses the flag a, given, beside an argument, which
	// b names (NAME).
	withoutArgs []rule
}

// rule is one relation between a and b; why, if any, follows the
// refusal.
type rule struct{ a, b, why string }

var (
	rootRelations = relations{goesWith: []rule{
		{"timeout", "prompt", ""}, {"result", "prompt", ""}, {"trajectory", "prompt", ""}, {"snapshot", "prompt", ""},
	}}
	serveRelations = relations{
		goesWith: []rule{{"a2a-escalate", "a2a", ""}, {"a2a-url", "a2a", ""}},
		together: [][]string{{"tls-cert", "tls-key"}},
	}
)

// preRun is r.check as a command's PreRunE.
func (r relations) preRun(cmd *cobra.Command, args []string) error {
	return r.check(cmd.Flags(), args)
}

// check refuses what the rules refuse of the flags fs was given and the
// arguments args.
func (r relations) check(fs *pflag.FlagSet, args []string) error {
	refuse := func(msg, why string) error {
		if why != "" {
			msg += ": " + why
		}
		return errors.New(msg)
	}
	for _, g := range r.goesWith {
		if fs.Changed(g.a) && !flagOn(fs, g.b) {
			return refuse(fmt.Sprintf("%s goes with %s", flagName(fs, g.a), flagName(fs, g.b)), g.why)
		}
	}
	for _, x := range r.exclusive {
		if fs.Changed(x.a) && fs.Changed(x.b) {
			return refuse(fmt.Sprintf("%s and %s are exclusive", flagName(fs, x.a), flagName(fs, x.b)), x.why)
		}
	}
	for _, t := range r.together {
		given := slices.IndexFunc(t, fs.Changed) >= 0
		all := !slices.ContainsFunc(t, func(n string) bool { return !fs.Changed(n) })
		if given && !all {
			names := make([]string, len(t))
			for i, n := range t {
				names[i] = flagName(fs, n)
			}
			return fmt.Errorf("%s go together", strings.Join(names, " and "))
		}
	}
	for _, w := range r.withoutArgs {
		if fs.Changed(w.a) && len(args) > 0 {
			return refuse(fmt.Sprintf("%s goes without %s", flagName(fs, w.a), w.b), w.why)
		}
	}
	return nil
}

// oneArg takes exactly one argument, what; without it the refusal
// names the command and what to give.
func oneArg(what string) cobra.PositionalArgs {
	return func(cmd *cobra.Command, args []string) error {
		if len(args) == 0 {
			return fmt.Errorf("%s: give %s", commandName(cmd), what)
		}
		return argsAtMost(1)(cmd, args)
	}
}

// argsAtMost takes at most n arguments, refusing the first past them
// as the command's.
func argsAtMost(n int) cobra.PositionalArgs {
	return func(cmd *cobra.Command, args []string) error {
		if len(args) > n {
			return fmt.Errorf("%s: unexpected argument %q", commandName(cmd), args[n])
		}
		return nil
	}
}

// commandName is cmd's path without the program's name: box up.
func commandName(cmd *cobra.Command) string {
	return strings.TrimPrefix(cmd.CommandPath(), cmd.Root().Name()+" ")
}

// flagOn reports whether the flag called name was given and is on: a
// bool flag true, any other flag not "" (the prompt "false" is a
// prompt).
func flagOn(fs *pflag.FlagSet, name string) bool {
	f := fs.Lookup(name)
	if f == nil || !f.Changed {
		return false
	}
	v := f.Value.String()
	if f.Value.Type() == "bool" {
		return v != "false"
	}
	return v != ""
}

// flagName is a flag as the user types it: its shorthand if it has one
// (-p), else --name.
func flagName(fs *pflag.FlagSet, name string) string {
	if f := fs.Lookup(name); f != nil && f.Shorthand != "" {
		return "-" + f.Shorthand
	}
	return "--" + name
}

// movedFlags are the root's old admin flags, each now a command of
// dax sessions.
var movedFlags = map[string]string{
	"list":    "dax sessions list",
	"verify":  "dax sessions verify <id>",
	"project": "dax sessions export <id>",
	"out":     "dax sessions export <id> --out <dir>",
	"import":  "dax sessions import <file>",
	"repair":  "dax sessions repair <id>",
	"gc":      "dax sessions gc pack|sweep",
}

// olderCaller is the annotation of a command another program runs (dax
// execute, from an executor command line): what an old spelling there
// means, and what to do.
const olderCaller = "dax.olderCaller"

// flagGuidance refuses, before cmd parses args, a flag written as the
// old command line wrote it: -name for a long flag of cmd, which takes
// two dashes now; a flag of dax serve's given to dax, or of dax's front
// given to dax serve; or an admin flag that is a command of dax sessions
// now. args are the whole command line; nothing past "--" is a flag.
func flagGuidance(root, cmd *cobra.Command, args []string) error {
	if cmd.DisableFlagParsing {
		return nil
	}
	cmd.InitDefaultHelpFlag()
	lookup := func(c *cobra.Command, name string) *pflag.Flag {
		if f := c.Flags().Lookup(name); f != nil {
			return f
		}
		return c.InheritedFlags().Lookup(name)
	}
	short := func(c *cobra.Command, s string) *pflag.Flag {
		if f := c.Flags().ShorthandLookup(s); f != nil {
			return f
		}
		return c.InheritedFlags().ShorthandLookup(s)
	}
	// takesNext reports whether f, written without "=value", takes the
	// next argument as its value, as pflag does.
	takesNext := func(f *pflag.Flag, a string) bool {
		return f != nil && f.NoOptDefVal == "" && !strings.Contains(a, "=")
	}
	serve, _, _ := root.Find([]string{"serve"})
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			break
		}
		if !strings.HasPrefix(a, "-") || len(a) < 2 {
			continue
		}
		var name string
		switch {
		case strings.HasPrefix(a, "--"):
			name, _, _ = strings.Cut(a[2:], "=")
			if f := lookup(cmd, name); f != nil {
				if takesNext(f, a) {
					i++ // its value, whatever it looks like
				}
				continue
			}
		case len(a) == 2:
			// A shorthand: one of dax's front given to dax serve.
			f := short(cmd, a[1:])
			if cmd == serve && f == nil && short(root, a[1:]) != nil {
				return fmt.Errorf("dax serve has no front of its own: drop -%s, and attach with dax attach", a[1:])
			}
			if takesNext(f, a) {
				i++
			}
			continue
		default:
			name, _, _ = strings.Cut(a[1:], "=")
			if lookup(cmd, name) != nil {
				msg := fmt.Sprintf("-%s: flags take two dashes now: --%s", name, name)
				if why := cmd.Annotations[olderCaller]; why != "" {
					msg += "; " + why
				}
				return errors.New(msg)
			}
		}
		switch {
		case cmd == root && serve != root && lookup(serve, name) != nil:
			return fmt.Errorf("--%s is dax serve's", name)
		case cmd == serve && serve != root && lookup(root, name) != nil:
			return fmt.Errorf("dax serve has no front of its own: drop %s, and attach with dax attach", flagName(root.Flags(), name))
		case cmd == root && movedFlags[name] != "":
			return fmt.Errorf("--%s is %s now", name, movedFlags[name])
		}
	}
	return nil
}
