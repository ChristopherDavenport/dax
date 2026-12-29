package dax

// This file is the command line: the command tree (dax, dax serve,
// dax sessions and the commands that read their own flags), then the
// session's settings, the provider and one front. The flags themselves
// are flags.go's.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/ChristopherDavenport/agentconsole/client"
	"github.com/ChristopherDavenport/agentconsole/view"
	"github.com/ChristopherDavenport/agenteval/price"
	"github.com/ChristopherDavenport/agentkit"
	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agentsession/cas"
	"github.com/ChristopherDavenport/agentturn/session"
	workspace "github.com/ChristopherDavenport/agentworkspace"
	wsremote "github.com/ChristopherDavenport/agentworkspace/remote"
	"github.com/ChristopherDavenport/openresponses"
	wslanguage "github.com/ChristopherDavenport/workspace-mcp/language"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/spf13/cobra"

	"github.com/ChristopherDavenport/dax/agent"
	"github.com/ChristopherDavenport/dax/ext/a2a"
	"github.com/ChristopherDavenport/dax/ext/agents"
	"github.com/ChristopherDavenport/dax/ext/hooks"
	"github.com/ChristopherDavenport/dax/ext/memory"
	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/internal/boxconfig"
	"github.com/ChristopherDavenport/dax/internal/boxplace"
	"github.com/ChristopherDavenport/dax/internal/config"
	"github.com/ChristopherDavenport/dax/internal/modelinfo"
	"github.com/ChristopherDavenport/dax/internal/provider"
	"github.com/ChristopherDavenport/dax/internal/render"
	"github.com/ChristopherDavenport/dax/policy"
	"github.com/ChristopherDavenport/dax/tool"
)

// hint says what to do about a store error that names no remedy the
// user can act on from dax.
func hint(err error) string {
	var damage cas.LogDamage
	switch {
	case errors.Is(err, agentsession.ErrSessionLocked):
		return "close the other dax holding it"
	case errors.Is(err, cas.ErrMigrationBusy):
		return "the store must move to per-session logs, and an older dax holds a session; stop every older dax, then start this one again"
	case errors.Is(err, cas.ErrLayout):
		return "a newer dax wrote this store; use that one"
	case errors.Is(err, cas.ErrLegacyStore):
		return "the store predates per-session logs; start a session or run dax sessions gc pack once to migrate it (older dax cannot read it after)"
	case errors.Is(err, cas.ErrStopped):
		return "a write to the store failed to reach the disk, so nothing more is written; restart dax and --resume the session"
	case errors.As(err, &damage):
		return "a session's log is damaged; dax sessions repair <id> keeps what still reads"
	}
	return ""
}

// run is the program: args are the command line after the program's
// name.
func run(ctx context.Context, args []string, p program) error {
	p.args = args
	return execute(ctx, newRootCmd(p), args)
}

// newRootCmd is the command tree: dax, its front or -p, and its
// commands.
func newRootCmd(p program) *cobra.Command {
	s, fr := &sessionFlags{}, &frontFlags{}
	defs := append(s.defs(), fr.defs()...)
	root := &cobra.Command{
		Use:   p.name,
		Short: "a coding agent: the terminal client, a REPL, or one prompt with -p",
		Long: "A coding agent: the terminal client, a REPL, or one prompt with -p.\n\n" +
			"Flags override ~/.config/dax/config.json and .dax/config.json; see dax's README.",
		Args:          cobra.NoArgs,
		SilenceUsage:  true,
		SilenceErrors: true,
		PreRunE:       rootRelations.preRun,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if fr.timeout < 0 {
				return errors.New("--timeout: want a duration of 0 or more")
			}
			flags, err := landFlags(cmd.Flags(), defs)
			if err != nil {
				return err
			}
			return runSession(cmd.Context(), p, s, flags, cmd.Flags().Changed, fr, nil)
		},
	}
	defineFlags(root.Flags(), defs)
	root.AddCommand(newServeCmd(p), newSessionsCmd(p), newExecuteCmd(p), newAttachCmd(p), newWorkspaceCmd(p),
		newBoxCmd(p, defaultBoxDeps()),
		newWorkspaceMCPCmd(p))
	return root
}

// execute runs the command args name in root's tree. A flag written as
// the old command line wrote it is refused with what to write now,
// before anything parses it. No args is no arguments, never the
// process's.
func execute(ctx context.Context, root *cobra.Command, args []string) error {
	if args == nil {
		// cobra reads os.Args for nil.
		args = []string{}
	}
	root.SetArgs(args)
	// A completion request is the shell's line, not the user's: cobra
	// completes it as written.
	if len(args) > 0 && (args[0] == cobra.ShellCompRequestCmd || args[0] == cobra.ShellCompNoDescRequestCmd) {
		return root.ExecuteContext(ctx)
	}
	// dax help <command> is found as cobra's help, not as root's line.
	root.InitDefaultHelpCmd()
	cmd, _, err := root.Find(args)
	if err != nil {
		cmd = root
	}
	if err := flagGuidance(root, cmd, args); err != nil {
		return err
	}
	return root.ExecuteContext(ctx)
}

// newServeCmd is dax serve: the session built as the fronts build it,
// from the same flags, served in place of a front.
func newServeCmd(p program) *cobra.Command {
	s, sv := &sessionFlags{}, &serveFlags{}
	shared := s.defs()
	cmd := &cobra.Command{
		Use:     "serve",
		Short:   "serve the session over HTTP for dax attach, and with --a2a over A2A",
		Args:    cobra.NoArgs,
		PreRunE: serveRelations.preRun,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if s.sessions == "" {
				return errors.New("dax serve needs a session store: an attached view follows the record; drop --sessions \"\"")
			}
			// The address and the TLS files are checked before anything
			// starts.
			if err := checkServeAddr(sv.listen, sv.tlsCert, sv.tlsKey); err != nil {
				return err
			}
			if cmd.Flags().Changed("a2a-url") {
				if _, err := checkA2AURL(sv.a2aURL); err != nil {
					return err
				}
			}
			flags, err := landFlags(cmd.Flags(), shared)
			if err != nil {
				return err
			}
			return runSession(cmd.Context(), p, s, flags, cmd.Flags().Changed, &frontFlags{}, sv)
		},
	}
	defineFlags(cmd.Flags(), append(shared, sv.defs()...))
	return cmd
}

// newSessionsCmd is dax sessions: the store's admin commands, each of
// which runs no session.
func newSessionsCmd(p program) *cobra.Command {
	var root string
	cmd := &cobra.Command{
		Use:   "sessions",
		Short: "list, verify, trace, export, import, repair and collect the recorded sessions, and show what the shadow judges said of them",
		Args:  cobra.NoArgs,
		RunE:  func(cmd *cobra.Command, _ []string) error { return cmd.Help() },
	}
	cmd.PersistentFlags().StringVar(&root, "sessions", agent.DefaultRoot(), "session store, a content-addressed store for every project")

	s := &sessionFlags{}
	selectors := []string{"config", "executor", "box", "workspace"}
	listDefs := pick(s.defs(), selectors...)
	var all bool
	list := &cobra.Command{
		Use:   "list",
		Short: "list the recorded sessions of this project: this directory's, or the configured executor's or served workspace's",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if all {
				for _, name := range selectors {
					if cmd.Flags().Changed(name) {
						return fmt.Errorf("--all lists every session of the store, so it goes with no --%s", name)
					}
				}
				return runListAll(cmd.Context(), cmd.OutOrStdout(), root)
			}
			dir, err := os.Getwd()
			if err != nil {
				return err
			}
			f, err := landFlags(cmd.Flags(), listDefs)
			if err != nil {
				return err
			}
			return runList(cmd.Context(), cmd.OutOrStdout(), root, dir, s.config, f)
		},
	}
	defineFlags(list.Flags(), append(slices.Clone(listDefs), flagOf(&all, "all", false, "list every session of the store, each with the workspace its tools acted in; with none of --config, --executor, --box and --workspace")))

	verify := &cobra.Command{
		Use:   "verify <id>",
		Short: "verify the request hashes of a session, its compactions' too",
		Args:  oneArg("the session's ID"),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runVerify(cmd.Context(), cmd.OutOrStdout(), root, args[0])
		},
	}

	trace := &cobra.Command{
		Use:   "trace <id> [entry]",
		Short: "follow a session's last answer, or an entry, back to every agent and session whose words it was made from",
		Args: func(cmd *cobra.Command, args []string) error {
			if len(args) == 0 {
				return fmt.Errorf("%s: give the session's ID", commandName(cmd))
			}
			return argsAtMost(2)(cmd, args)
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			return runTrace(cmd.Context(), cmd.OutOrStdout(), root, args[0], strings.Join(args[1:], ""))
		},
	}

	shadowCmd := &cobra.Command{
		Use:   "shadow [id]",
		Short: "show what the shadow judges said of a session's calls, or list the sessions they judged",
		Args:  argsAtMost(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runShadow(cmd.Context(), cmd.OutOrStdout(), root, strings.Join(args, ""))
		},
	}

	var out string
	export := &cobra.Command{
		Use:   "export <id>",
		Short: "write a session as a JSONL file into --out",
		Args:  oneArg("the session's ID"),
		RunE: func(cmd *cobra.Command, args []string) error {
			path, err := agent.Project(cmd.Context(), root, args[0], out)
			if err == nil {
				fmt.Fprintln(cmd.OutOrStdout(), path)
			}
			return err
		},
	}
	export.Flags().StringVar(&out, "out", ".", "directory the session's file is written into")

	importCmd := &cobra.Command{
		Use:   "import <file>",
		Short: "read a JSONL session file an earlier dax wrote into the store",
		Args:  oneArg("the JSONL file"),
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := agent.Import(cmd.Context(), root, args[0])
			if err == nil {
				fmt.Fprintln(cmd.OutOrStdout(), id)
			}
			return err
		},
	}

	repair := &cobra.Command{
		Use:   "repair <id>",
		Short: "rewrite a session's damaged log from what still reads",
		Args:  oneArg("the session's ID"),
		RunE: func(cmd *cobra.Command, args []string) error {
			rep, err := agent.Repair(cmd.Context(), root, args[0])
			if err != nil {
				return err
			}
			w := cmd.OutOrStdout()
			for _, d := range rep.Damage {
				fmt.Fprintln(w, "damaged:", d)
			}
			for _, d := range rep.Dropped {
				fmt.Fprintf(w, "dropped: %s: %v\n", d.Entry, d.Err)
			}
			fmt.Fprintf(w, "kept %d entries, head %s; the damaged log is %s\n", len(rep.Kept), rep.Head, rep.DamagedLog)
			return nil
		},
	}

	var dry bool
	gc := &cobra.Command{
		Use:       "gc pack|sweep",
		Short:     "pack the store's loose objects (pack), or repack and drop what no session needs (sweep)",
		ValidArgs: []string{"pack", "sweep"},
		Args:      cobra.MatchAll(oneArg("pack or sweep"), cobra.OnlyValidArgs),
		RunE: func(cmd *cobra.Command, args []string) error {
			if dry {
				if args[0] != "sweep" {
					return errors.New("--dry-run goes with gc sweep: a pack removes nothing")
				}
				return gcShadow(cmd.Context(), cmd.OutOrStdout(), root, true, true)
			}
			n, err := agent.GC(cmd.Context(), root, args[0] == "sweep", time.Hour)
			if err == nil {
				fmt.Fprintf(cmd.OutOrStdout(), "%s: %d object(s)\n", args[0], n)
				err = gcShadow(cmd.Context(), cmd.OutOrStdout(), root, args[0] == "sweep", false)
			}
			return err
		},
	}
	gc.Flags().BoolVar(&dry, "dry-run", false, "with sweep: say which shadow judgements of sessions that are gone it would remove, and do nothing; it says nothing of the objects a sweep drops")
	cmd.AddCommand(list, verify, trace, shadowCmd, export, importCmd, repair, gc)
	return cmd
}

// runSession is dax and dax serve: the settings, the provider, the
// workspace and the session, then the front fr chooses, or with sv the
// server dax serve is. flags are the settings the command line gave,
// and given reports whether the flag called name was.
func runSession(ctx context.Context, p program, s *sessionFlags, flags config.Flags, given func(string) bool, fr *frontFlags, sv *serveFlags) error {
	serving := sv != nil
	if sv == nil {
		sv = &serveFlags{}
	}
	dir, err := os.Getwd()
	if err != nil {
		return err
	}

	policyMode, ok := map[string]cas.SyncPolicy{"append": cas.SyncEveryAppend, "response": cas.SyncOnResponse, "never": cas.SyncNever}[s.sync]
	if !ok {
		return fmt.Errorf("--sync %q: want append, response or never", s.sync)
	}

	// The project's config is the repository's, so it is read through
	// a workspace over the project, as the session reads AGENTS.md and
	// the project's skills, and not from this machine's directory. The
	// session's workspace is opened below, once the settings say what
	// its processes may inherit; this one only reads, and runs nothing.
	// With an executor the project is where it runs, and its file is
	// read through it once it is connected (executorSettings); with a
	// served workspace, through that once it is dialed.
	var leftOut []string
	if s.bare {
		leftOut = bareLeftOut(given)
	}
	user, err := loadUserFor(s.config, leftOut)
	if err != nil {
		return err
	}
	applyBare(leftOut, &user, &flags, &s.skills)
	// It follows the links your config's follow_links names, as the
	// session's own workspace here will, when the project is here.
	var projOpts []workspace.LocalOption
	if !config.HasExecutor(user, flags) && !config.HasWorkspace(user, flags) && len(user.FollowLinks) > 0 {
		projOpts = append(projOpts, workspace.WithFollowLinks(user.FollowLinks...))
	}
	proj, err := workspace.NewLocal(dir, nil, projOpts...)
	if err != nil {
		return fmt.Errorf("workspace: %w", err)
	}
	settings, err := loadSettings(proj, user, flags)
	proj.Close()
	if err != nil {
		return err
	}
	// A box may write the project, so no program of this machine's is
	// looked up there: not the key command or claude, which the provider
	// below looks up, nor docker and git, nor what they start.
	if settings.Box != nil {
		if err := leaveProjects(os.Stderr, dir, dir); err != nil {
			return err
		}
	}
	// An editor names directories and files of this machine, and starts
	// its MCP servers where the tools act: over ssh that is another one.
	// Refused before anything is dialed or started.
	if w := settings.Workspace; fr.front == "acp" && w != nil && w.SSH != nil {
		return errors.New("--front acp does not go with a workspace over ssh: an editor's files are on this machine")
	}
	// A served workspace's token leaves the environment before anything
	// here starts a process, the key command first among them.
	var wsToken string
	if w := settings.Workspace; w != nil && w.Hub != nil {
		if wsToken, err = takeTunnelToken("workspace.hub", w.Hub.TokenEnv); err != nil {
			return err
		}
	} else if w != nil && w.SSH == nil {
		// An ssh workspace has no token: ssh signs in.
		if wsToken, err = takeWorkspaceToken("--workspace", w.TokenEnv); err != nil {
			return err
		}
	}
	// So does each servers workspace's.
	type serversConn struct {
		name  string
		w     *config.WorkspaceSettings
		token string
	}
	var swConns []serversConn
	for _, nw := range settings.Servers() {
		var tok string
		if nw.Hub != nil {
			tok, err = takeTunnelToken(nw.Hub.Setting(), nw.Hub.TokenEnv)
		} else {
			tok, err = takeWorkspaceToken(nw.Flag(), nw.TokenEnv)
		}
		if err != nil {
			return err
		}
		// A servers workspace's host is another machine, and holds its
		// token: one token for two connections, whatever their kinds,
		// would let that host use the other's grant (dial it, or enroll
		// at its hub first).
		if tok != "" && tok == wsToken {
			return fmt.Errorf("%s: its token is the session's workspace's too; give each connection a token of its own", nw.Name())
		}
		for _, o := range swConns {
			if tok != "" && tok == o.token {
				return fmt.Errorf("%s: its token is %s's too; give each connection a token of its own", nw.Name(), o.w.Name())
			}
		}
		swConns = append(swConns, serversConn{nw.Label, nw.WorkspaceSettings, tok})
	}
	cost, err := pricing(settings.PricingFile)
	if err != nil {
		return err
	}

	mainSpec := provider.Spec{Provider: settings.Provider, Model: settings.Model, SubagentModel: settings.SubagentModel, BaseURL: settings.BaseURL, KeyEnv: settings.APIKeyEnv, KeyCommand: settings.APIKeyCommand, KeyLogin: settings.APIKeyLogin, KeyScrub: settings.Credentials(), KeyEcho: keyEcho(), SessionHeader: settings.SessionHeader, ClientHeader: settings.ClientHeader, CacheTTL: settings.CacheTTL, SubagentCacheTTL: settings.SubagentCacheTTL, Client: p.name + "/" + p.version}
	if len(settings.Models) > 0 {
		// The other entries' keys are scrubbed, never this connection's
		// own, nor a claude-cli connection's sign-in.
		mainSpec.KeyScrub = provider.ScrubFor(mainSpec, settings.Credentials())
	}
	m, err := provider.New(ctx, mainSpec)
	if err != nil {
		return err
	}
	// With a catalogue the router holds every connection, the main one
	// built above and the others built on first use; modelLog is where
	// their modelinfo reports go once the session's log is known.
	var router *provider.Router
	var modelLog func(string)
	closeModels := m.Close
	if len(settings.Models) > 0 {
		router = provider.NewRouter(m, catalogueRoutes(settings, mainSpec), nil, func(msg string) {
			if modelLog != nil {
				modelLog(msg)
			}
		})
		closeModels = router.Close
	}
	if closeModels != nil {
		// A model that runs processes of its own (claude-cli's CLI) is
		// closed however dax ends: on return, on an exit a front makes
		// itself (exitNow), and when the terminal goes away.
		defer closeAtExit(closeModels)()
	}
	hookOpts, err := hookOptions(settings.Hooks)
	if err != nil {
		return err
	}
	// What the session offers the model: dax's extensions as the
	// settings say, then the program's. They are chosen before the
	// executor starts, whose command must not get their credentials;
	// what chooses them is the user's and the flags', which a project's
	// layer, read only once the executor runs, cannot set.
	// The sub-agents' own model, the sub-agent default. A subagent_model
	// the user set (a config file, --subagent-model) is one even when it
	// names the main model; the provider's own sub-agent name, when it
	// is only the main model's, is not: with no default there are no
	// side units, and agent_create is not offered.
	subagent := subagentDefault(m.Name, m.SubagentName, settings.Sources["subagent_model"])
	// With a catalogue its Default entry is the sub-agent default, and
	// with no Default entry there is none.
	catalogue := agentEntries(modelEntries(settings))
	if len(catalogue) > 0 {
		subagent = ""
	}
	// In a box the box host config decides whether language servers exist
	// (it is the consent for what runs inside the container), so it is read
	// here, before the extensions are chosen, and not again at the box.
	var boxHC boxconfig.HostConfig
	languageServers, languageMax := settings.LanguageServers, settings.LanguageServersMax
	if settings.Box != nil {
		hc, err := loadProjectHostConfig(settings.Box.HostConfig, dir)
		if err != nil {
			return fmt.Errorf("--box: %w", err)
		}
		boxHC = hc
		var note string
		if languageServers, languageMax, note, err = boxLanguage(settings, hc); err != nil {
			return fmt.Errorf("--box: %w", err)
		}
		if note != "" {
			fmt.Fprintln(os.Stderr, note)
		}
	}
	// The checks: this machine's file in a local session, a box's or the other
	// side's otherwise.
	checks, err := checksFor(settings, dir)
	if err != nil {
		return err
	}
	if checks.Note != "" {
		fmt.Fprintln(os.Stderr, checks.Note)
	}
	// The workspaces a session may make: a --box session's always, one on this machine's
	// when the config turns them on and the box host config can make one.
	var spaces *boxWorkspaces
	switch {
	case settings.Box != nil:
		// A config that does not resolve fails the box below, in its own words.
		spaces, _ = newBoxWorkspaces(ctx, boxHC, settings.Box.Request, settings.MaxReadBytes)
	case settings.Workspaces != nil && len(settings.Executor) == 0 && settings.ExecutorURL == "" && settings.Workspace == nil:
		hc, err := loadProjectHostConfig(settings.Workspaces.HostConfig, dir)
		if err == nil {
			spaces, err = newBoxWorkspaces(ctx, hc, settings.Workspaces.Request, settings.MaxReadBytes)
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, view.Clean("dax: workspaces are on but not offered: "+err.Error()))
		} else {
			boxHC = hc
		}
	}
	exts, err := p.selected(choice{
		MaxReadBytes: settings.MaxReadBytes,
		Agents:       settings.Agents, SubagentModel: subagent, Models: catalogue,
		Skills: s.skills, SkillsDirs: settings.SkillsDirs, TrustSkills: s.trustSkills,
		MemoryDir:          settings.MemoryDir,
		MemoryBackground:   backgroundPass(settings.Memory, m.SubagentName, fr.prompt != "", serving),
		MemoryIndex:        settings.Memory.IndexScopes,
		Peers:              settings.Peers,
		Hooks:              hookOpts,
		LanguageServers:    languageServers,
		LanguageServersMax: languageMax,
		Checks:             checks.Local,
		Workspaces:         spaces,
		Shadow:             shadowOptions(settings, s.sessions, os.Stderr),
		// What a workspace serves (checks, peers, services, language servers) is read
		// when the session binds its tools: the claims are made for any executor.
		ExecutorSession: settings.Box != nil || len(settings.Executor) > 0 || settings.ExecutorURL != "" || (settings.Workspace != nil && settings.Workspace.SSH != nil),
	})
	if err != nil {
		return err
	}
	// What no child of the session gets, whatever its name: the
	// extensions' secrets, the key's variable and every MCP server's
	// token and secret variables. A project's servers name neither, so
	// the user's settings, read before the executor, hold them all.
	// Every catalogue entry's key variable is the models' alone (none in
	// the shorthand, whose key is m.KeyEnv).
	secrets := append(agent.Secrets(exts, m.KeyEnv, mcpServersOf(settings, s.mcp)), settings.ModelKeyEnvs()...)
	if spaces != nil && settings.Box == nil {
		spaces.open = func(ctx context.Context) (*boxplace.Server, error) {
			srv, _, err := p.openBox(ctx, *settings.Workspaces, dir, boxHC, settings.MaxReadBytes, agent.LabelledWarnings("box"), &boxplace.FoundPlace{},
				slices.Concat(settings.PassEnv, settings.ExecutorPassEnv), secrets)
			return srv, err
		}
		// Closed after the session, whose close ends the workspaces' connections.
		defer spaces.close()
	}
	// Where the tools act: this directory, or an executor elsewhere
	// whose tools act where it runs. A container or a remote runtime
	// is another workspace.Workspace, given to the session and to the
	// extensions the same way.
	var (
		ws     workspace.Workspace
		ex     *agent.Executor
		wsRoot = dir
		from   = "--executor"
	)
	var unavailable []agent.Unavailable
	var (
		// boxT is the client end of the box server the session's place is,
		// served in process; nil unless the place runs in one.
		boxT   mcp.Transport
		boxSrv *boxplace.Server
		wsLine string
		// boxProject is the box's project name, the identity its place's
		// session goes by once the place is made (Executor.Adopt).
		boxProject string
		// found is the persistent place of another dax's the make takes.
		found boxplace.FoundPlace
		// hosted is the hub workspace.hub hosts, nil without one.
		hosted *hostedHub
		// dialed are the workspaces dialed at a URL, the session's and the
		// servers workspace, whose requests its close gives up past its
		// deadline.
		dialed []abandoner
	)
	if names := settings.PeerRelations; len(names) > 0 {
		fmt.Fprintf(os.Stderr, "peers: relation does nothing any more (%s): interrupting a run cancels what that run sent an agent, and closing the session cancels nothing. Remove it from your config\n", strings.Join(names, ", "))
	}
	if settings.Box != nil {
		hc := boxHC
		if settings.Box.GuardIgnored {
			fmt.Fprintln(os.Stderr, "box: box.guard is ignored: a box protects the repository itself now. In box.mode rw a program in the box can change what your git hooks run, such as node_modules/.bin, and your next git command may run it; clone does not have this. Remove box.guard from your config")
		}
		// A box is a place the place maker makes (boxplace): the session's tools
		// run in it, the profile's MCP units beside it, and its end returns or
		// abandons it. The place is workspace-mcp's box server, served in
		// process: the executor connects to it below. A unit's secrets are
		// resolved without this machine's credentials but those pass_env and
		// executor.pass_env name.
		srv, project, err := p.openBox(ctx, *settings.Box, dir, hc, settings.MaxReadBytes, os.Stderr, &found,
			slices.Concat(settings.PassEnv, settings.ExecutorPassEnv), secrets)
		if err != nil {
			return fmt.Errorf("--box: %w", err)
		}
		ct, st := mcp.NewInMemoryTransports()
		if _, err := srv.Connect(ctx, st); err != nil {
			_ = srv.Close()
			return fmt.Errorf("--box: %w", err)
		}
		// Registered before the executor's Close below, so the server
		// closes after the executor has closed. Its close errors say a
		// place was left behind or not returned, so they are said.
		defer func() {
			if err := srv.Close(); err != nil {
				fmt.Fprintln(os.Stderr, view.Clean("box: "+err.Error()))
			}
		}()
		boxSrv, boxT, from, boxProject = srv, ct, "--box", project
	}
	// A directory over ssh is an executor too: this program's binary there.
	var overSSH *config.WorkspaceSettings
	if w := settings.Workspace; w != nil && w.SSH != nil {
		overSSH, from = w, "--workspace"
	}
	if len(settings.Executor) > 0 || settings.ExecutorURL != "" || boxT != nil || overSSH != nil {
		// How the workspace is reached and what dax itself knows of it (entry),
		// and what the session is to it (client).
		client := agent.Client{Name: p.name, Version: p.version, MaxReadBytes: settings.MaxReadBytes}
		// What the command of this machine that reaches it is given.
		launch := agent.LaunchOptions{PassEnv: settings.PassEnv, KeyEnv: m.KeyEnv, Secrets: secrets, LauncherEnv: settings.ExecutorPassEnv}
		var entry agent.Workspace
		if overSSH != nil {
			// The local ssh is given workspace.ssh_env's variables,
			// and executor.pass_env's are not: no executor command runs.
			launch.LauncherEnv = overSSH.SSHEnv
			entry, err = agent.SSHWorkspace(*overSSH.SSH, agent.SSHOptions{
				LaunchOptions: launch, Name: p.name, Version: p.version,
				// The remote's serve offers the language tools, in its own
				// directory, when the session turned them on.
				LanguageServers: settings.LanguageServers, LanguageServersMax: settings.LanguageServersMax,
				// And derives the project's checks there, as a local session does
				// here (the settings' ecosystem_checks: none when off).
				EcosystemChecks: settings.EcosystemChecks,
			})
		} else if boxT != nil {
			// The box server is this program's own, so its place statement is
			// the session's whole (Made). Its lifecycle tools are the harness's,
			// not the model's: the places set, which a workspace derives from this
			// place and brings into it with, is asked for here and, like the place
			// set, hidden from every model. A unit that does not start says why.
			entry = agent.Workspace{
				Dial: func(context.Context) (mcp.Transport, error) { return boxT, nil }, Once: true,
				Made: true, Ask: boxAskedSets, Hide: boxHiddenSets,
				ServerFailure: boxSrv.StartFailure,
			}
		} else if settings.ExecutorURL != "" {
			// Already running where it serves; nothing here starts it,
			// so no environment goes with it.
			entry = agent.URLWorkspace(settings.ExecutorURL)
		} else {
			// The command that starts it gets this machine's environment
			// without credentials, the model's key's variable among them,
			// less those pass_env and executor.pass_env name; the latter
			// are that command's alone.
			entry, err = agent.CommandWorkspace(settings.Executor, launch)
		}
		if err == nil {
			ex, err = agent.OpenWorkspace(ctx, entry, client)
		}
		if err != nil {
			return fmt.Errorf("%s: %w", from, err)
		}
		defer ex.Close()
		if boxSrv != nil {
			// Before the executor closes: the server's end of the session
			// waits for a unit's start in flight, which this cancels.
			defer func() {
				if err := boxSrv.CloseUnits(); err != nil {
					fmt.Fprintln(os.Stderr, view.Clean("box: "+err.Error()))
				}
			}()
		}
		if boxT != nil {
			// The place is made before the session reads the executor's
			// workspace. Its end is registered after the executor's Close,
			// so it runs while the executor is still open.
			lc := boxplace.NewLifecycle(ex)
			made, err := startPlace(ctx, lc, *settings.Box, os.Stderr)
			if err != nil {
				return fmt.Errorf("--box: %w", found.Explain(err))
			}
			// The session goes by the place's identity from here on, as it
			// did when dax execute served the place: the box named only
			// "box" before it made one.
			ex.Adopt(placeDescriptor(made), boxProject)
			// What the policy goes by to run a clone box's tools unasked:
			// the maker's record, since a found persistent place keeps its
			// own mode, whatever box.mode says.
			mode := boxSrv.PlaceMode(made.ID)
			if settings.Box.Mode == config.BoxModeClone && mode != workspace.ModeClone {
				fmt.Fprintln(os.Stderr, "dax: --box: the box's tools will ask before they run: the mode of its place could not be read as clone")
			}
			ex.SetPlaceMode(mode)
			if spaces != nil {
				spaces.srv, spaces.own, spaces.ownID, spaces.rw = boxSrv, lc, made.ID, boxSrv.PlaceMode(made.ID) == workspace.ModeRW
			}
			pe := &placeEnd{}
			defer func() {
				endPlace(ctx, lc, made.ID, pe, settings.Box.Lifetime == config.BoxLifetimePersistent, os.Stderr)
			}()
			ctx = withPlaceEnd(ctx, pe)
		}
		// Read once the place is made: a box lists its sets then.
		if note := languageNote(len(languageServers) > 0, ex.Serves(wslanguage.ID), boxT != nil); note != "" {
			fmt.Fprintln(os.Stderr, note)
		}
		// What the session was set up to use and the server does not serve is told
		// to the model too, in the statement.
		var resolved *boxconfig.Resolved
		if boxT != nil {
			if r, err := boxHC.Resolve(settings.Box.Request); err == nil {
				resolved = &r
			}
		}
		unavailable = unavailableSets(ex.Serves, len(languageServers) > 0, resolved)
		if overSSH != nil {
			settings, err = projectSettings(from, ex.Workspace(), user, flags)
			wsLine = sshLine(ex.Workspace())
		} else {
			settings, err = executorSettings(ex.Workspace(), user, flags)
		}
		if err != nil {
			return err
		}
		wsRoot = ex.Workspace().Root()
	} else if settings.Workspace != nil && settings.Workspace.Hub != nil {
		// Served from a host that dials in: the session hosts the hub,
		// waits for the workspace, then acts in it as in one it dials.
		hub := *settings.Workspace.Hub
		if hosted, err = hostHub(ctx, hub, wsToken, p.name, os.Stderr); err != nil {
			return err
		}
		defer hosted.Close()
		if settings, err = projectSettings("workspace.hub", hosted.Workspace, user, flags); err != nil {
			return err
		}
		ws, wsRoot, wsLine = hosted.Workspace, hosted.Workspace.Root(), hubLine(hosted, hub.Name)
	} else if settings.Workspace != nil {
		// Served elsewhere: the tools, their facts and the policy run
		// here, and every file and process they touch is the served
		// workspace's. The project's file is read through it.
		served, err := dialWorkspace(ctx, *settings.Workspace, wsToken)
		if err != nil {
			return err
		}
		defer served.Close()
		if settings, err = projectSettings("--workspace", served, user, flags); err != nil {
			return err
		}
		ws, wsRoot, wsLine = served, served.Root(), workspaceLine(served)
		if a, ok := served.(abandoner); ok {
			dialed = append(dialed, a)
		}
	} else {
		localOpts := append(followLinks(settings.FollowLinks), agent.ReadRootOptions(dir, settings.ReadRoots, func(format string, args ...any) {
			fmt.Printf(format+"\n", args...)
		})...)
		local, err := workspace.NewLocal(dir, toolsEnv(settings, m.KeyEnv, secrets...), localOpts...)
		if err != nil {
			return fmt.Errorf("workspace: %w", err)
		}
		defer local.Close()
		ws = local
	}
	// The servers workspace, beside wherever the tools act: dialed, or
	// its hub hosted and waited for, as the session's own workspace is.
	// The session connects its offered servers alone, and refuses one
	// granted more than servers.
	var (
		sw       workspace.Workspace
		named    map[string]workspace.Workspace
		swLines  []string
		swHosted []*hostedHub
	)
	for _, c := range swConns {
		var (
			one  workspace.Workspace
			line string
		)
		if c.w.Hub != nil {
			h, err := hostHub(ctx, *c.w.Hub, c.token, p.name, os.Stderr)
			if err != nil {
				return err
			}
			defer h.Close()
			swHosted = append(swHosted, h)
			one, line = h.Workspace, "remote "+c.w.Hub.Name+" through the hub at "+view.Clean(h.URL)+" · its servers alone"
		} else {
			served, err := dialWorkspace(ctx, *c.w, c.token)
			if err != nil {
				return err
			}
			defer served.Close()
			d := served.Descriptor()
			one, line = served, view.Clean(d.Kind+" "+d.Ref)+" · its servers alone"
			if a, ok := served.(abandoner); ok {
				dialed = append(dialed, a)
			}
		}
		if c.name == config.ServersName {
			sw = one
		} else {
			if named == nil {
				named = map[string]workspace.Workspace{}
			}
			named[c.name] = one
		}
		if len(swConns) > 1 {
			line = c.name + ": " + line
		}
		swLines = append(swLines, line)
	}
	swLine := strings.Join(swLines, "; ")
	opts := agent.Options{
		Extensions: exts,
		Streamer:   m.Streamer, Model: m.Name, ModelEntry: settings.MainEntry, Think: settings.Think,
		// A resumed session goes on with the model its record last ran,
		// unless this command line names one.
		ModelGiven: given("model"), Provider: settings.Provider,
		Effort: openresponses.ReasoningEffort(settings.Effort), Dir: dir, ProjectText: checks.ProjectText, PlaceNotes: checks.PlaceNotes, Workspace: ws, ServersWorkspace: sw, ServersWorkspaces: named, Executor: ex, Root: s.sessions, Sync: policyMode,
		Unavailable:    unavailable,
		WorkspaceName:  settings.WorkspaceName,
		UserDir:        agent.DefaultUserDir(),
		MemoryDir:      settings.MemoryDir,
		PlanModel:      settings.PlanModel,
		ActModel:       settings.ActModel,
		AgentsMD:       s.agentsMD,
		NoUserAgentsMD: slices.Contains(leftOut, "agents_md_home"),
		NoMCPTrustFile: leftOut != nil,
		Bare:           leftOut,
		AgentsMDGlobal: settings.AgentsMDGlobal,
		FollowLinks:    settings.FollowLinks,
		ReadRoots:      settings.ReadRoots,
		PassEnv:        settings.PassEnv,
		KeyEnv:         m.KeyEnv,
		MaxReadBytes:   settings.MaxReadBytes,
		Compact:        s.compact,
		CompactServer:  s.compactServer,
		OneShot:        fr.prompt != "",
		CoAuthor:       settings.CoAuthor,
		BashMaxOutput:  settings.BashMaxOutput,
		ToolMaxOutput:  settings.ToolMaxOutput,
		Log:            func(format string, args ...any) { fmt.Printf(format+"\n", args...) },
	}
	opts.AgentsMDBudget, opts.AgentsMDProjectBudget = settings.AgentsMDBudget, settings.ProjectAgentsMDBudget
	if p.named {
		opts.Name, opts.Version = p.name, p.version
	}
	// Every request, a sub-agent's and the compaction summary's too,
	// has its reasoning effort fitted to what the vendor says the model
	// takes. The notice goes through opts.Log as the front leaves it.
	notify := func(msg string) {
		if opts.Log != nil {
			opts.Log("%s", msg)
		}
	}
	// described is the main model's streamer as modelinfo wraps it, and
	// winDescriber says what any other model's window is (nil: nothing).
	var described openresponses.Streamer
	var winDescriber modelDescriber
	userWindows := settings.ContextWindow
	if router != nil {
		// With a catalogue each request goes by its model id to its
		// entry's connection, each fitted by its own describer.
		modelLog = notify
		described = router.Main()
		opts.Streamer, opts.SubagentStreamer = router.Streamer(), router.SubagentStreamer()
		opts.Fit, opts.TakesImages = router.Fit, router.TakesImages
		opts.Connections = router
		winDescriber = router
		userWindows = entryWindows(settings)
		opts.Models = modelEntries(settings)
	} else {
		opts.Streamer = modelinfo.Wrap(m.Streamer, m.Describer, notify)
		described = opts.Streamer
		if d := modelinfo.Of(opts.Streamer); d != nil && m.Describer != nil {
			winDescriber = d
		}
	}
	// The fitting happens where each configuration is built, so the
	// session records the effort that is sent. The router's are set
	// above.
	switch w := modelinfo.Of(opts.Streamer); {
	case router != nil:
	case w != nil:
		opts.Fit = w.Fit
		opts.TakesImages = w.TakesImages
		// The sub-agents' own streamer, when they have one, is checked
		// against what the main one knows.
		if m.SubagentStreamer != nil {
			opts.SubagentStreamer = w.Over(m.SubagentStreamer)
		}
	default:
		opts.SubagentStreamer = m.SubagentStreamer
	}
	info, modelLine := describeModel(ctx, described, m)
	if s.contextWindow < 0 {
		return errors.New("--context-window: want a number of tokens, 0 for the vendor's")
	}
	if w := info.WithWindow(userWindows[m.Name], settings.ProjectContextWindow[m.Name], int64(s.contextWindow)); w.WindowFrom != info.WindowFrom {
		info, modelLine = w, w.String()
	}
	opts.CompactFrom = "flag"
	switch {
	case given("compact"):
	case settings.Compact != nil:
		opts.Compact, opts.CompactFrom = *settings.Compact, "config"
	default:
		// The model's window when the vendor reports one; otherwise
		// compaction stays off, as before.
		opts.Compact, opts.CompactFrom = info.CompactBudget(), "window"
	}
	opts.Window, opts.WindowFrom = windowOf(info)
	// A switch of model sizes the context by the new model's window:
	// the vendor's, under the user's context_window for it and the
	// project's. --context-window is the start model's alone, so the
	// start model's window is the one settled on here.
	opts.WindowOf = windowsByModel(winDescriber, m.Name, info, userWindows, settings.ProjectContextWindow)
	if settings.InstructionsFile != "" {
		data, err := os.ReadFile(settings.InstructionsFile)
		if err != nil {
			return fmt.Errorf("instructions_file: %w", err)
		}
		opts.Instructions = string(data)
	}
	opts.MCP = mcpServersOf(settings, s.mcp)
	// A one-shot run ends with its answer: no event starts another.
	opts.Events = fr.prompt == ""
	if s.maxTokens < 0 || s.maxCost < 0 {
		return errors.New("--max-tokens and --max-cost: want 0 or more")
	}
	opts.MaxTurns, opts.MaxTokens, opts.MaxCost = settings.MaxTurns, s.maxTokens, s.maxCost
	opts.InstructionRefresh = instructionRefresh(settings.InstructionRefresh, shortestLifetime(settings, m.Name))
	opts.CacheLifetime = cacheLifetimeOf(settings)
	depth := settings.MaxSubagentDepth
	opts.MaxSubagentDepth = &depth
	opts.MaxSubagents = settings.MaxSubagents
	if cost != nil {
		opts.Price = agent.Price(cost)
	}
	// Whether the model may create agents of its own, on the sub-agent
	// model: dax-a2a's agent_create, with agents on.
	peers := settings.Agents && hasExtension(exts, a2a.Name)
	if peers {
		// The session holds the sub-agent model, so /model subagent
		// changes it and the record keeps it; a resumed session goes on
		// with its own unless this command line names one.
		opts.SubagentModel, opts.SubagentModelGiven = subagent, given("subagent-model")
	}
	if router != nil {
		// Any entry's model may take a side unit's calls, so each needs
		// a price before anything spends under --max-cost.
		for _, n := range settings.EntryNames() {
			if id := settings.Models[n].Model; id != m.Name && !slices.Contains(opts.PricedModels, id) {
				opts.PricedModels = append(opts.PricedModels, id)
			}
		}
	} else if peers && m.SubagentName != "" && m.SubagentName != m.Name {
		// The sub-agents' calls count toward --max-cost too, so their
		// model needs a price before anything spends.
		opts.PricedModels = []string{m.SubagentName}
	}
	if fr.trajectory != "" && s.sessions == "" {
		return errors.New("--trajectory writes the recorded session: drop --sessions \"\"")
	}
	opts.TrustMCP = s.trustMCP
	// The policy is always built, so a session in bypassPermissions
	// (--no-policy's old meaning) can leave it.
	opts.Policy = &settings.Policy
	renderers, err := extension.Renderers(wsRoot, exts)
	if err != nil {
		return err
	}
	summarizers, err := extension.Summarizers(wsRoot, exts)
	if err != nil {
		return err
	}
	origin, err := extension.Origins(exts)
	if err != nil {
		return err
	}

	// A directory over ssh is a workspace to the person (sshLine).
	shownExecutor := ex
	if overSSH != nil {
		shownExecutor = nil
	}

	// The front is chosen here: -p prints one answer, otherwise --front
	// names the interactive one. A new front implements the front
	// interface in front.go and gets a case in selectFront.
	fi := frontInfo{
		Name: p.name, Version: p.version, Renderers: renderers, Summarizers: summarizers, Origin: origin,
		Provider: settings.Provider, CacheTTL: settings.CacheTTL, Connection: connectionOf(settings), Model: modelNames(m, peers), ModelInfo: modelLine, Dir: wsRoot, Executor: executorLine(shownExecutor), Workspace: wsLine, Servers: swLine, Think: settings.Think, ShowReasoning: settings.ShowReasoning, Prompt: fr.prompt, Timeout: fr.timeout, Result: fr.result, Trajectory: fr.trajectory, Snapshot: fr.snapshot, SnapshotMax: settings.SnapshotMaxBytes,
		Policy: policySummary(settings.Policy, exts), Cost: cost, Price: opts.Price, Verbose: fr.verbose,
		Status: settings.Status, Colors: settings.Colors, Windows: windowsOf(userWindows, m.Name, opts.Window),
		UserConfig: user.Path,
		Herdr:      settings.Herdr, Args: p.args, Recording: s.sessions != "",
	}
	// The session to close at the end: the one opened here, or the one
	// a front moved to (/new, /resume).
	var cur atomic.Pointer[agent.Session]
	fi.switched = cur.Store
	var f front
	if serving {
		// dax serve is in place of a front: the views attach to it.
		f = &serveFront{info: fi, addr: sv.listen, tlsCert: sv.tlsCert, tlsKey: sv.tlsKey, signals: true, a2a: sv.a2a, a2aEscalate: sv.a2aEscalate, a2aURL: sv.a2aURL, sessions: s.sessions, hostDir: dir, memoryDir: settings.MemoryDir}
	} else if f, err = selectFront(fr.front, fr.prompt, fi, frontEnvOf(s.sessions != "", s.trustMCP)); err != nil {
		return err
	}
	f.Prepare(&opts)
	sess, err := openSession(ctx, opts, s.resume)
	if err != nil {
		// What the front held back, a warning about the store say, is
		// shown before the error.
		if a, ok := f.(interface{ Abandon() }); ok {
			a.Abandon()
		}
		return err
	}
	// With a hub hosted or a workspace dialed, the whole close is
	// bounded, so a workspace that went away does not hold the exit.
	cur.Store(sess)
	end := func() error {
		return closeSession(cur.Load(), append([]*hostedHub{hosted}, swHosted...), dialed...)
	}
	if serving {
		// dax serve stops on the signals itself, and returns.
		defer end()
	} else {
		// Closed also on the ways out that skip deferred calls, which
		// would leave what the session started running.
		defer closeAtExit(end)()
	}
	// The front is the session's human plane: it drives the session as
	// agentturn's control contract, with dax's controls, as a front over
	// a wire would.
	return f.Run(ctx, sess)
}

// subagentDefault is the sub-agent model of a session with no
// catalogue: sub, the provider's resolved sub-agent name, unless it is
// only the main model's (name) and the user set no subagent_model
// (source "default"). A subagent_model the user set, in a config file
// or with --subagent-model, is a default even when it names the main
// model. "" means no sub-agent default: agent_create and /model subagent
// are not offered.
func subagentDefault(name, sub, source string) string {
	if sub == name && source == "default" {
		return ""
	}
	return sub
}

// windowsByModel is agent.Options.WindowOf: the window of start, the
// model the session starts with, as dax settled on it (--context-window
// included), and of any other model what the vendor says (describer,
// nil for none) under the user's and the project's context_window.
func windowsByModel(describer modelDescriber, startName string, start modelinfo.Info, user, proj map[string]int64) func(context.Context, string) (int64, string) {
	return func(ctx context.Context, name string) (int64, string) {
		if name == startName {
			return windowOf(start)
		}
		var i modelinfo.Info
		if describer != nil {
			i, _ = describer.Describe(ctx, name)
		}
		return windowOf(i.WithWindow(user[name], proj[name], 0))
	}
}

// modelDescriber says what a model takes: a *modelinfo.Streamer, or
// the router, which asks the model's own connection.
type modelDescriber interface {
	Describe(context.Context, string) (modelinfo.Info, error)
}

// catalogueRoutes are the catalogue's connections, each with the ids
// its entries name: entries on one connection share one provider. The
// first route is the main one's (main, built already), so every
// entry's id is routed and only a raw id is bound, to the connection
// of the model in force when it was chosen (provider.Router.Bind).
func catalogueRoutes(s config.Settings, main provider.Spec) []provider.Route {
	mainConn := s.Models[s.MainEntry].Connection
	var conns []config.Connection
	routes := []provider.Route{{Spec: main, Main: true}}
	for _, n := range s.EntryNames() {
		e := s.Models[n]
		if e.Connection.Same(mainConn) {
			if !slices.Contains(routes[0].Models, e.Model) {
				routes[0].Models = append(routes[0].Models, e.Model)
			}
			continue
		}
		i := slices.IndexFunc(conns, e.Connection.Same)
		if i < 0 {
			spec := provider.Spec{Provider: e.Provider, Model: e.Model, SubagentModel: e.Model, BaseURL: e.BaseURL, KeyEnv: e.APIKeyEnv, KeyCommand: e.APIKeyCommand, KeyLogin: e.APIKeyLogin, KeyEcho: keyEcho(),
				SessionHeader: e.SessionHeader, ClientHeader: e.ClientHeader, CacheTTL: e.CacheTTL, SubagentCacheTTL: e.CacheTTL, Client: main.Client}
			spec.KeyScrub = provider.ScrubFor(spec, s.Credentials())
			conns, routes = append(conns, e.Connection), append(routes, provider.Route{Spec: spec})
			i = len(routes) - 1
		} else {
			i++ // routes[0] is the main connection's
		}
		if !slices.Contains(routes[i].Models, e.Model) {
			routes[i].Models = append(routes[i].Models, e.Model)
		}
	}
	return routes
}

// entryWindows are the user's context_window by model id with each
// catalogue entry's own context_window over it.
func entryWindows(s config.Settings) map[string]int64 {
	out := maps.Clone(s.ContextWindow)
	if out == nil {
		out = map[string]int64{}
	}
	for _, e := range s.Models {
		if e.ContextWindow > 0 {
			out[e.Model] = e.ContextWindow
		}
	}
	return out
}

// modelEntries are the catalogue's entries as the session offers them.
func modelEntries(s config.Settings) []agent.ModelEntry {
	var out []agent.ModelEntry
	for _, n := range s.EntryNames() {
		e := s.Models[n]
		out = append(out, agent.ModelEntry{Name: n, Provider: e.Provider, Model: e.Model, Use: e.Use, Effort: e.Effort, Think: e.Think, Default: n == s.SubagentDefault})
	}
	return out
}

// agentEntries are the catalogue's entries as ext/agents takes them.
func agentEntries(es []agent.ModelEntry) []agents.ModelEntry {
	var out []agents.ModelEntry
	for _, e := range es {
		out = append(out, agents.ModelEntry{Name: e.Name, Provider: e.Provider, Model: e.Model, Use: e.Use, Effort: e.Effort, Think: e.Think, Default: e.Default})
	}
	return out
}

// windowOf is the window info gives and where it came from, the
// vendor's figure named by its source.
func windowOf(info modelinfo.Info) (int64, string) {
	from := info.WindowFrom
	if info.ContextWindow > 0 && from == "" {
		from = "vendor:" + info.Source
	}
	return info.ContextWindow, from
}

// windowsOf are the context windows the status line divides by: the
// user's context_window by model, and for the model the session starts
// with the window dax settled on (the vendor's, the config's or the
// flag's).
func windowsOf(user map[string]int64, model string, window int64) map[string]int64 {
	w := maps.Clone(user)
	if w == nil {
		w = map[string]int64{}
	}
	if window > 0 {
		w[model] = window
	}
	return w
}

// runList prints the sessions of the project here: this directory's,
// or with an executor or a served workspace configured (the --executor
// or --workspace flag or the user's file; a project's can name neither),
// the project of the workspace the latest session reached at that
// address recorded. Nothing is started or dialed. A session whose tools
// ran elsewhere than this machine says where at the end of its line.
func runList(ctx context.Context, w io.Writer, root, dir, cfgPath string, f config.Flags) error {
	// Where the tools act is resolved as a run resolves it (config's
	// Resolve: the executor, the workspace, then the box, from your file
	// and the flags), with the same refusals of two together, so dax sessions list
	// lists the project a run with these flags would act in.
	user, err := loadUser(cfgPath)
	if err != nil {
		return err
	}
	argv, url, err := config.ExecutorOf(user, f)
	if err != nil {
		return err
	}
	served, err := config.WorkspaceOf(user, f)
	if err != nil {
		return err
	}
	// A box's sessions are its place's, listed over dir below. Its config is
	// checked as a run checks it.
	if _, err := config.BoxOf(user, f); err != nil {
		return err
	}
	var (
		sums []agentsession.Summary
		ws   = workspace.Descriptor{Kind: workspace.KindLocal, Root: dir}
		// ats is each session's workspace suffix when the listing mixes
		// workspaces (this machine's and a --box place's); nil when every
		// session is in ws.
		ats []string
	)
	switch {
	case served != nil && served.SSH != nil:
		// Over ssh the sessions are those reached at this URL, listed
		// without running ssh.
		ws, sums, err = agent.ListExecutorSSH(ctx, root, *served.SSH)
	case served != nil:
		// A hub's workspace is listed by the ref its tunnel records,
		// and nothing listens.
		ws, sums, err = agent.ListWorkspaceURL(ctx, root, served.Ref())
	case url != "":
		ws, sums, err = agent.ListExecutorURL(ctx, root, url)
	case len(argv) > 0:
		ws, sums, err = agent.ListExecutor(ctx, root, argv)
	default:
		var listed []agent.Listed
		listed, err = agent.ListWorkspaces(ctx, root, dir, boxPlaceRef(dir))
		for _, l := range listed {
			sums = append(sums, l.Summary)
			ats = append(ats, workspaceAt(l.Workspace))
		}
	}
	if ats == nil {
		ats = slices.Repeat([]string{workspaceAt(ws)}, len(sums))
	}
	writeSessions(w, sums, ats)
	return err
}

// runListAll prints every session of the store, whatever its project: each
// with the workspace its tools acted in, this machine's by its directory.
// It is how a session is found that no --workspace, --executor or config
// names any more.
func runListAll(ctx context.Context, w io.Writer, root string) error {
	listed, err := agent.ListWorkspaces(ctx, root, "", "")
	var (
		sums []agentsession.Summary
		ats  []string
	)
	for _, l := range listed {
		at := workspaceAt(l.Workspace)
		if at == "" {
			at = "  " + l.Workspace.Root
		}
		// Another machine's word for its directory among them.
		sums, ats = append(sums, l.Summary), append(ats, view.Clean(at))
	}
	writeSessions(w, sums, ats)
	return err
}

// writeSessions prints a line a session, ats[i] saying where sums[i]'s
// tools acted.
func writeSessions(w io.Writer, sums []agentsession.Summary, ats []string) {
	for i, s := range sums {
		// A session with a servers workspace beside its own names it
		// after where its tools ran, by its identity, as the record does.
		servers := ""
		for _, b := range agent.ServersWorkspacesOf(s.Header) {
			servers += "  servers "
			if b.Name != config.ServersName {
				servers += view.Clean(b.Name) + "="
			}
			servers += view.Clean(b.Workspace.Kind + " " + b.Workspace.Ref)
		}
		// Its name (/name) is the person's text, cleaned as any is.
		name := ""
		if s.Name != "" {
			name = "  " + strconv.Quote(view.Clean(s.Name))
		}
		fmt.Fprintf(w, "%s  %s%s  %7d B  %s%s%s\n", s.Header.CreatedAt.Local().Format("2006-01-02 15:04"), s.Header.ID, name, s.Size, s.Path, ats[i], servers)
	}
}

// workspaceAt is the suffix a session's line gives the workspace its
// tools acted in: none for this machine's, else its kind, its ref and
// its root, as a box place reads ("container dax-proj-1a2b3c4d:/work").
func workspaceAt(ws workspace.Descriptor) string {
	if ws.Kind == workspace.KindLocal && ws.Ref == "" {
		return ""
	}
	if config.IsSSHRef(ws.Ref) {
		return "  " + ws.Ref + ":" + ws.Root
	}
	at := "  " + ws.Kind
	if ws.Ref != "" {
		at += " " + ws.Ref
	}
	return at + ":" + ws.Root
}

// loadUser reads the user's file: the one named, which must exist, or
// the default, which need not.
func loadUser(userPath string) (config.Layer, error) {
	explicit := userPath != ""
	if !explicit {
		userPath = config.Path()
	}
	return config.Load(userPath, false, explicit)
}

// bareLeftOut is what --bare leaves out of the user's own sources: the
// config (and with it its MCP servers, peers and rules), ~/.dax/AGENTS.md,
// agents_md_global, skills and memory, less those a flag given beside
// it brings back, each its one source: --config, --agents-md,
// --agents-md-global, --skills, --memory. The repository's own AGENTS.md
// files and config stay: they are part of the task. Never nil, so a
// bare run is recorded as one even with every source back.
func bareLeftOut(given func(string) bool) []string {
	out := []string{}
	for _, s := range []struct{ flag, source string }{
		{"config", "config"}, {"agents-md", "agents_md_home"}, {"agents-md-global", "agents_md_global"}, {"skills", "skills"}, {"memory", "memory"},
	} {
		if !given(s.flag) {
			out = append(out, s.source)
		}
	}
	return out
}

// loadUserFor is the user's layer, or none, unread, when a bare run
// leaves the config out: a broken file does not fail it.
func loadUserFor(userPath string, leftOut []string) (config.Layer, error) {
	if slices.Contains(leftOut, "config") {
		return config.Layer{}, nil
	}
	return loadUser(userPath)
}

// applyBare leaves out what leftOut names: the user's layer, the
// agents_md_global files, the skills and the memory. ~/.dax/AGENTS.md
// is the session's to leave out (agent.Options.NoUserAgentsMD).
func applyBare(leftOut []string, user *config.Layer, flags *config.Flags, skills *bool) {
	for _, s := range leftOut {
		switch s {
		case "config":
			*user = config.Layer{}
		case "agents_md_global":
			flags.AgentsMDGlobal = []string{}
		case "skills":
			*skills = false
		case "memory":
			none := ""
			flags.MemoryDir = &none
		}
	}
}

// loadSettings folds the user's layer, the project's read through the
// workspace the project is in, and the flags. With an executor or a
// served workspace, which only the user's layer and the flags can name,
// the project is there and not this directory, so project is not read:
// projectSettings reads it through the executor once it is connected,
// or through the workspace once it is dialed.
func loadSettings(project workspace.Workspace, user config.Layer, flags config.Flags) (config.Settings, error) {
	var proj config.Layer
	if !config.HasExecutor(user, flags) && !config.HasWorkspace(user, flags) {
		var err error
		if proj, err = config.LoadProject(project); err != nil {
			return config.Settings{}, err
		}
	}
	return config.Resolve([]config.Layer{user, proj}, flags, filepath.Join(agent.DefaultUserDir(), "memory"))
}

// executorSettings are the settings with the project's .dax/config.json
// read through the executor's workspace, view, folded in. The project's
// layer is validated as any project's: it can only tighten the policy
// and cannot name an executor, a provider or anything else that
// started the executor, so what started it stands. A file
// that cannot be read (a link out of the workspace, too large, the
// executor gone or too slow) fails the session's start: leaving it out
// would drop rules that only tighten.
func executorSettings(view workspace.Workspace, user config.Layer, flags config.Flags) (config.Settings, error) {
	return projectSettings("--executor", view, user, flags)
}

// projectSettings are the settings with the project's .dax/config.json
// read through view, the workspace the project is in elsewhere, folded
// in, as executorSettings says; from names the flag that put it there.
func projectSettings(from string, view workspace.Workspace, user config.Layer, flags config.Flags) (config.Settings, error) {
	proj, err := config.LoadProject(view)
	if errors.Is(err, wsremote.ErrForbidden) {
		if !config.ServersOnly(view) {
			// The session would act there under none of the project's
			// rules, which only tighten.
			return config.Settings{}, fmt.Errorf("%s: the workspace lets the session act in it but not read its project's config, whose rules would then not apply; grant read too (dax workspace refuses write or exec without it): %w", from, err)
		}
		// A served workspace granted its servers alone: the session
		// reads no file there and its tools touch none for a rule to
		// tighten; the session says the config was left out.
		proj, err = config.Layer{Project: true}, nil
	}
	if err != nil {
		return config.Settings{}, fmt.Errorf("%s: %w", from, err)
	}
	s, err := config.Resolve([]config.Layer{user, proj}, flags, filepath.Join(agent.DefaultUserDir(), "memory"))
	if err != nil {
		return config.Settings{}, fmt.Errorf("%s: %w", from, err)
	}
	return s, nil
}

// followLinks is the option that has a workspace.Local follow links
// into dirs, follow_links's directories; none for none.
func followLinks(dirs []string) []workspace.LocalOption {
	if len(dirs) == 0 {
		return nil
	}
	return []workspace.LocalOption{workspace.WithFollowLinks(dirs...)}
}

// toolsEnv is the environment the tools and MCP servers of a session
// on this machine get: this machine's, less its credentials but those
// pass_env names, and less the model's key's variable, keyEnv, and the
// extensions' secrets (a peer's token_env), whatever their names.
// executor.pass_env is the executor's launcher's alone and is not here.
// mcpServersOf are the settings' MCP servers and the --mcp flag's, as
// the session takes them.
func mcpServersOf(s config.Settings, flag string) []agent.MCPServer {
	var out []agent.MCPServer
	for _, m := range s.MCP {
		out = append(out, agent.MCPServer{
			Name: m.Name, Command: m.Command, Host: m.In == config.MCPInHost,
			URL: m.URL, TokenEnv: m.TokenEnv, OAuth: oauthOf(m.OAuth), Project: m.Project,
			Description: m.Description, SecretEnv: m.SecretEnv, Defer: m.Defer, Events: eventsOf(m.Events),
		})
	}
	if flag != "" {
		out = append(out, agent.MCPServer{Name: config.MCPFlagName, Command: flag, Flag: true})
	}
	return out
}

// eventsOf is a server's events block as the session takes it.
func eventsOf(e *config.MCPEvents) *agent.MCPEvents {
	if e == nil {
		return nil
	}
	out := &agent.MCPEvents{Dedicated: e.Session == config.MCPEventsDedicated}
	for _, t := range e.Types {
		out.Types = append(out.Types, agent.MCPEventType{Name: t.Name, Arguments: t.Arguments})
	}
	return out
}

func toolsEnv(s config.Settings, keyEnv string, secrets ...string) []string {
	return tool.DefaultEnv(s.PassEnv, append([]string{keyEnv}, secrets...)...)
}

// executorLine is the banner's line about the executor, "" for none.
func executorLine(ex *agent.Executor) string {
	if ex == nil {
		return ""
	}
	return ex.String()
}

// pricing loads the terminal client's price source. It is empty without
// one, and the client then shows token usage but no cost.
func pricing(path string) (client.Cost, error) {
	if path == "" {
		return nil, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("pricing_file: %w", err)
	}
	table, err := price.Parse(data)
	if err != nil {
		return nil, fmt.Errorf("pricing_file: %w", err)
	}
	return price.Hook(table), nil
}

func runVerify(ctx context.Context, w io.Writer, root, id string) error {
	responses, compactions, err := agent.Verify(ctx, root, id)
	if err != nil {
		return err
	}
	// A request recorded with no hash is one the recorder could not stand
	// behind, not one that failed its check.
	count := func(v agent.Verified) (unhashed, bad int) {
		for _, f := range v.Failed {
			if errors.Is(f, agentsession.ErrNoHash) {
				unhashed++
				continue
			}
			fmt.Fprintln(w, f)
			bad++
		}
		return unhashed, bad
	}
	unhashed, bad := count(responses)
	line := fmt.Sprintf("%d response(s), %d failed, %d without a request hash", responses.Checked, bad, unhashed)
	if compactions.Checked > 0 {
		// A dax before the record held a summary's request wrote none.
		unchecked, failed := count(compactions)
		line += fmt.Sprintf("; %d compaction(s), %d failed, %d that cannot be checked", compactions.Checked, failed, unchecked)
		bad += failed
	}
	fmt.Fprintln(w, line)
	if unhashed > 0 {
		causes, err := agent.Unhashed(ctx, root, id)
		if err != nil {
			return err
		}
		told := 0
		for _, c := range causes {
			fmt.Fprintf(w, "  %d unhashed from %s: %s\n", c.Responses, c.Entry, describeUnhashed(c))
			told += c.Responses
		}
		if told < unhashed {
			fmt.Fprintf(w, "  %d unhashed with no cause recorded (a recorder before agentturn v0.0.15 wrote none)\n", unhashed-told)
		}
	}
	if bad > 0 {
		os.Exit(1)
	}
	return nil
}

// describeUnhashed says where a request's input and the recorded path
// parted.
func describeUnhashed(c agent.UnhashedCause) string {
	item := func(i *session.UnhashedItem) string {
		if i == nil {
			return "nothing"
		}
		return strings.TrimSpace(strings.Join([]string{i.Type, i.ID, i.CallID}, " "))
	}
	return fmt.Sprintf("%s; at input %d sent %s, recorded %s", c.Reason, c.Index, item(c.Sent), item(c.Recorded))
}

// policySummary says in a line what policy is in force: the rules each
// extension ships, the user's and the project's.
func policySummary(p config.PolicySettings, exts []extension.Extension) string {
	parts := []string{"mode " + modeName(p.Mode)}
	for _, e := range exts {
		allow, rest := len(e.Policy.Allow), len(e.Policy.Ask)+len(e.Policy.Deny)
		if !p.Builtin {
			allow = 0
		}
		if allow+rest > 0 {
			parts = append(parts, fmt.Sprintf("%d rule(s) from %s", allow+rest, policy.SourceExtension(e.Name)))
		}
	}
	if !p.Builtin {
		parts = append(parts, "no shipped allow rules")
	}
	if n := len(p.User.Allow) + len(p.User.Ask) + len(p.User.Deny); n > 0 {
		parts = append(parts, fmt.Sprintf("%d rule(s) of yours", n))
	}
	if n := len(p.Project.Ask) + len(p.Project.Deny); n > 0 {
		parts = append(parts, fmt.Sprintf("%d rule(s) from the project", n))
	}
	return strings.Join(parts, ", ") + "; anything else: " + p.Fallback
}

// modeName is a mode as a front names it, "" being the default.
func modeName(m string) string {
	if m == "" {
		return policy.ModeDefault
	}
	return m
}

// describeModel is what the model's vendor says about it, and the
// banner's line about the model: what it takes, or why that could not
// be asked. Both are empty for a vendor that publishes nothing. The answer is kept, so the first
// request does not ask again.
func describeModel(ctx context.Context, s openresponses.Streamer, m provider.Model) (modelinfo.Info, string) {
	w := modelinfo.Of(s)
	if w == nil || m.Describer == nil {
		return modelinfo.Info{}, ""
	}
	info, err := w.Describe(ctx, m.Name)
	if err != nil && info.Known() {
		return info, info.String() + "; the rest is unknown (" + err.Error() + ")"
	}
	if err != nil {
		return modelinfo.Info{}, "unknown (" + err.Error() + "); reasoning is sent as asked"
	}
	return info, info.String()
}

// modelNames is the model for the banner, and the sub-agents' when they
// are offered and run another.
func modelNames(m provider.Model, withAgents bool) string {
	if withAgents && m.SubagentName != m.Name {
		return m.Name + " (sub-agents: " + m.SubagentName + ")"
	}
	return m.Name
}

// buildVersion is the main module's version, as `go install` stamps
// it, else fallback.
func buildVersion(fallback string) string {
	if bi, ok := debug.ReadBuildInfo(); ok && bi.Main.Version != "" && bi.Main.Version != "(devel)" {
		return bi.Main.Version
	}
	return fallback
}

// backgroundPass is dax-memory's background pass as the user's
// settings ask for it, on the sub-agent model, headless under -p
// (oneShot) and dax serve (serving): there no pass runs at all, auto or
// propose, since memory is updated in the background only from the
// person's own interactive sessions (#160).
func backgroundPass(m config.Memory, model string, oneShot, serving bool) memory.Background {
	return memory.Background{
		Mode: m.Background, Every: m.BackgroundEvery,
		MaxTokens: m.BackgroundMaxTokens, TrivialTokens: m.BackgroundTrivialTokens,
		Headless: oneShot || serving,
		Model:    model,
	}
}

// hookOptions are the user's hooks as dax-hooks takes them: a line run
// by the shell, an array with no shell, a relative program the one in
// the user's config directory; the config's check has compiled each
// matcher already.
func hookOptions(h *config.Hooks) (hooks.Options, error) {
	if h.Empty() {
		return hooks.Options{}, nil
	}
	of := func(event string, ms []config.HookMatcher) ([]hooks.Matcher, error) {
		var out []hooks.Matcher
		for i, m := range ms {
			re, err := config.HookPattern(m.Matcher)
			if err != nil {
				return nil, fmt.Errorf("hooks.%s[%d]: %w", event, i, err)
			}
			hm := hooks.Matcher{Tools: re}
			for j, c := range m.Hooks {
				shell, argv, err := c.Program(h.Dir)
				if err != nil {
					return nil, fmt.Errorf("hooks.%s[%d].hooks[%d]: %w", event, i, j, err)
				}
				hm.Commands = append(hm.Commands, hooks.Command{Shell: shell, Argv: argv, Timeout: time.Duration(c.Timeout) * time.Second})
			}
			out = append(out, hm)
		}
		return out, nil
	}
	pre, err := of("PreToolUse", h.PreToolUse)
	if err != nil {
		return hooks.Options{}, err
	}
	post, err := of("PostToolUse", h.PostToolUse)
	if err != nil {
		return hooks.Options{}, err
	}
	return hooks.Options{PreToolUse: pre, PostToolUse: post}, nil
}

// oauthOf is a url server's oauth block as the session takes it.
func oauthOf(o *config.MCPOAuth) *agent.OAuth {
	if o == nil {
		return nil
	}
	return &agent.OAuth{ClientID: o.ClientID, ClientSecretEnv: o.ClientSecretEnv, CallbackPort: o.CallbackPort}
}

// cacheLifetimeOf is how long the provider keeps a conversation's
// prompt cache on the model whose id is given (provider.CacheLifetime),
// as agent.Options.CacheLifetime asks: the connection of the catalogue
// entry that runs it, the first by name, else the session's own.
func cacheLifetimeOf(s config.Settings) func(model string) time.Duration {
	conn := connectionOf(s)
	return func(model string) time.Duration {
		p, ttl := conn(model)
		return provider.CacheLifetime(p, ttl, model)
	}
}

// connectionOf is the provider and cache_ttl of the connection serving
// a model id: the catalogue entry that runs it, the first by name, else
// the session's own (frontInfo.Connection).
func connectionOf(s config.Settings) func(model string) (string, string) {
	return func(model string) (string, string) {
		for _, n := range s.EntryNames() {
			if e := s.Models[n]; e.Model == model {
				return e.Provider, e.CacheTTL
			}
		}
		return s.Provider, s.CacheTTL
	}
}

// shortestLifetime is the shortest cache lifetime among the models the
// main conversation may run: start, and every catalogue entry, which
// /model may switch to. The kit holds one lifetime for instruction
// refresh (agentkit.RefreshWhenCold), so a conversation on a model
// cached for longer may take changed instructions while its cache is
// still warm, at the cost of one prefix rewrite; one on a shorter-lived
// model never sends a cold prefix it held for longer.
func shortestLifetime(s config.Settings, start string) time.Duration {
	of := cacheLifetimeOf(s)
	d := of(start)
	for _, n := range s.EntryNames() {
		d = min(d, of(s.Models[n].Model))
	}
	return d
}

// instructionRefresh is instruction_refresh as the kit's
// agentkit.Refresh: when_cold holds the instructions for ttl, the
// provider's cache lifetime (provider.CacheLifetime), after a
// conversation's last call: shortestLifetime, the shortest of the
// models /model may switch the session to.
func instructionRefresh(mode string, ttl time.Duration) agentkit.Refresh {
	switch mode {
	case "never":
		return agentkit.RefreshNever()
	case "each_call":
		return agentkit.RefreshEachCall()
	}
	return agentkit.RefreshWhenCold(ttl)
}

// languageNote is the one line said when language servers were asked for and the
// executor does not list the set, "" when there is nothing to say. A box lists the
// language set whenever its host config names servers, even for a place whose program
// cannot serve them (it refuses a call by name, and its place statement says so), so
// the box's line is only for a box that lists none; the session cannot see the other.
func languageNote(asked, serves, inBox bool) string {
	switch {
	case !asked || serves:
		return ""
	case inBox:
		return "language servers: the box host config asks for them, but the box lists no language set: the session goes on without them"
	}
	return "language servers: asked for, but this workspace does not serve them (is the program there older than this one, or started without --language-servers?): the session goes on without them"
}

// boxLanguage is the language servers a box session has: the box host config's
// for the session's profile, never the session's own language_servers, with a
// line, when the session gave its own, saying which applies.
func boxLanguage(settings config.Settings, hc boxconfig.HostConfig) (servers []string, max int, note string, err error) {
	r, err := hc.Resolve(settings.Box.Request)
	if err != nil {
		return nil, 0, "", fmt.Errorf("box: %w", err)
	}
	names, err := boxplace.LanguageServers(r)
	if err != nil {
		return nil, 0, "", err
	}
	switch {
	case len(settings.LanguageServers) > 0 && len(names) > 0:
		note = fmt.Sprintf("language servers: in a box the box host config's language_servers (profile %s: %s) applies, not yours or --language-servers", r.Profile, strings.Join(names, ", "))
	case len(settings.LanguageServers) > 0:
		note = fmt.Sprintf("language servers: a box offers none, since the box host config's profile %s names no language_servers; yours (or --language-servers) does not apply in a box", r.Profile)
	}
	// The ecosystems the box derives checks for must be valid; whether the box
	// offers the check set is read from what it serves.
	if _, err := boxplace.EcosystemChecks(r); err != nil {
		return nil, 0, "", err
	}
	return names, r.LanguageServersMax, note, nil
}

// keyEcho is where a key command's standard error goes as it runs, a
// writer of its own for each key source: dax's warnings, cleaned, each
// line starting "key command: ", so a front that owns the screen holds
// it with the other warnings and a refresh mid-session, or a model's
// first use, never writes raw under it.
func keyEcho() io.Writer {
	return render.CleanWriter(agent.LabelledWarnings("key command"))
}
