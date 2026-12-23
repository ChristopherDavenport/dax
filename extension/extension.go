// Package extension is what dax is made of. Everything a dax session
// offers the model, past the session itself (the model, the store, the
// policy engine, the workspace, AGENTS.md, MCP servers and compaction),
// comes from an Extension: the coding tools are dax-coding's, the
// peers dax-a2a's, skills dax-skills', memory
// dax-memory's. None of them is special. Each is built from what this
// package offers, and a program built on dax adds its own on the same
// terms, or leaves one of dax's out.
//
// A session builds its extensions in two phases. First every
// extension's tools, over a ToolEnv. Then each extension's kit options,
// over an Env that sees every extension's tools, so a sub-agent built
// in the second phase can be given a tool an extension listed after
// it adds.
//
// The package is pre-1.0: its API may change in a minor version, and
// dax's CHANGELOG says when.
package extension

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ChristopherDavenport/agentconsole/toolview"
	"github.com/ChristopherDavenport/agentkit"
	"github.com/ChristopherDavenport/agentpolicy"
	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agentskill"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"
	workspace "github.com/ChristopherDavenport/agentworkspace"
	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/policy"
	"github.com/ChristopherDavenport/dax/tool"
)

// ToolSet names a tool set an executor serves: its ID and its version, as
// workspace-mcp's toolset names them.
type ToolSet struct {
	ID, Version string
}

// Extension is one part of a dax session. Every field is optional but
// Name.
//
// An extension's tools run under the session's policy like any other:
// a call no rule allows asks first. The extension's own rules (Policy)
// are recorded under a source of their own, so a verdict one decides
// names the extension, and they may name only the tools the extension
// owns: its Tools, the names in Owns, and its
// Aliases. A tool name, an alias, and a name in Owns are unique across
// the session's extensions, compared without regard to case.
type Extension struct {
	// Name names the extension, dax-coding say; its rules are recorded
	// under policy.SourceExtension(Name). The extensions dax ships are
	// named dax-<what>.
	Name string

	// Set names the tool set an executor serves this extension's tools as,
	// with its version. Empty is "dax/" and the extension's name, version
	// "1". An extension whose tools a server the program does not build
	// serves (a box's fetch) names that server's set, so the session binds
	// those tools to it under their own names. dax-coding names the
	// standard set. Two extensions may not name one set.
	Set ToolSet

	// SetTools names the tools the extension's Set holds, for an extension
	// whose rules and matchers must name them although an executor may
	// serve none of them: dax-language's, whose set exists only where
	// language servers were turned on. A name here that the executor does
	// not serve is still the extension's (no other extension may take it,
	// and its rules, matchers and ReadOnly may name it) and is offered to
	// no one; one it serves is the extension's tool as any other.
	SetTools []string

	// BeforeCall is a step the session runs for a call of one of the
	// extension's Tools after the policy allowed it and before it runs: an
	// error refuses the call, answered as the tool's own error, and a note
	// is put before the call's result in the same text the model reads, so
	// a step that changed the world says so in the result. It is built over
	// the session's ToolEnv, as the tools are. dax-peer's step for bring is
	// the one: it hands over an idle peer's place first.
	BeforeCall func(ToolEnv) func(ctx context.Context, tool string, args json.RawMessage) (note string, err error)

	// InDir says how a call of one of the extension's tools is carried out
	// in another working directory, for a peer given one (WithWorkdir): it
	// returns the call's arguments as they are for a call made from dir, a
	// directory inside the workspace given relative to its root, with paths
	// that were relative to the session's directory made relative to dir
	// and a command made to start there. It is applied to the tool's
	// claim, replay and call alike, so what the policy decides on is what
	// runs. Arguments it does not understand it returns as given, for the
	// tool to refuse. Nil leaves the extension's tools as they are.
	InDir func(dir, tool string, args json.RawMessage) json.RawMessage

	// Tools are offered to the main agent, and to a sub-agent built
	// from Env.Tools, a created peer say, in this order.
	//
	// They are the session's execution: what touches the world. The
	// session runs them through its executor, which today is these
	// tools in this process and may be another machine, so what the
	// kit, the policy and Env.Tools hold are stand-ins whose calls,
	// facts claims and replay claims go to the executor; a tool's own
	// value is the executor's, which closes it. Tools an extension
	// adds through Kit (memory, the peer tools, skill) are control: they
	// run where the session does, and never go to the executor.
	Tools func(ToolEnv) []agenttool.Tool
	// ReadOnly names the Tools that only look (Env.ReadOnlyTools), which
	// dax-a2a names to the main agent as the ones to give a
	// peer that is to investigate: a tool none of
	// whose calls changes anything, or one whose calls that would the
	// policy asks about, as dax-coding's bash. A tool whose annotations
	// call it destructive may not be named here.
	ReadOnly []string
	// Owns names the tools the extension adds through its kit options
	// (skill, memory_save), so its rules may name them and no other
	// extension may take the names. A call of one whose tool makes the
	// facts claim (agenttool.Factual) is decided on that claim, as a
	// call of one of Tools is, once the session's kit is built.
	Owns []string
	// MachineTools names, of the tools in Owns, those that act on the
	// machine dax runs on, as opposed to the conversation, wherever the
	// session's other tools act: dax-memory's, over its store there, and
	// dax-skills'. A session whose tools act on more than one machine lists
	// them to the model under that machine's name (Env.WithWorkspaces). A
	// tool of Tools or of the Set acts in the workspace; one of Owns not
	// named here is listed under none, being the conversation's own (its
	// tasks, peers, plan mode). Origins cannot say this: it says
	// how a call is colored, and gives memory and a peer the same. A name
	// that is not in Owns is an error. The names are listed as they stand:
	// one the Kit adds no tool for in a session is still shown, as
	// dax-skills' skill is where a program gives no user directory and no
	// skill directories.
	MachineTools []string
	// PeerTools names, of the tools in Owns, those the main agent, or a
	// peer that holds them, may give a peer it creates (dax-a2a's
	// peer_create, tools argument): a tool that acts on the conversation
	// that calls it and on nothing of the session's main conversation, so
	// a peer's call of it is that peer's own. A tool in Owns acts on the
	// session, where a tool in Tools acts on the workspace, and one that
	// changes what outlives a peer's run, the session's tasks, its mode,
	// the tools it has loaded, is the main conversation's alone: so a
	// name in Owns is not given to a peer unless it is named here
	// (Env.PeerRefused names the rest). A name that is not in Owns is an
	// error.
	PeerTools []string
	// Retired names tools the extension, or one before it, offered once
	// and that no longer exist: dax-a2a's task, explore and fork. A call of
	// one is answered as an unknown tool's and nobody is asked about it,
	// whether the model makes it now or a resumed session holds it for
	// approval. A name the session has a tool for today, this
	// extension's or another's, is not retired. It is for a tool that is
	// gone, not for one an option of the session leaves out, whose held
	// call is still the person's to decide.
	Retired []string
	// SubagentTools are tools of the extension's that the sub-agents
	// other extensions build may take too (Env.SubagentTools): control
	// tools that only read, such as dax-memory's memory_search over the
	// session's memory scopes, which a created peer is given beside
	// Env.Tools. Each is one of the names in Owns, decided under that
	// name's rules, and annotated read-only and not destructive. They are
	// built over the session's Env before any extension's Kit runs.
	SubagentTools func(Env) ([]agenttool.Tool, error)
	// PersonOnly names tools of the extension's (its Tools or names in
	// Owns) that read or change what is the person's own beyond the
	// workspace and this conversation: their memory, the skills the
	// model wrote for them. An A2A caller's conversation, and its
	// sub-agents', is refused every call of one outright, whatever the
	// rules say, with policy.NoWorkAround's note, and no one is asked
	// (agent's personOnly): one approval would otherwise let a caller
	// read, or write into, what every later session of the person's
	// reads. dax-memory names its memory tools and dax-skills
	// skill_manage.
	PersonOnly []string

	// Matchers say how a rule's specifier matches a call of one of the
	// extension's tools: bash(git status:*) is dax-coding's bash matcher
	// reading the command. A tool without one is matched by name alone.
	// What a call is matched as, its subjects, is the tool's own facts
	// claim (agenttool.Factual) when it makes one: the session reads the
	// claim, so a matcher for a claiming tool supplies Match alone, and
	// one that brings Subjects too is an error at start. A tool with no
	// claim is matched on its arguments as given, or on a matcher's own
	// Subjects, which, as a claim, may name only the extension's own
	// tools: a subject that names another's asks. They are built over
	// the session's ToolEnv, as the tools are.
	Matchers func(ToolEnv) map[string]agentpolicy.ToolMatcher
	// Aliases are names a rule may use for several of the extension's
	// tools: dax-coding's Read stands for read, grep, glob and ls.
	Aliases map[string][]string
	// Policy are the rules the extension ships. They are trusted and
	// rank with every extension's, below the user's config: an
	// extension's rule cannot carve out another source's, a user's
	// carve-out can lift one of the extension's, and the config's
	// "builtin": false drops the allow rules (the asks and denies stay).
	// A rule may name only the extension's own tools and aliases, and
	// may not be a carve-out.
	Policy policy.Rules
	// ModeRules are the rules the extension adds in a permission mode,
	// by the mode's name (policy.Modes): dax-coding allows write and
	// edit in acceptEdits, asking about the paths that change what runs
	// or is trusted, and denies them in plan; dax-plan asks about
	// exit_plan_mode in plan and denies it in every other mode. An ask
	// one adds for plan stays an ask there, where every other call that
	// would ask is refused. They are held to the
	// extension's own tools and aliases as Policy is, and kept with
	// "builtin": false, since the user chose the mode.
	ModeRules map[string]policy.Rules
	// GrantRule is the rule a person's "yes, always" to a call of one
	// of the extension's tools (its Tools and Owns) grants, in the
	// policy's grammar, or "" to offer only "once": dax-coding offers
	// bash(<first two words>:*) for a line its analyzer reads whose
	// asking stages share them, and nothing for write or edit. A tool
	// with no extension's GrantRule is offered its bare name. The
	// session offers the rule only when no rule asked about the call (a
	// grant ranks below every source, policy.RankGrant). It is built
	// over the session's ToolEnv, as the tools are.
	GrantRule func(ToolEnv) func(ctx context.Context, tool string, args json.RawMessage) string
	// Lifts are the extension's tools whose asks a user's allow rule
	// with a specifier lifts: allowing read(.env) means reading .env,
	// though dax-coding asks about secret-looking paths.
	Lifts []string
	// HeldTo holds the calls of one of the extension's tools (a key:
	// one of its Tools or a name in Owns) to the ask and deny rules of
	// other extensions' tools (the value). A call a tool's facts claim
	// (agenttool.Factual) names of such a tool is a constraint on the
	// call (agentpolicy's Subject.Constrain): that tool's ask and deny
	// rules, whoever's they are, can make the call ask or refuse it,
	// and its allow rules never allow it, so the call still needs an
	// allow of its own tool's. A claim that names any other tool asks.
	// dax-skills holds skill to read: a project's skill file is
	// claimed as a read of it, so read(.env)'s question and a user's
	// deny of read(config/**) reach it, and an allow of read(...) does
	// not open it.
	HeldTo map[string][]string
	// BeforeToolCall decides or rewrites a call, as
	// agentkit.WithBeforeToolCall does, for the main agent and for every
	// sub-agent built with Env.ChildPolicy. Decisions fold deny over ask
	// over allow with the policy's, so it can make a call stricter but
	// not allow one the policy asks about. The rewrite a tool's facts
	// claim asks for (bash's stamped plan) is applied by the session
	// this way, with no hook of the extension's. It is built over the
	// session's ToolEnv, as the tools are.
	BeforeToolCall func(ToolEnv) func(context.Context, agentturn.ToolCallInfo) (*agentturn.ToolDecision, error)

	// PolicyHooks are hooks the session's policy engine runs for every
	// call it decides, the main agent's and its sub-agents' alike
	// (agentpolicy's WithHooks and WithAnsweringHooks), built over the
	// session as the kit options are. With the policy off, Decide alone
	// runs, as a BeforeToolCall hook of the main agent.
	PolicyHooks func(Env) (PolicyHooks, error)

	// AfterToolCall sees each tool call's result once the call ran, the
	// main agent's and every sub-agent's built with
	// Env.ChildAfterToolCall, and may replace it, as agentturn's
	// AfterToolCall does. The session runs every extension's in the
	// extensions' order, each seeing the result the one before it
	// left. It is built over the session as the kit options are. A
	// hook set through Kit with agentkit's WithAfterToolCall, which
	// chains, runs after these on the main agent alone; a sub-agent
	// takes only the hooks set here.
	AfterToolCall func(Env) (func(context.Context, agentturn.ToolResultInfo) (*agentturn.ToolOverride, error), error)

	// AfterRun is called after each run of the person's main agent
	// ends, however it ended and whatever started it (a prompt, a
	// resume, a steer that started a run), with what the run did. It
	// is built over the session as the kit options are, and called
	// off the loop, in a goroutine of its own, once the run's end is
	// on the record. Its context carries the session's elicitor
	// (agenttool.ElicitorFrom), which puts a question to the fronts
	// answering as a sub-agent's asked call is put; the session's close
	// waits for it, up to 30 seconds, then ends the context. A run of an A2A caller's
	// conversation, or a sub-agent's, calls none. dax-memory's
	// background pass starts here.
	AfterRun func(Env) (func(ctx context.Context, run Run), error)
	// BeforePrompt is called at the start of each of the person's
	// prompts (agent.Session.Prompt), before the prompt is sent, and
	// the prompt waits for it: the person is there, so a question it
	// asks through the session's elicitor on its context
	// (agenttool.ElicitorFrom) is answered meanwhile, as a sub-agent's
	// asked call is. A steer, a resume and an A2A caller's prompt call
	// none. dax-memory's proposing pass runs here.
	BeforePrompt func(Env) (func(ctx context.Context), error)

	// Instructions are added to the main agent's system prompt, after
	// dax's role line and in the order the extensions are given, before
	// the user's own instructions file. A sub-agent's prompt is its
	// extension's to build (Env.SystemPrompt).
	Instructions string

	// InstructWhenBound has the session give Instructions only when it has at
	// least one tool of the extension's Set, whether built in process or served by
	// the executor. An extension that claims a set where a workspace may or may not
	// offer it (and a set at another version than the executor's is not bound) sets
	// it, so the model is never told of tools it was not given. It is read at each
	// system prompt, after the session has bound its tools. It is judged by the main
	// session's bound sets: a sub-agent's or a created peer's prompt (Env.SystemPrompt)
	// follows the main session's, even a peer whose calls are routed to a place of
	// its own.
	InstructWhenBound bool

	// Kit returns agentkit options for what the fields above do not
	// cover: skills, memory, child agents, guards, hooks. It runs after
	// every extension's tools are built. The session owns the kit's
	// name, model, reasoning, instructions, policy, session and
	// compaction, and its own options go to the kit after the
	// extensions', so where an option replaces, the session's is the
	// one in force. An option that sets a policy on a session whose
	// policy is off is an error at start.
	Kit func(Env) ([]agentkit.Option, error)

	// FrameEvent, when set, words an event that a call or a task of one
	// of this extension's tools emitted, for the model, in place of the
	// session's frame of a tool's event, which shows the event's data as
	// JSON cut at 4096 bytes. The session asks it only of an event whose
	// origin names a tool of this extension, and frames what it returns
	// as every such event is framed: a header, the line saying it is
	// data and not instructions, and the text between fixed markers,
	// which are neutralised in it. ok false leaves the event to the
	// session's frame. The event is what the tool emitted, so its data
	// may be another program's words.
	FrameEvent func(tool string, ev agenttool.EventOccurrence) (f FramedEvent, ok bool)

	// TaskWords, when set, says in a few words what a task one of this
	// extension's tools handed back is doing (a command, a sub-agent's
	// work): the words of its line in the session's background note, which
	// tells the model at the start of a run what it has running. It is
	// made from the call's arguments alone, so it must be pure and needs
	// nothing of where the tool ran. The session asks it only of a call of
	// a tool of this extension, quotes what it returns on one line and cuts
	// it; "", and an extension without one, show the arguments as compact
	// JSON.
	TaskWords func(tool string, args json.RawMessage) string

	// EventConsent says that an allow by a rule this extension ships is
	// the user's consent for the events of the tasks its tools start, so
	// they may start a run of an idle agent, as those of a call a rule
	// of the user's own allowed may. Without it a shipped rule gives no
	// such consent. It is for tools that reach only what the user's
	// config or the session itself set up, as dax-a2a's peers, and it
	// reaches this extension's tools alone, since its rules name no
	// other's.
	EventConsent bool

	// Secrets name the environment variables the extension reads
	// credentials from: dax-a2a's peers' token variables, say. The
	// session takes them out of the environment its tools and MCP
	// servers get, whatever their names, unless the user's pass_env
	// names one, and always out of the environment of the command that
	// starts an executor, as it does the model's key. A name that looks
	// like a credential's (*_TOKEN, *_API_KEY) is taken out anyway; one
	// that does not is only taken out if it is here.
	Secrets []string

	// Renderers draw the extension's tool calls in the terminal client,
	// by tool name, for a session rooted at dir. A renderer reads only
	// the record, and declines (ok false) a call whose arguments or
	// schema it was not written for, such as one an older version
	// recorded; the client then draws the call as raw text. Two
	// extensions may not draw one tool, but a renderer of a name the
	// extension declares Retired gives way to another's.
	Renderers func(dir string) toolview.Renderers

	// Summarizers say in one line what a run of the extension's calls
	// of one tool did, by tool name, for a session rooted at dir: the
	// line the terminal client shows for a collapsed run of quiet
	// calls (ended, not failed, with a short output), in place of its
	// own counts. Like a renderer, a summarizer reads only the record,
	// is pure, and declines (ok false) a run it cannot say anything
	// useful of. An extension names only its own tools, and two
	// extensions may not summarize one tool.
	Summarizers func(dir string) toolview.Summarizers

	// Origins say where each of the extension's tools acts, by tool
	// name, which the terminal client colors the tool's calls by: a
	// toolview.Workspace tool acts in the workspace (dax-coding's read,
	// bash...), a toolview.Harness tool is the agent's own machinery
	// (sub-agents, memory, skills). A tool no extension names here is
	// drawn as toolview.Unknown. Two extensions may not name one tool,
	// but the origin of a name the extension declares Retired gives way
	// to another's.
	Origins map[string]toolview.Origin
}

// PolicyHooks are an extension's hooks in the policy engine's decision
// of a call. Either may be nil. Each must decide a call the same way
// however often it is asked, since the engine asks again for a
// sibling of the call being decided.
type PolicyHooks struct {
	// Decide is folded into the policy's decision strictest-wins, deny
	// over ask over allow, and recorded with its decider (By): it can
	// refuse a call or ask about it, never allow one the policy asks
	// about or refuses.
	Decide func(context.Context, agentturn.ToolCallInfo) (*agentturn.ToolDecision, error)
	// Answer may answer the policy's own ask with an allow, as a
	// person's yes would, and nothing else it returns counts. It lifts
	// only an ask of a source of rank 0 or below, the project's rules
	// and the fallback; never an extension's or the user's own ask
	// rules, a deny, an ask a Decide hook raised, nor any call of an
	// A2A caller's conversation, which is asked as before.
	Answer func(context.Context, agentturn.ToolCallInfo) (*agentturn.ToolDecision, error)
}

// Run is a run of the person's main agent that ended, as AfterRun
// sees it.
type Run struct {
	// ID is the run's, and End how it ended: its reason, the items it
	// appended to the conversation, the calls it left pending.
	ID  string
	End *agentturn.RunEnd
	// Calls are the tools the run called, by name, in the order they
	// started.
	Calls []string
	// OpenWorld says a call of the run reached past the workspace and
	// the session, so the conversation may hold text from anyone: an
	// MCP server's tool, or a tool annotated open-world (a remote
	// agent's). Memory's own reads are not.
	OpenWorld bool
	// OutputTokens are the output tokens the run's model responses
	// reported.
	OutputTokens int
}

// ToolEnv is what an extension's tools are built over.
type ToolEnv struct {
	// Workspace is where the tools act: this machine, a container or a
	// remote runtime, behind one interface. A tool reads and writes its
	// files and runs its processes through it, never through os or
	// os/exec, so it runs unchanged wherever the session's workspace is.
	// The session closes a workspace it opened.
	Workspace workspace.Workspace
	// Files is the session's view of Workspace for paths as the model
	// writes them (absolute in the workspace's root, or relative to
	// it), with the write lock dax's own write and edit hold. A tool
	// that takes a path from the model goes through it, so a path out
	// of the workspace is refused.
	Files *tool.Files
	// MaxReadBytes is the most of a file a tool should read; zero is
	// tool.DefaultMaxRead.
	MaxReadBytes int64
	// Served is set when the tools are served over MCP to a session that
	// reaches them through an executor (`dax execute`), not run in the
	// session's own process, over any connection (stdio or HTTP). The
	// output a task's work writes (agenttool.TaskWriter) is read from
	// there as it is from the session's own tasks, so a tool need say
	// nothing of it; dax's own tools are the same either way. A tool
	// served this way that uses agenttool.RunAsTask must stop its work in
	// Close: the executor ends a session's tasks with the session, and a
	// task's work the tool leaves running would outlive it.
	Served bool
	// NoTasks is set with Served when the connection takes no MCP Tasks
	// (HTTP offers none): a call the session makes runs in the call, and
	// the end of a background process is delivered to nobody, so a tool
	// whose description promises a task's end says otherwise there.
	NoTasks bool
	// Deliver hands the session an input that arrives on its own time:
	// a background process's exit, say (see Delivery), for the next run,
	// starting none. It is the
	// session's own, so it is set only for tools that run where the
	// session does; when the tools run in another process (an executor
	// elsewhere, `dax execute`) it is nil, and a tool that wants to
	// report to the session makes do without. It does not block.
	Deliver func(Delivery) error
}

// Delivery is an input an extension hands the session on its own time,
// with Env.Deliver or ToolEnv.Deliver: the result of work the model
// started and went on without, which the session takes as the agent's
// own. It never starts a run: agenttool RFC 0002 lets a harness start a
// run on input no person gave only for a producer with an open started
// record, and the work behind a delivery has ended. It is queued on the
// record for the session's next run (agentturn's Redeliver): a run in
// flight takes it before its next model call, an idle session's next
// run (the next prompt, a resume) takes it first, and while calls wait
// on a person it waits for the Resume that answers them, so no delivery
// is lost. Work that should wake the session is a task (agenttool's
// RunAsTask), whose end starts the run that takes it.
//
// The session frames it, never the extension: a header line, one line
// saying the payload is data and not instructions, and the payload
// between fixed markers, which are neutralised in it, cut to MaxBytes.
// The model reads a payload as untrusted, since a process prints, and a
// sub-agent answers with, text that files, the network or the model's
// own earlier input may have shaped; the record labels it so, and it
// never reads as the person's words.
type Delivery struct {
	// Trigger is what the input is recorded as arriving by. Its Kind
	// must be set and is not agentturn.TriggerHuman, which says a person
	// typed it; a sub-agent's late answer is agentturn.CalleeTrigger, and
	// other work names a kind of its own, with the work's id as the Ref.
	Trigger agentturn.Trigger
	// Header says in a line what this is and which work it is: the
	// extension's text, not the work's output.
	Header string
	// Payload is what the work produced, untrusted.
	Payload string
	// MaxBytes is the most of Payload the model is sent; zero is 4096
	// and the session allows at most 65536. Cut at the end: an
	// extension that wants a tail sends only the tail.
	MaxBytes int
}

// FramedEvent is what an extension's FrameEvent says of an event.
type FramedEvent struct {
	// About is said in the header beside the event's origin, on one
	// line: which agent, and which of its tasks, say. It is outside the
	// untrusted markers, so a name or an ID that comes from elsewhere
	// is quoted (%q) by the extension.
	About string
	// Text is what the event says, untrusted.
	Text string
	// MaxBytes is the most of Text the model is sent; zero is 4096 and
	// the session allows at most 65536. Cut at the end.
	MaxBytes int
}

// Rule is one rule of the user's or the project's, as Env.Rules gives
// them: the session's policy decides by them, and an extension reads
// them only to say something of one, never to decide.
type Rule struct {
	// Text is the rule as written: bash(git status:*), staging.
	Text string
	// Effect is allow, ask or deny.
	Effect string
	// Layer is where it is from: user (the user's config), project (the
	// project's) or saved (an allow the user kept, "yes, always").
	Layer string
	// Path is the file it came from, "" when the session was not told.
	Path string
}

// workdirKey carries the working directory of a peer's run.
type workdirKey struct{}

// WithWorkdir marks ctx as the run of an agent working in dir: a directory
// inside the workspace, relative to its root, that is not the session's own.
// The session carries out a call of a tool whose extension has InDir, and reads
// its claim, as made from dir. It is focus and not isolation: the agent can
// still name any path of the workspace. An empty dir is the session's own.
func WithWorkdir(ctx context.Context, dir string) context.Context {
	return context.WithValue(ctx, workdirKey{}, dir)
}

// WorkdirFrom is the directory WithWorkdir put on ctx, and "" for none.
func WorkdirFrom(ctx context.Context) string {
	dir, _ := ctx.Value(workdirKey{}).(string)
	return dir
}

// PlaceCell holds the place a peer's calls are made in: its key names the
// executor the session routes them to, and is empty while the peer has none.
// It is set by whoever opens the peer's place and read by the session for each
// call, claim and replay made on a context that carries the cell
// (WithPlaceCell), so a peer in a place of its own is the same tools under the
// same policy, run in its own place.
type PlaceCell struct {
	mu   sync.Mutex
	key  string
	name string
}

// Name is what the place goes by to the model and the person, "" for one
// not named: the name of the peer whose place it is.
func (c *PlaceCell) Name() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.name
}

// SetName names the place. Whoever makes a peer in a place of its own names
// the cell for the peer (Env.WithWorkspaces).
func (c *PlaceCell) SetName(name string) {
	c.mu.Lock()
	c.name = name
	c.mu.Unlock()
}

// Key is the place's key, "" for none.
func (c *PlaceCell) Key() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.key
}

// Set is the place's key, "" for none.
func (c *PlaceCell) Set(key string) {
	c.mu.Lock()
	c.key = key
	c.mu.Unlock()
}

type placeCellKey struct{}

// WithPlaceCell marks ctx as the run of a peer working in the place of cell.
func WithPlaceCell(ctx context.Context, cell *PlaceCell) context.Context {
	return context.WithValue(ctx, placeCellKey{}, cell)
}

// PlaceCellFrom is the cell WithPlaceCell put on ctx, nil for none.
func PlaceCellFrom(ctx context.Context) *PlaceCell {
	c, _ := ctx.Value(placeCellKey{}).(*PlaceCell)
	return c
}

// Places derives places of their own for peers, in a session whose place can:
// a box session whose server keeps them. A place is a copy of the session's own
// as it stands; the session cannot read it and it cannot reach the session's,
// and what it holds reaches the session only when it is brought.
type Places interface {
	// Open derives a place from the session's, opens it as a session of its own
	// and has the calls made under cell go to it. Its credential is the harness's
	// alone: no tool result, record or model ever holds it.
	Open(ctx context.Context, cell *PlaceCell) (Place, error)
	// Reopen opens again the place with the handle, which a peer left resting: it
	// has the box give the place a new credential, which the harness makes and
	// keeps in memory. A place that cannot be opened again (a session holds it,
	// it is gone, the box does not know the handle, or its credential was
	// replaced twice in a row) is a *PlaceUnavailableError carrying the place's
	// state; any other error is not known to be final.
	Reopen(ctx context.Context, cell *PlaceCell, handle string) (Place, error)
	// Keep says the place's handle may go on the record, so that a resumed
	// session finds a resting place again: the session's store is private to
	// the user and the place persists. No credential is ever recorded.
	Keep() bool
	// State is the state the box tells of the place with the handle, which no
	// session holds open: offered, working, resting, held, brought, gone or kept.
	State(ctx context.Context, handle string) (string, error)
	// Drop drops the place with the handle, in whatever state it is, without
	// opening it. A place that is gone is no error.
	Drop(ctx context.Context, handle string) error
	// DropIf drops the place with the handle only if its state is still expected:
	// it reads the state immediately before the drop and refuses, with
	// ErrPlaceChanged, when it differs. The box has no compare-and-drop, so a
	// change between that read and the drop is possible and the window is only as
	// small as one call to the box allows. A place that is gone is no error.
	DropIf(ctx context.Context, handle, expected string) error
}

// ErrPlaceChanged is what Places.DropIf returns when the place's state is no
// longer the one expected.
var ErrPlaceChanged = errors.New("the place changed state")

// ErrPlaceUnavailable is what Places.Reopen returns for a place that cannot be opened
// again right now. The error is a *PlaceUnavailableError, which says what state the
// box tells the place is in, so the caller can tell a place that is kept as it was
// (resting: try again) from one that is held, in use elsewhere or gone.
var ErrPlaceUnavailable = errors.New("the place cannot be opened again")

// PlaceUnavailableError is Reopen's refusal, with the state the box tells of the place
// when it was read after the refusal (one of the PlaceState constants; PlaceStateGone
// for a handle the box no longer lists). It matches ErrPlaceUnavailable.
type PlaceUnavailableError struct {
	State string
	Err   error
}

func (e *PlaceUnavailableError) Error() string {
	return fmt.Sprintf("%s (%s): %v", ErrPlaceUnavailable, e.State, e.Err)
}
func (e *PlaceUnavailableError) Unwrap() error        { return e.Err }
func (e *PlaceUnavailableError) Is(target error) bool { return target == ErrPlaceUnavailable }

// The states Places.State tells, as the box's derived tool names them.
const (
	PlaceStateOffered = "offered"
	PlaceStateWorking = "working"
	PlaceStateResting = "resting"
	PlaceStateHeld    = "held"
	PlaceStateBrought = "brought"
	PlaceStateGone    = "gone"
	// PlaceStateKept is a place the maker keeps and this box process cannot open:
	// its work may be there and cannot be brought from here.
	PlaceStateKept = "kept"
)

// Place is a peer's own place, open.
type Place interface {
	// Handle is short and public; the session's tools name the place by it.
	Handle() string
	// Return ends the place's own session with its work returned to the
	// session's place, held until it is brought: the peer's hand-over.
	Return(ctx context.Context) error
	// Drop ends the place and drops its work.
	Drop(ctx context.Context) error
	// Close ends the place's own session, leaving the place resting.
	Close() error
}

// SharedTask is a task that a call of a workspace tool handed back, as
// the session keeps it for the agents that hold the tool (Env.SharedTasks):
// a command left running, say. The session keeps the handle, and no output
// and no history.
type SharedTask struct {
	// Call is the ID of the call that handed the task back, and Tool the
	// name of its tool.
	Call, Tool string
	// Agent is the name of the agent that made the call (WithAgentName),
	// "" for the conversation's own agent.
	Agent string
	// Started is when the call handed the task back, zero when not known.
	Started time.Time
	// Task is the task's handle.
	Task agenttool.Task
}

// agentNameKey carries the name of the agent whose run it is.
type agentNameKey struct{}

// WithAgentName marks ctx as the run of the agent called name, one that is
// not the conversation's own (dax-a2a's created peers): the tasks its calls
// hand back are kept under that name (Env.SharedTasks).
func WithAgentName(ctx context.Context, name string) context.Context {
	return context.WithValue(ctx, agentNameKey{}, name)
}

// AgentNameFrom is the name WithAgentName put on ctx, and "" for none: the
// conversation's own agent.
func AgentNameFrom(ctx context.Context) string {
	name, _ := ctx.Value(agentNameKey{}).(string)
	return name
}

// ownerKey carries the owner of the work a run starts.
type ownerKey struct{}

// WithOwner marks ctx as the run of an agent that is not the session's
// main conversation and has tools and work of its own: owner names it
// (dax-a2a gives a created peer's conversation, by its spawn ID, and
// reads it to tell which conversation a peer call is made in).
func WithOwner(ctx context.Context, owner string) context.Context {
	return context.WithValue(ctx, ownerKey{}, owner)
}

// OwnerFrom is the owner WithOwner put on ctx, and "" for none: the
// main conversation's work.
func OwnerFrom(ctx context.Context) string {
	owner, _ := ctx.Value(ownerKey{}).(string)
	return owner
}

// Env is the session as an extension's kit options see it.
type Env interface {
	// ToolEnv is what the tools were built over.
	ToolEnv() ToolEnv
	// Name is the program's, dax unless it named itself.
	Name() string
	// HostEnv is the environment a process an extension starts on this
	// machine gets: this process's, less every secret the session keeps
	// from its children (SecretsOf, the model's key's variable, the MCP
	// servers' token and secret variables) unless pass_env keeps it.
	HostEnv() []string
	// Dir is the directory on this machine the session started in
	// (agent.Options.Dir); the tools act in ToolEnv().Workspace, which
	// may be elsewhere, and the project's files are read through it,
	// not from Dir. UserDir is the user's ~/.dax.
	Dir() string
	UserDir() string
	// Tools are every extension's tools, the read-only ones included,
	// in extension order; ReadOnlyTools are those alone.
	Tools() []agenttool.Tool
	ReadOnlyTools() []agenttool.Tool
	// SubagentTools are every extension's SubagentTools, in extension
	// order, cut to their caps as Tools are: what a sub-agent may read
	// of the session beyond the workspace, such as its memory.
	SubagentTools() []agenttool.Tool
	// SearchScope confines a search of the session store, agentkit's
	// conversation_search say (agentkit.SearchScope), to what the
	// call's caller may read: for the person, this project's top-level
	// sessions; for an A2A caller's conversation, none, the call
	// failing. It narrows q and never widens it. An extension that
	// searches the store sets it on every search, so a caller never
	// reads the person's conversations.
	SearchScope(ctx context.Context, q *agentsession.Query) error
	// Caller says whether ctx is an A2A caller's conversation, or one of
	// its sub-agents' (dax serve --a2a), and names it: who and the
	// session that records it. A caller is not the person: an extension
	// that holds the person's own data beyond the workspace shows a
	// caller none of it, as dax-memory's store does, which reads empty
	// on a caller's context, so a caller's requests carry no memory
	// block (PersonOnly refuses the tools).
	Caller(ctx context.Context) (who string, ok bool)
	// CarryCaller is to, made the context of the same A2A caller as from
	// when from is a caller's (Caller), and to as it is otherwise. It
	// carries who the caller is, and nothing else of from: not its
	// transcript, elicitor, tasks or events. An extension that serves an
	// agent on a context that does not descend from the call that made
	// it (dax-a2a's created peers) carries the creator's identity onto
	// the run, so every check that reads Caller (the memory, the
	// AGENTS.md chain and the tools kept to the person, the permission
	// mode, the conversations a search may read) sees a caller's peer as
	// the caller's, never as the person.
	CarryCaller(from, to context.Context) context.Context
	// ChildConsent is the Config.Consent of a sub-agent served as an
	// agent of its own with Config.Events: a call of its that
	// ChildPolicy decided gives its tasks' events the consent a call of
	// the main agent's would, a person's approval, or an allow of the
	// person's own rules or of an extension's that sets EventConsent. A
	// sub-agent with no such hook is woken by no event.
	ChildConsent() func(context.Context, agentturn.ConsentCall) string
	// ReloadSkills asks the session to discover its skills again
	// (agentkit's Kit.ReloadSkills) at the main agent's next turn,
	// before its model call, when none of its calls is being decided:
	// a skill an extension wrote since is listed and served from that
	// request on, in the run that wrote it or the next. A failed reload
	// is a warning, and the catalogue in force stays.
	ReloadSkills()
	// OwnSkills says which skills' text is the person's own, for the
	// extension that gives the session its skills: own reports it of a
	// skill in the catalogue. When the person invokes a skill
	// themselves (/<skill>) the session sends its instructions marked
	// untrusted unless own says they are the person's, and every skill
	// is so marked when no extension says. It decides the mark alone:
	// what a skill may grant is the extension's skill grants'.
	OwnSkills(own func(*agentskill.Skill) bool)
	// SystemPrompt is the main agent's part of the system prompt, with
	// the instructions of the extensions named in except left out: a
	// sub-agent's prompt is built from it.
	SystemPrompt(except ...string) string
	// WithWorkspaces is prompt, a sub-agent's, as one offered the tools
	// named is to read it: the session's Workspaces: section in it (as
	// SystemPrompt has it) replaced by that of these tools, or, in a prompt
	// that holds none, theirs after it. There is a section only when the
	// tools act in two or more workspaces. cell is the place the sub-agent
	// works in when that is not the session's own, named (PlaceCell.SetName)
	// by whoever made it, and nil otherwise. The section already in prompt
	// is found by its exact text, as the session built it: give prompt as
	// SystemPrompt gave it, since one in which that text was altered keeps
	// it and has this one after it.
	WithWorkspaces(prompt string, tools []string, cell *PlaceCell) string
	// AgentsMD is the AGENTS.md chain as a request on ctx carries it:
	// the main agent's prompt's, and on an A2A caller's context (Caller)
	// the chain without the person's own files (~/.dax/AGENTS.md,
	// agents_md_global), as the caller's requests carry it. Empty when
	// AGENTS.md is off.
	AgentsMD(ctx context.Context) string
	// Model is the session's model, and Live the model name and the
	// reasoning setting in force now, which /model and /think change
	// while the session runs.
	Model() openresponses.Streamer
	Live() (model string, think bool)
	// SubagentLive is the name of the sub-agent model in force now: the
	// one the session started with (agent.Options.SubagentModel), a
	// resumed session's recorded one, or what /model subagent last set.
	// "" says the session names none, and a sub-agent runs Live's
	// model. An extension that runs children of its own on the cheaper
	// model reads it at each call, as dax-a2a's peer_create does.
	SubagentLive() string
	// Priced says whether a call to model may start under the session's
	// cost limit: nil with no limit, or when the pricing knows model,
	// else the error a start on an unpriced model gives. An extension
	// that lets a call name its model asks before the call spends, since
	// one call to a model with no price stops every later call of the
	// session.
	Priced(model string) error
	// SubagentModel is the model a sub-agent's requests go through:
	// Model, unless the session was given one of its own for them
	// (agent.Options.SubagentStreamer), such as one whose prompt cache
	// lives for another time. A sub-agent's configuration takes it in
	// place of Model.
	SubagentModel() openresponses.Streamer
	// Reasoning is the reasoning a request to model asks for under
	// think, fitted to what the model's vendor says it takes.
	Reasoning(ctx context.Context, model string, think bool) openresponses.ReasoningConfig
	// Fit is r fitted to what model's vendor says it takes, as
	// Reasoning fits /think's effort: for an effort chosen elsewhere,
	// a catalogue entry's say. An effort fitted to none asks for no
	// summary.
	Fit(ctx context.Context, model string, r openresponses.ReasoningConfig) openresponses.ReasoningConfig
	// ChildBeforeTurn is the BeforeTurn hook a sub-agent's
	// configuration takes: the AGENTS.md files below the start
	// directory that the sub-agent's own work reaches, given as the main
	// agent's are, each once, recorded as composed from its file. Nil
	// when the session reads no AGENTS.md.
	ChildBeforeTurn() func(context.Context, agentturn.TurnStartInfo) (openresponses.Items, error)
	// ChildBeforeModelCall is the BeforeModelCall hook a sub-agent's
	// configuration takes: on an A2A caller's context (Caller) its
	// requests leave out what is the person's own, as the caller's own
	// requests do (their AGENTS.md, the definitions of the PersonOnly
	// tools); and a read's or the person's images are said, not shown,
	// to a sub-agent model that does not take images, so the
	// sub-agent's record holds what its model was sent.
	ChildBeforeModelCall() func(context.Context, *openresponses.Request) error
	// ChildPolicy is the BeforeToolCall hook of a sub-agent called name:
	// the session's policy and every extension's BeforeToolCall, with a
	// call the policy asks about put to the user from inside the run.
	// Nil when the session has no policy.
	ChildPolicy(name string) func(context.Context, agentturn.ToolCallInfo) (*agentturn.ToolDecision, error)
	// Tool is the session's tool called name, whoever added it: an
	// extension's, the kit's own (skill, a memory tool, a sub-agent) or
	// an MCP server's, one of a server held back until tool_search
	// loads it included, as the main agent would call it, its result
	// capped. It is how an extension that builds sub-agents gives one a
	// tool its call names (dax-a2a's peer_create). Having the tool decides
	// nothing: a sub-agent's calls go through ChildPolicy. False before
	// the session's kit is built, and for a name that is no tool.
	Tool(name string) (agenttool.Tool, bool)
	// StartTool is Tool, and first starts the server a name is under when
	// that server is one the session starts at its first use (an MCP server
	// a workspace offers, in a session with tool_search) and does not run
	// yet: how an extension that builds a sub-agent gives it a tool its call
	// names, ctx bounding the wait. Nil with no error for a name that is no
	// tool, and for one the policy leaves out of what is offered, whose
	// server is not started for it; an error naming the server for one that
	// did not start or has no such tool, and, under Restoring, for a name
	// that is another server's than the record's. Call it only once the
	// policy has admitted the call that asks, since it may run a command.
	StartTool(ctx context.Context, name string) (agenttool.Tool, error)
	// PeerRefused names the tools a peer created by a conversation may
	// not be given, sorted: every extension's Owns but its PeerTools.
	PeerRefused() []string
	// SubagentDepth is how many levels of sub-agents may nest below the
	// ones the main agent starts, the user's max_subagent_depth: 0 is
	// none, so only the main agent starts one. An extension whose
	// children can start children counts the levels and refuses a call
	// past it.
	SubagentDepth() int
	// ChildAfterToolCall is the AfterToolCall hook a sub-agent's
	// configuration takes: every extension's AfterToolCall, in order, as
	// the main agent runs them, and then the session's own, which keeps
	// the tasks of workspace tools (SharedTasks). A sub-agent that runs
	// in a place of its own (PlaceCell) is to call it with the cell on
	// the context, and one with a name with that (WithAgentName).
	ChildAfterToolCall() func(context.Context, agentturn.ToolResultInfo) (*agentturn.ToolOverride, error)
	// SharedTasks are the tasks that calls of workspace tools (the
	// executor's: the extensions' tool sets, and the sets none claims)
	// handed back, whichever agent of the session made the call, so that
	// an agent holding a tool can list, read and stop what runs of it, as
	// dax-tasks does. They are those the agent on ctx may see, oldest
	// first: those of an A2A caller's conversation (Caller) are that
	// conversation's alone, and the person's never a caller's; an agent in a
	// place of its own (PlaceCellFrom) sees those of its place alone, and
	// no other agent sees them; and holds says which tools the reading
	// agent holds, a task of any other tool being left out, as every task
	// is with a nil holds. The reader's own calls are among them. A task
	// is dropped some time after it ended.
	SharedTasks(ctx context.Context, holds func(tool string) bool) []SharedTask
	// Omit reports an instruction source the extension left out, as the
	// start lines show them: a repository's skills directory that is a
	// link out of it, say.
	Omit(o agentkit.Omission)
	// Log is a note for the user, as the front shows them.
	Log(format string, args ...any)
	// Rules are the rules the session was started with that are not an
	// extension's: the user's, the project's and the allows the user
	// kept, in that order, each layer's allows, asks and denies as
	// written. Empty with the policy off. An extension reads them to
	// tell the user of a rule that names something of its own that no
	// longer exists (dax-a2a: a peer's tool of an earlier version); what
	// a call gets is the policy's alone to decide.
	Rules() []Rule
	// SetMode puts the session in the permission mode (policy.Modes),
	// recorded with reason, as /mode does: during a run, from its next
	// turn. A tool the person's approval runs moves the session out of
	// a mode this way (dax-plan's exit_plan_mode).
	SetMode(ctx context.Context, mode, reason string) error
	// Kit is the session's kit once it is built, and nil while the
	// extensions' Kit options are being made: a hook that runs later,
	// AfterRun's say, starts a child agent the host runs itself through
	// it (agentkit's StartChild, ContinueChild, AttachChild and
	// ChildConfig), recorded as a subsession of the conversation and
	// decided by the session's engine under a grant scope of its own.
	Kit() *agentkit.Kit
	// DeferMCP is agentkit's WithToolSearch function for the session's
	// MCP servers: whether the server whose label is source, offering
	// tools, has them held back until the model loads them, from its
	// config's defer and, where that says nothing, their size
	// (agent.MCPDeferBytes), decided once per server for the session.
	// It holds back no other source. dax-toolsearch gives it to the
	// kit.
	DeferMCP(source string, tools []agenttool.Tool) bool
	// Deliver hands the session an input that arrives on its own time
	// (see Delivery): the answer of a sub-agent the model started and
	// went on without, say. It returns once the delivery is queued for
	// the session's next run, starting none, and fails for one the session cannot take (no kind
	// in its trigger, the session closed). It does not block, and may
	// be called from any goroutine.
	Deliver(d Delivery) error
	// CheckoutsMoved says a call may have moved the version control
	// state of the checkouts holding dirs, names relative to the
	// workspace's root, or made or removed one there: a git command
	// that commits, switches, pushes or adds a worktree. The session
	// follows each such checkout from then on, reads it again through
	// the workspace, and records an env entry, in the session the call
	// on ctx belongs to, when one changed (agentsession's env
	// checkouts). No dirs reads every checkout the session follows,
	// for a call that ran git where the caller cannot tell. It never
	// fails the call, and does nothing for a session that records
	// nothing. dax-coding calls it after a bash call that runs git; an
	// extension whose tool moves a checkout another way calls it the
	// same.
	CheckoutsMoved(ctx context.Context, dirs ...string)
	// OnClose registers fn to run when the session closes, before its
	// kit, record and workspace do, so work an extension started that
	// outlives a call (a background sub-agent) ends while what it
	// writes to is still open. The functions run once, last registered
	// first, and should return in seconds.
	OnClose(fn func())
	// Places derives places for peers, nil when the session's place cannot.
	Places() Places
}

// Renderers are the extensions' renderers for a session rooted at dir,
// for a front to hand the terminal client. Two extensions that draw one
// tool are an error, except that an extension's renderer of a name it
// declares Retired gives way to another's, whose tool it is now.
func Renderers(dir string, exts []Extension) (toolview.Renderers, error) {
	out := toolview.Renderers{}
	by := map[string]Extension{}
	for _, e := range exts {
		if e.Renderers == nil {
			continue
		}
		for name, r := range e.Renderers(dir) {
			keep, other := claims(by, e, name)
			if other != "" {
				return nil, fmt.Errorf("extensions %s and %s both draw %s", other, e.Name, name)
			}
			if keep {
				out[name] = r
			}
		}
	}
	return out, nil
}

// claims says whether what e gives for name is to be kept, by the
// extensions that gave it before, and records it in by. An extension's
// for a name it declares Retired gives way to another's, and of two
// that both declare it Retired the first is kept. other is the
// extension e's claim clashes with, "" for none.
func claims(by map[string]Extension, e Extension, name string) (keep bool, other string) {
	prev, ok := by[name]
	switch {
	case !ok:
	case slices.Contains(e.Retired, name):
		return false, ""
	case !slices.Contains(prev.Retired, name):
		return false, prev.Name
	}
	by[name] = e
	return true, ""
}

// Summarizers are the extensions' summarizers for a session rooted at
// dir, for a front to hand the terminal client beside Renderers. Two
// extensions that summarize one tool are an error.
func Summarizers(dir string, exts []Extension) (toolview.Summarizers, error) {
	out := toolview.Summarizers{}
	by := map[string]string{}
	for _, e := range exts {
		if e.Summarizers == nil {
			continue
		}
		for name, s := range e.Summarizers(dir) {
			if by[name] != "" {
				return nil, fmt.Errorf("extensions %s and %s both summarize %s", by[name], e.Name, name)
			}
			by[name] = e.Name
			out[name] = s
		}
	}
	return out, nil
}

// Origins are the extensions' Origins as the terminal client's
// classifier (console.WithToolOrigin): a tool's origin, or
// toolview.Unknown for one no extension names. Two extensions that
// name one tool are an error, a name one of them declares Retired apart,
// as for Renderers.
func Origins(exts []Extension) (func(name string) toolview.Origin, error) {
	out := map[string]toolview.Origin{}
	by := map[string]Extension{}
	for _, e := range exts {
		for name, o := range e.Origins {
			keep, other := claims(by, e, name)
			if other != "" {
				return nil, fmt.Errorf("extensions %s and %s both say where %s acts", other, e.Name, name)
			}
			if keep {
				out[name] = o
			}
		}
	}
	return func(name string) toolview.Origin { return out[name] }, nil
}

// Harness is Origins that call each of names a harness tool, for an
// extension whose tools are all the agent's own machinery.
func Harness(names ...string) map[string]toolview.Origin {
	out := make(map[string]toolview.Origin, len(names))
	for _, n := range names {
		out[n] = toolview.Harness
	}
	return out
}

// SecretsOf are the Secrets of exts, in order, each once.
func SecretsOf(exts []Extension) []string {
	var out []string
	for _, e := range exts {
		for _, n := range e.Secrets {
			if n != "" && !slices.Contains(out, n) {
				out = append(out, n)
			}
		}
	}
	return out
}

// ownGrantsKey marks a sub-agent's run whose "yes, always" stays its
// own (WithOwnGrants).
type ownGrantsKey struct{}

// WithOwnGrants is ctx, the context a sub-agent's run is prompted on
// (a host-started child's, Env.Kit's StartChild or ContinueChild), with
// the person's "yes, always" to one of its asked calls kept to that
// sub-agent: granted under its own grant scope for the rest of the
// session, not to the conversation, so neither the main agent nor any
// other sub-agent gains the rule. A background pass that writes
// unasked once the person said so (dax-memory's) is run on it, so the
// person's yes to the pass is no yes to the model they talk to.
func WithOwnGrants(ctx context.Context) context.Context {
	return context.WithValue(ctx, ownGrantsKey{}, true)
}

// OwnGrants says whether ctx is a sub-agent's run WithOwnGrants marked.
func OwnGrants(ctx context.Context) bool {
	own, _ := ctx.Value(ownGrantsKey{}).(bool)
	return own
}

// textSchema is the form of a TextQuestion: one string property,
// "answer", and dax's mark, which tells it from anyone else's form.
const textSchema = `{"type":"object","x-dax":"text-question","properties":{"answer":{"type":"string"}},"required":["answer"]}`

// TextQuestion is a question a tool asks the user for a line of text,
// not a yes or a no: "which colour?". It is a form of one string property
// with dax's mark, which every front of dax's answers with what the user
// typed: a reply that is not an explicit no is the answer, and a bare yes
// is "yes". Read the answer with TextAnswer. Only this form is answered
// so; any other form is cancelled, since its constraints (an enum, a
// pattern) are not the fronts' to check.
//
// Deprecated: dax puts no tool's question to the person, so this one is
// cancelled unshown. A tool that needs information returns the question
// as its result, for the model to answer in its next call.
func TextQuestion(message string) agenttool.Elicitation {
	return agenttool.Elicitation{Message: message, Schema: json.RawMessage(textSchema)}
}

// IsTextQuestion reports whether q is a TextQuestion: its form is
// exactly the one TextQuestion builds, mark included, however the JSON
// was spaced or ordered on its way.
func IsTextQuestion(q agenttool.Elicitation) bool {
	if len(q.Schema) == 0 || q.URL != "" {
		return false
	}
	var got, want any
	if json.Unmarshal(q.Schema, &got) != nil || json.Unmarshal([]byte(textSchema), &want) != nil {
		return false
	}
	return reflect.DeepEqual(got, want)
}

// TextAnswer is the text an accepted answer to the TextQuestion q gave:
// its form's field, or, from a front that answers with a note, the
// note, or "yes" for a bare yes. ok is false for a decline, a cancel,
// or a question that is not a TextQuestion.
//
// Deprecated: see TextQuestion.
func TextAnswer(q agenttool.Elicitation, a agenttool.Answer) (text string, ok bool) {
	if a.Action != agenttool.ActionAccept || !IsTextQuestion(q) {
		return "", false
	}
	if len(a.Content) > 0 {
		var form map[string]any
		if json.Unmarshal(a.Content, &form) == nil {
			if s, ok := form[textField].(string); ok && strings.TrimSpace(s) != "" {
				return strings.TrimSpace(s), true
			}
		}
	}
	if n := strings.TrimSpace(a.Note); n != "" {
		return n, true
	}
	return "yes", true
}

// TextContent is the form a front answers a TextQuestion with: text as
// its field.
//
// Deprecated: see TextQuestion.
func TextContent(text string) json.RawMessage {
	b, _ := json.Marshal(map[string]string{textField: text})
	return b
}

// textField is a TextQuestion's one property.
const textField = "answer"

// FixedMatchers is a Matchers for matchers that read only a call's
// arguments, a glob over one of them say, and so need nothing of the
// session.
func FixedMatchers(m map[string]agentpolicy.ToolMatcher) func(ToolEnv) map[string]agentpolicy.ToolMatcher {
	return func(ToolEnv) map[string]agentpolicy.ToolMatcher { return m }
}

// FixedHook is a BeforeToolCall for a hook that needs nothing of the
// session.
func FixedHook(h func(context.Context, agentturn.ToolCallInfo) (*agentturn.ToolDecision, error)) func(ToolEnv) func(context.Context, agentturn.ToolCallInfo) (*agentturn.ToolDecision, error) {
	return func(ToolEnv) func(context.Context, agentturn.ToolCallInfo) (*agentturn.ToolDecision, error) { return h }
}

// restoringKey marks a context as Restoring's.
type restoringKey struct{}

// Restoring is ctx as one that resolves again the tools a record names,
// rather than ones a call names now: what an extension passes to
// Env.StartTool when it builds again a sub-agent its record defines
// (dax-a2a's created peers). The session refuses there a tool of a server
// whose name means another server than it did in the record.
func Restoring(ctx context.Context) context.Context {
	return context.WithValue(ctx, restoringKey{}, true)
}

// IsRestoring says whether ctx is Restoring's.
func IsRestoring(ctx context.Context) bool {
	on, _ := ctx.Value(restoringKey{}).(bool)
	return on
}
