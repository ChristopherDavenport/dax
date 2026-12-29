// Package config reads dax's settings. There are three layers, each
// overriding the one before: the user's file
// (~/.config/dax/config.json), the project's (.dax/config.json in the
// working directory) and the command line. The files are JSON, read
// with the standard library, and strict: an unknown field is an error
// naming the file, so a typo is not a silently ignored setting.
//
// The project's file comes from a repository, which is not the user,
// so it can only tighten: it may add ask and deny rules, drop the
// built-in allow list and make the fallback stricter, and nothing
// else. Where the model runs, what it is told, what it remembers and
// what programs it starts are the user's to say.
package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"net"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	ecochecks "github.com/ChristopherDavenport/agentecosystem/checks"
	"github.com/ChristopherDavenport/agentpolicy"
	workspace "github.com/ChristopherDavenport/agentworkspace"
	"github.com/ChristopherDavenport/agentworkspace/remote"
	"github.com/ChristopherDavenport/agentworkspace/tunnel"

	"github.com/ChristopherDavenport/workspace-mcp/connect"
	"github.com/ChristopherDavenport/workspace-mcp/language"

	"github.com/ChristopherDavenport/dax/ext/a2a"
	"github.com/ChristopherDavenport/dax/internal/boxconfig"
	"github.com/ChristopherDavenport/dax/internal/cmdline"
	"github.com/ChristopherDavenport/dax/policy"
)

// Providers are the model providers dax can talk to.
var Providers = []string{"ollama", "openai", "openrouter", "openresponses", "anthropic", "gemini", "vertex", "claude-cli"}

// Efforts are the reasoning efforts effort may name; none is
// think false.
var Efforts = []string{"minimal", "low", "medium", "high", "xhigh"}

// InstructionRefreshes are the values instruction_refresh may name:
// when_cold (the default) holds a conversation's instructions byte for
// byte while its prompt cache is warm and renders them again once it is
// cold, never holds them for the whole conversation, and each_call
// renders them before every model call.
var InstructionRefreshes = []string{"when_cold", "never", "each_call"}

// Config is one file's settings. A field left out of the file is left
// to the layer below.
type Config struct {
	// Provider is ollama (the default), openai, openrouter,
	// openresponses, anthropic, gemini, vertex or claude-cli.
	Provider string `json:"provider,omitempty"`
	// Model is the provider's model name; empty takes the provider's
	// default.
	Model string `json:"model,omitempty"`
	// PlanModel is the model plan mode moves to, ActModel the one the
	// person's approval of a plan moves to; empty leaves the model.
	PlanModel string `json:"plan_model,omitempty"`
	ActModel  string `json:"act_model,omitempty"`
	// SubagentModel is the model the sub-agents run; empty takes the
	// provider's default for them, and with neither the session has no
	// sub-agents. With Models it is refused: SubagentDefault names an
	// entry in its place.
	SubagentModel string `json:"subagent_model,omitempty"`
	// Models is the user's model catalogue: named entries, each a model
	// with its provider, its connection and what it is for (ModelEntry).
	// Given, Model, PlanModel and ActModel name entries, and the top
	// level's provider and connection fields are refused: they are the
	// one-entry shorthand the catalogue replaces. A sub-agent's or a
	// created peer's model names an entry, which runs without asking.
	// Your file only: an entry carries a key command. A later file's
	// entry replaces an earlier one of the same name.
	Models map[string]ModelEntry `json:"models,omitempty"`
	// SubagentDefault names the entry of Models a sub-agent or a created
	// peer runs when its call names none; with Models and none, the
	// session has no sub-agents. Your file only.
	SubagentDefault string `json:"subagent_default,omitempty"`
	// BaseURL is the endpoint of an Open Responses server: another
	// Ollama host, or the server the openresponses provider talks to;
	// or, for anthropic, a server that speaks the Messages API in
	// place of api.anthropic.com.
	BaseURL string `json:"base_url,omitempty"`
	// APIKeyEnv names the environment variable that holds the
	// openresponses provider's key; the key itself never goes in a
	// config file.
	APIKeyEnv string `json:"api_key_env,omitempty"`
	// APIKeyCommand is a program and its arguments that print the
	// provider's key, run again whenever the key is due to be
	// replaced; in place of the key's environment variable.
	APIKeyCommand []string `json:"api_key_command,omitempty"`
	// APIKeyLogin says how to sign in again when the key command fails
	// or its key is refused, a URL or a command to run, shown with the
	// error; dax does not open or run it.
	APIKeyLogin string `json:"api_key_login,omitempty"`
	// SessionHeader names the request header that carries the ID of
	// the session each model call is made for, for a server that
	// groups a harness's calls, or keys a prompt cache, by session.
	SessionHeader string `json:"session_header,omitempty"`
	// ClientHeader names the request header that carries dax's name
	// and version, for a server that records which client called.
	ClientHeader string `json:"client_header,omitempty"`
	// CacheTTL is how long Claude's prompt cache keeps the main
	// conversation's prefix: 1h (the default, provider.DefaultCacheTTL),
	// which costs more to write and pays when you come back to a session
	// after 5 to 60 minutes, or 5m. Only for the anthropic and vertex providers.
	CacheTTL string `json:"cache_ttl,omitempty"`
	// SubagentCacheTTL is CacheTTL for the sub-agents' requests.
	SubagentCacheTTL string `json:"subagent_cache_ttl,omitempty"`
	// Think asks the model to reason and shows it.
	Think *bool `json:"think,omitempty"`
	// ShowReasoning starts the terminal client with every reasoning row
	// expanded, as Ctrl-R with no row selected does; Ctrl-R still
	// toggles. Default false: reasoning is shown collapsed.
	ShowReasoning *bool `json:"show_reasoning,omitempty"`
	// CoAuthor tells the model to end each git commit message it writes
	// with a Co-Authored-By trailer naming dax and the session's model.
	// Default false. Your file only: a repository may not decide what
	// your commits say.
	CoAuthor *bool `json:"co_author,omitempty"`
	// Herdr says whether an interactive session in a herdr pane reports
	// itself to herdr (state, title, the command that resumes it): auto
	// (the default) or off. A project may only turn it off.
	Herdr string `json:"herdr,omitempty"`
	// Effort is the reasoning effort Think asks for: minimal, low (the
	// default), medium, high or xhigh.
	Effort string `json:"effort,omitempty"`
	// InstructionRefresh says when a conversation's instructions (the
	// system prompt, with its memory block) are rendered again:
	// when_cold (the default) holds them while the provider's prompt
	// cache is warm, so another session's memory write reaches the
	// model as a note instead of re-writing the cached prefix; never
	// holds them for the whole conversation; each_call renders them
	// before every call. Your file only: holding is not a tightening.
	InstructionRefresh string `json:"instruction_refresh,omitempty"`
	// Agents offers agent_create, for agents the main agent creates;
	// default true.
	Agents *bool `json:"agents,omitempty"`
	// InstructionsFile is a file of your own instructions, added to
	// the system prompt after dax's and before the AGENTS.md chain.
	InstructionsFile string `json:"instructions_file,omitempty"`
	// WorkspaceName is what the machine dax runs on is called, to the model
	// and in /mcp, in place of its hostname, in a session whose tools act
	// in more than one workspace: letters, digits, ".", "_" and "-", at
	// most 64 bytes. Your file only: a repository does not name your
	// machine.
	WorkspaceName string `json:"workspace_name,omitempty"`
	// Workspaces offers workspace_create in a session on this machine, which makes
	// isolated copies in containers by your box host config; default false. A --box
	// session offers it always. Your file only: a repository does not start containers.
	Workspaces *bool `json:"workspaces,omitempty"`
	// SkillsDirs are further directories of skills, searched after
	// .dax/skills and ~/.dax/skills.
	SkillsDirs []string `json:"skills_dirs,omitempty"`
	// AgentsMDGlobal are instruction files of your own that apply to
	// every session, whatever the repository holds: read on this
	// machine after ~/.dax/AGENTS.md and before the repository's
	// AGENTS.md chain, in order, a missing one skipped.
	AgentsMDGlobal []string `json:"agents_md_global,omitempty"`
	// FollowLinks are directories outside the project that a symbolic
	// link inside it may lead into and be followed by the tools' file
	// operations, as though what it leads to were in the project, and
	// the policy's rules for the project apply to it; a link anywhere
	// else out stays outside. Each is absolute, or ~ and below; the
	// local workspace refuses one that does not exist. Your config
	// alone sets it, since it widens what the tools reach, and the last
	// file that names it replaces the list. A remote workspace follows
	// nothing.
	FollowLinks []string `json:"follow_links,omitempty"`
	// Allowed lists what the tools may reach beyond the project
	// without asking: today read roots. Your config alone sets it.
	Allowed *Allowed `json:"allowed,omitempty"`
	// AgentsMDBudget is the most bytes the AGENTS.md files together may
	// take, your own first: the first file that would take the total
	// past it is cut at a line, every file after it is left out whole,
	// and the session says so as it starts. 0 is DefaultAgentsMDBudget. A
	// project's file bounds only the repository's files with it, and
	// only below what your config leaves them.
	AgentsMDBudget int64 `json:"agents_md_budget,omitempty"`
	// SnapshotMaxBytes is the most bytes of a snapshot's patch -p's
	// run-end snapshot keeps (--snapshot): a patch past it is recorded
	// with its size and no data. 0 is DefaultSnapshotMaxBytes. The user
	// sets it; a project cannot, since a raised bound puts more of the
	// tree into every session.
	SnapshotMaxBytes int64 `json:"snapshot_max_bytes,omitempty"`
	// MemoryDir is where the model's memory is kept; "" in a file that
	// sets it turns memory off.
	MemoryDir *string `json:"memory_dir,omitempty"`
	// MCPServers are MCP servers, by name; the name is the prefix of
	// their tools, mcp__<name>__<tool>. A project's file may name them,
	// but they start only once the user trusts the project's set
	// (--trust-mcp).
	MCPServers map[string]MCPServer `json:"mcp_servers,omitempty"`
	// MaxReadBytes is the most bytes of a file the read tool scans and
	// the edit tool will rewrite; default 2 MiB.
	MaxReadBytes int64 `json:"max_read_bytes,omitempty"`
	// MaxTurns stops a run after this many turns; 0, the default, is
	// no limit. A project's file may set it only lower than the user's.
	MaxTurns int `json:"max_turns,omitempty"`
	// MaxSubagentDepth is how many levels of sub-agents may nest below
	// the ones the main agent starts: nil, the default, is 3
	// (DefaultSubagentDepth), and 0 is none. A project's file may set it
	// only lower than the user's.
	MaxSubagentDepth *int `json:"max_subagent_depth,omitempty"`
	// MaxSubagents is how many messages to peers one conversation may
	// have being worked on at once: nil, the default, is 8
	// (DefaultMaxSubagents). A project's file may set it only lower than
	// the user's.
	MaxSubagents *int `json:"max_subagents,omitempty"`
	// BashMaxOutput is the most bytes of a bash call's output the model
	// is sent, its first and last halves, and ToolMaxOutput the most of
	// a result of a tool that is not dax's own (an MCP server's, a
	// sub-agent's, a peer's); what is left out is kept with the session.
	// 0 is the default (DefaultBashMaxOutput, DefaultToolMaxOutput). A
	// project's file may set either only lower.
	BashMaxOutput int `json:"bash_max_output,omitempty"`
	ToolMaxOutput int `json:"mcp_max_output,omitempty"`
	// ContextWindow is the context window, in tokens, a model is served
	// at, by model name, for a server that cannot say or says the wrong
	// one (Ollama's trained length): the compaction budget is sized
	// from it. A project's file may only lower one.
	ContextWindow map[string]int64 `json:"context_window,omitempty"`
	// Compact is the compaction budget, in estimated tokens, of every
	// model, as --compact gives it for one start: 0 turns compaction off,
	// and nil sizes the budget from the model's window.
	Compact *int `json:"compact,omitempty"`
	// PassEnv names environment variables that look like credentials
	// (*_API_KEY, *_TOKEN, *_SECRET) which bash commands and MCP
	// servers are nevertheless given. By default they get none.
	PassEnv []string `json:"pass_env,omitempty"`
	// LanguageServers are the ecosystems whose language servers the model's
	// language tools may start (go, rust, ...), or "all"; none, the default,
	// offers no language tools. A language server runs the project's code to
	// analyse it, so a project's file may not turn one on, and naming one here
	// is the person's consent to start it.
	LanguageServers []string `json:"language_servers,omitempty"`
	// LanguageServersMax is the most language servers that run at once; 0 is
	// the library's default (4). The user's only, as language_servers is.
	LanguageServersMax int `json:"language_servers_max,omitempty"`
	// Policy decides which tool calls run, ask or are refused.
	Policy *Policy `json:"policy,omitempty"`
	// PricingFile is a JSON file of model prices, for the terminal
	// client's session cost. The user sets it; a project cannot.
	PricingFile string `json:"pricing_file,omitempty"`
	// EcosystemChecks says which ecosystems' checks a session whose tools run on
	// this machine derives from the project in its directory, with no config:
	// "all" (the default), "off", or a list (go, rust, typescript, python). They run
	// in place, as you, and are never definitive. A project's file may only turn it
	// off or narrow it.
	EcosystemChecks boxconfig.EcosystemChecks `json:"ecosystem_checks,omitzero"`
	// ProjectFile is "on" or "off" (the default): whether a session whose tools run on
	// this machine reads the project's workspace.md files: the checks they declare
	// (run in place as you, never definitive, each asked about before its first run
	// and again when its file changes) and their text, which the place statement
	// shows as the project's. The user's only. In a box see the box host config's
	// project_file, which is on by default.
	ProjectFile string `json:"project_file,omitempty"`
	// ChecksFile is a JSON file of checks (checks, check_kept_runs,
	// check_clip_bytes, as the box host config has them) that a session whose
	// tools run on this machine offers the model as check, check_status and
	// check_output, run in place. The commands run here as you, so it is yours
	// alone: a project cannot set it, and it must lie outside the project.
	ChecksFile string `json:"checks_file,omitempty"`
	// Executor runs the tools elsewhere: the command that starts `dax
	// execute` where they are to act, or the URL where it serves. The
	// user sets it; a project cannot, since it says where the session's
	// commands run.
	Executor *Executor `json:"executor,omitempty"`
	// Box runs the tools in a box: a container dax keeps for the
	// project, under gVisor by default, reached as an executor. Its
	// presence is --box's default. The user sets it; a project cannot,
	// for the reason it cannot set executor.
	Box *Box `json:"box,omitempty"`
	// Workspace runs the tools here against a workspace served
	// elsewhere (`dax workspace`): every file operation and process
	// crosses the wire, and the tools and the policy stay here. The user
	// sets it; a project cannot, since it would send the session's
	// files and commands to another machine.
	Workspace *Workspace `json:"workspace,omitempty"`
	// ServersWorkspace is a second served workspace, beside wherever
	// the tools act, whose offered MCP servers the session connects and
	// nothing else: one granted servers alone (dax workspace --scopes
	// servers), which may offer a server holding a secret of its host's.
	// No tool acts in it and no file of it is read. The user sets it; a
	// project cannot, since it chooses a machine the session's tool
	// calls go to.
	ServersWorkspace *Workspace `json:"servers_workspace,omitempty"`
	// ServersWorkspaces are more servers workspaces, by name, each as
	// servers_workspace is and with a token variable of its own: a
	// session reaches several hosts' secret-holding servers, each served
	// alone. A name is a DNS label, the one the record, dax sessions list and
	// messages give it; "servers" is servers_workspace's. The user sets
	// them; a project cannot.
	ServersWorkspaces map[string]*Workspace `json:"servers_workspaces,omitempty"`
	// Peers are remote A2A agents offered to the model as tools, by
	// the tool's name. The user sets them; a project cannot, since a
	// peer is an endpoint the session's work and a token are sent to.
	Peers map[string]Peer `json:"peers,omitempty"`
	// Status makes up the terminal client's status line; nil keeps the
	// client's default line. The user's alone.
	Status *Status `json:"status,omitempty"`
	// Colors are the colors the terminal client draws the conversation
	// in; nil keeps the client's. The user's alone.
	Colors *Colors `json:"colors,omitempty"`
	// Hooks are the user's own PreToolUse and PostToolUse hooks, in
	// Claude Code's shape (dax-hooks). The user sets them; a project
	// cannot, since a hook is a command run on this machine.
	Hooks *Hooks `json:"hooks,omitempty"`
	// Memory is dax-memory's background pass and how its block
	// renders. The user's alone: a project cannot turn on writes to the
	// user's memory nobody is asked about.
	Memory *Memory `json:"memory,omitempty"`
	// Shadow has two models judge the agent's calls beside the policy, which
	// changes nothing. The user's alone, since it sends the conversation to
	// them and spends the user's quota.
	Shadow *Shadow `json:"shadow,omitempty"`
}

// Shadow is dax-shadow's judges. All of it is required: there is no default
// model and no default cap.
type Shadow struct {
	// Quick is asked for one letter about every call judged, and Reason
	// about those Quick does not let through. Each is named as model is: the
	// provider's model, or beside models an entry of it, on any connection.
	Quick  string `json:"quick"`
	Reason string `json:"reason"`
	// MaxTokens is what the judges of one session take in all, cached
	// tokens among them.
	MaxTokens int `json:"max_tokens"`
}

func (s *Shadow) check() error {
	switch {
	case s.Quick == "":
		return errors.New("shadow.quick is required: the model asked about every call judged")
	case s.Reason == "":
		return errors.New("shadow.reason is required: the model that judges what shadow.quick does not let through")
	case s.MaxTokens <= 0:
		return fmt.Errorf("shadow.max_tokens %d: want the most tokens a session's judges may take, 1 or more", s.MaxTokens)
	}
	return nil
}

// Memory is dax-memory's background pass after a run (#160), and the
// scopes its block renders as an index.
type Memory struct {
	// Background is off (the default), propose or auto.
	Background string `json:"background,omitempty"`
	// BackgroundEvery is the runs between passes; 0 is 1.
	BackgroundEvery int `json:"background_every,omitempty"`
	// BackgroundMaxTokens caps a pass's tokens, input and output; 0 is
	// 8000.
	BackgroundMaxTokens int `json:"background_max_tokens,omitempty"`
	// BackgroundTrivialTokens: a run with no tool call and fewer output
	// tokens than this starts no pass; 0 is 500.
	BackgroundTrivialTokens int `json:"background_trivial_tokens,omitempty"`
	// IndexScopes are the scopes the memory block renders as an index,
	// each entry its heading and description alone, which the model
	// reads whole with memory_read (agentmemory's WithScopeIndex): "user",
	// "project" or both; none, the default, renders every entry whole.
	IndexScopes []string `json:"index_scopes,omitempty"`
}

// MemoryIndexScopes are memory.index_scopes' values.
// MaxLanguageServers bounds language_servers_max.
const MaxLanguageServers = 16

var MemoryIndexScopes = []string{"user", "project"}

// MemoryModes are memory.background's values.
var MemoryModes = []string{"off", "propose", "auto"}

// CheckMemoryBackground refuses a memory.background value that is not
// one of MemoryModes; "" is off.
func CheckMemoryBackground(v string) error {
	if v == "" || slices.Contains(MemoryModes, v) {
		return nil
	}
	return fmt.Errorf("memory.background %q: want off, propose or auto", v)
}

func (m *Memory) check() error {
	if err := CheckMemoryBackground(m.Background); err != nil {
		return err
	}
	for _, f := range []struct {
		name string
		n    int
	}{{"background_every", m.BackgroundEvery}, {"background_max_tokens", m.BackgroundMaxTokens}, {"background_trivial_tokens", m.BackgroundTrivialTokens}} {
		if f.n < 0 {
			return fmt.Errorf("memory.%s %d: want 0 or more", f.name, f.n)
		}
	}
	for i, sc := range m.IndexScopes {
		if !slices.Contains(MemoryIndexScopes, sc) || slices.Contains(m.IndexScopes[:i], sc) {
			return fmt.Errorf("memory.index_scopes %q: want user or project, each once", sc)
		}
	}
	return nil
}

// Peer is one remote A2A agent (dax-a2a).
type Peer struct {
	// URL is the agent's base URL, where its card is: https, or http
	// to a loopback host.
	URL string `json:"url"`
	// Relation does nothing any more, whatever it says: a config that has
	// it loads, and the session says so once (Settings.PeerRelations).
	Relation string `json:"relation,omitempty"`
	// TokenEnv names the environment variable holding the bearer
	// token sent to the agent; the token itself never goes in a config
	// file.
	TokenEnv string `json:"token_env,omitempty"`
}

// Workspace is a workspace served over HTTP (agentworkspace's remote),
// which the session's tools act in: one the session dials at URL, or
// one that dials the session's hub (Hub). Give one of the two.
type Workspace struct {
	// URL is where `dax workspace` serves: https, or http to a
	// loopback host, with no user, password, query or fragment. It is
	// also ssh://[user@]host[:port]/path, for the session's workspace
	// alone: a directory on another machine, where dax starts its own
	// server over ssh.
	URL string `json:"url,omitempty"`
	// TokenEnv names the variable holding the bearer token sent with
	// every request; default DAX_WORKSPACE_TOKEN. The token itself never
	// goes in a config file.
	TokenEnv string `json:"token_env,omitempty"`
	// TLSCA, for an https URL, is a CA certificate (PEM) to verify the
	// server's certificate against, in place of the system's roots.
	TLSCA string `json:"tls_ca,omitempty"`
	// Hub, in place of URL, has the session host a hub that the
	// workspace dials (`dax workspace --connect`, agentworkspace's
	// tunnel), for a workspace on a host the session cannot reach.
	Hub *WorkspaceHub `json:"hub,omitempty"`
	// SSHEnv, for an ssh URL, names variables of this machine's
	// environment, credentials included, that the local ssh is given
	// besides what it always gets (a ProxyCommand's, a cloud profile).
	// Nothing on the remote sees them unless your ssh configuration
	// sends them. The model's key may not be one.
	SSHEnv []string `json:"ssh_env,omitempty"`
}

// WorkspaceHub is the hub a session hosts for its workspace to dial
// into: where it listens, the name the workspace is enrolled under, and
// the variable holding the one token that enrolls it.
type WorkspaceHub struct {
	// Listen is the address the hub listens at: a loopback one unless
	// TLSCert and TLSKey are given. Its upgrade path is TunnelPath.
	Listen string `json:"listen"`
	// Name is the workspace's name, a DNS label (agentworkspace's
	// tunnel.ValidName): its identity in the record, dax sessions list and memory.
	Name string `json:"name"`
	// TokenEnv names the variable holding the token that enrolls the
	// workspace as Name; default DAX_TUNNEL_TOKEN. The token itself
	// never goes in a config file.
	TokenEnv string `json:"token_env,omitempty"`
	// TLSCert and TLSKey are the certificate and key (PEM) the hub
	// serves wss:// with, both or neither.
	TLSCert string `json:"tls_cert,omitempty"`
	TLSKey  string `json:"tls_key,omitempty"`
	// Wait is how long the session waits for the workspace to connect,
	// a Go duration ("90s", "5m"); default 60s.
	Wait string `json:"wait,omitempty"`
}

// WorkspaceTokenEnv is the variable a workspace's token is read from
// when token_env names none, the one `dax workspace` takes.
const WorkspaceTokenEnv = "DAX_WORKSPACE_TOKEN"

// TunnelTokenEnv is the variable the token that enrolls a workspace at
// a hub is read from: by `dax workspace --connect`, always, and by the
// session's hub when workspace.hub.token_env names none.
const TunnelTokenEnv = "DAX_TUNNEL_TOKEN"

// ServersWorkspaceTokenEnv and ServersTunnelTokenEnv are
// WorkspaceTokenEnv and TunnelTokenEnv for servers_workspace: the
// variables its token is read from when servers_workspace.token_env and
// servers_workspace.hub.token_env name none. They are not the session
// workspace's, so the two connections take a token each by default.
const (
	ServersWorkspaceTokenEnv = "DAX_SERVERS_WORKSPACE_TOKEN"
	ServersTunnelTokenEnv    = "DAX_SERVERS_TUNNEL_TOKEN"
)

// tokenVariables are the default variables of the served workspaces'
// and hubs' tokens, which no server is given.
var tokenVariables = []string{WorkspaceTokenEnv, TunnelTokenEnv, ServersWorkspaceTokenEnv, ServersTunnelTokenEnv}

// IsTokenVariable reports whether v is the default variable of a served
// workspace's or a hub's token, which no server is given.
func IsTokenVariable(v string) bool { return slices.Contains(tokenVariables, v) }

// TunnelPath is the path a session's hub takes its workspace's
// upgrade at.
const TunnelPath = "/tunnel"

// DefaultHubWait is how long a session waits for its hub's workspace
// to connect when workspace.hub.wait says nothing.
const DefaultHubWait = 60 * time.Second

// TunnelRef is the ref a workspace reached through a hub under name is
// recorded by: agentworkspace's tunnel's, a host that resolves nowhere,
// which no workspace.url may name (it is http to a host that is not
// loopback).
func TunnelRef(name string) string { return "http://" + name + ".tunnel.invalid" }

// WorkspaceSettings is the served workspace the session's tools act
// in, or with Field set the servers workspace beside it: Workspace with
// its defaults filled in. With Hub, URL is empty.
type WorkspaceSettings struct {
	URL, TokenEnv, TLSCA string
	Hub                  *HubSettings
	// SSH is URL parsed when it is an ssh URL, else nil. An ssh
	// workspace has no TokenEnv.
	SSH *connect.SSHTarget
	// SSHEnv is Workspace.SSHEnv.
	SSHEnv []string
	// Field is what messages call the setting: empty for the session's
	// workspace (workspace, --workspace), ServersField for the servers
	// workspace.
	Field string
}

// ServersField is servers_workspace's name in messages, and
// WorkspaceSettings.Field of the settings it gives.
const ServersField = "servers_workspace"

// ServersWorkspacesField is servers_workspaces' name in messages; an
// entry's Field is it, a dot and the entry's name.
const ServersWorkspacesField = "servers_workspaces"

// ServersName is the name servers_workspace goes by beside the
// servers_workspaces entries: in the record, dax sessions list and messages.
const ServersName = "servers"

// serversName is a servers_workspaces entry's name: a DNS label.
var serversName = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

// Name is what messages call the setting w came from: workspace, or
// servers_workspace.
func (w WorkspaceSettings) Name() string {
	if w.Field != "" {
		return w.Field
	}
	return "workspace"
}

// Flag is the flag that gives w's URL: --workspace, or
// --servers-workspace.
func (w WorkspaceSettings) Flag() string {
	if w.Field == ServersField {
		return "--servers-workspace"
	}
	if strings.HasPrefix(w.Field, ServersWorkspacesField+".") {
		return w.Field
	}
	return "--workspace"
}

// Ref is the identity the workspace is recorded and listed by: the
// URL's, a hub's TunnelRef or an ssh target's SSHRef.
func (w WorkspaceSettings) Ref() string {
	if w.SSH != nil {
		return SSHRef(*w.SSH)
	}
	if w.Hub != nil {
		return TunnelRef(w.Hub.Name)
	}
	return WorkspaceRef(w.URL)
}

// sshScheme starts an ssh workspace's URL, and the ref it goes by.
const sshScheme = "ssh://"

// IsSSHURL reports whether a workspace's URL is an ssh one, which
// connect.ParseSSH reads or refuses.
func IsSSHURL(s string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(s)), sshScheme)
}

// SSHRef is the identity of the machine an ssh workspace is on, which dax
// records as the ref of its workspace beside the directory: ssh://, the
// host as it is written and the port when the URL names one, without the
// user. A directory with a ref is never taken for one of this machine's,
// which has none, so this is what keeps the trust, the grants, the memory
// and the sessions of the two apart.
func SSHRef(t connect.SSHTarget) string {
	host := t.Host
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	if t.Port != "" {
		host += ":" + t.Port
	}
	return sshScheme + host
}

// IsSSHRef reports whether ref is an ssh workspace's (SSHRef).
func IsSSHRef(ref string) bool { return strings.HasPrefix(ref, sshScheme) }

// sshWorkspace is w, whose URL is an ssh one, checked: its target, or
// the refusal. field is what messages call the setting.
func sshWorkspace(field, url string) (*connect.SSHTarget, error) {
	t, err := connect.ParseSSH(strings.TrimSpace(url))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", field, err)
	}
	return &t, nil
}

// sshForSession is the refusal of an ssh URL given for a servers
// workspace. The URL is not repeated: it may hold a password.
func sshForSession(field string) error {
	return fmt.Errorf("%s: an ssh URL is for the session's workspace (workspace.url or --workspace), not for a servers workspace; give the https:// URL dax workspace serves at", field)
}

// HubSettings is workspace.hub, or servers_workspace.hub, with its
// defaults filled in.
type HubSettings struct {
	Listen, Name, TokenEnv, TLSCert, TLSKey string
	Wait                                    time.Duration
	// Field is what messages call the setting: empty for workspace.hub,
	// servers_workspace.hub for the servers workspace's.
	Field string
}

// Setting is what messages call the setting h came from: workspace.hub,
// or servers_workspace.hub.
func (h HubSettings) Setting() string {
	if h.Field != "" {
		return h.Field
	}
	return "workspace.hub"
}

// Box runs the tools in a box: a place on this machine's docker. What the
// box is (its image, runtime, limits and internet) is the box host
// config's; the session names a profile there and may only narrow it.
type Box struct {
	// Host is local (the default), the one value. An ssh URL is refused,
	// with the --workspace URL to use instead.
	Host string `json:"host,omitempty"`
	// Profile is one of the box host config's profiles; empty is its
	// default.
	Profile string `json:"profile,omitempty"`
	// MCP narrows which of the profile's MCP units the session gets, each
	// in a container of its own; empty is all of them. A unit the profile
	// has not is refused.
	MCP []string `json:"mcp,omitempty"`
	// Tighten narrows the profile: less memory, CPUs or processes, less
	// internet, fewer hosts. A widening is refused.
	Tighten *boxconfig.Tighten `json:"tighten,omitempty"`
	// HostConfig is the box host config to read in place of
	// ~/.config/dax/box-host.json.
	HostConfig string `json:"host_config,omitempty"`
	// Project, RemoteDax and SSH went with docker over ssh, and Checkout
	// was withdrawn before it. All are refused; the fields stay so the
	// refusals name them.
	Project   string       `json:"project,omitempty"`
	Checkout  *BoxCheckout `json:"checkout,omitempty"`
	RemoteDax string       `json:"remote_dax,omitempty"`
	SSH       []string     `json:"ssh,omitempty"`
	// Confine asked for a box's tools to run unasked, which a clone box's
	// now do, so it is refused. The field stays so the refusal names it.
	Confine string `json:"confine,omitempty"`
	// Mode is how the project is given to the box: clone (the default)
	// has the box work on clones of it, and its work comes back as
	// branches; rw has the box work on the project's own files.
	Mode string `json:"mode,omitempty"`
	// Lifetime is how long the box's place lasts: session (the default)
	// makes it at the session's start and returns it at its end;
	// persistent keeps one place per project running across sessions,
	// until it is returned or abandoned.
	Lifetime string `json:"lifetime,omitempty"`
	// Guard asked for a box's git guard, which is gone: a box protects the
	// repository itself now (mode), so false is refused and true is ignored,
	// with a line that says so. The field stays so the refusal names it.
	Guard *bool `json:"guard,omitempty"`
}

// The values of Box.Mode and Box.Lifetime.
const (
	BoxModeClone          = "clone"
	BoxModeRW             = "rw"
	BoxLifetimeSession    = "session"
	BoxLifetimePersistent = "persistent"
)

// CheckBoxMode refuses a value Box.Mode does not take.
func CheckBoxMode(field, v string) error {
	switch v {
	case "", BoxModeClone, BoxModeRW:
		return nil
	}
	return fmt.Errorf("%s %q: want clone or rw", field, v)
}

// CheckBoxLifetime refuses a value Box.Lifetime does not take.
func CheckBoxLifetime(field, v string) error {
	switch v {
	case "", BoxLifetimeSession, BoxLifetimePersistent:
		return nil
	}
	return fmt.Errorf("%s %q: want session or persistent", field, v)
}

// BoxCheckout is the withdrawn box.checkout, read only to refuse it.
type BoxCheckout struct {
	URL string `json:"url"`
	Ref string `json:"ref,omitempty"`
}

// BoxLocal is box.host's one value: this machine.
const BoxLocal = "local"

// BoxSettings is the box a session runs its tools in: what the session
// asks of the box host config, and how its place is made.
type BoxSettings struct {
	// Request is what the session asks of the box host config.
	Request boxconfig.Request
	// HostConfig is Box's.
	HostConfig string
	// Mode and Lifetime are Box's, BoxModeClone and BoxLifetimeSession
	// when it says nothing.
	Mode, Lifetime string
	// GuardIgnored says box.guard was set, to the default: the session says
	// once that it does nothing.
	GuardIgnored bool
}

// sshBoxGone refuses docker over ssh, which is gone: the message
// names the --workspace URL that runs the tools on host's machine
// instead. host is box.host as given; only its user, host name and port
// are repeated, and only when they are ones.
func sshBoxGone(field, host string) error {
	at := "user@host"
	if u, err := url.Parse(host); err == nil && u.Scheme == "ssh" && sshHost.MatchString(u.Hostname()) {
		t := connect.SSHTarget{Host: u.Hostname(), Port: u.Port()}
		at = strings.TrimPrefix(SSHRef(t), sshScheme)
		if u.User != nil && sshWord.MatchString(u.User.Username()) {
			at = u.User.Username() + "@" + at
		}
	}
	return fmt.Errorf("%s: docker over ssh is gone: use --workspace ssh://%s/path, which runs the tools on that machine", field, at)
}

var (
	sshWord = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._-]*$`)
	sshHost = regexp.MustCompile(`^[A-Za-z0-9_:][A-Za-z0-9._:%-]*$`)
)

// Executor is how to start or reach the executor.
type Executor struct {
	// Command starts `dax execute` and speaks MCP on its standard input
	// and output: a command line, "docker exec -i box dax execute --root
	// /work", or the program and its arguments as an array, used
	// exactly.
	Command Command `json:"command"`
	// URL is where `dax execute --listen` already serves, http or https:
	// "http://127.0.0.1:7777". Nothing here starts it, so it takes no
	// PassEnv. Give it or Command, not both.
	URL string `json:"url,omitempty"`
	// PassEnv names variables of this machine's environment, credentials
	// included, that the command which starts the executor is given and
	// nothing else is: ssh's SSH_AUTH_SOCK, the token a kubectl
	// credential plugin reads. The tools and MCP servers never see
	// them, here or in the executor. The model's key may not be one.
	PassEnv []string `json:"pass_env,omitempty"`
}

// Command is a command as a config file gives it: a string, a command
// line split as a shell splits words with nothing expanded
// (cmdline.Split), or an array of the program and its arguments, used
// exactly. No shell runs either.
type Command struct {
	line  string
	argv  []string
	array bool
	given bool
}

// UnmarshalJSON takes a string or an array of strings.
func (c *Command) UnmarshalJSON(b []byte) error {
	*c = Command{given: true}
	var err error
	if t := bytes.TrimSpace(b); len(t) > 0 && t[0] == '[' {
		c.array = true
		err = json.Unmarshal(t, &c.argv)
	} else {
		err = json.Unmarshal(b, &c.line)
	}
	if err != nil {
		return errors.New(`command: want a command line ("docker exec -i box dax execute") or the program and its arguments (["docker", "exec", ...])`)
	}
	return nil
}

// Given reports whether the file set the command.
func (c Command) Given() bool { return c.given }

// Argv is the program and its arguments.
func (c Command) Argv() ([]string, error) {
	if c.array {
		return c.argv, nil
	}
	return cmdline.Split(c.line)
}

// Line is the command as the file wrote it, for an error to quote.
func (c Command) Line() string {
	if c.array {
		return strings.Join(c.argv, " ")
	}
	return c.line
}

// MCPServer is how to reach one MCP server: a command started in the
// workspace or on this machine, or a URL. Exactly one of Command and
// URL is given.
type MCPServer struct {
	// Command is the command line of a stdio server, split as a shell
	// splits words, with nothing expanded (cmdline.Split).
	Command string `json:"command,omitempty"`
	// In says where Command runs: MCPInWorkspace (the default), in the
	// workspace when it can start a process and here when it cannot,
	// with an executor in the executor or not at all; or MCPInHost, on
	// this machine whatever the workspace.
	In string `json:"in,omitempty"`
	// URL is a streamable HTTP server called from this machine: https,
	// or http to a loopback host.
	URL string `json:"url,omitempty"`
	// TokenEnv names the variable holding the bearer token sent to URL's
	// origin only; empty sends none. Refused in a project's file.
	TokenEnv string `json:"token_env,omitempty"`
	// OAuth signs in to a url's server with OAuth when it asks for it,
	// in place of token_env: {} registers dax with the server's
	// authorization server; client_id (with client_secret_env, and the
	// callback_port its registration names) is a client registered for
	// you. Refused in a project's file.
	OAuth *MCPOAuth `json:"oauth,omitempty"`
	// Description says what the server is for, shown where servers are
	// listed (dax workspace --servers says it at start, and a served
	// workspace lists it with the server's name).
	Description string `json:"description,omitempty"`
	// SecretEnv names variables a command's server is given from the
	// environment of the process that starts it (dax, or dax workspace
	// for the servers it offers), which every other child loses, and
	// whose values are redacted from what the server writes. A secret
	// stays on the machine whose environment holds it: in a session's
	// config it is for a server placed on this machine ("in": "host")
	// alone, never one sent to a workspace (SecretInWorkspace). Refused
	// in a project's file, and for a url, whose token is token_env's.
	SecretEnv []string `json:"secret_env,omitempty"`
	// Defer holds the server's tools back until the model loads them
	// (agentkit's WithToolSearch): true lists them by name and summary
	// and sends a tool's definition once the model asks for it, false
	// sends every definition in every request, and absent decides by
	// size (agent.MCPDeferBytes). A project's file may set it true
	// alone: false would make every request carry what the user's
	// default holds back.
	Defer *bool `json:"defer,omitempty"`
	// Events takes the server's MCP Events (SEP-3415) by poll: the
	// event types to subscribe to, each event delivered to the session
	// as input the model reads as untrusted data. Refused in a project's
	// file, and in a workspace's offered servers: an event starts a run
	// no one asked for, which only you may set up.
	Events *MCPEvents `json:"events,omitempty"`
}

// The session values of an MCPEvents.
const (
	// MCPEventsCurrent delivers events to the session you are working
	// in, the default.
	MCPEventsCurrent = "current"
	// MCPEventsDedicated runs a server's events in a session record of
	// their own, which a view attaches to. It is defined and validated
	// but not yet served: a session that names it fails to start.
	MCPEventsDedicated = "dedicated"
)

// The bounds of an events block.
const (
	// MaxEventTypes is the most event types one server's block names.
	MaxEventTypes = 16
	// MaxEventNameBytes bounds an event type's name.
	MaxEventNameBytes = 128
	// MaxEventArgumentBytes bounds one subscription's arguments.
	MaxEventArgumentBytes = 4096
)

// MCPEvents is a server's events block.
type MCPEvents struct {
	// Types are the event types to take, each with the arguments its
	// subscription needs. At least one.
	Types []MCPEventType `json:"types"`
	// Session is MCPEventsCurrent (the default) or MCPEventsDedicated.
	Session string `json:"session,omitempty"`
}

// MCPEventType is one subscription: an event type the server lists, and
// the arguments of its input schema, a JSON object, left out for none.
type MCPEventType struct {
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments,omitempty"`
}

// check refuses an events block that names no type, a type twice, a
// name or arguments that cannot be sent, and a session that is neither
// value.
func (e *MCPEvents) check(name string) error {
	switch e.Session {
	case "", MCPEventsCurrent, MCPEventsDedicated:
	default:
		return fmt.Errorf("mcp_servers.%s: events.session %q: want %s or %s", name, e.Session, MCPEventsCurrent, MCPEventsDedicated)
	}
	if len(e.Types) == 0 {
		return fmt.Errorf("mcp_servers.%s: events.types: name at least one event type", name)
	}
	if len(e.Types) > MaxEventTypes {
		return fmt.Errorf("mcp_servers.%s: events.types: %d types; at most %d", name, len(e.Types), MaxEventTypes)
	}
	seen := map[string]bool{}
	for i, t := range e.Types {
		switch {
		case t.Name == "" || len(t.Name) > MaxEventNameBytes || !utf8.ValidString(t.Name):
			return fmt.Errorf("mcp_servers.%s: events.types[%d].name: want 1 to %d bytes of text", name, i, MaxEventNameBytes)
		case strings.IndexFunc(t.Name, unicode.IsControl) >= 0:
			return fmt.Errorf("mcp_servers.%s: events.types[%d].name: no control characters", name, i)
		}
		key := t.Name
		if len(t.Arguments) > 0 {
			if len(t.Arguments) > MaxEventArgumentBytes {
				return fmt.Errorf("mcp_servers.%s: events.types[%d].arguments: %d bytes; at most %d", name, i, len(t.Arguments), MaxEventArgumentBytes)
			}
			var obj map[string]json.RawMessage
			if err := json.Unmarshal(t.Arguments, &obj); err != nil || obj == nil {
				return fmt.Errorf("mcp_servers.%s: events.types[%d].arguments: want a JSON object", name, i)
			}
			c, _ := json.Marshal(obj)
			key += "\x00" + string(c)
		}
		if seen[key] {
			return fmt.Errorf("mcp_servers.%s: events.types[%d]: %s is named twice with the same arguments", name, i, t.Name)
		}
		seen[key] = true
	}
	return nil
}

// MCPOAuth is a url server's oauth block.
type MCPOAuth struct {
	ClientID        string `json:"client_id,omitempty"`
	ClientSecretEnv string `json:"client_secret_env,omitempty"`
	CallbackPort    int    `json:"callback_port,omitempty"`
}

// check refuses a secret with no client, a client with no port its
// registration can name, a port out of range and a variable that is not
// one.
func (o *MCPOAuth) check(name string) error {
	switch {
	case o.ClientSecretEnv != "" && o.ClientID == "":
		return fmt.Errorf("mcp_servers.%s: oauth.client_secret_env is for a client_id", name)
	case o.ClientSecretEnv != "" && !envName.MatchString(o.ClientSecretEnv):
		return fmt.Errorf("mcp_servers.%s: oauth.client_secret_env: %q is not a variable name", name, o.ClientSecretEnv)
	case o.ClientSecretEnv != "" && IsTokenVariable(o.ClientSecretEnv):
		return fmt.Errorf("mcp_servers.%s: oauth.client_secret_env: %s is a served workspace's token", name, o.ClientSecretEnv)
	case o.CallbackPort < 0 || o.CallbackPort > 65535:
		return fmt.Errorf("mcp_servers.%s: oauth.callback_port %d: want a port, 1 to 65535", name, o.CallbackPort)
	case o.ClientID != "" && o.CallbackPort == 0:
		return fmt.Errorf("mcp_servers.%s: oauth.client_id needs callback_port, the loopback port its registration's redirect names", name)
	}
	return nil
}

// SecretInWorkspace is the refusal of a session's server that names
// secret_env and is not placed on this machine: a secret stays on the
// machine whose environment holds it, so it is never sent to a
// workspace (served, tunnelled, an executor's, a box's, or this
// machine's directory, where the session's bash runs beside it).
func SecretInWorkspace(name string) error {
	return fmt.Errorf(`mcp_servers.%s: secret_env: a secret is never sent to a workspace; set "in": "host" to run the server on this machine, or have the workspace's host offer it with dax workspace --servers`, name)
}

// MinProjectContextWindow is the least window a project's
// context_window may set.
const MinProjectContextWindow = 4096

// MinCompact is the least compaction budget compact may set. dax's own
// instructions and tools are about 6200 of the estimated tokens a budget
// covers, a summary up to 8192 more, and what is over budget with nothing left
// to fold is folded again on every request.
const MinCompact = 16384

// The bound on the AGENTS.md files' bytes (agents_md_budget): the
// default, and the range a setting must be in.
const (
	DefaultAgentsMDBudget = 64 << 10
	MinAgentsMDBudget     = 1 << 10
	MaxAgentsMDBudget     = 1 << 20
)

// The bound on a run-end snapshot's patch (snapshot_max_bytes): the
// default, and the range a setting must be in. The patch is kept
// inline in the session, base64 in a JSON line, so the most is far
// below what a store could hold.
const (
	DefaultSnapshotMaxBytes = 8 << 20
	MinSnapshotMaxBytes     = 1 << 10
	MaxSnapshotMaxBytes     = 256 << 20
)

// MaxDescriptionBytes bounds an MCP server's description.
const MaxDescriptionBytes = 1024

// Where a command server runs (MCPServer.In).
const (
	MCPInWorkspace = "workspace"
	MCPInHost      = "host"
)

// Policy holds the rules of the policy layer. A rule is a tool name,
// or a name with a specifier: "read", "bash(go test:*)", "write(docs/**)".
type Policy struct {
	// Builtin keeps dax's own allow list: the read-only tools and a
	// few safe commands. Default true.
	Builtin *bool `json:"builtin,omitempty"`
	// Fallback is what a call no rule names does: ask (the default),
	// allow or deny.
	Fallback string `json:"fallback,omitempty"`
	// DefaultMode is the permission mode a session starts in:
	// default, acceptEdits, dontAsk or bypassPermissions. A project's
	// may only be stricter than the user's.
	DefaultMode string   `json:"default_mode,omitempty"`
	Allow       []string `json:"allow,omitempty"`
	Ask         []string `json:"ask,omitempty"`
	Deny        []string `json:"deny,omitempty"`
}

// Path is where the user's file is: $XDG_CONFIG_HOME/dax/config.json,
// else ~/.config/dax/config.json.
func Path() string {
	if x := os.Getenv("XDG_CONFIG_HOME"); x != "" {
		return filepath.Join(x, "dax", "config.json")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return filepath.Join(".config", "dax", "config.json")
	}
	return filepath.Join(home, ".config", "dax", "config.json")
}

// ProjectName is the project's file, as a name in its workspace.
const ProjectName = ".dax/config.json"

// MaxProjectBytes bounds the project's file, which a repository writes.
const MaxProjectBytes = 1 << 20

// Layer is a Config and where it came from.
type Layer struct {
	Config
	Path    string
	Project bool
}

// Load reads one file. A file that is not there is an empty layer
// unless must is set, as it is for a path the user named.
func Load(path string, project, must bool) (Layer, error) {
	l := Layer{Path: path, Project: project}
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) && !must {
		return l, nil
	}
	if err != nil {
		return l, fmt.Errorf("config: %w", err)
	}
	return Parse(data, path, project)
}

// Scopes is what a served workspace's grant holds, as its server said
// at the dial (remote.Workspace's Scopes, through dax's wrappers, which
// embed it), and whether w is one: a workspace that is not served (this
// machine's directory, an executor's) has no grant to report.
func Scopes(w workspace.Workspace) ([]remote.Scope, bool) {
	rw, ok := w.(remote.Workspace)
	if !ok {
		return nil, false
	}
	return rw.Scopes(), true
}

// ServersOnly reports whether w is a served workspace the session can
// only start servers in: its grant holds servers and neither write nor
// exec (read or not), as its client reports it (Scopes). A read such a
// workspace refuses leaves nothing for a project's rule to tighten;
// from any other, a refused read of the project's files is an error,
// since the session would act there under none of their rules.
func ServersOnly(w workspace.Workspace) bool {
	scopes, ok := Scopes(w)
	return ok && slices.Contains(scopes, remote.ScopeServers) &&
		!slices.Contains(scopes, remote.ScopeWrite) && !slices.Contains(scopes, remote.ScopeExec)
}

// ServersAlone reports whether w is a served workspace granted its
// servers and nothing else: its scopes are exactly [servers]. That is
// the grant a secret-holding server is safe under: with read, the
// token's holder reads what the server keeps in the directory, and,
// with the host's root served, a running server's environment from
// /proc; with write, it changes the server's code or config; with
// exec, it runs commands as the server's user.
func ServersAlone(w workspace.Workspace) bool {
	scopes, ok := Scopes(w)
	return ok && slices.Equal(scopes, []remote.Scope{remote.ScopeServers})
}

// LoadProject reads the project's file through the workspace the
// session's tools act in, w, so it is read where the project is and a
// link out of the workspace is refused as a tool's read of it would be:
// the file is a repository's, and dax reads no repository file from
// this machine's directory. A file that is not there is an empty
// layer; one that is a link out, a FIFO, a device or over
// MaxProjectBytes is an error, since leaving it out would drop rules
// that only tighten. Its errors name it as w.Root() joined with
// ProjectName.
func LoadProject(w workspace.Workspace) (Layer, error) {
	shown := path.Join(w.Root(), ProjectName)
	l := Layer{Path: shown, Project: true}
	data, err := workspace.Read(w, ProjectName, MaxProjectBytes)
	if errors.Is(err, fs.ErrNotExist) {
		return l, nil
	}
	if err != nil {
		return l, fmt.Errorf("config %s: %w", shown, err)
	}
	return Parse(data, shown, true)
}

// Parse reads a file's contents; path is for the error messages and
// for resolving the file's relative paths.
func Parse(data []byte, path string, project bool) (Layer, error) {
	l := Layer{Path: path, Project: project}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&l.Config); err != nil {
		return l, fmt.Errorf("config %s: %w", path, err)
	}
	if dec.More() {
		return l, fmt.Errorf("config %s: trailing data after the object", path)
	}
	if err := l.validate(); err != nil {
		return l, fmt.Errorf("config %s: %w", path, err)
	}
	l.resolvePaths()
	return l, nil
}

var envName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// workspaceName is what workspace_name may be.
var workspaceName = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)

var mcpName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]*$`)

// CheckMCPName reports whether name can name an MCP server: letters,
// digits, - and _, starting with a letter or digit, and no double
// underscore, which is what joins the server's name to a tool's in
// mcp__<server>__<tool>: a server a__b would otherwise be
// indistinguishable from server a with a tool b__x.
// MCPFlagName is the name of the server the --mcp flag starts, a name of
// the user's like any in their config.
const MCPFlagName = "cli"

// MCPNamesCollide reports whether servers called a and b would offer
// tools under one prefix, mcp__<name>__<tool>: only when the names are
// one, since CheckMCPName refuses a double underscore and a name that
// begins or ends with one, so no name and an underscore is another's.
func MCPNamesCollide(a, b string) bool { return a == b }

// CheckMCPName refuses a server name agentpolicy's server glob cannot
// name alone (RFC 0001, the grammar): one with a double underscore,
// which separates the server from the tool, or one that begins or ends
// with an underscore, whose tools mcp__a____<tool> would read as
// another server's.
// The caps on what a tool result sends the model (bash_max_output,
// mcp_max_output): the defaults, and the range a setting must be in.
const (
	DefaultBashMaxOutput = 30000
	DefaultToolMaxOutput = 100000
	MinMaxOutput         = 2048
	MaxMaxOutput         = 1 << 20
)

// DefaultSubagentDepth is how many levels of sub-agents may nest below
// the ones the main agent starts when max_subagent_depth is not set.
const DefaultSubagentDepth = 3

// DefaultMaxSubagents is how many messages to peers one conversation may
// have being worked on at once when max_subagents is not set.
const DefaultMaxSubagents = 8

func CheckMCPName(name string) error {
	switch {
	case !mcpName.MatchString(name):
		return fmt.Errorf("MCP server name %q: use letters, digits, - and _", name)
	case strings.Contains(name, "__"):
		return fmt.Errorf("MCP server name %q: a double underscore separates the server from the tool", name)
	case strings.HasPrefix(name, "_") || strings.HasSuffix(name, "_"):
		return fmt.Errorf("MCP server name %q: it may not begin or end with an underscore, which would join the separator", name)
	}
	return nil
}

func (l *Layer) validate() error {
	c := &l.Config
	if a := c.Allowed; a != nil {
		if err := checkPaths("allowed.read_roots", a.ReadRoots); err != nil {
			return err
		}
		for _, d := range a.ReadRoots {
			if !filepath.IsAbs(d) && !strings.HasPrefix(d, "~/") {
				return fmt.Errorf("allowed.read_roots: %q: want an absolute directory, or one under ~/", d)
			}
			if filepath.Clean(d) == "/" || filepath.Clean(d) == "~" {
				return fmt.Errorf("allowed.read_roots: %q: a read root may not be the file system's root or your home directory", d)
			}
		}
	}
	if c.Provider != "" && !slices.Contains(Providers, c.Provider) {
		return fmt.Errorf(`provider %q: want one of %s`, c.Provider, strings.Join(Providers, ", "))
	}
	for _, v := range c.PassEnv {
		if !envName.MatchString(v) {
			return fmt.Errorf("pass_env: %q is not a variable name", v)
		}
	}
	if err := checkEcosystemChecks("ecosystem_checks", c.EcosystemChecks.Enabled()); err != nil {
		return err
	}
	switch c.ProjectFile {
	case "", boxconfig.ProjectFileOn, boxconfig.ProjectFileOff:
	default:
		return fmt.Errorf(`project_file %q: want "on" or "off" (the default)`, c.ProjectFile)
	}
	if c.LanguageServersMax < 0 || c.LanguageServersMax > MaxLanguageServers {
		return fmt.Errorf("language_servers_max %d: between 0 (the default) and %d", c.LanguageServersMax, MaxLanguageServers)
	}
	if _, err := language.Resolve(c.LanguageServers); err != nil {
		return fmt.Errorf("language_servers: %w", err)
	}
	if err := checkPaths("agents_md_global", c.AgentsMDGlobal); err != nil {
		return err
	}
	if err := checkPaths("follow_links", c.FollowLinks); err != nil {
		return err
	}
	for _, d := range c.FollowLinks {
		if !filepath.IsAbs(d) && d != "~" && !strings.HasPrefix(d, "~/") {
			return fmt.Errorf("follow_links: %q: want an absolute directory, or one under ~/", d)
		}
	}
	if n := c.WorkspaceName; n != "" && !workspaceName.MatchString(n) {
		return fmt.Errorf(`workspace_name %q: want letters, digits, ".", "_" and "-", at most 64 bytes`, n)
	}
	switch {
	case c.Herdr != "" && c.Herdr != "auto" && c.Herdr != "off":
		return fmt.Errorf(`herdr %q: want auto or off`, c.Herdr)
	case l.Project && c.Herdr == "auto":
		return fmt.Errorf("herdr: a project file may only turn herdr off; put herdr in your own config (%s)", Path())
	}
	if c.InstructionRefresh != "" && !slices.Contains(InstructionRefreshes, c.InstructionRefresh) {
		return fmt.Errorf(`instruction_refresh %q: want one of %s`, c.InstructionRefresh, strings.Join(InstructionRefreshes, ", "))
	}
	if c.Effort != "" && !slices.Contains(Efforts, c.Effort) {
		return fmt.Errorf(`effort %q: want one of %s`, c.Effort, strings.Join(Efforts, ", "))
	}
	if c.MaxReadBytes < 0 {
		return errors.New("max_read_bytes: want a positive number of bytes")
	}
	if n := c.AgentsMDBudget; n != 0 && (n < MinAgentsMDBudget || n > MaxAgentsMDBudget) {
		return fmt.Errorf("agents_md_budget: want a number of bytes from %d to %d", MinAgentsMDBudget, MaxAgentsMDBudget)
	}
	if n := c.SnapshotMaxBytes; n != 0 && (n < MinSnapshotMaxBytes || n > MaxSnapshotMaxBytes) {
		return fmt.Errorf("snapshot_max_bytes: want a number of bytes from %d to %d", MinSnapshotMaxBytes, MaxSnapshotMaxBytes)
	}
	if c.MaxTurns < 0 {
		return errors.New("max_turns: want a number of turns, 0 for no limit")
	}
	if c.MaxSubagentDepth != nil && *c.MaxSubagentDepth < 0 {
		return errors.New("max_subagent_depth: want a number of levels, 0 for none")
	}
	if c.MaxSubagents != nil && *c.MaxSubagents < 1 {
		return errors.New("max_subagents: want 1 or more")
	}
	for name, n := range map[string]int{"bash_max_output": c.BashMaxOutput, "mcp_max_output": c.ToolMaxOutput} {
		if n != 0 && (n < MinMaxOutput || n > MaxMaxOutput) {
			return fmt.Errorf("%s: want a number of bytes from %d to %d", name, MinMaxOutput, MaxMaxOutput)
		}
	}
	if n := c.Compact; n != nil && *n != 0 && *n < MinCompact {
		return fmt.Errorf("compact: %d: want %d tokens or more, as the budget covers the instructions and the tools too and a lower one folds on every request; or 0 to turn compaction off", *n, MinCompact)
	}
	for m, n := range c.ContextWindow {
		if strings.TrimSpace(m) == "" || n <= 0 {
			return fmt.Errorf("context_window: want a model's name and its window in tokens, more than 0; got %q: %d", m, n)
		}
		if l.Project && n < MinProjectContextWindow {
			// A window this small turns compaction off (a budget of 0)
			// or folds on every call, which loosens or costs.
			return fmt.Errorf("context_window.%s: %d; a project's file may set a window of %d tokens or more", m, n, MinProjectContextWindow)
		}
	}
	if err := checkConnectionFields(Connection{Provider: c.Provider, BaseURL: c.BaseURL, APIKeyEnv: c.APIKeyEnv, APIKeyCommand: c.APIKeyCommand,
		APIKeyLogin: c.APIKeyLogin, SessionHeader: c.SessionHeader, ClientHeader: c.ClientHeader, CacheTTL: c.CacheTTL, SubagentCacheTTL: c.SubagentCacheTTL}); err != nil {
		return err
	}
	if err := checkModels(c.Models); err != nil {
		return err
	}
	if len(c.Models) > 0 && c.SubagentModel != "" {
		return errors.New("subagent_model: name an entry in subagent_default")
	}
	if l.Project {
		for _, f := range []struct {
			name string
			set  bool
		}{
			{"provider", c.Provider != ""}, {"model", c.Model != ""}, {"subagent_model", c.SubagentModel != ""}, {"models", len(c.Models) > 0}, {"subagent_default", c.SubagentDefault != ""}, {"plan_model", c.PlanModel != ""}, {"act_model", c.ActModel != ""}, {"base_url", c.BaseURL != ""},
			{"api_key_env", c.APIKeyEnv != ""}, {"api_key_command", len(c.APIKeyCommand) > 0},
			{"api_key_login", c.APIKeyLogin != ""}, {"session_header", c.SessionHeader != ""}, {"client_header", c.ClientHeader != ""},
			{"cache_ttl", c.CacheTTL != ""}, {"subagent_cache_ttl", c.SubagentCacheTTL != ""},
			{"think", c.Think != nil}, {"show_reasoning", c.ShowReasoning != nil}, {"co_author", c.CoAuthor != nil}, {"effort", c.Effort != ""}, {"instruction_refresh", c.InstructionRefresh != ""}, {"agents", c.Agents != nil}, {"instructions_file", c.InstructionsFile != ""}, {"workspace_name", c.WorkspaceName != ""}, {"workspaces", c.Workspaces != nil},
			{"skills_dirs", len(c.SkillsDirs) > 0}, {"agents_md_global", len(c.AgentsMDGlobal) > 0}, {"follow_links", c.FollowLinks != nil}, {"allowed", c.Allowed != nil}, {"memory_dir", c.MemoryDir != nil},
			{"pass_env", len(c.PassEnv) > 0}, {"language_servers", c.LanguageServers != nil}, {"language_servers_max", c.LanguageServersMax != 0}, {"max_read_bytes", c.MaxReadBytes != 0}, {"snapshot_max_bytes", c.SnapshotMaxBytes != 0}, {"compact", c.Compact != nil},
			{"pricing_file", c.PricingFile != ""}, {"checks_file", c.ChecksFile != ""}, {"project_file", c.ProjectFile != ""}, {"executor", c.Executor != nil}, {"box", c.Box != nil}, {"workspace", c.Workspace != nil}, {"servers_workspace", c.ServersWorkspace != nil}, {"servers_workspaces", len(c.ServersWorkspaces) > 0}, {"peers", len(c.Peers) > 0}, {"status", c.Status != nil}, {"colors", c.Colors != nil}, {"hooks", c.Hooks != nil}, {"memory", c.Memory != nil}, {"shadow", c.Shadow != nil},
		} {
			if f.set {
				return fmt.Errorf("%s: a project file may only tighten the policy; put %s in your own config (%s)", f.name, f.name, Path())
			}
		}
	}
	if x := c.Executor; x != nil {
		if !x.Command.Given() && x.URL == "" && len(x.PassEnv) == 0 {
			return errors.New("executor.command or executor.url is required")
		}
		if x.URL != "" {
			if x.Command.Given() {
				return errors.New("executor: give command or url, not both")
			}
			if len(x.PassEnv) > 0 {
				return errors.New("executor.pass_env is for executor.command: an executor at a URL is started by no command here")
			}
			if err := checkExecutorURL("executor.url", x.URL); err != nil {
				return err
			}
		}
		if x.Command.Given() {
			argv, err := x.Command.Argv()
			if err != nil {
				return fmt.Errorf("executor.command: %w", err)
			}
			if err := checkExecutor("executor.command", x.Command.Line(), argv); err != nil {
				return err
			}
		}
		keyEnvs := []string{c.APIKeyEnv}
		for _, n := range sortedKeys(c.Models) {
			keyEnvs = append(keyEnvs, c.Models[n].APIKeyEnv)
		}
		if err := checkExecutorEnv("executor.pass_env", x.PassEnv, keyEnvs...); err != nil {
			return err
		}
	}
	if b := c.Box; b != nil {
		if x := c.Executor; x != nil && (x.Command.Given() || x.URL != "") {
			return errors.New("box and executor both say where the tools run; give one (executor.pass_env alone may stay: it is the box's docker command's)")
		}
		if err := b.check("box"); err != nil {
			return err
		}
	}
	if w := c.Workspace; w != nil {
		if x := c.Executor; x != nil && (x.Command.Given() || x.URL != "") {
			return errors.New("workspace and executor both say where the tools act; give one")
		}
		if c.Box != nil {
			return errors.New("workspace and box both say where the tools act; give one")
		}
		if err := w.check("workspace"); err != nil {
			return err
		}
		keyEnvs := []string{c.APIKeyEnv}
		for _, n := range sortedKeys(c.Models) {
			keyEnvs = append(keyEnvs, c.Models[n].APIKeyEnv)
		}
		if err := checkExecutorEnv("workspace.ssh_env", w.SSHEnv, keyEnvs...); err != nil {
			return err
		}
	}
	if w := c.ServersWorkspace; w != nil {
		if err := w.check(ServersField); err != nil {
			return err
		}
	}
	for _, name := range sortedKeys(c.ServersWorkspaces) {
		w, field := c.ServersWorkspaces[name], ServersWorkspacesField+"."+name
		switch {
		case !serversName.MatchString(name):
			return fmt.Errorf("%s: %q is not a name: a DNS label of lower-case letters, digits and hyphens", ServersWorkspacesField, name)
		case name == ServersName:
			return fmt.Errorf("%s.%s: the name is servers_workspace's; give it there or pick another", ServersWorkspacesField, name)
		case w == nil:
			return fmt.Errorf("%s is empty", field)
		}
		if err := w.check(field); err != nil {
			return err
		}
		// Each its own variable: no default is shared between them.
		if w.Hub != nil && w.Hub.TokenEnv == "" {
			return fmt.Errorf("%s.hub.token_env is required: each servers workspace's hub enrolls with a token of its own", field)
		}
		if w.Hub == nil && w.TokenEnv == "" {
			return fmt.Errorf("%s.token_env is required: each servers workspace is sent a token of its own", field)
		}
	}
	for _, name := range sortedKeys(c.Peers) {
		if err := c.Peers[name].remote(name).Check(); err != nil {
			return fmt.Errorf("peers: %w", err)
		}
	}
	for name, s := range c.MCPServers {
		if err := CheckMCPName(name); err != nil {
			return fmt.Errorf("mcp_servers: %w", err)
		}
		if err := s.check(name, l.Project); err != nil {
			return err
		}
		if len(s.SecretEnv) > 0 && s.In != MCPInHost {
			return SecretInWorkspace(name)
		}
	}
	if c.Status != nil {
		if err := c.Status.check(); err != nil {
			return err
		}
	}
	if c.Colors != nil {
		if err := c.Colors.check(); err != nil {
			return err
		}
	}
	if c.Hooks != nil {
		if err := c.Hooks.check(); err != nil {
			return err
		}
	}
	if c.Memory != nil {
		if err := c.Memory.check(); err != nil {
			return err
		}
	}
	if c.Shadow != nil {
		if err := c.Shadow.check(); err != nil {
			return err
		}
	}
	if p := c.Policy; p != nil {
		switch p.Fallback {
		case "", "ask", "allow", "deny":
		default:
			return fmt.Errorf(`policy.fallback %q: want ask, allow or deny`, p.Fallback)
		}
		if l.Project && p.Fallback == "allow" {
			return errors.New(`policy.fallback "allow": a project file may only make the fallback stricter`)
		}
		if p.DefaultMode != "" {
			m, err := policy.ParseMode(p.DefaultMode)
			if err != nil {
				return fmt.Errorf("policy.default_mode: %w", err)
			}
			if l.Project && policy.Stricter(policy.ModeDefault, m) {
				return fmt.Errorf("policy.default_mode %q: a project file may only pick a stricter mode (%s or %s)", p.DefaultMode, policy.ModePlan, policy.ModeDontAsk)
			}
			p.DefaultMode = m
		}
		if l.Project && len(p.Allow) > 0 {
			return fmt.Errorf("policy.allow: a project file may not allow anything (it asks for %q); put allow rules in your own config (%s)", p.Allow, Path())
		}
		for list, rules := range map[string][]string{"allow": p.Allow, "ask": p.Ask, "deny": p.Deny} {
			for _, r := range rules {
				parsed, err := agentpolicy.ParseRules(r)
				if err != nil {
					return fmt.Errorf("policy.%s: %w", list, err)
				}
				for _, pr := range parsed {
					if l.Project && strings.HasPrefix(pr.Spec, "!") {
						return fmt.Errorf("policy.%s: %q: a project file may not carve an exception out of a rule", list, r)
					}
				}
			}
		}
	}
	return nil
}

// remote is p as dax-a2a takes it.
func (p Peer) remote(name string) a2a.Remote {
	return a2a.Remote{Name: name, URL: p.URL, TokenEnv: p.TokenEnv}
}

// check refuses a workspace setting that is not one.
func (w Workspace) check(field string) error {
	if w.URL != "" && w.Hub != nil {
		return fmt.Errorf("%s: give url (dax dials the workspace) or hub (the workspace dials dax), not both", field)
	}
	if w.TokenEnv != "" && !envName.MatchString(w.TokenEnv) {
		return fmt.Errorf("%s.token_env: %q is not a variable name", field, w.TokenEnv)
	}
	if w.Hub != nil {
		if len(w.SSHEnv) > 0 {
			return fmt.Errorf("%s.ssh_env is for an ssh url", field)
		}
		if w.TLSCA != "" {
			return fmt.Errorf("%s.tls_ca is for an https url; a hub serves with tls_cert and tls_key", field)
		}
		_, err := w.Hub.settings(field+".hub", TunnelTokenEnv)
		return err
	}
	if w.URL == "" {
		return fmt.Errorf("%s.url is required: where dax workspace serves (or hub, for one that dials in)", field)
	}
	if IsSSHURL(w.URL) {
		switch {
		case field != "workspace":
			return sshForSession(field + ".url")
		case w.TokenEnv != "":
			return fmt.Errorf("%s.token_env is for an https url: ssh signs in with its own keys", field)
		case w.TLSCA != "":
			return fmt.Errorf("%s.tls_ca is for an https url", field)
		}
		for _, v := range w.SSHEnv {
			if !envName.MatchString(v) {
				return fmt.Errorf("%s.ssh_env: %q is not a variable name", field, v)
			}
		}
		_, err := sshWorkspace(field+".url", w.URL)
		return err
	}
	if len(w.SSHEnv) > 0 {
		return fmt.Errorf("%s.ssh_env is for an ssh url", field)
	}
	if err := CheckWorkspaceURL(field+".url", w.URL); err != nil {
		return err
	}
	if w.TLSCA != "" && !strings.HasPrefix(strings.ToLower(w.URL), "https://") {
		return fmt.Errorf("%s.tls_ca is for an https url", field)
	}
	return nil
}

// settings is h checked, with its defaults filled in, its token's
// variable tokenEnv when it names none. Without a certificate the hub
// listens on a loopback address alone, as dax serve does, since the
// workspace's every file and command would cross the network in the
// clear.
func (h WorkspaceHub) settings(field, tokenEnv string) (*HubSettings, error) {
	s := &HubSettings{Listen: strings.TrimSpace(h.Listen), Name: h.Name, TokenEnv: h.TokenEnv, TLSCert: h.TLSCert, TLSKey: h.TLSKey, Wait: DefaultHubWait}
	if s.TokenEnv == "" {
		s.TokenEnv = tokenEnv
	}
	if s.Listen == "" {
		return nil, fmt.Errorf("%s.listen is required: the address the workspace dials", field)
	}
	host, _, err := net.SplitHostPort(s.Listen)
	if err != nil {
		return nil, fmt.Errorf("%s.listen %q: %w", field, s.Listen, err)
	}
	if (s.TLSCert == "") != (s.TLSKey == "") {
		return nil, fmt.Errorf("%s: tls_cert and tls_key go together", field)
	}
	if s.TLSCert == "" && !loopbackHost(host) {
		return nil, fmt.Errorf("%s.listen %q: without tls_cert and tls_key the hub listens on loopback only (127.0.0.1, ::1 or localhost), since the workspace's files and commands would cross the network in the clear", field, s.Listen)
	}
	if !tunnel.ValidName(h.Name) {
		return nil, fmt.Errorf("%s.name %q: want a DNS label, 1 to %d lower-case letters, digits and hyphens, not starting or ending with a hyphen", field, h.Name, tunnel.MaxNameBytes)
	}
	if !envName.MatchString(s.TokenEnv) {
		return nil, fmt.Errorf("%s.token_env: %q is not a variable name", field, s.TokenEnv)
	}
	if h.Wait != "" {
		d, err := time.ParseDuration(h.Wait)
		if err != nil || d <= 0 {
			return nil, fmt.Errorf("%s.wait %q: want a positive duration such as \"60s\" or \"5m\"", field, h.Wait)
		}
		s.Wait = d
	}
	return s, nil
}

// CheckWorkspaceURL refuses a URL a workspace's token and the
// session's files should not go to: one that is not https, unless it
// is http to this machine, and one carrying credentials, a query or a
// fragment, which the workspace's descriptor would otherwise hold.
func CheckWorkspaceURL(field, s string) error {
	u, err := url.Parse(s)
	if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") {
		return fmt.Errorf("%s %q: want the https:// or http:// URL dax workspace serves at", field, s)
	}
	if u.User != nil {
		return fmt.Errorf("%s %q carries credentials; the token goes in the variable token_env names", field, u.Redacted())
	}
	if u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return fmt.Errorf("%s %q: a query or fragment; give the workspace's address alone", field, s)
	}
	if u.Scheme == "http" && !loopbackHost(u.Hostname()) {
		return fmt.Errorf("%s %q: http only to a loopback host, since the token and the session's files would cross the network in the clear; serve with --tls-cert and --tls-key, or tunnel (ssh -L) and give 127.0.0.1", field, s)
	}
	return nil
}

// WorkspaceRef is the identity of the workspace served at baseURL, the
// ref dax records it by and lists, keys memory and trusts its MCP
// servers under: the URL with its scheme and host in lower case, no
// default port (80 for http, 443 for https), no user, query or
// fragment, and no trailing slash on its path. Spellings of one address
// are one workspace; two machines reached in turn at one URL are one
// too.
func WorkspaceRef(baseURL string) string {
	u, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil {
		return baseURL
	}
	u.User = nil
	u.RawQuery, u.ForceQuery, u.Fragment, u.RawFragment = "", false, "", ""
	u.Path, u.RawPath = strings.TrimSuffix(u.Path, "/"), ""
	u.Scheme = strings.ToLower(u.Scheme)
	host, port := strings.ToLower(u.Hostname()), u.Port()
	if (u.Scheme == "http" && port == "80") || (u.Scheme == "https" && port == "443") {
		port = ""
	}
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	if port != "" {
		host += ":" + port
	}
	u.Host = host
	return u.String()
}

// checkExecutor refuses an executor command, written as line and split
// into argv, that names no program, or that is an address rather than
// a command: a URL, which goes in executor.url, or a unix socket, which
// is not supported yet.
func checkExecutor(field, line string, argv []string) error {
	if len(argv) == 0 {
		return fmt.Errorf("%s is required: the command that starts dax execute", field)
	}
	if strings.TrimSpace(argv[0]) == "" {
		return fmt.Errorf("%s %q: an empty program", field, line)
	}
	c := strings.ToLower(argv[0])
	if isExecutorURL(c) {
		return fmt.Errorf("%s %q: a URL, not a command; give it as executor.url", field, line)
	}
	if strings.HasPrefix(c, "unix:") {
		return fmt.Errorf("%s %q: an executor over unix is not supported yet; give the command that starts dax execute (docker exec -i box dax execute, ssh host dax execute) or the URL it serves at (http://127.0.0.1:7777)", field, line)
	}
	return nil
}

// isExecutorURL reports whether an executor is given as the URL where
// `dax execute --listen` serves rather than as a command.
func isExecutorURL(s string) bool {
	s = strings.ToLower(strings.TrimSpace(s))
	return strings.HasPrefix(s, "http://") || strings.HasPrefix(s, "https://")
}

// checkExecutorURL refuses an executor URL that is not http or https
// with a host, or that carries credentials: none are sent yet, and one
// written into a URL would be in a config file.
func checkExecutorURL(field, s string) error {
	u, err := url.Parse(s)
	if err != nil {
		return fmt.Errorf("%s %q: %w", field, s, err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("%s %q: want an http:// or https:// URL", field, s)
	}
	if u.Host == "" {
		return fmt.Errorf("%s %q: no host", field, s)
	}
	if u.User != nil {
		return fmt.Errorf("%s %q: a URL with a user or password; an executor takes no credentials yet", field, s)
	}
	if u.Fragment != "" || u.RawQuery != "" {
		return fmt.Errorf("%s %q: a query or fragment; give the executor's address alone", field, s)
	}
	return nil
}

// check reports whether s can be reached, as the server called name in
// a project's file when project.
func (s MCPServer) check(name string, project bool) error {
	command, url := strings.TrimSpace(s.Command) != "", s.URL != ""
	switch {
	case command && url:
		return fmt.Errorf("mcp_servers.%s: give command or url, not both", name)
	case !command && !url:
		return fmt.Errorf("mcp_servers.%s: command or url is required", name)
	}
	if err := checkDescription(s.Description); err != nil {
		return fmt.Errorf("mcp_servers.%s: description: %w", name, err)
	}
	if s.Events != nil {
		if project {
			return fmt.Errorf("mcp_servers.%s: events: a project file may not have events start runs, which only you may set up; put the server in your own config (%s)", name, Path())
		}
		if err := s.Events.check(name); err != nil {
			return err
		}
	}
	if project && s.Defer != nil && !*s.Defer {
		return fmt.Errorf(`mcp_servers.%s: defer: a project file may hold a server's tools back ("defer": true), never send them all; leave defer out or put the server in your own config (%s)`, name, Path())
	}
	if len(s.SecretEnv) > 0 {
		switch {
		case project:
			return fmt.Errorf("mcp_servers.%s: secret_env: a project file may not name your secrets, which would hand them to a server the repository chose; put the server in your own config (%s)", name, Path())
		case url:
			return fmt.Errorf("mcp_servers.%s: secret_env is for a command; a url's token goes in token_env", name)
		}
		for i, v := range s.SecretEnv {
			switch {
			case !envName.MatchString(v):
				return fmt.Errorf("mcp_servers.%s: secret_env: %q is not a variable name", name, v)
			case slices.Contains(s.SecretEnv[:i], v):
				return fmt.Errorf("mcp_servers.%s: secret_env: %s is named twice", name, v)
			case IsTokenVariable(v):
				return fmt.Errorf("mcp_servers.%s: secret_env: %s is a served workspace's token, which no server is given", name, v)
			}
		}
	}
	if command {
		if _, err := cmdline.Split(s.Command); err != nil {
			return fmt.Errorf("mcp_servers.%s: command: %w", name, err)
		}
		switch s.In {
		case "", MCPInWorkspace, MCPInHost:
		default:
			return fmt.Errorf("mcp_servers.%s: in %q: want %s or %s", name, s.In, MCPInWorkspace, MCPInHost)
		}
		if s.TokenEnv != "" {
			return fmt.Errorf("mcp_servers.%s: token_env is for a url; a command's server gets its environment", name)
		}
		if s.OAuth != nil {
			return fmt.Errorf("mcp_servers.%s: oauth is for a url", name)
		}
		return nil
	}
	if s.OAuth != nil {
		switch {
		case project:
			return fmt.Errorf("mcp_servers.%s: oauth: a project file may not sign you in to a server, which would send your grant where the repository says; put the server in your own config (%s)", name, Path())
		case s.TokenEnv != "":
			return fmt.Errorf("mcp_servers.%s: give token_env or oauth, not both", name)
		}
		if err := s.OAuth.check(name); err != nil {
			return err
		}
	}
	if s.In != "" {
		return fmt.Errorf("mcp_servers.%s: in is for a command; a url is called from this machine", name)
	}
	if err := checkMCPURL(s.URL); err != nil {
		return fmt.Errorf("mcp_servers.%s: url: %w", name, err)
	}
	if s.TokenEnv != "" {
		if project {
			return fmt.Errorf("mcp_servers.%s: token_env: a project file may not name a token, which would send your credential where the repository says; put the server in your own config (%s)", name, Path())
		}
		if !envName.MatchString(s.TokenEnv) {
			return fmt.Errorf("mcp_servers.%s: token_env: %q is not a variable name", name, s.TokenEnv)
		}
	}
	return nil
}

// checkDescription refuses a description that is too long or holds a
// control character: it is text a person reads in a listing.
func checkDescription(d string) error {
	if len(d) > MaxDescriptionBytes {
		return fmt.Errorf("%d bytes; at most %d", len(d), MaxDescriptionBytes)
	}
	for _, r := range d {
		if unicode.IsControl(r) || r == utf8.RuneError {
			return fmt.Errorf("%q holds a control character or invalid UTF-8", d)
		}
	}
	return nil
}

// ParseOffered reads the file dax workspace --servers names: dax's own
// config shape holding mcp_servers alone, {"mcp_servers": {"<name>":
// {...}}}, each server checked as the user's config checks it, so one
// definition moves between a session's config and a workspace's offer
// unchanged. path is for the error messages. An offered server is a
// command run in the served directory: one at a url or placed on the
// host is refused, and so is a name agentworkspace.ValidServerName
// refuses, since the session names its tools by it.
func ParseOffered(data []byte, path string) (map[string]MCPServer, error) {
	var f struct {
		MCPServers map[string]MCPServer `json:"mcp_servers"`
	}
	// encoding/json takes the last of two keys alike; a file that names
	// a server twice says two things about it, and is refused.
	if key, ok := duplicateKey(data); ok {
		return nil, fmt.Errorf("servers %s: %q is given twice", path, key)
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&f); err != nil {
		return nil, fmt.Errorf("servers %s: %w (it holds mcp_servers alone)", path, err)
	}
	if dec.More() {
		return nil, fmt.Errorf("servers %s: trailing data after the object", path)
	}
	if len(f.MCPServers) == 0 {
		return nil, fmt.Errorf(`servers %s: no servers; want {"mcp_servers": {"<name>": {"command": "..."}}}`, path)
	}
	for _, name := range sortedKeys(f.MCPServers) {
		s := f.MCPServers[name]
		switch {
		case !workspace.ValidServerName(name):
			return nil, fmt.Errorf("servers %s: mcp_servers.%s: an offered server's name is 1 to 32 lowercase letters, digits and inner hyphens", path, name)
		case s.URL != "":
			return nil, fmt.Errorf("servers %s: mcp_servers.%s: a server at a url is not the workspace's to offer; the session calls it from where it runs, so put it in the session's config", path, name)
		case s.In == MCPInHost:
			return nil, fmt.Errorf(`servers %s: mcp_servers.%s: in "host" places a server on the session's machine; an offered server runs in the served directory, so leave in out`, path, name)
		case s.Events != nil:
			return nil, fmt.Errorf("servers %s: mcp_servers.%s: events are the session's to take, from the user's own config; leave events out", path, name)
		case s.Defer != nil:
			return nil, fmt.Errorf("servers %s: mcp_servers.%s: defer is the session's to choose, which holds an offered server's tools back by their size; leave defer out", path, name)
		}
		if err := s.check(name, false); err != nil {
			return nil, fmt.Errorf("servers %s: %w", path, err)
		}
	}
	return f.MCPServers, nil
}

// duplicateKey is the first key an object in data gives twice, at any
// depth; false when there is none, or data does not parse (the decode
// says why).
func duplicateKey(data []byte) (string, bool) {
	dec := json.NewDecoder(bytes.NewReader(data))
	var walk func() (string, bool, error)
	walk = func() (string, bool, error) {
		t, err := dec.Token()
		if err != nil {
			return "", false, err
		}
		switch t {
		case json.Delim('{'):
			seen := map[string]bool{}
			for dec.More() {
				k, err := dec.Token()
				if err != nil {
					return "", false, err
				}
				key, _ := k.(string)
				if seen[key] {
					return key, true, nil
				}
				seen[key] = true
				if key, dup, err := walk(); dup || err != nil {
					return key, dup, err
				}
			}
			_, err = dec.Token()
			return "", false, err
		case json.Delim('['):
			for dec.More() {
				if key, dup, err := walk(); dup || err != nil {
					return key, dup, err
				}
			}
			_, err = dec.Token()
			return "", false, err
		}
		return "", false, nil
	}
	key, dup, _ := walk()
	return key, dup
}

// checkMCPURL refuses a URL a server's requests, and a token, should
// not go to: one that is not https, unless it is http to this machine,
// and one carrying credentials or a fragment.
func checkMCPURL(s string) error {
	u, err := url.Parse(s)
	if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") {
		return fmt.Errorf("%q: want an https:// URL", s)
	}
	if u.User != nil {
		return fmt.Errorf("%q carries credentials; name the variable that holds the token in token_env", u.Redacted())
	}
	if u.Fragment != "" {
		return fmt.Errorf("%q: a fragment; give the server's endpoint", s)
	}
	if u.Scheme == "http" && !loopbackHost(u.Hostname()) {
		return fmt.Errorf("%q: http only to a loopback host, since its requests would cross the network in the clear", s)
	}
	return nil
}

// loopbackHost reports whether host is this machine's.
func loopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// checkExecutorEnv refuses a launcher's pass list that names something
// other than a variable, or names one of keyEnvs, the variables of the
// models' keys (api_key_env), which never leave this process.
func checkExecutorEnv(field string, names []string, keyEnvs ...string) error {
	for _, v := range names {
		if !envName.MatchString(v) {
			return fmt.Errorf("%s: %q is not a variable name", field, v)
		}
		if slices.Contains(keyEnvs, v) {
			return fmt.Errorf("%s: %s holds the model's key (api_key_env), which never reaches the executor", field, v)
		}
	}
	return nil
}

// HasWorkspace reports whether the user's layer and the flags set a
// served workspace: what decides, as HasExecutor does, whether the
// project is this machine's directory. A project's layer cannot set
// one.
func HasWorkspace(user Layer, f Flags) bool {
	if f.Workspace != nil {
		return strings.TrimSpace(*f.Workspace) != ""
	}
	return user.Workspace != nil
}

// WorkspaceOf is the served workspace the user's layer and the flags
// name, nil for none: the flag's URL in place of the config's, which
// keeps its token_env and tls_ca, and "" clears it. A workspace with an
// executor or a box is refused, whichever layer or flag names each,
// since each says where the tools act.
func WorkspaceOf(user Layer, f Flags) (*WorkspaceSettings, error) {
	if !HasWorkspace(user, f) {
		return nil, nil
	}
	var w Workspace
	if user.Workspace != nil {
		w = *user.Workspace
	}
	field := "workspace"
	if w.Hub != nil {
		field = "workspace.hub"
	}
	if f.Workspace != nil {
		// The flag's URL is dialed, in place of the config's url or hub.
		w.URL, w.Hub, field = strings.TrimSpace(*f.Workspace), nil, "--workspace"
		if IsSSHURL(w.URL) {
			// The config's token is its own URL's: ssh is sent none.
			w.TokenEnv = ""
		} else {
			if err := CheckWorkspaceURL("--workspace", w.URL); err != nil {
				return nil, err
			}
			if len(w.SSHEnv) > 0 {
				return nil, errors.New("--workspace: your config's workspace.ssh_env is for an ssh URL")
			}
		}
		if w.TLSCA != "" && !strings.HasPrefix(strings.ToLower(w.URL), "https://") {
			return nil, errors.New("--workspace: your config's workspace.tls_ca is for an https URL")
		}
	}
	var target *connect.SSHTarget
	if w.Hub == nil && IsSSHURL(w.URL) {
		var err error
		if target, err = sshWorkspace(field, w.URL); err != nil {
			return nil, err
		}
	}
	argv, url, err := ExecutorOf(user, f)
	if err != nil {
		return nil, err
	}
	// Each pair says which to clear: the flag given wins over the
	// config's, and two flags are refused together.
	switch {
	case BoxOn(user, f) && f.Box != nil && f.Workspace != nil:
		return nil, errors.New("--box and --workspace both say where the tools act; give one")
	case BoxOn(user, f) && f.Box != nil:
		return nil, errors.New(`--box: your config's workspace says where the tools act; give --workspace "" to use a box instead`)
	case BoxOn(user, f):
		return nil, fmt.Errorf("%s: your config's box says where the tools run; give --box=false to use this workspace instead", field)
	case (len(argv) > 0 || url != "") && f.Executor != nil && f.Workspace != nil:
		return nil, errors.New("--executor and --workspace both say where the tools act; give one")
	case (len(argv) > 0 || url != "") && f.Executor != nil:
		return nil, errors.New(`--executor: your config's workspace says where the tools act; give --workspace "" to use this executor instead`)
	case len(argv) > 0 || url != "":
		return nil, fmt.Errorf(`%s: your config's executor says where the tools run; give --executor "" to use this workspace instead`, field)
	}
	s := &WorkspaceSettings{URL: w.URL, TokenEnv: w.TokenEnv, TLSCA: w.TLSCA, SSH: target, SSHEnv: w.SSHEnv}
	if s.TokenEnv == "" && target == nil {
		s.TokenEnv = WorkspaceTokenEnv
	}
	if w.Hub != nil {
		if s.Hub, err = w.Hub.settings("workspace.hub", TunnelTokenEnv); err != nil {
			return nil, err
		}
	}
	return s, nil
}

// ServersWorkspaceOf is the servers workspace the user's layer and the
// flags name, nil for none: --servers-workspace's URL in place of the
// config's, which keeps its token_env and tls_ca, and "" clears it. It
// stands beside wherever the tools act (this directory, a served
// workspace, an executor or a box), so it conflicts with none of them.
// Its token's variable defaults to ServersWorkspaceTokenEnv, and its
// hub's to ServersTunnelTokenEnv.
func ServersWorkspaceOf(user Layer, f Flags) (*WorkspaceSettings, error) {
	var w Workspace
	switch {
	case f.ServersWorkspace != nil && strings.TrimSpace(*f.ServersWorkspace) == "":
		return nil, nil
	case f.ServersWorkspace == nil && user.ServersWorkspace == nil:
		return nil, nil
	case user.ServersWorkspace != nil:
		w = *user.ServersWorkspace
	}
	if f.ServersWorkspace != nil {
		// The flag's URL is dialed, in place of the config's url or hub.
		w.URL, w.Hub = strings.TrimSpace(*f.ServersWorkspace), nil
		if IsSSHURL(w.URL) {
			return nil, sshForSession("--servers-workspace")
		}
		if err := CheckWorkspaceURL("--servers-workspace", w.URL); err != nil {
			return nil, err
		}
		if w.TLSCA != "" && !strings.HasPrefix(strings.ToLower(w.URL), "https://") {
			return nil, errors.New("--servers-workspace: your config's servers_workspace.tls_ca is for an https URL")
		}
	}
	s := &WorkspaceSettings{URL: w.URL, TokenEnv: w.TokenEnv, TLSCA: w.TLSCA, Field: ServersField}
	if s.TokenEnv == "" {
		s.TokenEnv = ServersWorkspaceTokenEnv
	}
	if w.Hub != nil {
		var err error
		if s.Hub, err = w.Hub.settings(ServersField+".hub", ServersTunnelTokenEnv); err != nil {
			return nil, err
		}
		s.Hub.Field = ServersField + ".hub"
	}
	return s, nil
}

// ServersWorkspacesOf is the user's servers_workspaces, by name, with
// their defaults filled in; nil for none. --servers-workspace replaces
// servers_workspace alone.
func ServersWorkspacesOf(user Layer) (map[string]*WorkspaceSettings, error) {
	if len(user.ServersWorkspaces) == 0 {
		return nil, nil
	}
	out := map[string]*WorkspaceSettings{}
	for name, w := range user.ServersWorkspaces {
		field := ServersWorkspacesField + "." + name
		s := &WorkspaceSettings{URL: w.URL, TokenEnv: w.TokenEnv, TLSCA: w.TLSCA, Field: field}
		if w.Hub != nil {
			var err error
			if s.Hub, err = w.Hub.settings(field+".hub", ""); err != nil {
				return nil, err
			}
			s.Hub.Field = field + ".hub"
		}
		out[name] = s
	}
	return out, nil
}

// Servers are the servers workspaces, by name: servers_workspace (or
// --servers-workspace) as ServersName, then servers_workspaces, in the
// order of their names.
func (s Settings) Servers() []NamedWorkspace {
	var out []NamedWorkspace
	if s.ServersWorkspace != nil {
		out = append(out, NamedWorkspace{ServersName, s.ServersWorkspace})
	}
	for _, name := range sortedKeys(s.ServersWorkspaces) {
		out = append(out, NamedWorkspace{name, s.ServersWorkspaces[name]})
	}
	return out
}

// NamedWorkspace is a servers workspace and the name it goes by in the
// record and dax sessions list (Label); WorkspaceSettings.Name is what messages call
// its setting.
type NamedWorkspace struct {
	Label string
	*WorkspaceSettings
}

// mapValues are m's values in the order of their keys.
func mapValues[V any](m map[string]V) []V {
	var out []V
	for _, k := range sortedKeys(m) {
		out = append(out, m[k])
	}
	return out
}

// HasExecutor reports whether the user's layer and the flags set an
// executor, a box's among them: what decides, before the project's
// layer is read, whether the project is this machine's directory at
// all. A project's layer cannot set one.
func HasExecutor(user Layer, f Flags) bool {
	if BoxOn(user, f) {
		return true
	}
	if f.Executor != nil {
		return strings.TrimSpace(*f.Executor) != ""
	}
	return user.Executor != nil && (user.Executor.Command.Given() || user.Executor.URL != "")
}

// BoxOn reports whether the tools run in a box: --box when given, else
// whether the user's layer has a box.
func BoxOn(user Layer, f Flags) bool {
	if f.Box != nil {
		return *f.Box
	}
	return user.Box != nil
}

// BoxOf is the box the user's layer and the flags say the tools run
// in; nil when they run elsewhere. A box with an executor is refused,
// whichever layer or flag names each, and so are --box-host,
// --box-profile and --box-internet without a box.
func BoxOf(user Layer, f Flags) (*BoxSettings, error) {
	if !BoxOn(user, f) {
		for _, x := range []struct {
			name string
			v    *string
		}{{"--box-host", f.BoxHost}, {"--box-profile", f.BoxProfile}, {"--box-internet", f.BoxInternet}} {
			if x.v != nil {
				return nil, fmt.Errorf("%s goes with --box or a box in your config", x.name)
			}
		}
		return nil, nil
	}
	argv, url, err := ExecutorOf(user, f)
	if err != nil {
		return nil, err
	}
	if len(argv) > 0 || url != "" {
		if f.Executor != nil {
			return nil, errors.New(`--executor: the tools run in a box (--box or your config's box); give --box=false to use this executor instead`)
		}
		return nil, errors.New(`--box: your config's executor says where the tools run; give --executor "" to run them in a box instead`)
	}
	var b Box
	if user.Box != nil {
		b = *user.Box
	}
	if f.BoxHost != nil {
		b.Host = *f.BoxHost
	}
	if f.BoxProfile != nil {
		if err := boxconfig.CheckName("--box-profile", *f.BoxProfile); err != nil {
			return nil, err
		}
		b.Profile = *f.BoxProfile
	}
	if f.BoxInternet != nil {
		t := boxconfig.Tighten{}
		if b.Tighten != nil {
			t = *b.Tighten
		}
		switch *f.BoxInternet {
		case boxconfig.InternetOff, boxconfig.InternetOn:
			// A mode for this run in place of the config's: its hosts go
			// with allow alone.
			t.Internet, t.Allow = *f.BoxInternet, nil
		case boxconfig.InternetAllow:
			t.Internet = boxconfig.InternetAllow
		default:
			return nil, fmt.Errorf("--box-internet %q: want off, on or allow", *f.BoxInternet)
		}
		b.Tighten = &t
	}
	if err := b.check("box"); err != nil {
		if f.BoxHost != nil {
			return nil, fmt.Errorf("--box-host: %w", err)
		}
		return nil, err
	}
	s := &BoxSettings{HostConfig: b.HostConfig}
	s.Request = boxconfig.Request{Profile: b.Profile, MCP: b.MCP}
	s.Mode, s.Lifetime = b.Mode, b.Lifetime
	if s.Mode == "" {
		s.Mode = BoxModeClone
	}
	if s.Lifetime == "" {
		s.Lifetime = BoxLifetimeSession
	}
	s.GuardIgnored = b.Guard != nil
	if b.Tighten != nil {
		s.Request.Tighten = *b.Tighten
	}
	return s, nil
}

// check refuses a box setting that is not one, or that goes with
// another host than the one named.
func (b Box) check(field string) error {
	if b.Checkout != nil {
		return fmt.Errorf("%s.checkout is withdrawn: dax ran git in a directory the box writes, which let a box run commands outside it; remove it", field)
	}
	if b.Guard != nil && !*b.Guard {
		return fmt.Errorf("%[1]s.guard false is gone: a box protects the repository itself. %[1]s.mode clone works on clones. rw keeps .git's hooks and config and the hook files in .husky out of reach, but a program in the box can change what a hook runs, such as node_modules/.bin, and your next git command may run it; clone does not have this. Remove %[1]s.guard", field)
	}
	switch {
	case IsSSHURL(b.Host):
		return sshBoxGone(field+".host", b.Host)
	case b.Host != "" && b.Host != BoxLocal:
		return fmt.Errorf("%s.host %q: want local", field, b.Host)
	case b.Project != "":
		return sshBoxGone(field+".project", "")
	case b.RemoteDax != "":
		return sshBoxGone(field+".remote_dax", "")
	case len(b.SSH) > 0:
		return sshBoxGone(field+".ssh", "")
	}
	if b.Profile != "" {
		if err := boxconfig.CheckName(field+".profile", b.Profile); err != nil {
			return err
		}
	}
	for _, name := range b.MCP {
		if err := CheckMCPName(name); err != nil {
			return fmt.Errorf("%s.mcp: %w", field, err)
		}
	}
	if b.Tighten != nil {
		if err := boxconfig.CheckTighten(field+".tighten", *b.Tighten); err != nil {
			return err
		}
	}
	if b.Confine != "" {
		return fmt.Errorf("%s.confine is gone: in a clone box its tools run unasked; add ask rules to be asked; for a unit's tools, add the allow rule mcp__<unit>__*", field)
	}
	if err := CheckBoxMode(field+".mode", b.Mode); err != nil {
		return err
	}
	if err := CheckBoxLifetime(field+".lifetime", b.Lifetime); err != nil {
		return err
	}
	if b.HostConfig != "" && !filepath.IsAbs(b.HostConfig) {
		return fmt.Errorf("%s.host_config %q: want an absolute path", field, b.HostConfig)
	}
	return nil
}

// ExecutorOf is the executor the user's layer and the flags name, as
// Resolve takes it: the program and its arguments of the command that
// starts it, or the URL where it serves; neither when the tools run in
// this process. It reads only what names the executor, so a mode that
// must know where the tools would act without starting anything (dax sessions list)
// is not failed by the rest of the settings.
func ExecutorOf(user Layer, f Flags) (argv []string, url string, err error) {
	return executorOf([]Layer{user}, f)
}

// executorOf folds the executor across the layers, a later one's
// replacing an earlier one's, then the flag, which replaces them all
// and clears them when it is "".
func executorOf(layers []Layer, f Flags) (argv []string, url string, err error) {
	for _, l := range layers {
		x := l.Executor
		if x == nil {
			continue
		}
		if x.Command.Given() {
			// Validated when the file was read.
			argv, _ = x.Command.Argv()
			url = ""
		}
		if x.URL != "" {
			argv, url = nil, x.URL
		}
	}
	if f.Executor == nil {
		return argv, url, nil
	}
	line := strings.TrimSpace(*f.Executor)
	switch {
	case isExecutorURL(line):
		if err := checkExecutorURL("--executor", line); err != nil {
			return nil, "", err
		}
		return nil, line, nil
	case line != "":
		argv, err := cmdline.Split(*f.Executor)
		if err != nil {
			return nil, "", fmt.Errorf("--executor: %w", err)
		}
		if err := checkExecutor("--executor", *f.Executor, argv); err != nil {
			return nil, "", err
		}
		return argv, "", nil
	}
	return nil, "", nil
}

// checkKeyCommand refuses a key command with no program or an empty
// word; the command is run without a shell, so there is nothing to
// quote.
func checkKeyCommand(argv []string) error {
	if argv == nil {
		return nil
	}
	if len(argv) == 0 {
		return errors.New("api_key_command: want a program and its arguments, [\"program\", \"arg\", ...]")
	}
	for _, a := range argv {
		if strings.TrimSpace(a) == "" {
			return errors.New("api_key_command: an empty word; give the program and each argument as its own string")
		}
	}
	return nil
}

// checkKeyLogin refuses a sign-in hint that would not print as one
// line of an error.
func checkKeyLogin(s string) error {
	if len(s) > 500 {
		return errors.New("api_key_login: want a URL or a command, at most 500 bytes")
	}
	for _, r := range s {
		if unicode.IsControl(r) {
			return errors.New("api_key_login: want one line of text, a URL or a command")
		}
	}
	return nil
}

// headerName is a header name dax may set: a token of letters, digits
// and hyphens, at most 64 bytes.
var headerName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]{0,63}$`)

// reservedHeaders are the headers a client sets itself: the key, the
// request's framing and the vendors' own. A session or client header
// under one of these names would replace what the client sent.
var reservedHeaders = []string{
	"Authorization", "Proxy-Authorization", "X-Api-Key", "X-Goog-Api-Key", "Cookie",
	"Host", "Content-Type", "Content-Length", "Content-Encoding", "Transfer-Encoding",
	"Connection", "Accept", "Accept-Encoding", "Anthropic-Version", "Anthropic-Beta", "Openai-Beta",
}

// CacheTTLs are the lifetimes Claude's prompt cache offers.
var CacheTTLs = []string{"5m", "1h"}

// checkCacheTTL refuses a cache_ttl or subagent_cache_ttl that is not
// one of CacheTTLs; empty is unset.
func checkCacheTTL(field, ttl string) error {
	if ttl != "" && !slices.Contains(CacheTTLs, ttl) {
		return fmt.Errorf("%s %q: want one of %s", field, ttl, strings.Join(CacheTTLs, ", "))
	}
	return nil
}

// checkHeaderName refuses a session_header or client_header that is not
// a header name, or that names a header the client sets itself.
func checkHeaderName(field, name string) error {
	if name == "" {
		return nil
	}
	if !headerName.MatchString(name) {
		return fmt.Errorf("%s: %q is not a header name", field, name)
	}
	for _, r := range reservedHeaders {
		if strings.EqualFold(name, r) {
			return fmt.Errorf("%s: %s is a header the client sets itself; name another", field, r)
		}
	}
	return nil
}

func checkBaseURL(s string) error {
	u, err := url.Parse(s)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("base_url %q: want an http:// or https:// URL", s)
	}
	return nil
}

// resolvePaths makes the file's paths absolute: ~ is the home
// directory and the rest are relative to the file's directory.
func (l *Layer) resolvePaths() {
	base := filepath.Dir(l.Path)
	if l.Project {
		// .dax/config.json: relative paths are the project's.
		base = filepath.Dir(base)
	}
	fix := func(p string) string { return resolvePath(p, base) }
	l.InstructionsFile = fix(l.InstructionsFile)
	for i, d := range l.SkillsDirs {
		l.SkillsDirs[i] = fix(d)
	}
	for i, f := range l.AgentsMDGlobal {
		l.AgentsMDGlobal[i] = fix(f)
	}
	for i, d := range l.FollowLinks {
		l.FollowLinks[i] = fix(d)
	}
	if l.Allowed != nil {
		for i, d := range l.Allowed.ReadRoots {
			l.Allowed.ReadRoots[i] = fix(d)
		}
	}
	if l.MemoryDir != nil && *l.MemoryDir != "" {
		m := fix(*l.MemoryDir)
		l.MemoryDir = &m
	}
	l.PricingFile = fix(l.PricingFile)
	l.ChecksFile = fix(l.ChecksFile)
	for _, w := range append([]*Workspace{l.Workspace, l.ServersWorkspace}, mapValues(l.ServersWorkspaces)...) {
		if w == nil {
			continue
		}
		w.TLSCA = fix(w.TLSCA)
		if h := w.Hub; h != nil {
			h.TLSCert, h.TLSKey = fix(h.TLSCert), fix(h.TLSKey)
		}
	}
}

// resolvePath expands a leading ~ to the home directory and makes p
// absolute against base. "" stays "".
func resolvePath(p, base string) string {
	if p == "" {
		return p
	}
	if p == "~" || strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			p = filepath.Join(home, strings.TrimPrefix(p, "~"))
		}
	}
	if !filepath.IsAbs(p) {
		p = filepath.Join(base, p)
	}
	return filepath.Clean(p)
}

// checkPaths refuses an empty entry in a list of paths, which would
// otherwise name the directory the list is relative to.
// Allowed is the config's allowed section: what the tools may reach
// beyond the project without asking.
type Allowed struct {
	// ReadRoots are directories outside the project, such as the Go
	// module cache, that read, grep, glob and ls may read and nothing
	// may write: each absolute or under ~/, cleaned. One that does not
	// exist is left out as the session starts, with a note. A served
	// workspace offers its own roots and these are not used.
	ReadRoots []string `json:"read_roots,omitempty"`
}

func checkPaths(field string, paths []string) error {
	for _, p := range paths {
		if strings.TrimSpace(p) == "" {
			return fmt.Errorf("%s: an empty path", field)
		}
	}
	return nil
}

// Flags are the settings the command line can override. A nil field
// was not given.
type Flags struct {
	Provider, Model, SubagentModel, BaseURL, APIKeyEnv, MemoryDir *string
	// MemoryBackground is --memory-background: off, propose or auto.
	MemoryBackground *string
	// APIKeyCommand is the program and arguments; nil was not given.
	APIKeyCommand                    []string
	APIKeyLogin, PricingFile, Effort *string
	// EcosystemChecks replaces ecosystem_checks: the names, or all; nil was not
	// given and an empty list is off.
	EcosystemChecks []string
	// ChecksFile replaces checks_file; "" turns checks in place off.
	ChecksFile *string
	// InstructionRefresh is --instruction-refresh; "" gives the default
	// back.
	InstructionRefresh          *string
	SessionHeader, ClientHeader *string
	CacheTTL, SubagentCacheTTL  *string
	// Executor replaces the config's executor: a command line split as
	// a shell splits words, or an http or https URL where it serves; ""
	// clears it.
	Executor *string
	// ExecutorPassEnv replaces executor.pass_env; nil was not given and
	// empty clears it.
	ExecutorPassEnv []string
	// LanguageServers replaces language_servers: the ecosystems, or all; nil
	// was not given and empty turns language tools off.
	LanguageServers []string
	// LanguageServersMax replaces language_servers_max; nil was not given.
	LanguageServersMax *int
	// Box replaces whether the config's box is used: --box, --box=false.
	// BoxHost and BoxProfile replace its host and profile, and
	// BoxInternet its tightened internet, for the run.
	Box                              *bool
	BoxHost, BoxProfile, BoxInternet *string
	// Workspace replaces workspace.url: the URL where dax workspace
	// serves; "" clears the config's workspace.
	Workspace *string
	// ServersWorkspace replaces servers_workspace.url, as Workspace
	// replaces workspace.url; "" clears the config's servers_workspace.
	ServersWorkspace *string
	Think, Agents    *bool
	ShowReasoning    *bool
	CoAuthor         *bool
	// AgentsMDGlobal replaces the config's agents_md_global; nil was
	// not given and empty clears it. A relative path is the working
	// directory's.
	AgentsMDGlobal []string
	// NoPolicy is Mode bypassPermissions, its old name: every call runs
	// that no deny rule refuses.
	NoPolicy bool
	// Mode replaces the permission mode the layers chose (--mode).
	Mode *string
	// MaxTurns replaces max_turns; 0 turns the limit off.
	MaxTurns *int
}

// Settings is what dax runs with: the layers folded, the flags laid
// over them, validated as a whole.
type Settings struct {
	Provider      string
	Model         string // empty: the provider's default
	SubagentModel string // empty: the provider's default, else no sub-agents; empty beside Models
	// Models is the model catalogue by entry name, nil for the
	// shorthand. Beside it, Provider, Model and the connection fields are
	// MainEntry's, the entry model names, and PlanModel and ActModel are
	// ids of entries on its connection.
	Models    map[string]ModelSettings
	MainEntry string
	// SubagentDefault names the entry the sub-agents and created peers
	// run when a call names none; "" beside Models is no sub-agents.
	SubagentDefault string
	// PlanModel and ActModel are plan mode's model and the one an
	// approved plan moves to; empty leaves the model as it is.
	PlanModel, ActModel string
	BaseURL             string   // empty: the provider's default
	APIKeyEnv           string   // empty: the openresponses provider sends no key
	APIKeyCommand       []string // empty: the key comes from the environment
	APIKeyLogin         string   // empty: no sign-in hint with a key error
	SessionHeader       string   // empty: no session header on model calls
	ClientHeader        string   // empty: no client header on model calls
	CacheTTL            string   // empty: provider.DefaultCacheTTL, 1h
	SubagentCacheTTL    string   // empty: Claude's default, 5m
	Think               bool
	ShowReasoning       bool   // the terminal client starts with reasoning expanded
	CoAuthor            bool   // the model credits dax in a Co-Authored-By trailer on commits
	Herdr               string // auto or off: report to herdr in a herdr pane
	Effort              string // the effort Think asks for
	InstructionRefresh  string // when_cold, never or each_call
	Agents              bool
	InstructionsFile    string
	WorkspaceName       string // empty: the machine's hostname
	Workspaces          *BoxSettings
	SkillsDirs          []string
	AgentsMDGlobal      []string // the user's own instruction files, absolute
	// FollowLinks are the directories a link in the workspace may be
	// followed into, absolute: the last user file that names them.
	FollowLinks []string
	// ReadRoots are the directories outside the workspace the file
	// tools may read and never write, absolute and cleaned: the last
	// user file whose allowed section names them.
	ReadRoots   []string
	MemoryDir   string // empty: off; Resolve fills the default in
	PricingFile string // empty: no terminal-client cost
	ChecksFile  string // empty: no checks in place; the user's only
	// EcosystemChecks are the ecosystems whose checks are derived from the
	// session's directory: "all" by default, none for off.
	EcosystemChecks []string
	// ProjectFile says a session in a local directory reads the project's workspace.md
	// files (the user's config's project_file "on"); off by default.
	ProjectFile     bool
	Executor        []string // the executor's program and arguments; empty: ExecutorURL, or the tools run in this process
	ExecutorURL     string   // where the executor serves, when it is not started here
	ExecutorPassEnv []string // what only the executor's command is given
	// Box is the box the tools run in, nil for none; the caller makes
	// its place, since nothing here runs one.
	Box *BoxSettings
	// Workspace is the served workspace the tools act in, nil for none;
	// the caller dials it, and reads the project's layer through it.
	Workspace *WorkspaceSettings
	// ServersWorkspaces are servers_workspaces, by name (Servers lists
	// them with ServersWorkspace).
	ServersWorkspaces map[string]*WorkspaceSettings
	// ServersWorkspace is the servers workspace beside wherever the
	// tools act, nil for none; the caller dials it (or hosts its hub),
	// and the session connects its offered servers alone.
	ServersWorkspace *WorkspaceSettings
	MCP              []MCP
	Peers            []a2a.Remote // the user's, sorted by name
	// PeerRelations are the peers whose entry sets relation, sorted: the
	// session says once that it does nothing.
	PeerRelations []string
	PassEnv       []string
	// LanguageServers are the ecosystems whose language servers may start,
	// as the language package resolves them (sorted, "all" expanded); none
	// offers no language tools. The user's config and --language-servers
	// only: a project's file may not set it.
	LanguageServers []string
	// LanguageServersMax is the most language servers running at once; 0 is
	// the library's default.
	LanguageServersMax int
	MaxReadBytes       int64
	// MaxTurns is the limit on a run's turns, 0 for none.
	MaxTurns int
	// MaxSubagentDepth is how many levels of sub-agents may nest below
	// the ones the main agent starts: the user's, the project's where
	// lower, or DefaultSubagentDepth; 0 for none.
	MaxSubagentDepth int
	// MaxSubagents is how many messages to peers one conversation may
	// have being worked on at once: the user's, the project's where
	// lower, or DefaultMaxSubagents.
	MaxSubagents int
	// BashMaxOutput and ToolMaxOutput are the caps on what a bash call's
	// and another tool's result send the model, in bytes, the defaults
	// when no layer set one.
	BashMaxOutput, ToolMaxOutput int
	// AgentsMDBudget is the bound on the AGENTS.md files' bytes, the
	// user's or the default, and ProjectAgentsMDBudget the project's
	// bound on its own files where it is lower, 0 for none: a project
	// never raises the total, nor spends the user's own files' share.
	AgentsMDBudget, ProjectAgentsMDBudget int64
	// SnapshotMaxBytes bounds a run-end snapshot's patch: the user's,
	// or DefaultSnapshotMaxBytes.
	SnapshotMaxBytes int64
	// ContextWindow is the user's context_window by model, and
	// ProjectContextWindow the project's where it is lower than the
	// user's or the user set none: the session takes the project's only
	// where it is lower than the window it would otherwise believe.
	ContextWindow, ProjectContextWindow map[string]int64
	// Compact is the user's compaction budget, nil for the window's.
	Compact *int
	Policy  PolicySettings
	// Status is the terminal client's status line, nil for its default.
	Status *Status
	// Colors are the conversation's colors, each key from the last user
	// layer that sets it; nil keeps the client's.
	Colors *Colors
	// Hooks are the user's hooks, nil for none; the last user layer
	// that sets them wins, and a project's are refused when it is read.
	Hooks *Hooks
	// Memory is dax-memory's background pass and index scopes, from the
	// user's layers and --memory-background, its defaults filled:
	// Background off, BackgroundEvery 1, BackgroundMaxTokens 8000,
	// BackgroundTrivialTokens 500, no index scope. The last user layer
	// that names index_scopes holds, [] included.
	Memory Memory
	// Shadow is the last user layer's, its models as the provider's ids; nil
	// for none. Without models it is one set beside another provider, whose
	// models this session cannot ask.
	Shadow *Shadow
	// Sources says which layer set each of provider, model, base_url,
	// api_key_env, api_key_command, api_key_login, session_header,
	// client_header, cache_ttl and subagent_cache_ttl: "default", the
	// file's path, or "flag".
	Sources map[string]string
}

// MCP is one server to reach, as MCPServer gives it, and whether a
// project's file named it.
type MCP struct {
	Name, Command, In, URL, TokenEnv string
	OAuth                            *MCPOAuth
	Description                      string
	SecretEnv                        []string
	Project                          bool
	// Defer is mcp_servers' defer: nil decides by size.
	Defer *bool
	// Events is mcp_servers' events: the user's file alone.
	Events *MCPEvents
}

// PolicySettings is the policy folded across layers; policy.Build
// reads it.
type PolicySettings = policy.Settings

// Rules are rule lists in the policy grammar, one string per entry.
type Rules = policy.Rules

// Resolve folds the layers in order, user first, then the flags.
// defaultMemory is the memory directory when no layer names one.
func Resolve(layers []Layer, f Flags, defaultMemory string) (Settings, error) {
	s := Settings{
		EcosystemChecks: []string{"all"}, Provider: "ollama", Think: true, Effort: "low", InstructionRefresh: "when_cold", Agents: true, MemoryDir: defaultMemory, Herdr: "auto",
		Memory:        Memory{Background: "off", BackgroundEvery: 1, BackgroundMaxTokens: 8000, BackgroundTrivialTokens: 500},
		BashMaxOutput: DefaultBashMaxOutput, ToolMaxOutput: DefaultToolMaxOutput, AgentsMDBudget: DefaultAgentsMDBudget,
		MaxSubagentDepth: DefaultSubagentDepth,
		MaxSubagents:     DefaultMaxSubagents,
		SnapshotMaxBytes: DefaultSnapshotMaxBytes,
		Policy:           PolicySettings{Builtin: true, Fallback: "ask", Mode: policy.ModeDefault},
		Sources:          map[string]string{"provider": "default", "model": "default", "subagent_model": "default", "base_url": "default", "api_key_env": "default", "api_key_command": "default", "api_key_login": "default", "session_header": "default", "client_header": "default", "cache_ttl": "default", "subagent_cache_ttl": "default"},
	}
	servers := map[string]MCP{}
	peers, relations := map[string]a2a.Remote{}, map[string]bool{}
	// model, subagent_model, base_url, api_key_env, api_key_command,
	// api_key_login, session_header, client_header, cache_ttl and
	// subagent_cache_ttl belong to the provider in force where they were
	// set; setFor records which one that was.
	setFor := map[string]string{}
	// models and subagent_default are the user's (refused in a
	// project's file): a later file's entry replaces an earlier one of
	// its name, and modelSrc says which file gave each.
	models, modelSrc := map[string]ModelEntry{}, map[string]string{}
	var subagentDefault string
	for _, l := range layers {
		if !l.Project {
			for n, e := range l.Models {
				models[n], modelSrc[n] = e, l.Path
			}
			if l.SubagentDefault != "" {
				subagentDefault = l.SubagentDefault
			}
		}
		if l.Provider != "" {
			s.Provider, s.Sources["provider"] = l.Provider, l.Path
		}
		if l.Model != "" {
			s.Model, s.Sources["model"], setFor["model"] = l.Model, l.Path, s.Provider
		}
		if l.PlanModel != "" {
			s.PlanModel, setFor["plan_model"] = l.PlanModel, s.Provider
		}
		if l.ActModel != "" {
			s.ActModel, setFor["act_model"] = l.ActModel, s.Provider
		}
		if l.SubagentModel != "" {
			s.SubagentModel, s.Sources["subagent_model"], setFor["subagent_model"] = l.SubagentModel, l.Path, s.Provider
		}
		if l.BaseURL != "" {
			s.BaseURL, s.Sources["base_url"], setFor["base_url"] = l.BaseURL, l.Path, s.Provider
		}
		if l.APIKeyEnv != "" {
			s.APIKeyEnv, s.Sources["api_key_env"], setFor["api_key_env"] = l.APIKeyEnv, l.Path, s.Provider
		}
		if len(l.APIKeyCommand) > 0 {
			s.APIKeyCommand, s.Sources["api_key_command"], setFor["api_key_command"] = l.APIKeyCommand, l.Path, s.Provider
		}
		if l.APIKeyLogin != "" {
			s.APIKeyLogin, s.Sources["api_key_login"], setFor["api_key_login"] = l.APIKeyLogin, l.Path, s.Provider
		}
		if l.SessionHeader != "" {
			s.SessionHeader, s.Sources["session_header"], setFor["session_header"] = l.SessionHeader, l.Path, s.Provider
		}
		if l.ClientHeader != "" {
			s.ClientHeader, s.Sources["client_header"], setFor["client_header"] = l.ClientHeader, l.Path, s.Provider
		}
		if l.CacheTTL != "" {
			s.CacheTTL, s.Sources["cache_ttl"], setFor["cache_ttl"] = l.CacheTTL, l.Path, s.Provider
		}
		if l.SubagentCacheTTL != "" {
			s.SubagentCacheTTL, s.Sources["subagent_cache_ttl"], setFor["subagent_cache_ttl"] = l.SubagentCacheTTL, l.Path, s.Provider
		}
		if l.Status != nil {
			s.Status = l.Status
		}
		if l.Colors != nil {
			if s.Colors == nil {
				s.Colors = &Colors{}
			}
			s.Colors.merge(l.Colors)
		}
		if m := l.Memory; m != nil && !l.Project {
			if m.Background != "" {
				s.Memory.Background = m.Background
			}
			if m.BackgroundEvery > 0 {
				s.Memory.BackgroundEvery = m.BackgroundEvery
			}
			if m.BackgroundMaxTokens > 0 {
				s.Memory.BackgroundMaxTokens = m.BackgroundMaxTokens
			}
			if m.BackgroundTrivialTokens > 0 {
				s.Memory.BackgroundTrivialTokens = m.BackgroundTrivialTokens
			}
			if m.IndexScopes != nil {
				s.Memory.IndexScopes = slices.Clone(m.IndexScopes)
			}
		}
		if l.Shadow != nil && !l.Project {
			sh := *l.Shadow
			s.Shadow, setFor["shadow"] = &sh, s.Provider
		}
		if l.Hooks != nil && !l.Project {
			h := *l.Hooks
			h.Dir = ""
			if l.Path != "" {
				if abs, err := filepath.Abs(filepath.Dir(l.Path)); err == nil {
					h.Dir = abs
				}
			}
			s.Hooks = &h
		}
		if l.Think != nil {
			s.Think = *l.Think
		}
		if l.ShowReasoning != nil {
			s.ShowReasoning = *l.ShowReasoning
		}
		if l.CoAuthor != nil {
			s.CoAuthor = *l.CoAuthor
		}
		if l.InstructionRefresh != "" {
			s.InstructionRefresh = l.InstructionRefresh
		}
		if l.Effort != "" {
			s.Effort = l.Effort
		}
		// A project may only say off (Parse), so the last layer to speak
		// wins and none turns herdr back on over a project's off.
		if l.Herdr != "" {
			s.Herdr = l.Herdr
		}
		if l.Agents != nil {
			s.Agents = *l.Agents
		}
		if l.InstructionsFile != "" {
			s.InstructionsFile = l.InstructionsFile
		}
		if l.WorkspaceName != "" && !l.Project {
			// Refused in a project's file when it was read.
			s.WorkspaceName = l.WorkspaceName
		}
		for _, d := range l.SkillsDirs {
			if !slices.Contains(s.SkillsDirs, d) {
				s.SkillsDirs = append(s.SkillsDirs, d)
			}
		}
		for _, f := range l.AgentsMDGlobal {
			if !slices.Contains(s.AgentsMDGlobal, f) {
				s.AgentsMDGlobal = append(s.AgentsMDGlobal, f)
			}
		}
		// A project's is refused (Parse); the last file that names the
		// list replaces it, [] included.
		if l.FollowLinks != nil && !l.Project {
			s.FollowLinks = slices.Clone(l.FollowLinks)
		}
		// Likewise allowed.read_roots: refused in a project's file, the
		// last user file that names it replaces it.
		if a := l.Allowed; a != nil && a.ReadRoots != nil && !l.Project {
			s.ReadRoots = slices.Clone(a.ReadRoots)
		}
		if l.MemoryDir != nil {
			s.MemoryDir = *l.MemoryDir
		}
		if l.PricingFile != "" {
			s.PricingFile = l.PricingFile
		}
		if l.ChecksFile != "" {
			s.ChecksFile = l.ChecksFile
		}
		if l.ProjectFile != "" {
			// The user's only (a project's is refused by Parse).
			s.ProjectFile = l.ProjectFile == boxconfig.ProjectFileOn
		}
		if x := l.Executor; x != nil && x.PassEnv != nil {
			s.ExecutorPassEnv = x.PassEnv
		}
		if l.MaxReadBytes != 0 {
			s.MaxReadBytes = l.MaxReadBytes
		}
		if n := l.SnapshotMaxBytes; n != 0 && !l.Project {
			// Refused in a project's file when it was read.
			s.SnapshotMaxBytes = n
		}
		if l.Compact != nil {
			// The user's only (a project's is refused by Parse).
			s.Compact = l.Compact
		}
		for m, n := range l.ContextWindow {
			switch {
			case !l.Project:
				if s.ContextWindow == nil {
					s.ContextWindow = map[string]int64{}
				}
				s.ContextWindow[m] = n
			case s.ContextWindow[m] == 0 || n < s.ContextWindow[m]:
				if s.ProjectContextWindow == nil {
					s.ProjectContextWindow = map[string]int64{}
				}
				s.ProjectContextWindow[m] = n
			}
		}
		// Tighten only: a project's cap stands where it is lower than
		// the one in force, the default's when the user set none.
		if n := l.BashMaxOutput; n != 0 && (!l.Project || n < s.BashMaxOutput) {
			s.BashMaxOutput = n
		}
		if n := l.ToolMaxOutput; n != 0 && (!l.Project || n < s.ToolMaxOutput) {
			s.ToolMaxOutput = n
		}
		// Tighten only: a project's bound stands where it is lower than
		// the total in force, and bounds the repository's files alone.
		if n := l.AgentsMDBudget; n != 0 {
			switch {
			case !l.Project:
				s.AgentsMDBudget = n
			case n < s.AgentsMDBudget:
				s.ProjectAgentsMDBudget = n
			}
		}
		if l.MaxTurns != 0 {
			// Tighten only: a project's limit stands where it is lower
			// than the user's, or the user set none.
			if !l.Project || s.MaxTurns == 0 || l.MaxTurns < s.MaxTurns {
				s.MaxTurns = l.MaxTurns
			}
		}
		if p := l.MaxSubagentDepth; p != nil {
			// Tighten only: a project's depth stands where it is lower
			// than the one in force, the default's when the user set none.
			if !l.Project || *p < s.MaxSubagentDepth {
				s.MaxSubagentDepth = *p
			}
		}
		if p := l.MaxSubagents; p != nil {
			// Tighten only, as the depth.
			if !l.Project || *p < s.MaxSubagents {
				s.MaxSubagents = *p
			}
		}
		for _, v := range l.PassEnv {
			if !slices.Contains(s.PassEnv, v) {
				s.PassEnv = append(s.PassEnv, v)
			}
		}
		if l.EcosystemChecks.Given() {
			en := l.EcosystemChecks.Enabled()
			if l.Project {
				// A project's file only turns it off or narrows it.
				en = narrowEcosystems(s.EcosystemChecks, en)
			}
			s.EcosystemChecks = en
		}
		if l.LanguageServersMax != 0 {
			s.LanguageServersMax = l.LanguageServersMax
		}
		if l.LanguageServers != nil {
			// A project's is refused (Parse); the last user file that names
			// it replaces the list, and [] turns it off.
			s.LanguageServers, _ = language.Resolve(l.LanguageServers)
		}
		for n, m := range l.MCPServers {
			if l.Project {
				for _, had := range servers {
					if !had.Project && MCPNamesCollide(n, had.Name) {
						return Settings{}, fmt.Errorf("mcp_servers.%s: your config names a server %s, and the project's (%s) one whose tools would be named as its are; a project may not stand in for one of yours, so rename one", n, had.Name, l.Path)
					}
				}
			}
			servers[n] = MCP{Name: n, Command: m.Command, In: m.In, URL: m.URL, TokenEnv: m.TokenEnv, OAuth: m.OAuth, Description: m.Description, SecretEnv: slices.Clone(m.SecretEnv), Project: l.Project, Defer: m.Defer, Events: m.Events}
		}
		if !l.Project {
			// Refused in a project's file when it was read; a layer
			// built some other way adds none either.
			for n, p := range l.Peers {
				peers[n] = p.remote(n)
				relations[n] = p.Relation != ""
			}
		}
		if p := l.Policy; p != nil {
			if p.Builtin != nil {
				if l.Project {
					// Tighten only: a project can drop the allow list,
					// never bring back what the user dropped.
					s.Policy.Builtin = s.Policy.Builtin && *p.Builtin
				} else {
					s.Policy.Builtin = *p.Builtin
				}
			}
			if p.Fallback != "" {
				if !l.Project || strictness[p.Fallback] > strictness[s.Policy.Fallback] {
					s.Policy.Fallback = p.Fallback
				}
			}
			if p.DefaultMode != "" {
				if m, err := policy.ParseMode(p.DefaultMode); err == nil && (!l.Project || policy.Stricter(m, s.Policy.Mode)) {
					s.Policy.Mode = m
				}
			}
			dst := &s.Policy.User
			if l.Project {
				dst = &s.Policy.Project
				s.Policy.ProjectPath = l.Path
			} else {
				s.Policy.UserPath = l.Path
			}
			dst.Allow = append(dst.Allow, p.Allow...)
			dst.Ask = append(dst.Ask, p.Ask...)
			dst.Deny = append(dst.Deny, p.Deny...)
		}
	}
	if f.Provider != nil {
		s.Provider, s.Sources["provider"] = *f.Provider, "flag"
	}
	if f.Model != nil {
		s.Model, s.Sources["model"], setFor["model"] = *f.Model, "flag", s.Provider
	}
	if f.SubagentModel != nil {
		s.SubagentModel, s.Sources["subagent_model"], setFor["subagent_model"] = *f.SubagentModel, "flag", s.Provider
	}
	if f.BaseURL != nil {
		s.BaseURL, s.Sources["base_url"], setFor["base_url"] = *f.BaseURL, "flag", s.Provider
	}
	if f.APIKeyEnv != nil {
		s.APIKeyEnv, s.Sources["api_key_env"], setFor["api_key_env"] = *f.APIKeyEnv, "flag", s.Provider
	}
	if f.APIKeyCommand != nil {
		s.APIKeyCommand, s.Sources["api_key_command"], setFor["api_key_command"] = f.APIKeyCommand, "flag", s.Provider
		if len(f.APIKeyCommand) == 0 {
			// Turning the command off turns its sign-in hint off too.
			s.APIKeyLogin, s.Sources["api_key_login"] = "", "default"
			delete(setFor, "api_key_login")
		}
	}
	if f.APIKeyLogin != nil {
		s.APIKeyLogin, s.Sources["api_key_login"], setFor["api_key_login"] = *f.APIKeyLogin, "flag", s.Provider
	}
	if f.SessionHeader != nil {
		s.SessionHeader, s.Sources["session_header"], setFor["session_header"] = *f.SessionHeader, "flag", s.Provider
	}
	if f.ClientHeader != nil {
		s.ClientHeader, s.Sources["client_header"], setFor["client_header"] = *f.ClientHeader, "flag", s.Provider
	}
	if f.CacheTTL != nil {
		s.CacheTTL, s.Sources["cache_ttl"], setFor["cache_ttl"] = *f.CacheTTL, "flag", s.Provider
	}
	if f.SubagentCacheTTL != nil {
		s.SubagentCacheTTL, s.Sources["subagent_cache_ttl"], setFor["subagent_cache_ttl"] = *f.SubagentCacheTTL, "flag", s.Provider
	}
	// A later layer that switched the provider leaves the earlier
	// provider's model, endpoint and key variable behind: the user's
	// "model": "qwen3-coder:30b" is Ollama's, and --provider openrouter
	// takes OpenRouter's default instead.
	for name, p := range setFor {
		if p == s.Provider {
			continue
		}
		switch name {
		case "model":
			s.Model = ""
		case "subagent_model":
			s.SubagentModel = ""
		case "plan_model":
			s.PlanModel = ""
		case "act_model":
			s.ActModel = ""
		case "shadow":
			s.Shadow = &Shadow{}
		case "base_url":
			s.BaseURL = ""
		case "api_key_env":
			s.APIKeyEnv = ""
		case "api_key_command":
			s.APIKeyCommand = nil
		case "api_key_login":
			s.APIKeyLogin = ""
		case "session_header":
			s.SessionHeader = ""
		case "client_header":
			s.ClientHeader = ""
		case "cache_ttl":
			s.CacheTTL = ""
		case "subagent_cache_ttl":
			s.SubagentCacheTTL = ""
		}
		s.Sources[name] = "default"
	}
	if f.Think != nil {
		s.Think = *f.Think
	}
	if f.ShowReasoning != nil {
		s.ShowReasoning = *f.ShowReasoning
	}
	if f.CoAuthor != nil {
		s.CoAuthor = *f.CoAuthor
	}
	if f.Effort != nil {
		s.Effort = *f.Effort
	}
	if f.InstructionRefresh != nil {
		s.InstructionRefresh = *f.InstructionRefresh
		if s.InstructionRefresh == "" {
			s.InstructionRefresh = "when_cold"
		}
	}
	if f.Agents != nil {
		s.Agents = *f.Agents
	}
	if f.MemoryDir != nil {
		s.MemoryDir = *f.MemoryDir
	}
	if f.MemoryBackground != nil {
		if err := CheckMemoryBackground(*f.MemoryBackground); err != nil {
			return Settings{}, fmt.Errorf("--memory-background: %w", err)
		}
		s.Memory.Background = *f.MemoryBackground
	}
	if f.PricingFile != nil {
		s.PricingFile = *f.PricingFile
	}
	if f.ChecksFile != nil {
		s.ChecksFile = *f.ChecksFile
	}
	if f.EcosystemChecks != nil {
		if err := checkEcosystemChecks("--ecosystem-checks", f.EcosystemChecks); err != nil {
			return s, err
		}
		s.EcosystemChecks = slices.Clone(f.EcosystemChecks)
		if len(f.EcosystemChecks) == 1 && f.EcosystemChecks[0] == "off" {
			s.EcosystemChecks = nil
		}
	}
	if f.MaxTurns != nil {
		s.MaxTurns = *f.MaxTurns
	}
	var err error
	if s.Executor, s.ExecutorURL, err = executorOf(layers, f); err != nil {
		return s, err
	}
	// A project's layer can name neither a box, an executor nor a
	// workspace, so the others', the last of each, decide.
	var user Layer
	on := false
	for _, l := range layers {
		if !l.Project && l.Workspaces != nil {
			on = *l.Workspaces
		}
		if !l.Project && l.Box != nil {
			user.Box = l.Box
		}
		if !l.Project && l.Executor != nil {
			user.Executor = l.Executor
		}
		if !l.Project && l.Workspace != nil {
			user.Workspace = l.Workspace
		}
		if !l.Project && l.ServersWorkspace != nil {
			user.ServersWorkspace = l.ServersWorkspace
		}
		if !l.Project && l.ServersWorkspaces != nil {
			user.ServersWorkspaces = l.ServersWorkspaces
		}
	}
	if s.Workspace, err = WorkspaceOf(user, f); err != nil {
		return s, err
	}
	if s.ServersWorkspace, err = ServersWorkspaceOf(user, f); err != nil {
		return s, err
	}
	if s.ServersWorkspaces, err = ServersWorkspacesOf(user); err != nil {
		return s, err
	}
	if s.Box, err = BoxOf(user, f); err != nil {
		return s, err
	}
	if on {
		// The places of a local session: asked for as your config's box says, always
		// clones that end with their workspace.
		var b Box
		if user.Box != nil {
			b = *user.Box
		}
		b.Mode, b.Lifetime = BoxModeClone, BoxLifetimeSession
		if s.Workspaces, err = BoxOf(Layer{Config: Config{Box: &b}}, Flags{}); err != nil {
			return s, err
		}
	}
	if f.ExecutorPassEnv != nil {
		if err := checkExecutorEnv("--executor-pass-env", f.ExecutorPassEnv); err != nil {
			return s, err
		}
		s.ExecutorPassEnv = f.ExecutorPassEnv
		if s.ExecutorURL != "" && len(f.ExecutorPassEnv) > 0 {
			return s, errors.New("--executor-pass-env: an executor at a URL is started by no command here, so nothing is given them")
		}
	}
	if f.LanguageServersMax != nil {
		if *f.LanguageServersMax < 0 || *f.LanguageServersMax > MaxLanguageServers {
			return s, fmt.Errorf("--language-servers-max %d: between 0 (the default) and %d", *f.LanguageServersMax, MaxLanguageServers)
		}
		s.LanguageServersMax = *f.LanguageServersMax
	}
	if f.LanguageServers != nil {
		l, err := language.Resolve(f.LanguageServers)
		if err != nil {
			return s, fmt.Errorf("--language-servers: %w", err)
		}
		s.LanguageServers = l
	}
	if f.AgentsMDGlobal != nil {
		if err := checkPaths("--agents-md-global", f.AgentsMDGlobal); err != nil {
			return s, err
		}
		wd, err := os.Getwd()
		if err != nil {
			return s, err
		}
		s.AgentsMDGlobal = []string{}
		for _, p := range f.AgentsMDGlobal {
			if p = resolvePath(p, wd); !slices.Contains(s.AgentsMDGlobal, p) {
				s.AgentsMDGlobal = append(s.AgentsMDGlobal, p)
			}
		}
	}
	if f.NoPolicy && f.Mode != nil {
		return s, errors.New("--no-policy is --mode bypassPermissions; give one")
	}
	if f.NoPolicy {
		s.Policy.Mode = policy.ModeBypass
	}
	if f.Mode != nil {
		m, err := policy.ParseMode(*f.Mode)
		if err != nil {
			return s, fmt.Errorf("--mode: %w", err)
		}
		s.Policy.Mode = m
	}
	for _, n := range sortedKeys(servers) {
		s.MCP = append(s.MCP, servers[n])
	}
	for _, n := range sortedKeys(peers) {
		s.Peers = append(s.Peers, peers[n])
		if relations[n] {
			s.PeerRelations = append(s.PeerRelations, n)
		}
	}
	if err := s.resolveModels(models, modelSrc, subagentDefault, f); err != nil {
		return s, err
	}
	if !slices.Contains(Providers, s.Provider) {
		return s, fmt.Errorf("provider %q: want one of %s", s.Provider, strings.Join(Providers, ", "))
	}
	topConn := Connection{Provider: s.Provider, BaseURL: s.BaseURL, APIKeyEnv: s.APIKeyEnv, APIKeyCommand: s.APIKeyCommand, APIKeyLogin: s.APIKeyLogin,
		SessionHeader: s.SessionHeader, ClientHeader: s.ClientHeader, CacheTTL: s.CacheTTL, SubagentCacheTTL: s.SubagentCacheTTL}
	if err := checkConnection("", topConn, func(field string) string { return s.Sources[field] }); err != nil {
		return s, err
	}
	if !slices.Contains(InstructionRefreshes, s.InstructionRefresh) {
		return s, fmt.Errorf("instruction_refresh %q: want one of %s", s.InstructionRefresh, strings.Join(InstructionRefreshes, ", "))
	}
	if !slices.Contains(Efforts, s.Effort) {
		return s, fmt.Errorf("effort %q: want one of %s", s.Effort, strings.Join(Efforts, ", "))
	}
	if err := checkExecutorEnv("executor.pass_env", s.ExecutorPassEnv, s.apiKeyEnvs()...); err != nil {
		return s, err
	}
	if w := s.Workspace; w != nil {
		if err := checkExecutorEnv("workspace.ssh_env", w.SSHEnv, s.apiKeyEnvs()...); err != nil {
			return s, err
		}
	}
	// The workspace's token is sent to it alone, and a hub's is
	// compared with the one its workspace sends: no command, server or
	// launcher here may be handed either, and the servers workspace's
	// are held to the same.
	if err := checkConnectionTokens(s); err != nil {
		return s, err
	}
	// A server's secrets are its own: no other credential's variable,
	// and no pass list that would hand them to every child.
	if err := checkSecretEnv(s); err != nil {
		return s, err
	}
	// A peer's token is the peer's alone: no command, server or
	// launcher may be handed it.
	for _, p := range s.Peers {
		for _, list := range s.passLists() {
			if p.TokenEnv != "" && slices.Contains(list.names, p.TokenEnv) {
				return s, fmt.Errorf("%s: %s holds peer %s's token (token_env), which only that peer is sent; take it out of %s", list.field, p.TokenEnv, p.Name, list.field)
			}
		}
	}
	return s, nil
}

// passList is a setting that hands variables of this machine to a
// program that is not this process.
type passList struct {
	field string
	names []string
}

// passLists are s's: what the tools' processes get (pass_env), what the
// executor's command gets (executor.pass_env) and what the local ssh
// gets (workspace.ssh_env). No other credential may be named in one.
func (s Settings) passLists() []passList {
	lists := []passList{{"pass_env", s.PassEnv}, {"executor.pass_env", s.ExecutorPassEnv}}
	if s.Workspace != nil {
		lists = append(lists, passList{"workspace.ssh_env", s.Workspace.SSHEnv})
	}
	return lists
}

// connectionToken is the variable a served workspace's or a hub's token
// is read from, what messages call it, and what it holds.
type connectionToken struct {
	field, env, what string
}

// tokenOf is the variable w's token is read from: its hub's when it
// has one, and its URL's otherwise.
func tokenOf(w *WorkspaceSettings) []connectionToken {
	switch {
	case w == nil:
		return nil
	case w.Hub != nil:
		return []connectionToken{{w.Hub.Setting() + ".token_env", w.Hub.TokenEnv, "the token that enrolls the workspace at the hub"}}
	case w.TokenEnv == "":
		// An ssh workspace: no token.
		return nil
	}
	return []connectionToken{{w.Name() + ".token_env", w.TokenEnv, "the workspace's token, which only the workspace is sent"}}
}

// checkConnectionTokens refuses a served workspace's or a hub's token
// variable that a pass list hands every child, or that another
// credential reads (the model's key, a server's or a peer's token, the
// other connection's): one variable for two credentials would send one
// where the other goes, and dax takes each connection's out of its
// environment, so the other would find none. The servers workspace is
// refused where it is the session's own workspace, under one identity.
func checkConnectionTokens(s Settings) error {
	var all []connectionToken
	all = append(all, tokenOf(s.Workspace)...)
	for _, sw := range s.Servers() {
		all = append(all, tokenOf(sw.WorkspaceSettings)...)
	}
	for i, t := range all {
		for _, list := range s.passLists() {
			if slices.Contains(list.names, t.env) {
				return fmt.Errorf("%s: %s holds %s; take it out of %s", list.field, t.env, t.what, list.field)
			}
		}
		if slices.Contains(s.apiKeyEnvs(), t.env) {
			return fmt.Errorf("%s: %s is api_key_env too, the model's key; name a variable of the workspace's own", t.field, t.env)
		}
		for _, m := range s.MCP {
			if m.TokenEnv == t.env {
				return fmt.Errorf("%s: %s is MCP server %s's token_env too; name a variable of the workspace's own", t.field, t.env, m.Name)
			}
		}
		for _, p := range s.Peers {
			if p.TokenEnv == t.env {
				return fmt.Errorf("%s: %s is peer %s's token_env too; name a variable of the workspace's own", t.field, t.env, p.Name)
			}
		}
		for _, o := range all[:i] {
			if o.env == t.env {
				return fmt.Errorf("%s: %s is %s too, the other connection's token; name a variable of its own", t.field, t.env, o.field)
			}
		}
	}
	// A hub's token is not its workspace's token_env, which a flag's URL
	// given over the hub is sent.
	conns := []*WorkspaceSettings{s.Workspace}
	for _, sw := range s.Servers() {
		conns = append(conns, sw.WorkspaceSettings)
	}
	for _, w := range conns {
		if w != nil && w.Hub != nil && w.Hub.TokenEnv == w.TokenEnv {
			return fmt.Errorf("%s.token_env: %s is %s.token_env too, a served workspace's token; name a variable of the hub's own", w.Hub.Setting(), w.TokenEnv, w.Name())
		}
	}
	// Two hubs on one port: the second's listen would fail only once the
	// first's workspace connected, up to its wait.
	for i, a := range conns {
		for _, b := range conns[i+1:] {
			if a == nil || b == nil || a.Hub == nil || b.Hub == nil {
				continue
			}
			_, p1, _ := net.SplitHostPort(a.Hub.Listen)
			_, p2, _ := net.SplitHostPort(b.Hub.Listen)
			if p1 == p2 && p1 != "" && p1 != "0" {
				return fmt.Errorf("%s.listen %q: port %s is %s's too; give each hub a port of its own", b.Hub.Setting(), b.Hub.Listen, p2, a.Hub.Setting())
			}
		}
	}
	for i, a := range conns {
		for _, b := range conns[i+1:] {
			if a == nil || b == nil || a.Ref() != b.Ref() {
				continue
			}
			if a == s.Workspace {
				return fmt.Errorf("%s %s is the session's workspace too; the servers workspace stands beside it, so name another or leave it out", b.Name(), b.Ref())
			}
			return fmt.Errorf("%s %s is %s too; name each servers workspace once", b.Name(), b.Ref(), a.Name())
		}
	}
	return nil
}

// checkSecretEnv refuses a server's secret_env that names another
// credential's variable (the model's key, a token_env, the workspace's
// or the hub's token), which would hand that credential to the server,
// or that a pass list names, which would hand the secret to every
// child.
func checkSecretEnv(s Settings) error {
	others := map[string]string{}
	for _, v := range s.apiKeyEnvs() {
		others[v] = "api_key_env, the model's key"
	}
	for _, m := range s.MCP {
		if m.TokenEnv != "" {
			others[m.TokenEnv] = "MCP server " + m.Name + "'s token_env"
		}
	}
	for _, p := range s.Peers {
		if p.TokenEnv != "" {
			others[p.TokenEnv] = "peer " + p.Name + "'s token_env"
		}
	}
	conns := []*WorkspaceSettings{s.Workspace}
	for _, sw := range s.Servers() {
		conns = append(conns, sw.WorkspaceSettings)
	}
	for _, w := range conns {
		if w == nil {
			continue
		}
		if w.TokenEnv != "" {
			others[w.TokenEnv] = w.Name() + ".token_env, the workspace's token"
		}
		if w.Hub != nil && w.Hub.TokenEnv != "" {
			others[w.Hub.TokenEnv] = w.Hub.Setting() + ".token_env, the hub's token"
		}
	}
	for _, m := range s.MCP {
		if m.Events != nil {
			// Refused when the file was read; a layer built some other
			// way is held to the same rules.
			if m.Project {
				return fmt.Errorf("mcp_servers.%s: events: a project file may not have events start runs", m.Name)
			}
			if err := m.Events.check(m.Name); err != nil {
				return err
			}
		}
		if m.Project && m.Defer != nil && !*m.Defer {
			// Refused when the file was read, as below.
			return fmt.Errorf("mcp_servers.%s: defer: a project file may hold a server's tools back, never send them all", m.Name)
		}
		if len(m.SecretEnv) > 0 {
			// Refused when the file was read; a layer built some other
			// way is held to the same rules.
			switch {
			case m.Project:
				return fmt.Errorf("mcp_servers.%s: secret_env: a project file may not name your secrets", m.Name)
			case m.URL != "":
				return fmt.Errorf("mcp_servers.%s: secret_env is for a command; a url's token goes in token_env", m.Name)
			case m.In != MCPInHost:
				return SecretInWorkspace(m.Name)
			}
		}
		for _, v := range m.SecretEnv {
			if what, ok := others[v]; ok {
				return fmt.Errorf("mcp_servers.%s: secret_env: %s is %s, which no server is given; name a variable of the server's own", m.Name, v, what)
			}
			for _, list := range s.passLists() {
				if slices.Contains(list.names, v) {
					return fmt.Errorf("%s: %s is MCP server %s's secret (secret_env), which only that server is given; take it out of %s", list.field, v, m.Name, list.field)
				}
			}
		}
	}
	return nil
}

// Credentials are the variables of the credentials s gives servers and
// peers, besides the model's key: each MCP server's token_env and
// secret_env and each peer's token_env, and the key variable of each
// entry of models (ModelKeyEnvs). They are theirs alone, so a child
// that is none of them (the key command among them)
// loses them.
func (s Settings) Credentials() []string {
	out := s.ModelKeyEnvs()
	for _, m := range s.MCP {
		if m.TokenEnv != "" {
			out = append(out, m.TokenEnv)
		}
		if m.OAuth != nil && m.OAuth.ClientSecretEnv != "" {
			out = append(out, m.OAuth.ClientSecretEnv)
		}
		out = append(out, m.SecretEnv...)
	}
	for _, p := range s.Peers {
		if p.TokenEnv != "" {
			out = append(out, p.TokenEnv)
		}
	}
	return out
}

// Credentials are Settings.Credentials of the layer l alone.
func (l Layer) Credentials() []string {
	var out []string
	for _, n := range sortedKeys(l.Models) {
		if v := l.Models[n].connection().KeyEnv(); v != "" && !slices.Contains(out, v) {
			out = append(out, v)
		}
	}
	for _, n := range sortedKeys(l.MCPServers) {
		m := l.MCPServers[n]
		if m.TokenEnv != "" {
			out = append(out, m.TokenEnv)
		}
		if m.OAuth != nil && m.OAuth.ClientSecretEnv != "" {
			out = append(out, m.OAuth.ClientSecretEnv)
		}
		out = append(out, m.SecretEnv...)
	}
	for _, n := range sortedKeys(l.Peers) {
		if t := l.Peers[n].TokenEnv; t != "" {
			out = append(out, t)
		}
	}
	return out
}

// strictness orders the fallbacks; a project's may only raise it.
var strictness = map[string]int{"allow": 0, "ask": 1, "deny": 2}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

// checkEcosystemChecks refuses an ecosystem that has no checks shipped: names is what
// ecosystem_checks or --ecosystem-checks gave (all, off and the shipped names).
func checkEcosystemChecks(field string, names []string) error {
	for _, n := range names {
		if _, ok := ecochecks.Shipped()[n]; !ok && n != "all" && n != "off" {
			return fmt.Errorf("%s: no checks are shipped for %q: want all, off or one of %s", field, n, strings.Join(slices.Sorted(maps.Keys(ecochecks.Shipped())), ", "))
		}
	}
	return nil
}

// narrowEcosystems is what a project's ecosystem_checks leaves of the ecosystems in
// force: never more than they were. "all" in force is whatever the project names.
func narrowEcosystems(have, project []string) []string {
	if len(project) == 0 || len(have) == 0 {
		return nil
	}
	if slices.Contains(have, "all") {
		return project
	}
	if slices.Contains(project, "all") {
		return have
	}
	var out []string
	for _, n := range project {
		if slices.Contains(have, n) {
			out = append(out, n)
		}
	}
	return out
}
