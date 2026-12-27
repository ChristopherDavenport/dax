// Package agent assembles one dax session with agentkit: the model, the
// prompt frame, the AGENTS.md chain, the confirmation policy, MCP
// servers and compaction, recorded into an agentsession
// content-addressed store (RFC 0002), and the extensions that offer
// everything else (Options.Extensions; see package extension). The
// session knows no tool: dax's file tools and bash are dax-coding's, the
// sub-agents dax-a2a's, and so on. What the kit cannot express is
// wired here by hand beside it, each place saying why.
//
// The package is pre-1.0 and its API may change between minor versions.
package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/ChristopherDavenport/agentconsole/view"
	"github.com/ChristopherDavenport/agentkit"
	"github.com/ChristopherDavenport/agentpolicy"
	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agentsession/cas"
	"github.com/ChristopherDavenport/agentskill"
	"github.com/ChristopherDavenport/agentsmd"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agenttool/mcpclient"
	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/agentturn/compact"
	"github.com/ChristopherDavenport/agentturn/session"
	workspace "github.com/ChristopherDavenport/agentworkspace"
	"github.com/ChristopherDavenport/agentworkspace/mcpworkspace"
	"github.com/ChristopherDavenport/agentworkspace/remote"
	"github.com/ChristopherDavenport/openresponses"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/internal/cmdline"
	"github.com/ChristopherDavenport/dax/internal/config"
	"github.com/ChristopherDavenport/dax/internal/offer"
	"github.com/ChristopherDavenport/dax/internal/render"
	"github.com/ChristopherDavenport/dax/policy"
	"github.com/ChristopherDavenport/dax/tool"
	"github.com/ChristopherDavenport/workspace-mcp/connect"
)

// Version is what the session header names as the harness version.
const Version = "0.1.0-dev"

// What the model sees for a call that will never get a real answer.
// Each says what the loop's PendingReason says and no more: a call cut
// off in flight may have taken effect, a deferred call never ran, and
// a call found unanswered in a transcript the record says nothing
// about is one nobody can account for.
const (
	abortedOutput    = "Error: this call was cut off while it was running; it may have taken effect."
	deniedOutput     = "Error: the user denied this call. " + policy.NoWorkAround
	unknownOutput    = "Error: an earlier run left this call unanswered; whether it ran is not recorded."
	neverRanOutput   = "Error: this call was cut off before it reached its tool; it did not run."
	unansweredOutput = "Error: this call needed approval and nobody was there to give it, so it did not run. " + policy.NoWorkAround
	heldOutput       = "Error: this call was waiting for approval when the session stopped, and may have run before it was held; it will not run again."
)

// Options configure a session.
type Options struct {
	// ProjectText is the text of the project's workspace.md files in a local
	// directory the user turned them on for (project_file "on"): the place statement
	// shows it as the project's, declared and not ours. Used only where the tools act
	// on this machine's directory; an executor's or a box's statement is its own.
	ProjectText []workspace.ProjectText
	// PlaceNotes are notes the statement of this machine's directory carries beside
	// its own, such as why a project there gets no check. Used where ProjectText is.
	PlaceNotes []workspace.Note
	// Name and Version are what the session calls its harness: in the
	// system prompt, to the kit, and in the session header. Empty is
	// dax and Version. A program built on dax gives its own.
	Name, Version string
	// Description is what the kit says the agent is; empty is dax's
	// for dax, and a plain line for a program that named itself.
	Description string
	// Extensions are everything the session offers the model past
	// itself, in order: dax's command line gives dax-coding, and
	// dax-a2a, dax-skills and dax-memory as the settings say. With
	// none the model has no tools but MCP servers'.
	Extensions []extension.Extension
	// Streamer is the model; dax's command line builds one from the
	// configuration.
	Streamer openresponses.Streamer
	// SubagentStreamer is the model the sub-agents' requests go through
	// (extension.Env's SubagentModel); nil is Streamer. dax's command
	// line gives one of its own when the sub-agents' prompt cache lives
	// for another time than the main conversation's (subagent_cache_ttl).
	// Compaction and an A2A caller's conversation go through Streamer.
	SubagentStreamer openresponses.Streamer
	// Model is the model name a new session's requests carry. A resumed
	// session goes on with the model its record last ran (recorded.go),
	// unless ModelGiven.
	Model string
	// ModelEntry is the name of the catalogue entry (Models) the session
	// starts on, "" without a catalogue or for a raw id. Two entries may
	// name one model id on one connection (an entry per effort), so the
	// start entry is found by this name, and by Model only when it is "".
	// It is recorded in a new session's header (dax:model_entry).
	ModelEntry string
	// ModelGiven says Model was named for this start, by --model on the
	// command line, and not read from a config file: a resumed session
	// then runs it in place of the model its record last ran, and may be
	// resumed under another provider than the one recorded.
	ModelGiven bool
	// SubagentModel is the model name a new session's sub-agents start
	// on (extension.Env's SubagentLive), recorded in its header
	// (dax:subagent_model); "" names none, and the sub-agents run the
	// main model. SetSubagentModel changes it, and a resumed session
	// goes on with the one its record last named, unless
	// SubagentModelGiven: it was named for this start, by
	// --subagent-model on the command line.
	SubagentModel      string
	SubagentModelGiven bool
	// Provider is the name of the provider Streamer reaches, recorded
	// in a new session's header (dax:provider). A model's name means
	// nothing to another provider, so a session recorded under one is
	// not resumed under another unless ModelGiven. "" records nothing
	// and checks nothing.
	Provider string
	// MaxTurns stops each run after this many turns, stopped with
	// cause max_turns; zero is no limit. The sub-agents keep their own.
	MaxTurns int
	// InstructionRefresh says when the kit renders a conversation's
	// instructions again (agentkit.WithInstructionRefresh). The zero
	// value is agentkit.RefreshEachCall, every call; dax's command
	// gives agentkit.RefreshWhenCold with the provider's cache
	// lifetime unless instruction_refresh says otherwise, so a memory
	// write by another session does not re-write a warm cached prefix.
	InstructionRefresh agentkit.Refresh
	// CacheLifetime is how long the provider keeps a conversation's
	// prompt cache on the model named (by its id), read when an A2A
	// caller's conversation starts a task (PeerConfig): one whose last
	// response is older than its model's lifetime, or a new one, takes
	// the session's model as the person last set it, and a warm one
	// stays on the model it ran. dax's command gives the provider's
	// lifetime of each catalogue entry; nil keeps every conversation on
	// the model the callers were first served.
	CacheLifetime func(model string) time.Duration
	// MaxSubagentDepth is how many levels of sub-agents may nest below
	// the ones the main agent starts; nil is the default,
	// config.DefaultSubagentDepth (3), and 0 is none.
	MaxSubagentDepth *int
	// MaxSubagents is how many messages to peers one conversation may
	// have being worked on at once; 0 is the default,
	// config.DefaultMaxSubagents (8).
	MaxSubagents int
	// MaxTokens and MaxCost stop a run, stopped with cause guard,
	// before its next model call once the session's model calls, the
	// sub-agents' among them, have used this many tokens (input and
	// output) or cost this many US dollars by Price; a sub-agent's next
	// call is refused then too. Zero is no limit. Under MaxCost a model
	// Price does not know refuses the session's start, or stops the run
	// once a call goes to one.
	MaxTokens int
	MaxCost   float64
	Price     Price
	// PricedModels are the other models the session's calls go to (the
	// sub-agents'), each of which Price must know under MaxCost, checked
	// at start as Model is.
	PricedModels []string
	// Models is the model catalogue (the config's models), sorted by
	// name: the models a side unit may be put on without asking. Empty
	// for the one-model shorthand. Streamer already routes each entry's
	// id to its connection; this says which entries there are.
	Models []ModelEntry
	// Connections, when not nil, are the catalogue's connections behind
	// Streamer: SetModel builds the new model's connection before the
	// switch, so a failed sign-in is the switch's error, and makes it
	// the one a raw id goes to. dax's is its provider router; a program
	// with one model leaves it nil.
	Connections ModelConnections
	// Fit is the reasoning effort to ask a model for in place of the
	// one Think implies, from what its vendor says it takes; nil asks
	// as configured. It is applied where each configuration is built,
	// never to a request on its way out, so the session records the
	// request that was sent.
	Fit func(ctx context.Context, model string, want openresponses.ReasoningEffort) openresponses.ReasoningEffort
	// TakesImages reports whether model takes images as input, as its
	// vendor says (internal/modelinfo). An image a file read returns,
	// or one the person attaches, is sent only to a model it says yes
	// for; nil is never.
	TakesImages func(ctx context.Context, model string) bool
	Think       bool
	// Effort is the reasoning effort Think asks for; empty is low.
	Effort openresponses.ReasoningEffort
	// Dir is the directory on this machine the session started in.
	// With no Workspace it is where the tools act, as a
	// workspace.Local. The project's instructions (AGENTS.md, an
	// extension's project files such as .dax/skills) are read through
	// the workspace, not from Dir; only when the workspace is Dir on
	// this machine and Dir is below its repository's root are the
	// AGENTS.md files between the two read from here.
	Dir string
	// Workspace is where the tools act and what the session records as
	// its cwd and workspace: a container, a remote runtime, or this
	// machine. Nil is a workspace.Local over Dir, with an environment
	// scrubbed of credentials (PassEnv, KeyEnv), which the session
	// closes; one given here is the caller's to close.
	Workspace workspace.Workspace
	// ServersWorkspace is a second workspace beside Workspace (or the
	// executor's), whose offered servers (workspace.ServerProvider) the
	// session connects and nothing else: a served or tunnelled one
	// granted servers alone (config.ServersAlone), so a server holding a
	// secret of another machine's is used while the tools act in the
	// session's own workspace. Its servers are connected as the
	// workspace's offered ones are, through mcpStart, under the same
	// names, rules and restarts (one whose name is taken is renamed, as
	// the workspace's are); no tool acts in it, no file
	// of it is read, and its servers are recorded under its identity in
	// the session's header. One that offers none, that is the
	// workspace, or that grants more than servers (exec, which reads a
	// running server's environment, or write, which changes its code)
	// fails the session. It is the caller's to close, after the session.
	ServersWorkspace workspace.Workspace
	// ServersWorkspaces are more servers workspaces, by name (config's
	// servers_workspaces), each held to ServersWorkspace's rules, which
	// is named ServersName beside them: and across them, no two are one
	// workspace. A server name two of them offer is one's and, renamed
	// name-<workspace>, the other's. A name is a DNS label. Each is the
	// caller's to close, after the session.
	ServersWorkspaces map[string]workspace.Workspace
	// Executor, which OpenWorkspace gives, runs the extensions' tools
	// elsewhere, in `dax execute`, in place of building them in this
	// process over a workspace: their calls, facts and stamps are the executor's, and
	// the session records its workspace. Setting both Executor and
	// Workspace is an error. Every extension with Tools must be one the
	// executor runs, and no extension's matcher may give a served
	// tool's subjects (the policy reads the executor only through the
	// tools' facts). MCP servers start in the executor (its workspace
	// is a workspace.Starter there), and an executor that cannot start
	// one fails them, never starting them here. The project's files
	// are read through it. It is the caller's to close, after the
	// session.
	Executor *Executor
	// Store records the session: a store the caller opened, which it
	// closes after the session; a remote one (agentsession RFC 0003)
	// fits here as a local one does. Nil opens the content-addressed
	// store at Root.
	Store agentsession.Store
	// Root is the local session store, a content-addressed store
	// holding every project's sessions, used when Store is nil; both
	// empty disables recording.
	Root string
	// Recorder is a recorder the caller opened, which the session
	// records into in place of a store of its own: an evaluation
	// runner's (agenteval's Runner.Build), whose run's header is
	// HeaderOf's and whose options are SessionOptionsOf's. It is
	// exclusive with Store and Root, and with Resume; the session
	// attaches nothing, since the recorder's owner attaches it to the
	// agent it runs (Build).
	Recorder *session.Recorder
	// Sync is when an append to the store at Root is durable before it
	// returns: every append (the default), a response or a call's
	// output and what came before it, or at Close.
	Sync cas.SyncPolicy
	// UserDir is the user's dax directory, ~/.dax: its AGENTS.md is
	// read before the project's.
	UserDir string
	// PlanModel is the model plan mode moves the session to, before
	// the next run once the mode is entered; ActModel the one the
	// person's approval of the plan moves it to, before the Resume that
	// answers it. "" leaves the model as it is.
	PlanModel, ActModel string
	// MemoryDir is where dax-memory keeps the person's memory, which
	// /memory undo acts on; "" with memory off.
	MemoryDir string
	// Instructions is text of the user's own, from the config's
	// instructions_file, added to dax's part of the system prompt.
	Instructions string
	// WorkspaceName, when set, is what the model and the person are told the
	// machine dax runs on is called, in place of its hostname, in a session
	// whose tools act in more than one workspace: the user's config's
	// workspace_name. Letters, digits, ".", "_" and "-", at most 64 bytes.
	WorkspaceName string

	// AgentsMD reads UserDir/AGENTS.md, AgentsMDGlobal and the
	// AGENTS.md chain from the repository's root down to the
	// workspace's root into the instructions (https://agents.md);
	// never a file above the repository.
	AgentsMD bool
	// AgentsMDGlobal are the user's own instruction files for every
	// session (the config's agents_md_global), read under AgentsMD
	// after UserDir/AGENTS.md and before the chain, in order. They are
	// paths on this machine whatever the workspace, since they are the
	// user's and not the project's, and are not screened; a missing
	// one is skipped.
	AgentsMDGlobal []string
	// NoUserAgentsMD leaves UserDir/AGENTS.md out of the chain under
	// AgentsMD (dax --bare); the repository's files are still read.
	NoUserAgentsMD bool
	// AgentsMDBudget bounds the bytes of the files AgentsMD reads, the
	// user's own first: the first file that would take the total past
	// it is cut at a line, with agentsmd's marker, and every file after
	// it is left out whole, each listed in Omitted (agentsmd's
	// Options.Budget and Truncate). 0 is
	// config.DefaultAgentsMDBudget. AgentsMDProjectBudget, when more
	// than 0, bounds the files after the user's own (the project's
	// agents_md_budget), within AgentsMDBudget: a repository may make
	// its files cost less, never leave the user's own out.
	AgentsMDBudget, AgentsMDProjectBudget int64
	// BashMaxOutput and ToolMaxOutput cap what a bash call's result, and
	// a result of a tool that is not dax's own, send the model, in bytes
	// (bash_max_output, mcp_max_output); 0 is config's default. What is
	// cut is kept with the session (Session.ToolOutput).
	BashMaxOutput, ToolMaxOutput int
	// OneShot is a run nobody replies to (-p): the model is told so in a
	// part of its own (PartOneShot), recorded with the instructions, so
	// it finishes the task rather than ending on a question.
	OneShot bool
	// CoAuthor tells the model, in a part of its own (PartCoAuthor), to
	// end each git commit message it writes with a Co-Authored-By
	// trailer naming the agent and the session's model (co_author,
	// --co-author).
	CoAuthor bool
	// Bare names the sources a bare run (dax --bare) left out, which the
	// header records as dax.profile so two sessions read as the
	// configurations they were; nil for a run that is not bare.
	Bare []string
	// Compact, when positive, is the estimated token budget above which
	// the transcript is folded before a call.
	Compact int
	// CompactFrom says where Compact came from, for the header's
	// dax.context: "flag" (--compact) or "window" (three quarters of
	// Window, at most modelinfo.MaxCompactBudget); empty with Compact 0
	// is "off".
	CompactFrom string
	// Window is the context window, in tokens, dax believes the model
	// has, 0 unknown, and WindowFrom where that came from: the vendor's
	// figure ("vendor:<name>"), Ollama's served window, or the user's
	// (config, flag). Both are recorded in the header's dax.context.
	Window     int64
	WindowFrom string
	// WindowOf is the context window, in tokens, of the model named,
	// and where that came from, as Window and WindowFrom are: what a
	// switch of model (SetModel) sizes the context by. When Compact
	// came from the window (CompactFrom "window"), the switch sizes the
	// budget from the new window, three quarters of it up to
	// modelinfo.MaxCompactBudget, and the
	// compaction is built even with a budget of 0, which folds only
	// when asked (Compact), for a later switch to size; a budget from
	// anywhere else is kept. nil leaves the context as the session
	// opened with it.
	WindowOf func(ctx context.Context, model string) (window int64, from string)
	// CompactServer folds through the server's compaction endpoint
	// (compact.New) instead of a local summary (compact.NewLocal).
	CompactServer bool
	// Policy is the user's and the project's rules; the session adds
	// the extensions' (Settings.Shipped) and builds the policy that
	// decides which calls run, ask or are refused. nil lets every call
	// run, and the extensions' BeforeToolCall hooks are not run.
	Policy *policy.Settings
	// MCP are the MCP servers connected with the session, each offering
	// its tools as mcp__<Name>__<tool>. A command's server runs in the
	// workspace when it can start a process (workspace.Starter), at its
	// root and with its environment, and otherwise on this machine; with
	// an Executor it runs in the executor, and one that cannot start a
	// process fails the session. A server placed on the host runs on
	// this machine whatever the workspace, and one at a URL is called
	// from this machine. The servers the workspace offers of its own
	// (workspace.ServerProvider: a box's units) are connected
	// beside these; one whose name is a server's here is renamed
	// <name>-ws. A project's servers, and the offered ones but a box's
	// units, start only when TrustMCP is set or the trust file holds
	// their set for this workspace. Their stderr is dax's, cleaned.
	MCP []MCPServer
	// TrustMCP trusts the set of MCP servers the project's config names
	// for this workspace, starts them, and records the trust in
	// MCPTrustFile, so a later session of the project with the same set
	// starts them without it (--trust-mcp). It trusts in the same way the
	// servers the workspace and the servers workspaces offer, but a box's
	// units, which need no trust; a later Reopen of the session takes a
	// list that has changed since as untrusted.
	TrustMCP bool
	// offeredTrust are the offered lists TrustMCP trusted in the session
	// this one is reopened from, and offeredSpent says that it has been
	// used on them (admitOffered).
	offeredTrust []trustedOffered
	offeredSpent bool
	// MCPTrustFile is where the trusted sets are kept; empty is
	// DefaultMCPTrustFile under DefaultUserDir.
	MCPTrustFile string
	// NoMCPTrustFile neither reads nor writes the trust file (dax --bare):
	// a project's servers, and offered ones, start only with TrustMCP, for
	// this session.
	NoMCPTrustFile bool
	// MaxReadBytes is the most bytes of a file a tool should read,
	// which extension.ToolEnv carries; zero is tool.DefaultMaxRead.
	// With an Executor, its tools take Client.MaxReadBytes,
	// given when it was dialed, and not this.
	MaxReadBytes int64
	// PassEnv names credential-looking variables the processes of the
	// workspace.Local the session opens when Workspace is nil, MCP
	// servers among them, may still inherit; every other credential is
	// removed from their environment. A workspace given in Workspace
	// carries its own (Workspace.Env), and an MCP server that cannot
	// start in it runs on this machine with an environment scrubbed the
	// same way.
	PassEnv []string
	// FollowLinks are directories outside Dir that a symbolic link
	// inside it may lead into and be followed, as though what it leads
	// to were in the workspace (workspace.WithFollowLinks): for the
	// workspace.Local the session opens when Workspace and Executor are
	// nil, and ignored otherwise. Each must be absolute and exist.
	FollowLinks []string
	// ReadRoots are directories outside Dir the file tools may read and
	// never write (workspace.WithReadRoots): for the workspace.Local
	// the session opens when Workspace and Executor are nil, and
	// ignored otherwise, where the workspace offers its own. One that
	// is not an existing directory is left out with a note through Log.
	ReadRoots []string
	// KeyEnv is the variable the provider's key was read from. It is
	// removed from the same environments even when its name does not
	// look like a credential's, unless PassEnv names it, as are the
	// variables the extensions name in Secrets.
	KeyEnv string
	// Log receives dax's own notes: compactions, denials, skill grants.
	// nil discards them.
	Log func(format string, args ...any)
	// ViewGrace is how long an A2A caller's conversation's question
	// waits for a view to attach again once the last has gone, as one
	// reconnecting does, before it is given up; zero is
	// DefaultViewGrace.
	ViewGrace time.Duration

	// Unavailable are providers the program knows the session could not have
	// (a set of the workspace's it was to use and the server does not serve): each is
	// one line in the statement the model reads, under "Not available:", in
	// Reason's words, cleaned.
	Unavailable []Unavailable

	// Events takes the MCP Events of the servers that name them
	// (MCPServer.Events): a front that stays, the REPL, the terminal
	// client, dax serve, sets it; a one-shot run does not, since it
	// ends with its prompt's answer.
	Events bool
	// eventsFloor is the least between polls and the first wait after
	// one fails, for tests; 0 is a second.
	eventsFloor time.Duration
	// rewatchEvery is how often a server's types the agent stopped
	// watching are looked at again (rewatch); zero is rewatchEvery.
	rewatchEvery time.Duration
	// watchMaxFailures is the agent's MaxFailures for each subscription;
	// zero is agentturn's default. Tests set it low.
	watchMaxFailures int

	// noConsent says no one is at the terminal to sign in to a URL
	// server (a session Reopen opens while a front has the screen).
	noConsent bool

	// executor runs the extensions' tools in place of the session's
	// in-process one, which builds them over the workspace; the session
	// closes it. It is the seam the tests use to stand in for an
	// executor elsewhere.
	executor connect.Executor
}

// MCPServer is an MCP server to connect: a command's stdio server, or
// one at a URL.
//
// A grant kept for one of its tools is this server's alone. One built by
// a program with no Flag and no Project counts as the user's own config:
// its name and URL say which it is, not its command.
type MCPServer struct {
	// Name is the prefix of the server's tools.
	Name string
	// Command is the command line, split as a shell splits words with
	// nothing expanded; no shell runs it.
	Command string
	// Host runs Command on this machine whatever the workspace, with
	// this machine's environment scrubbed, even with an Executor: a
	// server called independently of the sandbox.
	Host bool
	// URL is a streamable HTTP server called from this machine, in
	// place of a command; TokenEnv names the variable whose token is
	// sent to its origin alone, and which every child's environment
	// loses.
	URL, TokenEnv string
	// OAuth signs in to the URL's server with OAuth, in place of
	// TokenEnv (mcpoauth.go); nil sends no token or TokenEnv's.
	OAuth *OAuth
	// Project says the project's config named the server: it starts only
	// when the user trusts the project's set (Options.TrustMCP).
	Project bool
	// Flag says --mcp gave the server on the command line, not a config:
	// a grant kept for one of its tools records the server as that.
	Flag bool
	// Description says what the server is for, for a person reading a
	// list of servers.
	Description string
	// offeredBy is the workspace that offers the server of its own
	// (workspace.ServerProvider), the session's or the servers
	// workspace: it is started by name there, and the session sets it,
	// never a caller. offeredAs and offeredAt are that placement as
	// Info.MCP lists it.
	offeredBy workspace.ServerProvider
	// declared is the name the offering workspace knows the server by,
	// which starts it there; Name is then the session's for it
	// (finalNames).
	declared string
	// origin is originAdd or originEditor for a server the session
	// started mid-way, and offeredID an offered server's identity, nil
	// for one that has none (grantservers.go).
	origin    string
	offeredID *grantServer
	offeredAs Placement
	offeredAt string
	// offeredSecrets is the offering's mark that it gives the server
	// secrets there, for the listing.
	offeredSecrets bool
	// SecretEnv names variables a command's server is given from this
	// process's environment, which every other child of the session
	// loses (Secrets): it is started as a workspace's offered server is
	// (agentworkspace's Offer), its output, standard output and standard
	// error, redacted of their values before the session reads any of
	// it. A secret stays on the machine whose environment holds it, so
	// such a server must be placed on this machine (Host), never in a
	// workspace; not for a project's server or a URL; and none may be
	// KeyEnv, a TokenEnv, an extension's secret, a pass list's or a
	// served workspace's token variable.
	SecretEnv []string
	// Defer holds the server's tools back until the model loads them
	// with tool_search (agentkit's WithToolSearch, through dax-toolsearch):
	// true always, false never, nil when its definitions pass
	// MCPDeferBytes. A server /mcp add starts, or a workspace offers, is
	// nil.
	Defer *bool
	// Events takes the server's MCP Events by poll, each event
	// delivered to the session as untrusted input (mcpevents.go). Never
	// a project's server's, and only with Options.Events.
	Events *MCPEvents
	// secretValues are SecretEnv's values when a front gave them (an
	// editor's MCP server over ACP), in place of this process's
	// environment.
	secretValues map[string]string
}

// Placement is where one of a session's MCP servers runs, as Info.MCP
// lists it.
type Placement string

// The placements an MCP server has. Whichever it is, the server is
// connected the one way (its tools mcp__<name>__<tool>, its restarts,
// its output cleaned), so a listing differs only in this.
const (
	// PlacedHost is a command on this machine: placed on the host, one
	// holding secrets, or one beside a workspace that cannot start a
	// process.
	PlacedHost Placement = "host"
	// PlacedWorkspace is a command started in the session's workspace:
	// this directory, an executor, a box, or a served or tunnelled
	// workspace whose grant runs commands.
	PlacedWorkspace Placement = "workspace"
	// PlacedURL is a streamable HTTP server, called from this machine.
	PlacedURL Placement = "url"
	// PlacedOffered is a server the session's workspace offers of its
	// own: a box's unit, or a served or tunnelled workspace's
	// --servers.
	PlacedOffered Placement = "offered"
	// PlacedServersWorkspace is a server the servers workspace offers
	// (Options.ServersWorkspace).
	PlacedServersWorkspace Placement = "servers workspace"
	// PlacedMade is a workspace made in the session
	// (extension.Env.Workspaces).
	PlacedMade Placement = "made workspace"
)

// MCPServerInfo is one of a session's MCP servers as Info.MCP lists
// it: the same fields wherever it runs.
type MCPServerInfo struct {
	// Name is the prefix of its tools, mcp__<name>__<tool>.
	Name string
	// Placement is where it runs, and Where names that place: the
	// workspace, as a session's warnings name one, or the URL's origin
	// alone (urlPlace), since a hosted server's key is often in its
	// path. Where is empty on this machine.
	Placement Placement
	Where     string
	// Description is what the config, or the workspace that offers the
	// server, says it is for: text from whoever wrote it, which a front
	// cleans before it shows it.
	Description string
	// Secrets says this session gives it secrets (MCPServer.SecretEnv)
	// and starts it on this machine, redacting them from what it
	// writes.
	Secrets bool
	// HoldsSecrets says the workspace that offers it gives it secrets
	// there (agentworkspace's Server.Secrets): it informs the listing
	// alone, since a server not marked may still hold one.
	HoldsSecrets bool
	// Workspace is the name of the workspace its tools act in, as the
	// session's prompt has it, in a session whose tools act in more than
	// one; empty otherwise, and for one dax does not place. A server at a
	// URL acts in the machine it is reached from.
	Workspace string
	// OwnContainer says it runs in a container of its own, a box's unit,
	// and Workspace names that. It is set where Workspace is.
	OwnContainer bool
	// Added is the label RemoveMCP takes, for a server AddMCP started;
	// empty for one the session opened with.
	Added string
	// State is where the server's session is when Info is read: "not
	// started", for an offered server until its first use, with Failure
	// when a start failed; "changed", with Failure, when a start was
	// refused because its workspace no longer lists it as it did; and
	// then mcpclient's Remote.State: live, ended (its process exited or its
	// connection dropped; the next call to one of its tools starts it
	// again), restarting, failed (its last restart, with Failure, the
	// error; the next call tries again) or closed. Empty from a dax
	// that did not say.
	State   string `json:",omitempty"`
	Failure string `json:",omitempty"`
	// Deferred is how many of its tools are held back until the model
	// loads them with tool_search (MCPServer.Defer, else by size), zero
	// when every one is sent in every request, and Loaded how many of
	// those the person's conversation has loaded (Info.Loaded names
	// them).
	Deferred int `json:",omitempty"`
	Loaded   int `json:",omitempty"`
	// deferSet is MCPServer.Defer, which deferMCP reads.
	deferSet *bool
}

// DefaultUserDir is ~/.dax.
func DefaultUserDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ".dax"
	}
	return filepath.Join(home, ".dax")
}

// DefaultRoot is ~/.dax/sessions.
func DefaultRoot() string { return filepath.Join(DefaultUserDir(), "sessions") }

// Session is one dax conversation: the kit that assembled it, the
// in-process human plane over it (Backend), dax's own controls
// (Controls), and the store it is written to.
type Session struct {
	Kit *agentkit.Kit

	// outs are the tool outputs it cut and kept (ToolOutput), in its
	// session; the kit puts it on every run (agentkit.WithKeptOutputs).
	outs *agentkit.SessionOutputs
	// templates are the prompt templates it offers (Templates).
	templates []PromptTemplate
	// tasks are what a fold keeps beside the person's own messages.
	tasks tasks
	// serverCompaction is set when the kit folds through the model's
	// compaction endpoint (--compact-server), which every model SetModel
	// switches to must then have.
	serverCompaction bool
	// forwards are the ports Forward put on this machine's loopback, by
	// the workspace's port; each ends with the session.
	fwdMu    sync.Mutex
	forwards map[int]net.Listener

	opts Options
	// sizing is the context in force (window.go): Options' budget and
	// window as the last switch of model sized them.
	sizing sizing
	// base is the Options the session was opened with, as the caller
	// gave them, which Reopen opens another over.
	base Options
	// place is the place statement the session works in (place.go),
	// computed once when it opens; empty when the session has none.
	place workspace.Place
	// spaces are the names of the workspaces the tools act in and the
	// prompt's section of them (workspaces.go), made once when it opens.
	spaces *workspaces

	live live
	// switching is held for the whole of a switch of model or of
	// reasoning (setModel, SetThink), so two at once, a served /model
	// and a /think, cannot interleave their reads of live, the agent's
	// config and the router's bindings. live.mu stays for the short
	// reads everyone else makes; nothing that takes switching is called
	// with it held.
	switching sync.Mutex
	modes     modes
	grants    grants
	// grantRules are the extensions' GrantRule by tool (GrantOffer).
	grantRules map[string]func(context.Context, string, json.RawMessage) string
	// personOnly are the tools an A2A caller is refused
	// (personOnlyRefusal).
	personOnly map[string]bool
	env        []string // what an MCP server outside the workspace starts with
	// serverNames are the offered servers' two names (finalNames), which
	// the header records, and configured the config's servers the session
	// connects.
	serverNames []offeredName
	configured  []MCPServer
	// newNames is the map a resume has to record when namesChanged
	// (changedNames).
	newNames     []offeredName
	namesChanged bool
	// moved are the server names that mean another server than in the
	// record a resume goes on from (movedNames).
	moved []string
	// wasLoaded are the tools of offered servers a resumed record had
	// loaded, and untrusted the names of the servers left out whose list
	// the user has not trusted (missingTools).
	wasLoaded []string
	untrusted map[string]bool
	// unmapped says the resumed record holds no map of the offered
	// servers' names, so it does not say which server a name was.
	unmapped bool
	// firstUse are the offered servers started at their first use, by
	// name, under serversMu (firstuse.go). ready is closed once the
	// session is open or closed, and shut says which.
	firstUse  map[string]bool
	ready     chan struct{}
	readyOnce sync.Once
	shut      atomic.Bool
	// beside are the servers workspaces, by name, each with its
	// descriptor and the MCP servers it offered, connected at open.
	beside []ServersBeside
	// reserved are the names no other server may take: the offered
	// servers' final names, a box's units' among them, and those a
	// resumed session recorded.
	reserved []string
	mcpNames []string // the configured servers connected at open
	// added are the servers AddMCP started, by label, in the order they
	// were, which Reopen starts again.
	added   []addedMCP
	refused []agentkit.Omission // repository files screened out before the kit
	ws      workspace.Workspace
	ownWS   bool // the session opened ws, and closes it
	files   *tool.Files
	x       connect.Executor // runs the extensions' tools; the session closes it
	set     *connect.Set     // x's tools as the kit has them
	store   agentsession.Store
	own     bool // the session opened store, and closes it
	// recorded is false when the store is one the session made in
	// memory because nothing was to be kept.
	recorded bool
	// agentsMDBudget is the bound the AGENTS.md chain was read under,
	// and agentsMDProject the project's bound on its own files when it
	// was the tighter one, 0 otherwise.
	agentsMDBudget, agentsMDProject int64

	// afterTool is the extensions' after-tool hooks composed, the
	// main agent's and every sub-agent's (aftertool.go); nil for none.
	afterTool afterHook
	// taskCalls is what the background note says of the calls that
	// handed back the main agent's open tasks, by call ID, and told the
	// set the last note told (taskKey), empty for none; both under
	// noteMu. words are the extensions' TaskWords, by tool name, set at
	// start.
	noteMu    sync.Mutex
	taskCalls map[string]taskCall
	// shared is the one list of the tasks of workspace tools, whichever
	// agent's call made them (shared.go).
	shared sharedList
	told   string
	words  map[string]func(string, json.RawMessage) string

	ag     *agentturn.Agent  // the one agent
	ctl    *agentkit.Control // the kit's control of it, which the session's own delegates to
	detach func()
	// answering counts the fronts answering questions (Answering).
	answering atomic.Int32
	// arrivals wakes the permissions that wait for somebody to answer
	// them (arrival).
	arrivals arrivals
	// skillsStale is set when an extension asked for its skills to be
	// discovered again (skillsTurn).
	skillsStale atomic.Bool
	// ownSkill says a skill's text is the person's own, as the
	// extension that gives the skills says (extension.Env.OwnSkills);
	// nil when none says.
	ownSkill func(*agentskill.Skill) bool
	// views counts the views attached to it (Viewing), which an A2A
	// caller's conversation's questions need.
	views views
	// host is this machine's directory as a workspace, over env, made
	// for the first server that runs here (hostStarter); the session
	// closes it.
	host   *workspace.Local
	hostMu sync.Mutex
	// servers are the MCP servers connected, in the order they were,
	// as Info.MCP lists them.
	servers   []MCPServerInfo
	serversMu sync.Mutex
	// mcpIDs is, by name, which server each MCP server the session
	// connects is, as a saved grant records it, nil for one it cannot
	// identify; serversMu guards it.
	mcpIDs map[string]*grantServer
	// made are the workspaces made in the session (made.go).
	made madeWorkspaces
	// starting are the names of the servers being started mid-session
	// (claimMCPName), under serversMu.
	starting map[string]bool
	// deferred is deferMCP's answer for each server by name, decided
	// once (mcpdefer.go), under serversMu.
	deferred map[string]bool
	// held are the tools of each deferred server, by server and by
	// name, as the kit last listed them (hold); serversMu guards them.
	held map[string]map[string]agenttool.Tool
	// nestedMD gives the model the AGENTS.md files below the start
	// that the work reaches (nestedmd.go), main agent and sub-agents
	// alike; nil with AGENTS.md off.
	nestedMD func(context.Context, agentturn.TurnStartInfo) (openresponses.Items, error)
	// retiredNames are the names the extensions declare removed
	// (extension.Extension.Retired), read through retired.
	retiredNames map[string]bool
	// bound are the IDs of the tool sets the session has a tool of, which an
	// extension's InstructWhenBound is judged by (systemPrompt).
	bound map[string]bool
	// callerMD is the AGENTS.md part without the person's own files, as
	// an A2A caller's requests carry it (caller.go).
	callerMD callerMD
	// opened is set once open has returned the session: a URL server's
	// sign-in is asked for only before (consent).
	opened atomic.Bool
	// callbacks are the OAuth redirects' loopback listeners, held from
	// their handler's making until the session has opened.
	cbMu      sync.Mutex
	callbacks []net.Listener
	// after are the extensions' AfterRun hooks (afterrun.go), and
	// beforePrompt their BeforePrompt hooks.
	after        afterRuns
	beforePrompt []func(context.Context)
	// childAsked are the sub-agents' calls asked about for want of a
	// rule (QuestionOffer).
	childAsked childAsked
	// closing makes Close once, and closeErr is its error.
	closing  sync.Once
	closeErr error

	// watching is the setup of the session's MCP event subscriptions,
	// nil for none (mcpwatch.go).
	watching *watching
	// watchServers are the servers open found, whose events
	// watchEvents watches.
	watchServers []MCPServer
	// sources names the MCP server of each watched subscription, for
	// its events' frame (eventframe.go).
	sources sourceServers
	// prompts counts what the person has sent the conversation
	// (peerevents.go's heard).
	prompts atomic.Uint64
	// unavail lists the providers the session has not got (unavailable.go), which a
	// part of the instructions tells the model; providers tells it, once, of one
	// that went away.
	unavail   unavailable
	providers *providerNotices
	// frames are the extensions' words for their tools' events
	// (extension.Extension.FrameEvent), by tool name, set at start.
	frames map[string]eventFramer
	// childObserve is told the verdicts of the sub-agents' calls
	// (childPolicy), from which childConsent gives a served sub-agent's
	// events the consent the main agent's calls would have
	// (Env.ChildConsent).
	childObserve func(context.Context, agentpolicy.Verdict)
	childConsent func(context.Context, agentturn.ConsentCall) string
	// onClose are the functions extensions asked to run when the session
	// closes (Env.OnClose).
	closeMu sync.Mutex
	onClose []func()
	// dl are the session's deliveries (deliver.go), made on first use.
	dlMu sync.Mutex
	dl   *deliverer
	// snap is where the workspace started, as StartSnapshot read it
	// (snapshot.go).
	snap snapshots
	// checkouts are the git checkouts the session follows and what it
	// last read of each (checkouts.go).
	checkouts checkouts
}

// live is what /think and /model have set, read by each sub-agent
// call, which may run while the main agent's settings change.
type live struct {
	mu    sync.Mutex
	think bool
	main  string
	// effort is the reasoning effort Think asks for: the live entry's
	// when it names one, else Options.Effort.
	effort openresponses.ReasoningEffort
	// entry is the live catalogue entry's name, "" for a raw id or no
	// catalogue; provider is the live connection's provider.
	entry, provider string
	// sub is the sub-agent model's name, "" when the session names
	// none (subagent.go).
	sub string
}

// now is the Think setting and the main model in force.
func (s *Session) now() (think bool, main string) {
	s.live.mu.Lock()
	defer s.live.mu.Unlock()
	return s.live.think, s.live.main
}

// Describe is one line for the user: the call and why it is unanswered.
func Describe(p agentturn.PendingCall) string {
	s := fmt.Sprintf("%s(%s) %s", p.Call.Name, p.Call.Arguments, p.Reason)
	if p.Reason == agentturn.PendingDeferred && p.Dispatched {
		s += " after its dispatch"
	}
	return s
}

// withPinnedFacts is the session's adjustment to the agent's
// configuration. The facts of the model response's calls are held for
// their decisions (connect.Set.PinBatch), so the policy's subjects, the
// rewrite a call runs with, the decision about that rewrite and the
// batch hold's reading of each sibling come from one reading of the
// response, two requests to an executor elsewhere. What a deferred
// call's question is about travels on the decision (its Subject, from
// the verdict) and is recorded with the verdict, so the reason stays
// the policy's own.
func (s *Session) withPinnedFacts(cfg agentturn.Config) agentturn.Config {
	inner := cfg.BeforeToolCall
	if inner == nil {
		return cfg
	}
	set := s.set
	cfg.BeforeToolCall = func(ctx context.Context, info agentturn.ToolCallInfo) (*agentturn.ToolDecision, error) {
		ctx, done := set.PinBatch(ctx, info)
		defer done()
		return inner(ctx, info)
	}
	return cfg
}

// withModeTurn is cfg with the session's skillsTurn and modeTurn after
// its BeforeTurn.
func (s *Session) withModeTurn(cfg agentturn.Config) agentturn.Config {
	added := func(context.Context, agentturn.TurnStartInfo) (openresponses.Items, error) {
		return s.workspaceNotes(), nil
	}
	cfg.BeforeTurn = agentturn.ChainBeforeTurn(cfg.BeforeTurn, s.skillsTurn, s.modeTurn, added)
	return cfg
}

// skillsTurn reloads the kit's skills before the turn's model call when
// an extension asked for it (extension.Env.ReloadSkills): at a turn's
// start no call of the agent is being decided, the last batch done, so
// no call is decided on one catalogue's claim and served from the
// other's, which a reload in the middle of a batch would allow
// (agentkit's Kit.ReloadSkills). A failed reload keeps the catalogue
// in force, with a warning.
//
// The gap it leaves: an A2A caller's conversation (PeerConfig) runs on
// the same kit at the same time as the main agent, and nothing here
// orders its batches against the main agent's turns, so a caller's
// batch can be decided on one catalogue and served from the next. A
// reload follows only the person's own write (skill_manage is refused
// to a caller, extension.Extension.PersonOnly), and a caller reads
// only installed skills (dax-skills' callerReads); what can
// straddle it is a learned skill's listing, never its body, and an
// installed skill as its directory stood when the reload read it.
func (s *Session) skillsTurn(ctx context.Context, _ agentturn.TurnStartInfo) (openresponses.Items, error) {
	if !s.skillsStale.Swap(false) {
		return nil, nil
	}
	if err := s.Kit.ReloadSkills(ctx); err != nil {
		fmt.Fprintf(warnings{}, "dax: skills: %v\n", err)
	}
	return nil, nil
}

// PartOneShot is the id of the instructions part a one-shot run
// (Options.OneShot) adds.
const PartOneShot = "one-shot"

// oneShotLine is what a one-shot run's model is told.
const oneShotLine = "This is a one-shot run: nobody will reply to your last message, and the run ends with it. " +
	"Act on your best judgement and finish the task rather than ending with a question or a list of options; " +
	"say what you chose and why in your final report. " +
	"Work you started as a task is the exception: the run stays open until it ends, and its result comes to you as the call's late result, " +
	"so you may end your turn and report when it arrives."

// PartCoAuthor is the id of the instructions part Options.CoAuthor
// adds.
const PartCoAuthor = "co-author"

// coAuthorEmail is the address the Co-Authored-By trailer names.
const coAuthorEmail = "noreply+dax@christopherdavenport.tech"

// coAuthorLine is what the model is told under Options.CoAuthor: the
// trailer names the agent, its first letter upper-cased, and model, the
// model the session's requests go to; an empty model is left out.
func coAuthorLine(name, model string) string {
	if r, n := utf8.DecodeRuneInString(name); n > 0 {
		name = string(unicode.ToUpper(r)) + name[n:]
	}
	who := name
	if model != "" {
		who += " " + model
	}
	return "When you write a git commit message, end it with a blank line and then this trailer line exactly: " +
		"Co-Authored-By: " + who + " <" + coAuthorEmail + ">"
}

// answerOf is the output the model is given for an unanswered call: a
// call whose tool returned before a stop is owed what it returned
// (#162), and every other call what is known of it.
func answerOf(p agentturn.PendingCall) *openresponses.FunctionCallOutput {
	if p.Reason == agentturn.PendingReturned && p.Ran != nil {
		out := *p.Ran
		out.CallID = p.Call.CallID
		return &out
	}
	return openresponses.NewFunctionCallOutput(p.Call.CallID, output(p))
}

// output is what the model is told about an unanswered call.
func output(p agentturn.PendingCall) string {
	switch p.Reason {
	case agentturn.PendingDeferred:
		if p.Dispatched {
			return heldOutput
		}
		return deniedOutput
	case agentturn.PendingAborted, agentturn.PendingAnswered:
		return abortedOutput
	case agentturn.PendingUndispatched:
		return neverRanOutput
	}
	return unknownOutput
}

func (o Options) log(format string, args ...any) {
	if o.Log != nil {
		o.Log(format, args...)
	}
}

// reasoningFor is the reasoning Think implies, fitted to model.
func (o Options) reasoningFor(ctx context.Context, model string) openresponses.ReasoningConfig {
	return o.fit(ctx, model, o.reasoning())
}

// fit fits r's effort to model; an effort fitted to none asks for no
// summary.
func (o Options) fit(ctx context.Context, model string, r openresponses.ReasoningConfig) openresponses.ReasoningConfig {
	if o.Fit == nil || r.Effort == "" {
		return r
	}
	if e := o.Fit(ctx, model, r.Effort); e != r.Effort {
		r.Effort = e
		if e == openresponses.ReasoningEffortNone {
			r.Summary = ""
		}
	}
	return r
}

func (o Options) reasoning() openresponses.ReasoningConfig {
	if o.Think {
		e := o.Effort
		if e == "" {
			e = openresponses.ReasoningEffortLow
		}
		return openresponses.ReasoningConfig{
			Effort:  e,
			Summary: openresponses.ReasoningSummaryAuto,
		}
	}
	return openresponses.ReasoningConfig{Effort: openresponses.ReasoningEffortNone}
}

// open assembles the kit and the agent. resume, when not empty, is the
// session to continue; the store is nil when nothing is recorded.
//
// The extensions are built in two phases: every extension's tools, then
// each one's kit options, over an Env that sees all the tools. The
// session's own options go to the kit after the extensions', so where
// an option replaces (the name, the model, the instructions, the
// policy, the session) the session's is the one in force.
func open(ctx context.Context, o Options, store agentsession.Store, own bool, resume string) (*Session, error) {
	if o.Streamer == nil {
		return nil, errors.New("no model")
	}
	base := o
	ws, ownWS, err := o.openWorkspace()
	if err != nil {
		return nil, err
	}
	o = o.named()
	if o.MaxTurns < 0 || o.MaxTokens < 0 || o.MaxCost < 0 {
		return nil, errors.New("a limit on turns, tokens or cost is zero or more")
	}
	if o.MaxSubagentDepth != nil && *o.MaxSubagentDepth < 0 {
		return nil, errors.New("a limit on sub-agent depth is zero or more")
	}
	if o.MaxSubagents < 0 {
		return nil, errors.New("a limit on sub-agents is zero or more")
	}
	if n := o.WorkspaceName; n != "" && !workspaceName.MatchString(n) {
		return nil, fmt.Errorf("workspace name %q: want letters, digits, \".\", \"_\" and \"-\", at most 64 bytes", n)
	}
	// Every model call the session makes, a sub-agent's or a fold's
	// summary among them, goes through the meter.
	m, err := newMeter(o)
	if err != nil {
		return nil, err
	}
	if r, ok := store.(agentsession.Reader); ok && m != nil && resume != "" {
		// A resumed session goes on from what its record says it spent.
		m.seed(ctx, r, resume, o.Model)
	}
	o.Streamer, o.SubagentStreamer = m.wrap(o.Streamer), m.wrap(o.SubagentStreamer)
	// A read's and the person's images reach only a model that takes
	// them, each request judged by the model it names: the session's
	// requests in its BeforeModelCall and a fold's where it is made, so
	// the record holds what was sent, and any other here (images.go).
	o.Streamer, o.SubagentStreamer = textOnly(o.TakesImages, o.Streamer), textOnly(o.TakesImages, o.SubagentStreamer)
	s := &Session{opts: o, base: base, store: store, own: own, ws: ws, ownWS: ownWS, files: tool.NewFiles(ws), ready: make(chan struct{})}
	s.place = sessionPlace(ctx, o, ws)
	s.providers = &providerNotices{owner: s}
	for _, u := range o.Unavailable {
		s.unavail.add(u.Name, u.Reason)
	}
	// A servers-only workspace's project config was not read either
	// (the program reading it leaves it out the same way); say so, as
	// for its AGENTS.md.
	if config.ServersAlone(ws) {
		s.refused = append(s.refused, omission("config", path.Join(ws.Root(), config.ProjectName), noRead))
	}
	s.live.think, s.live.main, s.live.sub = o.Think, o.Model, o.SubagentModel
	s.live.effort, s.live.provider = o.Effort, o.Provider
	if e := o.startEntry(); e != nil {
		s.live.entry, s.live.provider = e.Name, e.Provider
	}
	s.sizing.now = sizesOf(o)
	// The user's own templates are of the home directory a bare run
	// leaves out; the project's are part of its task.
	userDir := o.UserDir
	if o.Bare != nil {
		userDir = ""
	}
	var wsFS fs.FS
	if !config.ServersAlone(ws) {
		wsFS = ws.FS()
	}
	s.templates = loadTemplates(userDir, wsFS, func(msg string) { fmt.Fprintf(warnings{}, "dax: %s\n", msg) })
	ok := false
	defer func() {
		if !ok {
			s.shut.Store(true)
			s.markReady()
			s.releaseCallbacks()
			s.closeTools()
			s.closeHost()
			if ownWS {
				ws.Close()
			}
		}
	}()
	model := o.Streamer
	var engine atomic.Pointer[agentpolicy.Engine]
	// An MCP server runs in the workspace when it can start one, and
	// otherwise on this machine, with this machine's environment
	// scrubbed (onHost).
	env := tool.DefaultEnv(o.PassEnv, o.secrets()...)
	s.env = env
	te := extension.ToolEnv{Workspace: ws, Files: s.files, MaxReadBytes: o.MaxReadBytes}
	// The extensions' tools run in the executor, one served in this
	// process when the session is given none; the session decides on their
	// calls and runs them through it.
	x, skip, err := o.openTools(ctx, ws, s.files)
	if err != nil {
		return nil, err
	}
	s.x = x
	a, err := buildFrom(ctx, o.Extensions, te, s.x, o.reached().hide, skip)
	if err != nil {
		return nil, err
	}
	s.retiredNames = a.retired
	s.set = a.set
	s.bound = a.bound
	// The tools whose tasks the session lists for every agent (shared.go).
	s.shared.tools = map[string]bool{}
	for _, t := range a.allTools() {
		s.shared.tools[t.Name()] = true
	}
	a.told.lost = s.executorLost
	s.grantRules = a.grantRules
	s.personOnly = a.personOnly

	// agentsText is the AGENTS.md part as the kit renders it, for a
	// sub-agent whose configuration is fixed before the kit is built.
	// The kit has no instruction budget, under which it renders the
	// chain whole, so the same options give the same text.
	var kopts []agentkit.Option
	agentsText := ""
	if o.AgentsMD {
		// The chain is read through the workspace, screened first so
		// that a file that is a link out of it is left out and
		// reported rather than failing the session (trust.go). With
		// an executor it is the executor's workspace, read through it,
		// and no directory of this machine is the workspace's,
		// whatever its descriptor says (an executor of kind local may
		// be on another host), so no file above it is read from here.
		dir := o.Dir
		if o.reached().connected {
			dir = ""
		}
		userDir := o.UserDir
		if o.NoUserAgentsMD {
			userDir = ""
		}
		mdOpts, personal, refused := agentsMDOptions(ws, dir, userDir, o.AgentsMDGlobal, agentsMDBudget(o.AgentsMDBudget))
		s.refused = append(s.refused, refused...)
		res, err := agentsmd.Chain(agentsMDPath, mdOpts)
		if err != nil {
			return nil, fmt.Errorf("AGENTS.md: %w", err)
		}
		// The project's bound is on its own files: what the user's own
		// took is theirs, and the rest is held to the project's bound.
		// A file of the user's own left out leaves out every file after
		// it, so the project's bound has nothing left to bound.
		nestedOpts := mdOpts
		if p := o.AgentsMDProjectBudget; p > 0 && !ownOmitted(res.Omitted, personal) {
			nestedOpts.Budget = min(mdOpts.Budget, p)
			if b := ownBytes(res.Files, personal) + p; b < mdOpts.Budget {
				mdOpts.Budget = b
				s.agentsMDProject = p
				if res, err = agentsmd.Chain(agentsMDPath, mdOpts); err != nil {
					return nil, fmt.Errorf("AGENTS.md: %w", err)
				}
			}
		}
		s.agentsMDBudget = mdOpts.Budget
		kopts = append(kopts, agentkit.WithAgentsMD(agentsMDPath, mdOpts))
		agentsText = agentsmd.Render(res.Files)
		// The person's own files are not an A2A caller's (caller.go).
		s.callerMD = newCallerMD(res.Files, personal)
		// The files below the start directory reach the model as the
		// work reaches their directories (nestedmd.go).
		var start []string
		for _, f := range res.Files {
			start = append(start, f.Path)
		}
		// One hook for the main agent and its sub-agents (ChildBeforeTurn),
		// which shares what it read of each bash line.
		s.nestedMD = nestedAgentsMD(s.files, nestedOpts, start, tool.BashSubjects(s.files, o.MaxReadBytes))
		kopts = append(kopts, agentkit.WithBeforeTurn(s.nestedMD))
	}
	kopts = append(kopts, agentkit.WithTools(a.allTools()...))
	// An A2A caller's request leaves out what is the person's own
	// (caller.go); the person's go as the kit makes them. A request's
	// images are said to a model that does not take them here, before
	// the recorder takes it (images.go).
	kopts = append(kopts, agentkit.WithBeforeModelCall(s.beforeModelCall))
	// Every tool's result is cut to its cap, an MCP server's and a
	// child agent's among them, in every placement (outputcap.go).
	// A read's image is shown only to a model that takes images (images.go).
	xenv := &sessionEnv{s: s, a: a, te: te, agentsMD: agentsText, eng: &engine}
	s.frames, s.words = a.frames, a.words
	// The agent takes tasks (agenttool RFC 0002, experimental): a tool
	// may answer at once and go on as a task, whose end comes back as
	// the call's late result. An abort cancels the run's tasks.
	kopts = append(kopts, agentkit.WithTasks(), agentkit.WithLateResultFrame(frameLateResult))
	// Each call, and each task it starts, carries an event inbox bound
	// to it, so a tool may say what happened, and the agent watches the
	// MCP servers' subscriptions (agenttool RFC 0002, experimental). An
	// allow of the person's own, theirs at the prompt or a rule of their
	// config, a grant of the session or a saved one, is consent for the
	// call's tasks' events to start runs, and so is an allow of a rule
	// shipped by an extension that says so (EventConsent); with the
	// policy off nothing consents (eventframe.go).
	consented := append([]string{policy.SourceUser, policy.SourceSession, policy.SourceSaved}, a.consenting...)
	s.childObserve, s.childConsent = agentkit.VerdictConsent(consented...)
	kopts = append(kopts, agentkit.WithEvents(consented...),
		agentkit.WithEventFrame(s.frameEvent))
	kopts = append(kopts, agentkit.WithToolWrap(func(_ string, t agenttool.Tool) agenttool.Tool {
		return s.wrapTool(t)
	}))
	// The session's MCP servers are decided before the extensions' Kit,
	// whose Env.Rules says which saved grants are in force with them.
	// The servers the workspace offers of its own, a box's units among
	// them, and the servers workspaces', each connected below as the
	// config's are.
	lists, beside, err := offeringsOf(ctx, o, ws)
	if err != nil {
		return nil, err
	}
	s.beside = beside
	// What the workspaces offer starts only once the user trusts it
	// (offeredtrust.go); a box's units are the user's own.
	var unread unreadTrust
	admitted := trustOffered(o, ws.Descriptor(), lists, &unread)
	lists = admitted.lists
	// --trust-mcp trusts the lists as they are at this start: one that has
	// changed by a /new or a /resume needs it again.
	s.base.offeredTrust = append(slices.Clone(o.offeredTrust), admitted.now...)
	s.base.offeredSpent = o.offeredSpent || o.TrustMCP
	// The config's servers, which keep their names, and then the offered
	// ones', decided before anything goes by one (offerednames.go).
	_, starts := ws.(workspace.Starter)
	servers := trusted(o.MCP, ws.Descriptor(), !starts, o.trustFile(), o.TrustMCP, &unread)
	s.configured = servers
	var before resumedRecord
	if resume != "" && store != nil {
		// A header that cannot be read fails the resume below, in the
		// kit's words, unless there are offered servers to name by it.
		before, err = readResumed(ctx, store, resume)
		if err != nil && (!errors.Is(err, errUnread) || slices.ContainsFunc(lists, func(l workspaceServers) bool { return len(l.servers) > 0 })) {
			return nil, err
		}
	}
	recorded := before.names
	if s.serverNames, err = nameOffered(servers, lists, recorded); err != nil {
		return nil, err
	}
	if resume != "" {
		s.newNames, s.namesChanged = changedNames(recorded, s.serverNames, servers)
		s.moved = movedNames(recorded, before.was, s.serverNames, servers)
		s.noteResumed(before, admitted.left)
	}
	var offered []MCPServer
	for _, l := range lists {
		for _, m := range l.servers {
			s.reserved = append(s.reserved, m.Name)
			offered = append(offered, m)
		}
	}
	// Which server has each name, which a saved grant goes by.
	for _, m := range slices.Concat(servers, offered) {
		s.setMCPIdentity(m.Name, m.identity())
	}
	// A recorded name stays its server's, offered now or not.
	for _, final := range slices.Sorted(maps.Values(recorded)) {
		if !slices.Contains(s.reserved, final) {
			s.reserved = append(s.reserved, final)
		}
	}
	// The names of the workspaces the tools act in, a box's units, each in
	// a container of its own, among them (workspaces.go).
	s.spaces = newWorkspaces(o, ws, s.place, beside, boxUnits(ctx, o, offered))
	s.spaces.bindTools(a, o.Extensions)
	if err := xenv.buildSubagentTools(o.Extensions); err != nil {
		return nil, err
	}
	// The extensions' hooks in the policy's decision (policyhooks.go).
	decide, answer, err := policyHooks(o.Extensions, xenv)
	if err != nil {
		return nil, err
	}
	if s.after.hooks, err = afterRunHooks(o.Extensions, xenv); err != nil {
		return nil, err
	}
	if s.beforePrompt, err = beforePromptHooks(o.Extensions, xenv); err != nil {
		return nil, err
	}
	// The extensions' after-tool hooks, chained (aftertool.go), go to
	// the kit ahead of the extensions' options, so a Kit option that
	// adds one runs after them.
	afters, err := afterToolHooks(o.Extensions, xenv)
	if err != nil {
		return nil, err
	}
	if s.afterTool = agentturn.ChainAfterToolCall(afters...); s.afterTool != nil {
		kopts = append(kopts, agentkit.WithAfterToolCall(s.afterTool))
	}
	for _, e := range o.Extensions {
		if e.Kit == nil {
			continue
		}
		eo, err := e.Kit(xenv)
		if err != nil {
			return nil, fmt.Errorf("extension %s: %w", e.Name, err)
		}
		kopts = append(kopts, eo...)
	}
	// Last, so it sees each result as the other hooks leave it: what the
	// session keeps of the tasks calls hand back (keepTaskCall). A caller's
	// and an eval's agent are built from this configuration and run it too,
	// and sub-agents take it with ChildAfterToolCall.
	kopts = append(kopts, agentkit.WithAfterToolCall(s.keepTaskCall))

	kopts = append(kopts,
		agentkit.WithName(o.Name, o.Description),
		agentkit.WithModel(model, o.Model),
		agentkit.WithReasoning(o.reasoningFor(ctx, o.Model)),
		agentkit.WithRetry(agentturn.Retry{MaxAttempts: 3}),
		agentkit.WithInstructionRefresh(o.InstructionRefresh),
	)
	if o.MaxTurns > 0 {
		kopts = append(kopts, agentkit.WithMaxTurns(o.MaxTurns))
	}
	if o.OneShot {
		kopts = append(kopts, agentkit.WithPart(PartOneShot, "dax", func(context.Context) (agentkit.PartRender, error) {
			return agentkit.PartRender{Text: oneShotLine}, nil
		}))
	}
	if o.CoAuthor {
		// agentkit renders a part at New and again for every request,
		// so reading the model here follows /model (SetModel): the
		// request after a switch names the new model, and the kit
		// records the changed text in the session's next config delta.
		kopts = append(kopts, agentkit.WithPart(PartCoAuthor, "dax", func(context.Context) (agentkit.PartRender, error) {
			_, model := s.now()
			return agentkit.PartRender{Text: coAuthorLine(o.Name, model)}, nil
		}))
	}
	// Last of the instructions parts: its text changes when a provider is lost or
	// comes back, and a change invalidates the cache from there on.
	kopts = append(kopts, s.unavailablePart())
	if m != nil {
		kopts = append(kopts, agentkit.WithBeforeTurn(m.beforeTurn))
	}
	if o.Policy != nil {
		settings := *o.Policy
		settings.Shipped = append(slices.Clone(settings.Shipped), a.shipped...)
		// The rules the user kept for this project ("yes, always").
		if f := o.grantsFile(); f != "" {
			settings.SavedPath = f
			kept, err := readGrants(f, ws.Descriptor())
			if err != nil {
				fmt.Fprintf(warnings{}, "dax: %v\n", err)
			}
			s.modes.given, s.modes.kept = settings.Saved, kept
			_, held := grantsInForce(kept, s.identities())
			if line := heldLine(held, settings.Saved, f); line != "" {
				fmt.Fprintf(warnings{}, "dax: %s\n", line)
			}
			// A rule saved by name is told of once: it is moved aside,
			// where /permissions lists it.
			if kept.savedByName() {
				if err := retireGrants(f, ws.Descriptor()); err != nil {
					fmt.Fprintf(warnings{}, "dax: the grants file %s could not be changed, so its rules saved by name are told of again at the next start: %v\n", f, err)
				} else {
					s.modes.kept.retire()
				}
			}
			settings.Saved = s.savedRules(settings.Saved, s.modes.kept)
		}
		// In a box place made as a clone, its tools run unasked (boxtools.go).
		settings.Box = o.boxTools(a)
		s.modes.boxFloor = boxFloor(settings.Box, settings.Shipped, o.Extensions)
		p, err := policy.Build(settings)
		if err != nil {
			return nil, err
		}
		// The settings stay with the session, so a mode switch
		// rebuilds the same rules (SetMode).
		s.modes.settings, s.modes.mode = &settings, settings.Mode
		if s.modes.mode == "" {
			s.modes.mode = policy.ModeDefault
		}
		s.modes.planAsks = policy.PlanAsks(settings.Shipped)
		if s.modes.mode == policy.ModePlan && o.PlanModel != "" {
			// Started in plan mode: its model before the first run.
			s.modes.model = o.PlanModel
		}
		s.modes.inForce.Store(s.modes.mode)
		// The A2A callers' floor: the same rules in the default mode,
		// which a call of theirs is held to (peerFloor).
		pp, err := peerPolicy(settings)
		if err != nil {
			return nil, err
		}
		lookup := agentpolicy.WithToolsFor(func(ctx context.Context, name string) (agenttool.Tool, bool) { return s.Kit.LookupToolFor(ctx, name) })
		if s.modes.peers, err = agentpolicy.Build(pp, a.matchers, agentpolicy.WithAliases(a.aliases), lookup); err != nil {
			return nil, err
		}
		hooks := []agentpolicy.Option{
			agentpolicy.WithAliases(a.aliases),
			// retiredRefusal is here, not ahead of the engine, so that the
			// batch hold reads a sibling of a removed tool as refused and
			// holds no call for a question nobody is asked; a child's
			// calls pass it too (childPolicy's Would).
			agentpolicy.WithHooks(s.retiredRefusal, s.peerFloor, s.personOnlyRefusal, s.dontAskRefusal),
			agentpolicy.WithHooks(decide...),
			agentpolicy.WithAnsweringHooks(notForCallers(answer)...),
		}
		kopts = append(kopts, agentkit.WithPolicy(p, a.matchers, hooks...))
		if h := a.hook(); h != nil {
			kopts = append(kopts, agentkit.WithBeforeToolCall(h))
		}
	} else {
		// With the policy off nothing is asked, and a caller is still
		// refused what is the person's own; the extensions' policy
		// hooks still refuse or ask (Decide), with nothing to answer.
		kopts = append(kopts, agentkit.WithBeforeToolCall(s.personOnlyRefusal))
		// A Decide hook's question is not asked of a removed tool's call.
		kopts = append(kopts, agentkit.WithBeforeToolCall(s.retiredRefusal))
		for _, h := range decide {
			kopts = append(kopts, agentkit.WithBeforeToolCall(h))
		}
	}
	// A tool's question mid-call is a question event to the fronts
	// answering, past the session's rules (elicit).
	kopts = append(kopts, agentkit.WithToolElicitor(agentpolicy.ByHuman, s.elicit))
	// Set whether or not a server is configured, since /mcp may add one.
	kopts = append(kopts, agentkit.WithMCPStderr(render.CleanWriter(warnings{label: "mcp"})))
	// Two servers whose tools would be named alike are refused: a rule
	// for one's tools would be the other's (the --mcp flag's "cli"
	// beside a configured "cli" among them). An offered server's name is
	// never one of theirs (nameOffered).
	for i, a := range servers {
		for _, b := range servers[i+1:] {
			if config.MCPNamesCollide(a.Name, b.Name) {
				return nil, fmt.Errorf("mcp %s and %s: their tools would be named alike; rename one", a.Name, b.Name)
			}
		}
	}
	if err := checkEvents(servers); err != nil {
		return nil, err
	}
	for _, m := range servers {
		s.mcpNames = append(s.mcpNames, m.Name)
	}
	var lanes []mcpLane
	for _, m := range servers {
		l, info, err := s.lane(m)
		if err != nil {
			return nil, fmt.Errorf("mcp %s: %w", m.Name, err)
		}
		lanes = append(lanes, l)
		s.servers = append(s.servers, info)
	}
	// The offered servers are connected as the configured ones are,
	// so a server's tools, their names, its restarts,
	// how its output reaches the session and how Info lists it are one
	// wherever it runs; with tool_search, not until their first use
	// (firstuse.go). A server that cannot start is skipped with a note
	// (mcpskip.go).
	var later []agentkit.DeferredMCP
	for _, m := range offered {
		if o.startsAtFirstUse() {
			d, info, err := s.atFirstUse(m)
			if err != nil {
				return nil, fmt.Errorf("mcp %s: %w", m.Name, err)
			}
			later = append(later, d)
			s.servers = append(s.servers, info)
			continue
		}
		l, info, err := s.lane(m)
		if err != nil {
			return nil, fmt.Errorf("mcp %s: %w", m.Name, err)
		}
		lanes = append(lanes, l)
		s.servers = append(s.servers, info)
	}
	if len(later) > 0 {
		kopts = append(kopts, agentkit.WithDeferredMCP(later...))
	}
	// The prompt, once the servers are placed: it says where each acts.
	s.spaces.build(s.servers)
	kopts = append(kopts, agentkit.WithInstructions(s.systemPrompt()))
	if o.Compact > 0 || compactsByWindow(o) {
		fold := agentkit.WithFoldObserver(func(_ context.Context, f compact.Fold) {
			switch {
			case errors.Is(f.Err, compact.ErrSummaryTooLarge), errors.Is(f.Err, compact.ErrSummaryIncomplete), errors.Is(f.Err, compact.ErrSummaryNoText):
				// The fold is given up and the transcript sent whole;
				// compaction does not ask about this prefix again until
				// it has grown.
				o.log("[not compacted: %v; %d tokens sent unfolded]", f.Err, f.TokensBefore)
			case f.Err != nil:
				o.log("[compaction failed after %d call(s): %v]", f.Attempts, f.Err)
			case f.Summary != nil && f.Forced:
				o.log("[compacted on request: %d item(s) folded, %d tokens before]", f.Split, f.TokensBefore)
			case f.Summary != nil:
				o.log("[compacted: %d item(s) folded, %d tokens before]", f.Split, f.TokensBefore)
			}
		})
		if o.CompactServer {
			// A budget of 0 sized by the window builds no compaction on
			// a provider without the endpoint, as before.
			// The budget then stays 0 through a switch, which says why
			// (window.go).
			if c, ok := model.(compact.Compactor); ok {
				s.serverCompaction = true
				kopts = append(kopts, agentkit.WithCompactor(c, o.Compact, compact.WithPin(s.tasks.pin), compact.WithCompactRequest(func(r *openresponses.CompactRequest) {
					r.Input = foldInput(o.TakesImages, r.Model, r.Input)
				})), fold)
			} else if o.Compact > 0 {
				return nil, errors.New("--compact-server: this provider has no compaction endpoint")
			} else {
				s.noCompaction()
			}
		} else {
			// The kit asks the summary under the agent's reasoning, which
			// under --think is effort low. qwen3.5 then spends most of
			// the summary's output cap reasoning: of three folds of one
			// transcript, two were asked twice, the summaries were 106
			// to 649 bytes against 858 to 1,313 at effort none, and they
			// took 3.4 times as long. So the summary stays at none.
			// Fitted to the model the summary is asked of, which may be
			// one that always reasons.
			asked := compact.WithRequest(func(r *openresponses.Request) {
				r.Input = foldInput(o.TakesImages, r.Model, r.Input)
				r.Reasoning = o.fit(context.Background(), r.Model, openresponses.ReasoningConfig{Effort: openresponses.ReasoningEffortNone})
			})
			// The person's own messages are kept through every fold
			// (agentturn's compact default), and an autonomous run's
			// task beside them (tasks), each recorded in the compaction
			// entry.
			kopts = append(kopts, agentkit.WithCompaction(o.Compact, asked, compact.WithPin(s.tasks.pin)), fold)
		}
	}
	switch {
	case o.Recorder != nil && resume != "":
		return nil, errors.New("a session resumes from a store, not a Recorder")
	case o.Recorder != nil:
		kopts = append(kopts, agentkit.WithRecorder(o.Recorder))
	case store != nil:
		if resume != "" {
			kopts = append(kopts, agentkit.WithResumedSession(store, resume, s.recorderOptions()...))
		} else {
			kopts = append(kopts, agentkit.WithSession(store, s.header(), s.recorderOptions()...))
		}
	}

	s.outs = newOutputs()
	kopts = append(kopts, agentkit.WithKeptOutputs(s.outs))
	kit, err := s.newKit(ctx, kopts, lanes)
	if err != nil {
		return nil, err
	}
	// A call whose context carries no recorder keeps its output in the
	// session's own.
	s.outs.Recorder = kit.Recorder()
	s.Kit = kit
	if err := a.bind(kit); err != nil {
		kit.Close()
		return nil, err
	}
	if e := kit.Engine(); e != nil {
		if o.Policy == nil {
			// The session's policy would have replaced it; with none,
			// an extension's would decide calls the user turned the
			// policy off for.
			kit.Close()
			return nil, errors.New("an extension set a policy on a session with the policy off")
		}
		engine.Store(e)
	}
	// The session as the store holds it now, not New's reading: an
	// agent seeded from an older reading would hold an item the record's
	// omit leaves out since, a quarantine's, and send it again.
	seed, err := kit.ReadAgentOptions(ctx)
	if err != nil {
		kit.Close()
		return nil, err
	}
	cfg := s.withModeTurn(s.withPinnedFacts(kit.Config()))
	// A watched source's error no call returns is said (mcpwatch.go).
	// TODO: agentkit has no option for it yet; set here on the config.
	cfg.OnWatchError = func(id string, err error) { warnf("events of source %s: %v", id, err) }
	// A permission a held task asks after its call returned (a peer's) is
	// asked of the person as a call's is (elicit).
	cfg.AskTaskQuestions = cfg.Tasks
	s.ag = agentturn.New(cfg, seed...)
	// A fold keeps the record's unclaimed prompts too: an older
	// record's typed lines, -p's prompt.
	s.claimUnclaimed()
	// The kit's recorder subscribes first, so an entry is in the store
	// before any front sees the event that wrote it.
	s.detach = kit.Attach(s.ag)
	s.ag.Subscribe((&truncationWatch{log: o.log}).handle)
	// A mode asked for during a run starts at its next turn.
	s.ag.Subscribe(s.modeAtTurn)
	// The checkouts once a run has ended, its record written: a commit
	// no call said was git's is on the record before the next run.
	s.ag.Subscribe(func(ctx context.Context, ev agentturn.Event) error {
		if _, ok := ev.(*agentturn.RunEnd); ok {
			s.checkoutsAtRunEnd(ctx)
		}
		return nil
	})
	// The extensions' AfterRun hooks, once a run is on the record.
	if len(s.after.hooks) > 0 {
		actx, cancel := context.WithCancel(context.WithoutCancel(ctx))
		// A hook's question goes to the fronts answering, as a
		// sub-agent's asked call does (elicit).
		s.after.ctx, s.after.cancel = agenttool.ContextWithElicitor(actx, s.elicit), cancel
		s.after.lookup = kit.LookupTool
		s.ag.Subscribe(s.after.handle)
	}
	if s.modes.settings != nil && s.modes.mode != policy.ModeDefault {
		s.annotateMode(ctx, modeEntry{Mode: s.modes.mode, Reason: "start"})
	}
	// The kit's control hands the agent the inputs a stopped session
	// accepted and no run took, which it takes after the next prompt.
	// The session's elicitor is the kit's own, so the control leaves
	// the agent's config as it is.
	if s.ctl, err = kit.Control(s.ag); err != nil {
		return nil, err
	}
	// The servers' events are watched once the session can take them
	// and a resumed one's sweep has ended what the process before left
	// open (watchEvents, after resumed).
	s.watchServers = servers
	ok = true
	s.opened.Store(true)
	s.releaseCallbacks()
	s.markReady()
	return s, nil
}

// named is o with the agent's name, version and description filled:
// dax's when it names none.
func (o Options) named() Options {
	switch {
	case o.Name == "":
		o.Name, o.Version = "dax", Version
		if o.Description == "" {
			o.Description = "A coding agent that reads, writes and edits files and runs shell commands in a project."
		}
	case o.Description == "":
		o.Description = "An agent built on dax."
	}
	return o
}

// header names the harness and the cwd: the workspace's root, the
// path the tools act in, on whichever machine that is; and in dax's
// own members, the workspace whole and the executor's address, hashed
// (extras), which say which machine.
func (s *Session) header() agentsession.Header {
	return newHeader(s.opts, s.ws.Root(), s.extras())
}

// newHeader is the header of a session under o, its options named
// (named), whose workspace is rooted at root, with dax's members extra.
func newHeader(o Options, root string, extra map[string]json.RawMessage) agentsession.Header {
	return agentsession.Header{
		// Media, an image a read returned or the person attached, is
		// kept as the store's blobs beside the log (images.go).
		Media:   agentsession.MediaSidecar,
		CWD:     root,
		Harness: &agentsession.Harness{Name: o.Name, Version: o.Version},
		Extra:   extra,
	}
}

// recorderOptions are what every recorder the session opens is given, its
// own and each A2A caller's conversation's (OpenPeer).
func (s *Session) recorderOptions() []session.Option {
	return []session.Option{s.envOption(), linkedTools(s.opts.Extensions)}
}

// linkedTools has a recorder take the word of the tools the extensions own
// for which agent a call reached, and write it as a link of the call. Those
// run in this process and are of no server: their names are claimed (build),
// and what an MCP server or the workspace serves goes by another. An
// evaluation's recorder has it too (SessionOptionsOf), and it is the one
// place that says so.
func linkedTools(exts []extension.Extension) session.Option {
	var names []string
	for _, e := range exts {
		names = append(names, e.Owns...)
	}
	return session.WithCalleeTools(names...)
}

// envOption is the environment entry the recorder asks for once per
// run: the directory the tools are rooted at and which file system it
// is in, from the workspace's descriptor (this machine, a container, a
// remote runtime). The recorder writes it only when it differs from the
// last one on the path, so a session that stays in one workspace holds
// one entry and a resume in another says so. Once StartSnapshot has
// read the commit the workspace's git tree is on, the entry's vcs says
// it, and whether the tree was dirty. A recorded session's entry lists
// the git checkouts it follows too (checkouts.go), read as the entry is
// asked for, and the vcs is then the one of the checkout holding the
// root, read with them.
func (s *Session) envOption() session.Option {
	base := envOf(s.x, s.snap.vcs, s.place)
	return session.WithEnv(func(ctx context.Context) (*agentsession.EnvEntry, error) {
		e, err := base(ctx)
		if err != nil || e == nil {
			return e, err
		}
		if list, vcs, rooted, ok := s.readCheckouts(ctx); ok {
			e.Checkouts = list
			if rooted {
				e.VCS = vcs
			}
		}
		return e, nil
	})
}

// envOf is the environment entry of the workspace x's tools act in,
// with vcs's answer as its vcs when vcs is set, and the session's place
// statement p as its place when p says anything (agentsession's place
// member, which a substitution does not compare). p is the statement
// sessionPlace computed when the session opened.
func envOf(x connect.Executor, vcs func() *agentsession.VCS, p workspace.Place) func(context.Context) (*agentsession.EnvEntry, error) {
	return func(context.Context) (*agentsession.EnvEntry, error) {
		d := x.Descriptor()
		e := agentsession.NewEnvEntry(d.Root)
		// The machine and the file system's instance too, which the
		// substitution rule compares (agentworkspace RFC 0001 §12).
		w := e.SetWorkspace(d.Kind, d.Ref)
		w.Host, w.Instance = d.Host, d.Instance
		if vcs != nil {
			e.VCS = vcs()
		}
		raw, err := canonicalPlace(p)
		if err != nil {
			return nil, fmt.Errorf("the place statement: %w", err)
		}
		if string(raw) != "{}" {
			if err := e.SetPlace(raw); err != nil {
				return nil, fmt.Errorf("the place statement: %w", err)
			}
		}
		return e, nil
	}
}

// canonicalPlace is the place statement p as the store hands it back:
// its keys sorted, as encoding/json sorts a map's, its numbers as they
// were and no HTML escaping. agentsession's env entry compares its place
// as written, so a resume's entry is the recorded one only when both are
// written this way; a struct's field order is not the store's.
func canonicalPlace(p workspace.Place) (json.RawMessage, error) {
	raw, err := json.Marshal(p)
	if err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}

// New starts a fresh session.
func New(ctx context.Context, o Options) (*Session, error) {
	store, own, err := o.openStore()
	if err != nil {
		return nil, err
	}
	recorded := store != nil
	if !recorded {
		store, own = memoryStore(), true
	}
	s, err := open(ctx, o, store, own, "")
	if s != nil {
		s.recorded = recorded
	}
	if err != nil {
		if c, ok := store.(io.Closer); ok && own {
			c.Close()
		}
		return nil, err
	}
	s.watchEvents(s.watchServers)
	return s, nil
}

// openStore is the store the session records into: the caller's, or
// the one at Root, which the session owns; nil when neither is set.
func (o Options) openStore() (store agentsession.Store, own bool, err error) {
	switch {
	case o.Recorder != nil && (o.Store != nil || o.Root != ""):
		return nil, false, errors.New("a session records into its Recorder or a store, not both")
	case o.Recorder != nil:
		return o.Recorder.Store(), false, nil
	case o.Store != nil:
		return o.Store, false, nil
	case o.Root != "":
		cs, err := openStore(o.Root, cas.WithSync(o.Sync))
		if err != nil {
			return nil, false, err
		}
		return cs, true, nil
	}
	return nil, false, nil
}

// memoryStore is the store of a session nothing is kept of: the
// backend follows a record, so there is one, in memory, gone at Close.
func memoryStore() agentsession.Store { return agentsession.NewMemoryStore() }

// Resume reopens a recorded session and continues it from its leaf.
// Calls an earlier run left unanswered become pending on the agent,
// each with the reason the file's dispatch records give it, and are
// answered by the next Prompt.
func Resume(ctx context.Context, o Options, id string) (*Session, error) {
	store, own, err := o.openStore()
	if err != nil {
		return nil, err
	}
	if store == nil {
		return nil, errors.New("resume needs a session store")
	}
	s, err := open(ctx, o, store, own, id)
	if s != nil {
		s.recorded = true
	}
	if err != nil {
		if c, ok := store.(io.Closer); ok && own {
			c.Close()
		}
		return nil, err
	}
	if err := s.resumed(id); err != nil {
		s.Close()
		return nil, err
	}
	s.watchEvents(s.watchServers)
	return s, nil
}

// resumed checks a session open has just resumed as id, and warns of
// what changed since it was recorded: a session that cannot be
// continued is an error, and the caller closes it.
func (s *Session) resumed(id string) error {
	sess := s.Kit.Session()
	if t := sess.Truncated(); t != nil {
		fmt.Fprintf(warnings{}, "dax: session %s: %v (dropped)\n", id, t)
	}
	// A session whose header or entries hold a redaction's members from
	// before 0.13 is never raised (agentsession.ErrNoRaise), so nothing
	// can be appended to it: it is refused here, rather than by the
	// first prompt's append.
	if err := sess.RaiseRefused(agentsession.Format); err != nil {
		return fmt.Errorf("session %s cannot be continued: %w", id, err)
	}
	// A session of this machine's is not continued over ssh, nor one over
	// ssh here or on another host; refused before anything is written.
	if err := acrossSSH(id, workspaceOf(sess.Header()), s.identity()); err != nil {
		return err
	}
	// The model its record last ran is the one it goes on with, before
	// anything is written (recorded.go).
	if err := s.resumedModel(sess, id); err != nil {
		return err
	}
	if err := s.resumedSubagentModel(sess, id); err != nil {
		return err
	}
	if f := sess.DeclaredFormat(); f != agentsession.Format {
		// The recorder raises the header before its first append, after
		// which a reader that knows only earlier formats refuses it.
		fmt.Fprintf(warnings{}, "dax: session %s was written as %s; this dax writes %s, and readers that know only earlier formats refuse it from the next entry\n", id, f, agentsession.Format)
	}
	// The workspace the header records against the one the session
	// continues in: a session that ran in a container and continues
	// here, or the other way, is said to, even when the two roots are
	// the same path. One recorded before dax wrote its workspace says
	// only its cwd, which is compared with the root as before.
	now := s.identity()
	if was, ok := recordedIn(sess.Header()); ok && !sameWorkspace(was, now) {
		// Named by host and instance only when they are the change.
		name := where
		if sameProject(was, now) {
			name = placed
		}
		fmt.Fprintf(warnings{}, "dax: session was recorded in %s, continuing in %s\n", name(was), name(now))
	} else if cwd := sess.Header().CWD; !ok && cwd != "" && cwd != now.Root {
		fmt.Fprintf(warnings{}, "dax: session was recorded in %s, continuing in %s\n", view.CleanLine(cwd), where(now))
	}
	// So is the servers workspace: the header keeps the one the session
	// started with, which dax sessions list names.
	if w := serversResumed(sess.Header(), s.beside); w != "" {
		fmt.Fprintf(warnings{}, "dax: %s\n", w)
	}
	// The person's "yes, always" for the session holds on (#186).
	s.regrant(context.Background())
	// Settings that shape its requests and differ from those its record
	// last had are recorded where it goes on (#207).
	s.resumedContext(context.Background())
	// So is a sub-agent model that is not the one its record last
	// named: one named for this start, or the first a session recorded
	// before dax wrote it goes on with.
	if sub := s.SubagentModel(); sub != recordedSubagentModel(sess, sess.Leaf()) {
		s.recordSubagentModel(context.Background(), sub)
	}
	// The offered servers' names, where this resume decided other than the
	// record held (offerednames.go), after the grants are made again, so a
	// name is not recorded as meaning its new server while a grant given to
	// the old one still stands.
	if s.namesChanged {
		s.recordServerNames(context.Background(), s.newNames)
	}
	// The loaded tools of offered servers the session no longer has.
	s.missingTools(context.Background())
	// Background work its calls started ended with the dax that ran it.
	s.endLostBackground(context.Background())
	return nil
}

// serversResumed is what to say when a session whose header h records
// its servers workspaces (none, one, or several by name) continues
// with others (now); "" when they are the same.
func serversResumed(h agentsession.Header, now []ServersBeside) string {
	name := func(d workspace.Descriptor) string { return d.Kind + " " + d.Ref }
	was := ServersWorkspacesOf(h)
	single := func(l []ServersBeside) bool {
		return len(l) == 0 || len(l) == 1 && l[0].Name == config.ServersName
	}
	if single(was) && single(now) {
		// One servers workspace, or none, either side: said as before.
		switch {
		case len(was) == 1 && len(now) == 0:
			return "session's servers were recorded from servers workspace " + name(was[0].Workspace) + ", continuing without one"
		case len(was) == 0 && len(now) == 1:
			return "session was recorded without a servers workspace, continuing with " + name(now[0].Workspace)
		case len(was) == 1 && len(now) == 1 && (was[0].Workspace.Kind != now[0].Workspace.Kind || was[0].Workspace.Ref != now[0].Workspace.Ref):
			return "session's servers were recorded from servers workspace " + name(was[0].Workspace) + ", continuing with " + name(now[0].Workspace)
		}
		return ""
	}
	list := func(l []ServersBeside) string {
		if len(l) == 0 {
			return "none"
		}
		var parts []string
		for _, b := range l {
			parts = append(parts, b.Name+" "+name(b.Workspace))
		}
		return strings.Join(parts, ", ")
	}
	if list(was) == list(now) {
		return ""
	}
	return "session's servers were recorded from servers workspaces " + list(was) + ", continuing with " + list(now)
}

// namedWorkspace is a servers workspace the session connects and its
// name.
type namedWorkspace struct {
	name string
	ws   workspace.Workspace
}

// serversWorkspaces are o's servers workspaces, by name: ServersWorkspace
// as config.ServersName, then ServersWorkspaces in the order of their
// names, each name a DNS label.
func serversWorkspaces(o Options) ([]namedWorkspace, error) {
	var out []namedWorkspace
	if o.ServersWorkspace != nil {
		out = append(out, namedWorkspace{config.ServersName, o.ServersWorkspace})
	}
	names := slices.Sorted(maps.Keys(o.ServersWorkspaces))
	for _, n := range names {
		switch {
		case !serversName.MatchString(n):
			return nil, fmt.Errorf("servers workspace %q: a name is a DNS label of lower-case letters, digits and hyphens", n)
		case n == config.ServersName && o.ServersWorkspace != nil:
			return nil, fmt.Errorf("servers workspace %s: the name is ServersWorkspace's", n)
		case o.ServersWorkspaces[n] == nil:
			continue
		}
		out = append(out, namedWorkspace{n, o.ServersWorkspaces[n]})
	}
	return out, nil
}

// serversName is a servers workspace's name: a DNS label.
var serversName = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

// ID is the session ID, empty when not recording.
func (s *Session) ID() string { return s.Kit.SessionID() }

// Path is the session's directory in the local store, its header, log
// and head; empty when not recording, or recording into a store that is
// not a local one.
func (s *Session) Path() string {
	cs, ok := s.store.(*cas.Store)
	if !ok {
		return ""
	}
	return filepath.Join(cs.Root(), "sessions", s.ID())
}

// Omitted is what the instruction layers considered and left out. A
// file of the AGENTS.md chain the kit left out is named by its path in
// the workspace's root, as the screening names one, where the kit
// names it within the workspace's file system.
func (s *Session) Omitted() []agentkit.Omission {
	out := append([]agentkit.Omission(nil), s.refused...)
	for _, om := range s.Kit.Omitted() {
		if om.Source == agentkit.SourceAgentsMD {
			om.What, om.By = s.inRoot(om.What), s.inRoot(om.By)
		}
		out = append(out, om)
	}
	return out
}

// inRoot is a name in the workspace's file system as a path in its
// root; an absolute path, such as the user's own file, or nothing, is
// returned as it is.
func (s *Session) inRoot(name string) string {
	if name == "" || path.IsAbs(name) {
		return name
	}
	return path.Join(s.ws.Root(), name)
}

// Tools lists the tools the kit assembled, each with its source.
func (s *Session) Tools() []agentkit.ToolOrigin { return s.Kit.Tools() }

// held reports a call held for approval before its dispatch: it never
// ran, and a person may still allow it.
func held(p agentturn.PendingCall) bool {
	return p.Reason == agentturn.PendingDeferred && !p.Dispatched
}

// SetModel changes the model for later runs, with the reasoning fitted
// to it. With a catalogue (Options.Models), name may be an entry's name
// or its model id: the requests then carry the entry's id, under the
// entry's effort and think where it sets them (else the session's
// current ones), and its connection is built now (Options.Connections),
// so a failed sign-in is this call's error. Any other name is a raw id
// bound to the connection of the model in force, which it stays on
// until it is chosen again on another (ModelConnections). Under
// --compact-server, a model whose connection has no compaction endpoint
// is refused. On an error, a run going among them, nothing changes.
// ModelEntry and ModelProvider then say what it chose. One switch of
// model or reasoning is taken at a time. The loop leaves the reasoning items another model
// produced out of the new model's requests, so a switch under --think
// sends no signature the new model refuses; the recorder writes those
// requests' responses unhashed.
//
// What runs the main model beside the conversation, the memory pass,
// follows it from its next run. The context follows it too (window.go): the new model's
// window, from Options.WindowOf, and a compaction budget sized from the
// window, recorded when they change; the next fold's summary is asked
// of the new model.
func (s *Session) SetModel(name string) error { return s.setModel(name, true) }

// setModel is SetModel, recording a context the switch changed when
// record is set. A resume leaves that to resumedContext, which writes
// the context only when it is not the one the record last had.
func (s *Session) setModel(name string, record bool) error {
	return s.setModelOn(name, "", record)
}

// setModelOn is setModel with on, the model whose connection a raw id
// is bound to: "" is the model in force here, which is the switch a
// person makes. Reopen gives the old session's model, so a raw id it
// carries over keeps the connection it ran on there.
//
// The order is what keeps a refusal from changing anything: the
// compaction check and Prepare build and ask without moving any
// request; SetConfig, which refuses while a run is going, is the
// switch; only then is a raw id bound and live updated.
func (s *Session) setModelOn(name, on string, record bool) error {
	s.switching.Lock()
	defer s.switching.Unlock()
	ctx := context.Background()
	s.live.mu.Lock()
	think, before, provider, effort := s.live.think, s.live.main, s.live.provider, s.opts.Effort
	wasEntry, wasProvider := s.live.entry, s.live.provider
	s.live.mu.Unlock()
	if on == "" {
		on = before
	}
	o := s.opts
	id, entry := name, ""
	if e := o.entry(name); e != nil {
		id, entry, provider = e.Model, e.Name, e.Provider
		if e.Think != nil {
			think = *e.Think
		}
		if e.Effort != "" {
			effort = openresponses.ReasoningEffort(e.Effort)
		}
	}
	conns := o.Connections
	if conns != nil {
		if s.serverCompaction {
			ok, err := conns.Compacts(ctx, id, on)
			if err != nil {
				return err
			}
			if !ok {
				return fmt.Errorf("model %s: its provider has no compaction endpoint, which this session's compaction (--compact-server) needs", name)
			}
		}
		if err := conns.Prepare(ctx, id, on); err != nil {
			return err
		}
	}
	o.Think, o.Effort = think, effort
	a := s.ag
	cfg := a.Config()
	cfg.ModelName = id
	cfg.Reasoning = o.reasoningFor(ctx, id)
	if err := a.SetConfig(cfg); err != nil {
		return err
	}
	if conns != nil {
		conns.Bind(id, on)
	}
	s.live.mu.Lock()
	s.live.main, s.live.think, s.live.effort = id, think, effort
	s.live.entry, s.live.provider = entry, provider
	s.live.mu.Unlock()
	// A change of id alone is recorded with a catalogue, where a resume
	// before the next run would otherwise read the old id's entry;
	// without one the kit's config entry at that run records it.
	if record && ((id != before && len(o.Models) > 0) || entry != wasEntry || provider != wasProvider) {
		s.recordModel(ctx, id, entry, provider)
	}
	s.resize(ctx, id, record)
	return nil
}

// ModelEntry is the name of the catalogue entry later runs go to, as
// the start or SetModel chose it; "" for a raw id or a session with no
// catalogue. A front's reply to /model names it.
func (s *Session) ModelEntry() string {
	s.live.mu.Lock()
	defer s.live.mu.Unlock()
	return s.live.entry
}

// ModelProvider is the provider later runs go to: the live entry's, or
// for a raw id the connection it stays on. A front's reply to /model
// says when a switch changed it, so nothing is cached for the next
// request.
func (s *Session) ModelProvider() string {
	s.live.mu.Lock()
	defer s.live.mu.Unlock()
	return s.live.provider
}

// entry is the catalogue entry name names, by its name or else its
// model id; nil when there is none.
func (o Options) entry(name string) *ModelEntry {
	if i := slices.IndexFunc(o.Models, func(e ModelEntry) bool { return e.Name == name }); i >= 0 {
		return &o.Models[i]
	}
	if i := slices.IndexFunc(o.Models, func(e ModelEntry) bool { return e.Model == name }); i >= 0 {
		return &o.Models[i]
	}
	return nil
}

// Model is the model name later runs go to, as /model last set it: the
// name the requests carry, which a status line names.
func (s *Session) Model() string {
	_, m := s.now()
	return m
}

// Git reads the workspace's repository for a status line: its branch
// and whether the tree is dirty (tool.GitHead), wherever the tools act.
func (s *Session) Git(ctx context.Context) (tool.Git, error) { return tool.GitHead(ctx, s.files) }

// mcpPrefix is the prefix of a server's tools, mcp__<name>__<tool>
// once the client adds its separator; the policy's mcp__* rules and
// aliases name servers this way, whether the server came from the
// config or from /mcp add.
func mcpPrefix(name string) (string, error) {
	if err := config.CheckMCPName(name); err != nil {
		return "", err
	}
	return "mcp__" + name, nil
}

// claimMCPName holds name for a server about to start mid-session, and
// refuses one that a server of the session has, connected or starting: a
// saved grant goes by the server that has the name (grantservers.go), so
// only one may. release ends the hold, once the server is in s.servers
// or has failed to start.
func (s *Session) claimMCPName(name string) (release func(), err error) {
	refused := func(label string) error {
		if label == "" {
			return fmt.Errorf("mcp %s: a server connected in this session offers tools under that name", name)
		}
		return fmt.Errorf("mcp %s: a server started in this session offers tools under that name; /mcp remove %s first", name, label)
	}
	// The kit's servers are read first: serversMu is held over no call
	// into the kit. They add those an extension connects itself.
	kit := s.Kit.MCPServers()
	s.serversMu.Lock()
	defer s.serversMu.Unlock()
	for _, m := range s.servers {
		if config.MCPNamesCollide(name, m.Name) {
			return nil, refused(m.Added)
		}
	}
	for _, m := range kit {
		if m.Remote.Name("") == "mcp__"+name+"__" {
			return nil, refused("")
		}
	}
	if s.starting[name] {
		return nil, fmt.Errorf("mcp %s: a server of that name is starting", name)
	}
	if s.starting == nil {
		s.starting = map[string]bool{}
	}
	s.starting[name] = true
	return func() {
		s.serversMu.Lock()
		defer s.serversMu.Unlock()
		delete(s.starting, name)
	}, nil
}

// joinMCP connects a server mid-session, offering its tools from the next
// run as mcp__<name>__<tool>, and returns the kit's label of it. open is
// called once the name is held. ready is called once the kit holds the
// server under label: it says which server it is and completes how Info
// lists it, or removes it with an error.
func (s *Session) joinMCP(ctx context.Context, name string,
	open func() (mcp.Transport, []mcpclient.Option, MCPServerInfo, error),
	ready func(label string, info *MCPServerInfo) (*grantServer, error)) (string, error) {
	// A server whose tools would be named as an offered server's or a
	// unit's is refused, since a rule names a unit's tools by their
	// name, and so is one named as a configured server's.
	for _, u := range s.reserved {
		if collidesWithOffered(name, u) {
			return "", fmt.Errorf("mcp %s: the workspace's server %s offers tools under that name; pick another", name, u)
		}
	}
	for _, m := range s.mcpNames {
		if config.MCPNamesCollide(name, m) {
			return "", fmt.Errorf("mcp %s: the configured server %s offers tools under that name; pick another", name, m)
		}
	}
	release, err := s.claimMCPName(name)
	if err != nil {
		return "", err
	}
	defer release()
	t, opts, info, err := open()
	if err != nil {
		return "", err
	}
	label, err := s.Kit.AddMCPTransport(ctx, t, opts...)
	if err != nil {
		s.made.remove(name) // a workspace's, put there by open
		return "", err
	}
	id, err := ready(label, &info)
	if err != nil {
		return "", errors.Join(err, s.removeMCP(name, label))
	}
	info.Name = name
	s.setMCPIdentity(name, id)
	s.serversMu.Lock()
	s.servers = append(s.servers, info)
	s.serversMu.Unlock()
	// Not ctx, which may carry a peer's grant scope.
	if err := s.serversChanged(context.Background(), "the MCP server "+name+" added", name); err != nil {
		return "", errors.Join(err, s.removeMCP(name, label))
	}
	s.noteAdded(name)
	return label, nil
}

// joinDeclared is joinMCP of m, /mcp add's or an editor's.
func (s *Session) joinDeclared(ctx context.Context, m MCPServer) (string, error) {
	return s.joinMCP(ctx, m.Name,
		func() (mcp.Transport, []mcpclient.Option, MCPServerInfo, error) { return s.mcpStart(ctx, m) },
		func(label string, info *MCPServerInfo) (*grantServer, error) {
			info.Added = label
			if m.origin == originAdd {
				// Kept before the server is listed, so that a /mcp remove finds it.
				s.serversMu.Lock()
				defer s.serversMu.Unlock()
				s.added = append(s.added, addedMCP{label: label, server: MCPServer{Name: m.Name, Command: m.Command}})
			}
			return m.identity(), nil
		})
}

// AddMCP starts a stdio MCP server mid-session and offers its tools
// from the next run as mcp__<name>__<tool>. It returns the label
// RemoveMCP takes. A name another server of the session has is refused.
func (s *Session) AddMCP(ctx context.Context, name, command string) (string, error) {
	label, err := s.joinDeclared(ctx, MCPServer{Name: name, Command: command, origin: originAdd})
	if err != nil {
		return "", err
	}
	// A server of this name that was skipped is here now.
	s.unavail.remove(mcpName(name))
	return label, nil
}

// RemoveMCP closes a server AddMCP started; its tools are not offered
// from the next run, and Info no longer lists it. The kit drops a
// server it added before it closes it, so a close that fails still
// leaves it unlisted. A made workspace is not removed this way, since
// closing it looks to its work first.
func (s *Session) RemoveMCP(label string) error {
	if name, ok := s.made.labelled(label); ok {
		return fmt.Errorf("mcp: %s is the workspace %s, made in this session; it is closed, not removed", label, name)
	}
	// The label "" is that of every server the session did not start
	// mid-way, which this leaves as they are.
	var name string
	for _, m := range s.serverList() {
		if label != "" && m.Added == label {
			name = m.Name
		}
	}
	return s.removeMCP(name, label)
}

// removeMCP closes the server the kit holds under label and forgets all
// the session keeps by its name, "" for none.
func (s *Session) removeMCP(name, label string) error {
	err := s.Kit.RemoveMCP(label)
	s.serversMu.Lock()
	delete(s.mcpIDs, name)
	delete(s.held, name)
	delete(s.deferred, name)
	s.made.remove(name)
	s.servers = slices.DeleteFunc(s.servers, func(m MCPServerInfo) bool { return m.Name == name })
	s.added = slices.DeleteFunc(s.added, func(a addedMCP) bool { return a.label == label })
	s.serversMu.Unlock()
	s.forgetAdded(name)
	// So that Kit.LookupTool, and a peer created now, no longer has its tools.
	s.holdStarted()
	return errors.Join(err, s.serversChanged(context.Background(), "an MCP server removed", ""))
}

// mcpServers are the MCP servers connected, as Info.MCP lists them:
// never nil, so a session with none says so (an empty list in the
// served info), where a nil list is a session that does not list them.
func (s *Session) mcpServers() []MCPServerInfo {
	s.serversMu.Lock()
	out := append([]MCPServerInfo{}, s.servers...)
	s.serversMu.Unlock()
	s.nameServers(out)
	if s.Kit == nil {
		return out
	}
	// Each server's remote is the kit's, found by the prefix it names
	// its tools under, which no two servers share.
	remotes := map[string]*mcpclient.Remote{}
	for _, m := range s.Kit.MCPServers() {
		remotes[m.Remote.Name("")] = m.Remote
	}
	loaded := s.loadedTools()
	for i := range out {
		r, ok := remotes["mcp__"+out[i].Name+"__"]
		if !ok {
			continue
		}
		st, err := r.State()
		out[i].State, out[i].Failure = st.String(), ""
		if err != nil {
			out[i].Failure = err.Error()
		}
		if s.deferDecided(out[i].Name) || s.startedLater(out[i].Name) {
			out[i].Deferred = len(r.Tools())
			prefix := "mcp__" + out[i].Name + "__"
			for _, n := range loaded {
				if strings.HasPrefix(n, prefix) {
					out[i].Loaded++
				}
			}
		}
	}
	return out
}

// UserDir is the user's directory the session reads its own sources
// from (Options.UserDir), ~/.dax, empty for none: a front's commands
// that change what the user keeps there, such as approving a skill the
// model wrote, act on it.
func (s *Session) UserDir() string { return s.opts.UserDir }

// MemoryDir is Options.MemoryDir: the person's memory, for /memory
// undo, which acts on this machine.
func (s *Session) MemoryDir() string { return s.opts.MemoryDir }

// Dir is Options.Dir, the directory on this machine the session
// started in.
func (s *Session) Dir() string { return s.opts.Dir }

// SetThink turns reasoning on or off for later runs, fitted to the
// model in force, and keeps the setting for a later SetModel. The memory
// pass follows it from its next run, and peers created from now on.
func (s *Session) SetThink(on bool) error {
	s.switching.Lock()
	defer s.switching.Unlock()
	o := s.liveOptions()
	o.Think = on
	a := s.ag
	cfg := a.Config()
	cfg.Reasoning = o.reasoningFor(context.Background(), cfg.ModelName)
	if err := a.SetConfig(cfg); err != nil {
		return err
	}
	s.live.mu.Lock()
	s.live.think = on
	s.live.mu.Unlock()
	return nil
}

// liveOptions is the session's Options with the reasoning in force:
// Think as /think or the live entry set it, and Effort as the live
// entry set it, else Options.Effort. What asks for reasoning on the
// session's behalf (the memory pass, a sub-agent's call) reads
// these, not the Options the session started with.
func (s *Session) liveOptions() Options {
	o := s.opts
	s.live.mu.Lock()
	o.Think, o.Effort = s.live.think, s.live.effort
	s.live.mu.Unlock()
	return o
}

// Compact has the next request fold the conversation whatever the
// compaction budget, with instructions, when not empty, for that fold
// alone (/compact): the fold a request over budget makes, noted and
// recorded as one. The next request is the main agent's next model
// call; a sub-agent's call in that run comes after it. With compaction
// off it returns agentkit.ErrNoCompaction.
func (s *Session) Compact(ctx context.Context, instructions string) error {
	// The kit's next request of any agent takes the fold, a sub-agent's
	// among them, so it is asked for only between runs.
	if s.ag.State().Running {
		return errors.New("compact waits for the run to end")
	}
	if err := s.ctl.Compact(ctx, instructions); err != nil {
		if errors.Is(err, agentkit.ErrNoCompaction) {
			return fmt.Errorf("compaction is off for this session (--compact 0, or the model's window is not known; give --compact N): %w", err)
		}
		return err
	}
	return nil
}

// Forward puts port on the workspace's loopback, a server something
// started where the tools act (a dev server in a box, say), on this
// machine's loopback alone, and returns its URL there, http://127.0.0.1:<p>
// (agentworkspace's Forward, RFC 0001 §9): each connection to it is a
// stream to the port, over whatever carries the workspace. It is the
// person's act, as running a command is; no tool opens one. A port
// forwarded already gives the URL it has; every forward ends with the
// session. A workspace that cannot connect to a port refuses, as
// unsupported.
func (s *Session) Forward(ctx context.Context, port int) (string, error) {
	s.fwdMu.Lock()
	defer s.fwdMu.Unlock()
	if ln, ok := s.forwards[port]; ok {
		return "http://" + ln.Addr().String(), nil
	}
	// The forward outlives the call that asked for it.
	ln, err := workspace.Forward(context.WithoutCancel(ctx), s.ws, port)
	if err != nil {
		return "", err
	}
	if s.forwards == nil {
		s.forwards = map[int]net.Listener{}
	}
	s.forwards[port] = ln
	return "http://" + ln.Addr().String(), nil
}

// Close detaches the recorder and releases the MCP server and the
// store. A second Close returns the first's error and does nothing: a
// front that moved to another session (Reopen) has closed this one.
func (s *Session) Close() error {
	s.shut.Store(true)
	s.markReady()
	s.closing.Do(func() { s.closeErr = s.close() })
	return s.closeErr
}

// closeTasksTimeout is how long closing a session waits for its tasks
// to let go.
const closeTasksTimeout = 5 * time.Second

func (s *Session) close() error {
	// The subscriptions' setup and re-watching end before the agent's
	// events close, so none is watched again, nor said to be, as they do.
	s.cancelWatching()
	// A run still going is aborted, and its end waited for a moment: closing
	// alone would leave a command it is in behind.
	if s.ag != nil && s.State().Running {
		s.Abort()
		ctx, cancel := context.WithTimeout(context.Background(), closeTasksTimeout)
		_ = s.ag.WaitForIdle(ctx)
		cancel()
	}
	// The agent's tasks end first, while the record their ended records
	// go to is open; no late result is delivered for them. A task of a
	// server's is left for a resumed session to find again, but for those
	// of the tools served in this process, which end with the server
	// (endServedTasks).
	if s.ag != nil {
		ctx, cancel := context.WithTimeout(context.Background(), closeTasksTimeout)
		kept, err := s.ag.CloseTasks(ctx)
		if err != nil {
			s.opts.log("the session's tasks did not end: %v", err)
		}
		s.endServedTasks(ctx, kept)
		cancel()
	}
	// What extensions started ends first, while the record it writes to
	// is open.
	s.closeMu.Lock()
	fns := s.onClose
	s.onClose = nil
	s.closeMu.Unlock()
	for i := len(fns) - 1; i >= 0; i-- {
		fns[i]()
	}
	s.releaseCallbacks()
	// The event subscriptions end before the kit and the record they
	// deliver to.
	s.stopWatching()
	s.stopDeliveries()
	// The extensions' AfterRun hooks end first, while the kit and the
	// recorder they write through are open.
	s.after.stop()
	if s.detach != nil {
		s.detach()
	}
	s.fwdMu.Lock()
	for port, ln := range s.forwards {
		ln.Close()
		delete(s.forwards, port)
	}
	s.fwdMu.Unlock()
	err := s.Kit.Close()
	if s.set != nil {
		s.set.ReleaseAll()
	}
	s.closeTools()
	s.closeHost()
	if s.ownWS {
		s.ws.Close()
	}
	if c, ok := s.store.(io.Closer); ok && s.own {
		if cerr := c.Close(); err == nil {
			err = cerr
		}
	}
	return err
}

// closeTools closes the executor of the extensions' tools, once.
func (s *Session) closeTools() {
	if s.x != nil {
		s.x.Close()
		s.x = nil
	}
}

// closeHost closes the workspace on this machine the session's servers
// that run here started in (hostStarter), once.
func (s *Session) closeHost() {
	s.hostMu.Lock()
	defer s.hostMu.Unlock()
	if s.host != nil {
		s.host.Close()
		s.host = nil
	}
}

// readOnly opens the store for reading, without the session locks, so
// a session a running dax holds can be listed, verified and projected.
func readOnly(root string) (*cas.Store, error) { return cas.Open(root, cas.WithReadOnly()) }

// Verified is how many requests of a kind a session records, and what failed of
// them: agentsession.ErrNoHash for one that is recorded without what it would be
// checked against, which is no mismatch.
type Verified struct {
	Checked int
	Failed  []error
}

// Verify rebuilds every model call recorded in a session, and the request each
// compaction's summary was written to, and checks each against the stored
// request hash, then holds the path to the leaf to RFC 0001's records rules,
// whose failures are among the responses'.
func Verify(ctx context.Context, root, id string) (responses, compactions Verified, err error) {
	store, err := readOnly(root)
	if err != nil {
		return responses, compactions, err
	}
	defer store.Close()
	sess, err := store.Open(ctx, id)
	if err != nil {
		return responses, compactions, err
	}
	for _, e := range sess.Entries() {
		var of *Verified
		switch e.(type) {
		case *agentsession.ResponseEntry:
			of = &responses
		case *agentsession.CompactionEntry:
			of = &compactions
		default:
			continue
		}
		of.Checked++
		if err := sess.Verify(e.Base().ID); err != nil {
			of.Failed = append(of.Failed, err)
		}
	}
	if err := sess.VerifyRecords(sess.Leaf()); err != nil {
		responses.Failed = append(responses.Failed, err)
	}
	return responses, compactions, nil
}

// UnhashedCause is a reason the recorder wrote for leaving requests
// unhashed, and how many responses after it went without a hash.
type UnhashedCause struct {
	Entry string
	session.Unhashed
	Responses int
}

// Unhashed lists the causes the recorder gave, in the session's order,
// for the responses it wrote with no request hash. A response with no
// hash before any cause was written by a recorder that gave none.
func Unhashed(ctx context.Context, root, id string) ([]UnhashedCause, error) {
	store, err := readOnly(root)
	if err != nil {
		return nil, err
	}
	defer store.Close()
	sess, err := store.Open(ctx, id)
	if err != nil {
		return nil, err
	}
	var causes []UnhashedCause
	for _, e := range sess.Entries() {
		switch e := e.(type) {
		case *agentsession.CustomEntry:
			if e.NS != session.UnhashedNS {
				continue
			}
			c := UnhashedCause{Entry: e.ID}
			if err := json.Unmarshal(e.Data, &c.Unhashed); err != nil {
				return causes, fmt.Errorf("%s entry %s: %w", session.UnhashedNS, e.ID, err)
			}
			causes = append(causes, c)
		case *agentsession.ResponseEntry:
			if e.RequestHash == "" && len(causes) > 0 {
				causes[len(causes)-1].Responses++
			}
		}
	}
	return causes, nil
}

// Project writes a recorded session as an RFC 0001 JSONL file into dir,
// <id>.jsonl, for tools that read files rather than the store, such as
// agentsession show and verify. It returns the file's path.
func Project(ctx context.Context, root, id, dir string) (string, error) {
	store, err := readOnly(root)
	if err != nil {
		return "", err
	}
	defer store.Close()
	return store.ProjectDir(ctx, dir, id)
}

// Import reads an RFC 0001 JSONL session, one an earlier dax wrote,
// into the store as the session's record, so dax sessions list, --resume and dax sessions verify
// reach it. It returns the session's ID.
func Import(ctx context.Context, root, path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	store, err := openStore(root)
	if err != nil {
		return "", err
	}
	defer store.Close()
	sess, err := store.Import(ctx, f, true)
	if err != nil {
		return "", err
	}
	return sess.Header().ID, nil
}

// GC packs the store's loose objects, or with sweep repacks everything
// into one pack and drops what no session needs, sparing objects
// younger than grace. It returns the number of objects packed or
// removed. A dax holding a session may keep writing meanwhile.
func GC(ctx context.Context, root string, sweep bool, grace time.Duration) (int, error) {
	store, err := openStore(root)
	if err != nil {
		return 0, err
	}
	defer store.Close()
	if sweep {
		return store.Sweep(ctx, grace)
	}
	return store.Pack(ctx)
}

// Repair rewrites a session whose log a crash or the disk damaged, so
// it opens again and the store can be swept: every record that still
// reads is kept, with the entries whose objects are whole, and the
// damaged log is kept beside it.
func Repair(ctx context.Context, root, id string) (cas.RepairReport, error) {
	store, err := openStore(root)
	if err != nil {
		return cas.RepairReport{}, err
	}
	defer store.Close()
	return store.Repair(ctx, id, cas.RepairOptions{})
}

// mcpDial makes the transport an MCP server is started over, each time
// it is started: its first start, and each restart after its session
// ended (mcpclient.WithReconnect).
type mcpDial func(context.Context) (mcp.Transport, error)

// offeredServers are the servers sp offers, by says who, as the session
// connects them: each started by name there, and listed (Info.MCP) as
// placed, at at. One name offered twice is refused, since it would be
// two servers under one prefix, and one's rules the other's; so is a name agentworkspace does not allow a
// server (workspace.ValidServerName: no underscore), which remote's
// client already refuses but a provider given in Options need not: "u_"
// would have tools mcp__u___<tool>, which a rule for unit u's
// mcp__u__* would take.
func offeredServers(ctx context.Context, sp workspace.ServerProvider, by string, placed Placement, at string) ([]MCPServer, error) {
	list, err := sp.Servers(ctx)
	if err != nil {
		return nil, fmt.Errorf("%s's MCP servers: %w", by, err)
	}
	var out []MCPServer
	for _, u := range list {
		if !workspace.ValidServerName(u.Name) {
			return nil, fmt.Errorf("%s offers an MCP server called %q, which is not a server's name: 1 to 32 lowercase letters, digits and inner hyphens", by, u.Name)
		}
		if slices.ContainsFunc(out, func(m MCPServer) bool { return m.Name == u.Name }) {
			return nil, fmt.Errorf("%s offers two MCP servers called %s", by, u.Name)
		}
		out = append(out, MCPServer{Name: u.Name, declared: u.Name, Description: u.Description, offeredBy: sp, offeredAs: placed, offeredAt: at, offeredSecrets: u.Secrets})
	}
	return out, nil
}

// checkServersWorkspace is the servers workspace sw as the server
// provider it must be, beside ws, the session's: one that offers
// servers, that is not ws, and whose grant is servers alone
// (config.ServersAlone): no exec, with which the session runs commands
// as its servers' user and reads a running server's environment from
// /proc; no write, with which it changes a server's code or config to
// print its secret past the redaction; and no read, with which it reads
// what a server keeps in the directory, and /proc too when the host
// serves its root. That grant is the point of the seam: a secret holder
// is safe under it alone (agentworkspace's remote.ScopeServers). The
// grant is the scopes its client reports, as the server said them at
// the dial; a workspace that is not served reports none, and is
// refused.
func checkServersWorkspace(sw, ws workspace.Workspace) (workspace.ServerProvider, error) {
	d := sw.Descriptor()
	sp, offers := sw.(workspace.ServerProvider)
	if !offers {
		return nil, fmt.Errorf("the servers workspace %s offers no MCP servers: its grant lacks servers, or it is not a served workspace", where(d))
	}
	if wd := ws.Descriptor(); wd.Kind == d.Kind && wd.Ref == d.Ref && (d.Ref != "" || wd.Root == d.Root) {
		return nil, fmt.Errorf("the servers workspace %s is the session's workspace; it stands beside it, so name another or leave it out", where(d))
	}
	scopes, served := config.Scopes(sw)
	if !served {
		return nil, fmt.Errorf("the servers workspace %s is not a served workspace, whose grant would say it may start its servers alone; serve it with dax workspace --scopes servers", where(d))
	}
	if !config.ServersAlone(sw) {
		return nil, fmt.Errorf("the servers workspace %s grants more than servers (%s), with which the session could read or change what its servers hold, their secrets among it; serve it with dax workspace --scopes servers", where(d), scopeNames(scopes))
	}
	return sp, nil
}

// scopeNames is a grant's scopes, comma-separated and cleaned: a
// served workspace's server names them.
func scopeNames(scopes []remote.Scope) string {
	names := make([]string, len(scopes))
	for i, s := range scopes {
		names[i] = string(s)
	}
	return view.Clean(strings.Join(names, ","))
}

// mcpCommand is the dial of an MCP server started from a command line,
// split as a shell splits words with nothing expanded (cmdline.Split),
// in ws, at its root and with its environment, over the process's pipes
// (mcpworkspace.CommandTransport), with its diagnostics on dax's stderr.
// An executor's view is such a workspace, so with --executor a restart
// starts the server in the executor again, over the executor's
// connection of the moment.
func mcpCommand(ws workspace.Starter, name, command string) (mcpDial, error) {
	fields, err := splitCommand(command)
	if err != nil {
		return nil, err
	}
	// A server's diagnostics are text from a program the model may have
	// chosen; they get the same cleaning as its output, through a
	// cleaner of each start's own, so a character one start's output
	// ends inside never joins the next's.
	return func(context.Context) (mcp.Transport, error) {
		return mcpworkspace.CommandTransport(ws, workspace.Command{Args: fields, Stream: render.CleanWriter(mcpWarnings(name))}), nil
	}, nil
}

// mcpWarnings is where the diagnostics of the MCP server the person knows
// as name go: dax's warnings, each line starting "mcp <name>: ". The name
// is cleaned, since a workspace or a config chose it.
func mcpWarnings(name string) warnings {
	return warnings{label: "mcp " + view.CleanLine(name)}
}

// mcpOffered is the dial of the server called name that the workspace
// offers (workspace.ServerProvider): a box's unit, started where the box
// runs it, its diagnostics cleaned onto dax's stderr, each line labelled
// with label, the name the person knows the server by (which is not name
// for a secret holder's one-server Offering, or when the session renamed
// a server whose name another had).
func mcpOffered(sp workspace.ServerProvider, name, label string) mcpDial {
	// A cleaner of each start's own, as mcpCommand's.
	return func(context.Context) (mcp.Transport, error) {
		return mcpworkspace.ServerTransport(sp, name, render.CleanWriter(mcpWarnings(label))), nil
	}
}

// mcpDialOf is the dial of m wherever it runs, and m as Info.MCP lists
// it, placed by the same choice: one the workspace offers, by name
// there; at its URL; a command in the session's workspace when that can
// start a process (workspace.Starter), and otherwise, or placed on the
// host, on this machine (onHost), through an Offering of its own when it
// holds secrets (mcpHolding). A
// project's command server is placed in the workspace or not at all:
// in a workspace elsewhere that cannot start a process (a served one
// whose token lacks exec), it is refused rather than moved to this
// machine, as an executor that cannot start one fails it. Your own
// servers keep the rule that they run here then.
func (s *Session) mcpDialOf(m MCPServer) (mcpDial, MCPServerInfo, error) {
	info := MCPServerInfo{Name: m.Name, Description: m.Description, Secrets: len(m.SecretEnv) > 0, HoldsSecrets: m.offeredSecrets, deferSet: m.Defer}
	placed := func(p Placement, at string, dial mcpDial, err error) (mcpDial, MCPServerInfo, error) {
		info.Placement, info.Where = p, at
		return dial, info, err
	}
	switch {
	case m.offeredBy != nil:
		return placed(m.offeredAs, m.offeredAt, offeredDial(m), nil)
	case m.URL != "":
		dial, err := s.mcpURL(context.Background(), m)
		return placed(PlacedURL, urlPlace(m.URL), dial, err)
	case len(m.SecretEnv) > 0:
		dial, err := s.mcpHolding(m)
		return placed(PlacedHost, "", dial, err)
	}
	starter, starts := s.ws.(workspace.Starter)
	if starts && !m.Host {
		dial, err := mcpCommand(starter, m.Name, m.Command)
		return placed(PlacedWorkspace, where(s.ws.Descriptor()), dial, err)
	}
	if !m.Host && m.Project {
		if d := s.ws.Descriptor(); d.Kind != workspace.KindLocal {
			return nil, info, fmt.Errorf("the project's server would run on this machine, since its workspace, %s, cannot start a process; a project's servers run in its workspace or not at all: serve the workspace with a token that may run commands (dax workspace's does), or leave this server out of the project's config", where(d))
		}
	}
	dial, err := s.onHost(func(h workspace.Starter) (mcpDial, error) { return mcpCommand(h, m.Name, m.Command) })
	return placed(PlacedHost, "", dial, err)
}

// heldServer is the name a secret-holding server is offered under in
// the one-server Offering that starts it (mcpHolding): its tools take
// the configured name's prefix, never this.
const heldServer = "server"

// mcpHolding is the dial of a command's server that holds secrets
// (MCPServer.SecretEnv), which runs on this machine alone, placed on
// the host (checkSecretEnv): a secret stays on the machine whose
// environment holds it, and is never sent to a workspace, where the
// session's own bash would run beside the server as its user. It is
// started as a workspace's offered server is, by internal/offer, the
// path dax workspace --servers offers its servers through, in this
// machine's working directory (onHost): given the variables from
// this process's environment, which no other child gets, and read
// through the secrets filter, so what it writes reaches the session,
// the model and the record redacted of their values. A variable that
// is not set, or is too short to redact, fails the session before
// anything starts.
func (s *Session) mcpHolding(m MCPServer) (mcpDial, error) {
	for _, v := range m.SecretEnv {
		value := os.Getenv(v)
		if m.secretValues != nil {
			value = m.secretValues[v]
		}
		switch {
		case value == "":
			return nil, fmt.Errorf("secret_env %s is not set; the server is not started without it", v)
		case len(value) < offer.MinSecretBytes:
			return nil, fmt.Errorf("secret_env %s is shorter than %d bytes, too short to redact without breaking the server's own messages", v, offer.MinSecretBytes)
		}
	}
	lookup := os.LookupEnv
	if m.secretValues != nil {
		lookup = func(k string) (string, bool) { v, ok := m.secretValues[k]; return v, ok }
	}
	return s.onHost(func(h workspace.Starter) (mcpDial, error) {
		o, err := offer.Offer(h, []offer.Server{{Name: heldServer, Command: m.Command, SecretEnv: m.SecretEnv}}, lookup)
		if err != nil {
			return nil, err
		}
		return mcpOffered(o, heldServer, m.Name), nil
	})
}

// onHost is the dial that dial makes over this machine's directory
// (hostStarter). A directory that cannot be opened fails the server's
// start, so that the server is skipped and the session goes on.
func (s *Session) onHost(dial func(workspace.Starter) (mcpDial, error)) (mcpDial, error) {
	h, err := s.hostStarter()
	if err != nil {
		return func(context.Context) (mcp.Transport, error) { return nil, err }, nil
	}
	return dial(h)
}

// hostStarter is this machine's working directory as a workspace whose
// processes start with the session's scrubbed environment, s.env: where
// every server that runs here starts.
func (s *Session) hostStarter() (*workspace.Local, error) {
	s.hostMu.Lock()
	defer s.hostMu.Unlock()
	if s.host != nil {
		return s.host, nil
	}
	dir, err := os.Getwd()
	if err != nil {
		return nil, err
	}
	h, err := workspace.NewLocal(dir, s.env)
	if err != nil {
		return nil, fmt.Errorf("this machine's directory: %w", err)
	}
	s.host = h
	return h, nil
}

// checkSecretEnv refuses a server's SecretEnv that a project's config
// gave, that is for a URL, that is for a server not placed on this
// machine (a secret is never sent to a workspace: config.SecretInWorkspace),
// or that names another credential's variable (the model's key, a
// server's token, an extension's secret, a served workspace's or hub's
// token) or one PassEnv hands every child: each would give a secret to
// what should not have it.
func checkSecretEnv(o Options) error {
	extSecrets := extension.SecretsOf(o.Extensions)
	for _, m := range o.MCP {
		if len(m.SecretEnv) == 0 {
			continue
		}
		switch {
		case m.Project:
			return fmt.Errorf("mcp %s: secret_env: a project's server is given none of your secrets", m.Name)
		case m.URL != "":
			return fmt.Errorf("mcp %s: secret_env is for a command; a URL's token goes in token_env", m.Name)
		case !m.Host:
			return config.SecretInWorkspace(m.Name)
		}
		for _, v := range m.SecretEnv {
			why := ""
			switch {
			case v == "":
				why = "is not a variable name"
			case v == o.KeyEnv:
				why = "holds the model's key"
			case config.IsTokenVariable(v):
				why = "is a served workspace's token"
			case slices.Contains(o.PassEnv, v):
				why = "is in PassEnv, which hands it to every child"
			case slices.ContainsFunc(o.MCP, func(t MCPServer) bool { return t.TokenEnv == v }):
				why = "is a server's token_env"
			case slices.Contains(extSecrets, v):
				why = "is an extension's secret"
			}
			if why != "" {
				return fmt.Errorf("mcp %s: secret_env %s %s; name a variable of the server's own", m.Name, v, why)
			}
		}
	}
	return nil
}

// mcpStart is what the session connects the MCP server m to, whether
// the config or /mcp add named it: the transport of its first start,
// and the client's options, which name its tools mcp__<name>__<tool>
// and start it again when its session ends (a process that exited, or,
// with --executor, the connection it was started over lost), each
// restart reported (mcpRestarted); and m as Info.MCP lists it.
func (s *Session) mcpStart(ctx context.Context, m MCPServer) (mcp.Transport, []mcpclient.Option, MCPServerInfo, error) {
	dial, info, err := s.mcpDialOf(m)
	if err != nil {
		return nil, nil, info, err
	}
	t, opts, err := s.mcpConnect(ctx, m.Name, dial, m.Events != nil && s.opts.Events)
	return t, opts, info, err
}

// mcpConnect is mcpStart's for a dial already made.
func (s *Session) mcpConnect(ctx context.Context, name string, dial mcpDial, events bool) (mcp.Transport, []mcpclient.Option, error) {
	prefix, err := mcpPrefix(name)
	if err != nil {
		return nil, nil, err
	}
	t, err := dial(ctx)
	if err != nil {
		return nil, nil, dialError{err}
	}
	opts := append([]mcpclient.Option{mcpclient.WithPrefix(prefix)}, s.mcpOptions(name, dial)...)
	if events {
		// The extension is offered only to a server the user's events
		// block names.
		opts = append(opts, mcpclient.WithEvents())
	}
	return t, opts, nil
}

// mcpOptions are the client's options of the server called name besides its
// prefix: it is started again over dial when its session ends, each restart
// and end reported, and offered MCP Tasks.
func (s *Session) mcpOptions(name string, dial mcpDial) []mcpclient.Option {
	return append([]mcpclient.Option{
		mcpclient.WithReconnect(dial),
		mcpclient.WithReconnected(s.mcpRestarted(name)),
		mcpclient.WithEnded(s.mcpEnded(name)),
		// A server's question for a page to open is the person's. Only a
		// server they set up, which is what is connected here, is offered
		// it, and asked for one (urlquestion.go).
		mcpclient.WithURLQuestions(),
	}, s.mcpCallOptions(name)...)
}

// mcpCallOptions are every server's, started again or not.
func (s *Session) mcpCallOptions(name string) []mcpclient.Option {
	return []mcpclient.Option{
		// Every server is offered MCP Tasks (agenttool RFC 0002,
		// experimental). A call takes a task only when the agent put its
		// tasks on the call's context, so a server's slow tool answers at
		// once and its result arrives as the call's late result, as a dax
		// tool's task does. Only from protocol 2026-07-28: an older
		// server's slow tool holds its call.
		mcpclient.WithTasks(),
		// A server's question is the call's result, which the model's
		// next call of the tool answers (mcpelicit.go).
		mcpclient.WithQuestionsAsResults(mcpclient.RefuseQuestions(s.refuseCredential(name))),
	}
}

// mcpEnded is the hook of the server called name for the end of each of
// its sessions (mcpclient.WithEnded), seen when it ends, not when a
// call next finds it so: one of dax's warnings, so the user knows the
// server is down, and whatever it held gone, before any call. Info
// lists it ended until the next call to one of its tools starts it
// again, which the restart's warning and record entry then say.
func (s *Session) mcpEnded(name string) func(error) {
	return func(err error) {
		fmt.Fprintf(warnings{}, "dax: MCP server %s's session ended (%v); the next call to one of its tools starts it again\n", name, err)
	}
}

// mcpRestartNS is the namespace of the entry the session's record gets
// for each attempt to start one of its MCP servers again, an
// mcpRestart: a restart says the server lost whatever it held (open
// handles, subscriptions), which no tool call shows when its tools are
// the same.
const mcpRestartNS = "dax.mcp.restart"

// mcpRestart is one attempt to start an MCP server again after its
// session ended, as the session's record has it under mcpRestartNS.
type mcpRestart struct {
	// Server is the server's name, the config's or /mcp add's.
	Server string `json:"server"`
	// Why is what ended the session the restart replaces.
	Why string `json:"why"`
	// OK says the server started again. Error is why it did not; the
	// next call to one of its tools tries again.
	OK    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
	// Implementation and Version are what the restarted server calls
	// itself.
	Implementation string `json:"implementation,omitempty"`
	Version        string `json:"version,omitempty"`
	// Changed says its tools differ from the ones before the restart;
	// Added and Removed name the tools that came and went. Changed
	// with neither is a tool whose definition or claims changed.
	Changed bool     `json:"changed,omitempty"`
	Added   []string `json:"added,omitempty"`
	Removed []string `json:"removed,omitempty"`
}

// mcpSessionEnded is an mcpRestart's Why: the client does not say what
// ended the session, a process that exited or a connection lost.
const mcpSessionEnded = "the server's session ended"

// mcpRestarted is the hook of the server called name for each attempt
// to start it again (mcpclient.WithReconnected): one of dax's warnings,
// and an mcpRestart in the session's record. The attempt runs on the
// client's own, outside any run, so the entry is written at the
// session's leaf, beside the calls, never as one.
func (s *Session) mcpRestarted(name string) func(mcpclient.ReconnectInfo) {
	return func(info mcpclient.ReconnectInfo) {
		r := mcpRestartOf(name, info)
		fmt.Fprintf(warnings{}, "dax: %s\n", r.warning())
		// The model is told once, by an event, however many calls fail after.
		s.mcpNotice(name, r.OK)
		if s.Kit == nil {
			return
		}
		if rec := s.Kit.Recorder(); rec != nil {
			// A write that fails is lost, as a verdict's is.
			_, _ = rec.Annotate(context.Background(), mcpRestartNS, r)
		}
	}
}

// mcpRestartOf is an attempt to start the server called name again as
// the record has it.
func mcpRestartOf(name string, info mcpclient.ReconnectInfo) mcpRestart {
	r := mcpRestart{Server: name, Why: mcpSessionEnded}
	if info.Err != nil {
		r.Error = info.Err.Error()
		return r
	}
	r.OK = true
	r.Implementation, r.Version = info.Server.Name, info.Server.Version
	r.Changed = info.Changed
	for _, n := range info.After {
		if !slices.Contains(info.Before, n) {
			r.Added = append(r.Added, n)
		}
	}
	for _, n := range info.Before {
		if !slices.Contains(info.After, n) {
			r.Removed = append(r.Removed, n)
		}
	}
	return r
}

// warning is the line dax warns with about r.
func (r mcpRestart) warning() string {
	if !r.OK {
		return fmt.Sprintf("MCP server %s: %s", r.Server, r.Error)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "MCP server %s ended and was started again", r.Server)
	if r.Implementation != "" {
		fmt.Fprintf(&b, " (%s %s)", r.Implementation, r.Version)
	}
	b.WriteString("; whatever it held is gone")
	switch {
	case !r.Changed:
		b.WriteString(", and its tools are the same")
	case len(r.Added) == 0 && len(r.Removed) == 0:
		b.WriteString(", and a tool's definition changed")
	default:
		b.WriteString(", and its tools changed:")
		if len(r.Added) > 0 {
			b.WriteString(" added " + strings.Join(r.Added, ", "))
			if len(r.Removed) > 0 {
				b.WriteString(";")
			}
		}
		if len(r.Removed) > 0 {
			b.WriteString(" removed " + strings.Join(r.Removed, ", "))
		}
	}
	return b.String()
}

// splitCommand is an MCP server's command line as its program and
// arguments.
func splitCommand(command string) ([]string, error) {
	fields, err := cmdline.Split(command)
	if err != nil {
		return nil, fmt.Errorf("command %q: %w", command, err)
	}
	if len(fields) == 0 || strings.TrimSpace(fields[0]) == "" {
		return nil, errors.New("empty command")
	}
	return fields, nil
}

// childPolicy decides a call of a sub-agent called name under the
// parent's policy and the extensions' BeforeToolCall hooks (hook, nil
// for none), folded deny over ask over allow: a block blocks it, an
// allow lets it run (with the arguments a hook rewrote, a bash line
// dax-coding stamped say), and a call either asks about is put to the
// user, and runs rewritten too if they approve. With no one to ask, it
// is refused. A policy that is off governs nothing, the child included.
//
// The facts of the sub-agent's model response are held in set for the
// decisions about its calls (connect.Set.PinBatch), so a call's
// verdict, the hooks' rewrite and the decision about that rewrite come
// from one reading of the response. The batch is let go before a
// question, so a person's slow answer holds no reading open; the next
// call of the response is read in a batch of its own.
func (s *Session) childPolicy(name string, eng *atomic.Pointer[agentpolicy.Engine], hook func(context.Context, agentturn.ToolCallInfo) (*agentturn.ToolDecision, error), set *connect.Set) func(context.Context, agentturn.ToolCallInfo) (*agentturn.ToolDecision, error) {
	return func(ctx context.Context, info agentturn.ToolCallInfo) (*agentturn.ToolDecision, error) {
		e := eng.Load()
		if e == nil {
			return nil, nil
		}
		// A sub-agent's own grants for the session, which a new message
		// of the person's may have ended, are in force again.
		s.ownGrantsHeld(ctx)
		bctx, done := set.PinBatch(ctx, info)
		defer done() // a no-op after the done below, which comes before the question
		v, err := e.Would(bctx, info)
		if err != nil {
			return &agentturn.ToolDecision{Action: agentturn.Block, Reason: "the policy could not decide this call: " + err.Error()}, nil
		}
		v = s.sessionGrantFor(bctx, e, info, v)
		s.recordVerdict(ctx, v)
		s.childObserve(ctx, v)
		var h *agentturn.ToolDecision
		if hook != nil {
			h, err = hook(bctx, info)
		}
		done()
		if err != nil {
			return &agentturn.ToolDecision{Action: agentturn.Block, Reason: "a hook could not decide this call: " + err.Error()}, nil
		}
		switch {
		case v.Action == agentturn.Block:
			return &agentturn.ToolDecision{Action: agentturn.Block, Reason: v.Reason, By: agentpolicy.ByPolicy}, nil
		case h != nil && h.Action == agentturn.Block:
			return h, nil
		case v.Action == agentturn.Defer || h != nil && h.Action == agentturn.Defer:
			why, subject := v.Reason, v.Subject
			if v.Action != agentturn.Defer {
				why, subject = h.Reason, ""
			}
			// Where the call acts, as this sub-agent sees it, goes before
			// the reason; only here is the sub-agent's place on ctx.
			asks := childAsks(name, inWorkspace(s.actsIn(info.Call.Name), why))
			if s.spaces != nil {
				s.spaces.remember(info.Call.CallID, asks)
			}
			var args json.RawMessage
			if h != nil {
				args = h.Args
			}
			set.Release(bctx)
			if _, peer := ctx.Value(peerKey{}).(string); !peer && v.Action == agentturn.Defer && v.Rule == nil && (h == nil || h.Action != agentturn.Defer) {
				// Asked for want of a rule: "yes, always" may be
				// offered for it (QuestionOffer), granted to the
				// conversation, or to the sub-agent alone when it
				// keeps its grants (never to the conversation for
				// want of a scope of its own). Never for an A2A
				// caller's sub-agent, whose conversation is not the
				// session's, though an escalation asks the person.
				a := askedFor{name: info.Call.Name, args: json.RawMessage(info.Call.Arguments)}
				if extension.OwnGrants(ctx) {
					a.scope = agentpolicy.GrantScopeFromContext(ctx)
				}
				if a.scope != "" || !extension.OwnGrants(ctx) {
					s.childAsked.add(info.Call.CallID, a)
				}
			}
			// The deferral stands, and whoever runs the sub-agent puts
			// it (a created peer's task, dax-memory's pass with
			// agentturn.Ask): the question the fronts show is this
			// reason (elicit), and with nobody to ask the sub-agent
			// ends input-required.
			// A decline is told in dax's words, as a person's refusal
			// of the main agent's call is (Refusal), and what the
			// answerer said follows them (agentturn.Ask, #304).
			return &agentturn.ToolDecision{Action: agentturn.Defer, Reason: asks, Subject: subject, Args: args, By: agentpolicy.ByPolicy,
				DeclineText: childDeclined(why)}, nil
		}
		// The verdict is returned rather than left implicit, so the
		// sub-agent's session records a decision for each call, as the
		// main agent's does through the engine's observer.
		d := &agentturn.ToolDecision{Action: agentturn.Allow, Reason: v.Reason, By: agentpolicy.ByPolicy}
		if h != nil && h.Args != nil {
			d.Args = h.Args
		}
		return d, nil
	}
}

// sessionGrantFor is v, a child's verdict under its own grant scope, or
// the verdict under its session's scope when a grant in force there
// allows the call: a child, a sub-agent, inherits what the
// main conversation was granted, the person's grant for the session
// ("a", policy.SourceSession) and the tools of a skill the main agent
// read, for as long as the main conversation holds it. It applies only
// where v asks for want of a rule, or is dontAsk's refusal of such a
// call, so no ask or deny rule is passed over; and a rule that allows
// under the session's scope where none did under the child's is a
// granted set's, the rules of the policy itself being the same in both.
// What a child is granted of its own stays its own. It never applies to
// an A2A caller's sub-agent, whose conversation is not the session's.
func (s *Session) sessionGrantFor(ctx context.Context, e *agentpolicy.Engine, info agentturn.ToolCallInfo, v agentpolicy.Verdict) agentpolicy.Verdict {
	if _, peer := ctx.Value(peerKey{}).(string); peer || s.Kit == nil {
		return v
	}
	asks := v.Action == agentturn.Defer && v.Rule == nil
	refused := v.Action == agentturn.Block && (v.Reason == policy.DontAskNote || v.Reason == policy.PlanNote)
	if !asks && !refused {
		return v
	}
	scope := s.Kit.GrantScope(context.Background())
	if scope == agentpolicy.GrantScopeFromContext(ctx) {
		return v
	}
	g, err := e.Would(agentpolicy.ContextWithGrantScope(ctx, scope), info)
	if err != nil || g.Action != agentturn.Allow || g.Rule == nil {
		return v
	}
	return g
}

// recordVerdict writes a sub-agent's verdict to its run's session under
// agentpolicy.VerdictNS, as the kit does for each of the main agent's
// engine verdicts: the rule, the reason and the part of the call it was
// about (its Subject) are on the record beside the call's decision,
// which keeps the policy's reason as it gave it. The engine's Would
// observes nothing, so the hook writes it. A write that fails is lost,
// as an observer's is.
func (s *Session) recordVerdict(ctx context.Context, v agentpolicy.Verdict) {
	rec := agentkit.RecorderFromContext(ctx)
	if rec == nil {
		rec = s.Kit.Recorder()
	}
	if rec == nil {
		return
	}
	ns, data := v.Record()
	_, _ = rec.Annotate(ctx, ns, json.RawMessage(data))
}

// childAsks is the question a sub-agent's deferred call puts, as the
// fronts show it and the record keeps it: the sub-agent's name, then
// the policy's reason.
func childAsks(name, why string) string { return "the " + name + " sub-agent asks: " + why }

// childDeclined is what a sub-agent's model reads for a call of its own
// declined when asked, the policy's reason why it asked in brackets:
// policy.NoWorkAround's rule, but with no user of its own to let
// decide, it says so in the result its caller reads. agentturn adds
// what the answerer said after it.
func childDeclined(why string) string {
	rule, _, _ := strings.Cut(policy.NoWorkAround, ";")
	return "declined when asked about this call (" + why + "). " + rule + "; if it is still needed, say so in your result"
}

// isChildAsk reports whether reason is a sub-agent's question
// (childAsks).
func isChildAsk(reason string) bool {
	rest, ok := strings.CutPrefix(reason, "the ")
	return ok && strings.Contains(rest, " sub-agent asks: ")
}

// secrets are the variables taken out of the environment the session's
// tools and MCP servers get whatever their names (Secrets).
func (o Options) secrets() []string { return Secrets(o.Extensions, o.KeyEnv, o.MCP) }

// localOptions are the options of the workspace.Local the session
// opens over Dir: its FollowLinks and its ReadRoots.
func (o Options) localOptions() []workspace.LocalOption {
	var opts []workspace.LocalOption
	if len(o.FollowLinks) > 0 {
		opts = append(opts, workspace.WithFollowLinks(o.FollowLinks...))
	}
	return append(opts, ReadRootOptions(o.Dir, o.ReadRoots, o.FollowLinks, o.log)...)
}

// Secrets are the variables every child of a session loses whatever
// their names: the extensions' Secrets, the model's key's variable
// keyEnv, and each MCP server's TokenEnv and SecretEnv. A program that builds the
// session's workspace, or starts its executor, itself scrubs those
// environments of these, as dax's command line does, since
// Options.Workspace carries its own environment.
func Secrets(exts []extension.Extension, keyEnv string, servers []MCPServer) []string {
	out := extension.SecretsOf(exts)
	if keyEnv != "" {
		out = append(out, keyEnv)
	}
	for _, m := range servers {
		if m.OAuth != nil && m.OAuth.ClientSecretEnv != "" {
			out = append(out, m.OAuth.ClientSecretEnv)
		}
		if m.TokenEnv != "" {
			out = append(out, m.TokenEnv)
		}
		// A server's secrets are its own (MCPServer.SecretEnv).
		out = append(out, m.SecretEnv...)
	}
	return out
}

// ModelConnections are the model catalogue's connections as a session
// switches between them (Options.Connections). An entry's id runs on
// its entry's connection; a raw id runs on the connection it was bound
// to when it was chosen, else the main one. In each method on is the
// model in use when model is chosen, whose connection a raw id stays
// on.
type ModelConnections interface {
	// Prepare builds the connection model would run on, if it is not
	// yet, and changes no routing.
	Prepare(ctx context.Context, model, on string) error
	// Bind binds a raw id to on's connection, once the switch is taken;
	// for an entry's id it does nothing.
	Bind(model, on string)
	// Compacts reports whether the connection model would run on has a
	// compaction endpoint, building it if it is not yet.
	Compacts(ctx context.Context, model, on string) (bool, error)
}

// ModelEntry is one entry of the model catalogue, as Options.Models
// carries it: a name the main agent may give for a side unit's model,
// the provider and model id it runs, when to use it, and the reasoning
// it asks for (empty Effort and nil Think leave the session's).
// Default marks the entry a call naming none gets (subagent_default).
type ModelEntry struct {
	Name, Provider, Model, Use string
	Effort                     string
	Think                      *bool
	Default                    bool
}
