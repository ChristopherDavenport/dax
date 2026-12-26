// Package a2a is dax-a2a, the extension that offers the session's peers
// and agents. An agent is one the user's config names, served elsewhere
// over A2A and reached through a2a-mcp, an MCP server of them in this
// process (agents.go): agents lists them, agent_send gives one work or a
// message, agent_read and agent_cancel show and stop its tasks. A peer is
// one the main agent creates during the session (peer_create), served in
// this process: peer_send sends a message to a peer by name, in a
// conversation the peer keeps between messages, through agentturn's
// tools/a2a, and peers lists them. It is built only from what package
// extension offers any extension.
//
// These tools are control, not execution: they are added through
// the kit (Owns), so they run where the session does, with the user's
// environment and the session's questions, and never in an executor,
// which reads no config.
//
// Work that goes on is a task: the call returns once the agent or the peer
// has named it, and the task is cancelled, theirs too, by task_cancel or by
// an abort of the run that sent it. An agent's task goes on at the agent
// when the session closes and is found again on a resume.
//
// The shipped rules allow these tools and ask about a message to an agent,
// and a cancel of its task (PeerCall), which the user's config allows by
// the agent's name: peer(staging). A created peer acts under the session's
// policy, call by call, so a message to it asks nothing more.
package a2a

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/ChristopherDavenport/agentconsole/toolview"
	"github.com/ChristopherDavenport/agentkit"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"
	a2atool "github.com/ChristopherDavenport/agentturn/tools/a2a"

	"github.com/ChristopherDavenport/dax/ext/agents"
	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/internal/foreign"
	"github.com/ChristopherDavenport/dax/policy"
	"github.com/ChristopherDavenport/dax/toolrender"
	"github.com/ChristopherDavenport/workspace-mcp/tools/taskguide"
)

// Name is the extension's name, and so its rules' source:
// extension:dax-a2a.
const Name = "dax-a2a"

// The relations a peer may have to the session, as the session's
// record links its callee.
const (
	// Subsession is a remote agent whose task is the call's own work,
	// cancelled when the call is given up. It is the default.
	Subsession = a2atool.RelationSubsession
	// Peer is a remote agent whose work outlives the call and keeps its
	// own record; its task is never cancelled.
	Peer = a2atool.RelationPeer
)

// DefaultCardTimeout bounds the fetch of each peer's agent card when the
// session starts.
const DefaultCardTimeout = 5 * time.Second

// A Remote is one A2A agent the model may call, as the user's config
// names it.
type Remote struct {
	// Name is the agent's name, which agent_send's agent argument and a
	// rule, peer(<name>), name. The card's own name never replaces it.
	Name string
	// URL is where the agent's card is: the agent's base URL, the card
	// read from /.well-known/agent-card.json below it. https, or http to
	// a loopback host only.
	URL string
	// Relation is Subsession (the default when empty) or Peer.
	Relation string
	// TokenEnv names the environment variable that holds the bearer
	// token sent to the agent, at URL's origin only; empty sends none.
	// The token is never printed, logged or written.
	TokenEnv string
}

// Options configure dax-a2a.
type Options struct {
	// Remotes are the configured agents, addressed through agent_send by
	// their names; a name is given once.
	Remotes []Remote
	// CardTimeout bounds each card's fetch; zero is DefaultCardTimeout.
	CardTimeout time.Duration
	// Subagent is ext/agents' options, which a created peer's model is
	// resolved under. peer_create and the guide to it are offered only
	// when they name a sub-agent default (agents.Options.HasDefault).
	Subagent agents.Options
	// NoCreate is dax's agents setting, off: the session creates no
	// agent, so peer_create is left out, and it runs none, so a peer an
	// earlier start of the session created is listed and not sent to.
	// peer_send and peers stay. The configured agents are reached all the
	// same. A session with no sub-agent default runs no created peer either.
	NoCreate bool

	// transport carries the clients' requests; nil is
	// http.DefaultTransport. Only this package's tests set it, to trust
	// a test server's certificate.
	transport http.RoundTripper
	// watch, when set, is given the session's hub of peers. Only this
	// package's tests set it.
	watch func(*hub)
}

var (
	toolName = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_-]{0,63}$`)
	envName  = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
)

// Check reports whether r can be offered: a tool name, a URL a token
// may be sent to, a known relation and a variable's name.
func (r Remote) Check() error {
	switch {
	case !toolName.MatchString(r.Name):
		return fmt.Errorf("peer name %q: want a letter, then letters, digits, - and _, at most 64", r.Name)
	case strings.HasPrefix(strings.ToLower(r.Name), "mcp__"):
		return fmt.Errorf("peer name %q: mcp__ names an MCP server's tools", r.Name)
	case r.Name == SenderPeer:
		return fmt.Errorf("peer name %q: it means whoever sent an agent its message; choose another name", r.Name)
	}
	if err := checkURL(r.URL); err != nil {
		return fmt.Errorf("peer %s: url: %w", r.Name, err)
	}
	switch r.Relation {
	case "", Subsession, Peer:
	default:
		return fmt.Errorf("peer %s: relation %q: want %s or %s", r.Name, r.Relation, Subsession, Peer)
	}
	if r.TokenEnv != "" && !envName.MatchString(r.TokenEnv) {
		return fmt.Errorf("peer %s: token_env: %q is not a variable name", r.Name, r.TokenEnv)
	}
	return nil
}

// checkURL refuses a URL a token or a task should not be sent to: one
// that is not https, unless it is http to this machine, and one that
// carries credentials, a query or a fragment.
func checkURL(s string) error {
	u, err := url.Parse(s)
	if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") {
		return fmt.Errorf("%q: want an https:// URL", s)
	}
	if u.User != nil {
		return fmt.Errorf("%q carries credentials; name the variable that holds the token in token_env", u.Redacted())
	}
	if u.RawQuery != "" || u.Fragment != "" {
		// Not quoted: a query is where a key would be.
		return errors.New("want the agent's base URL, with no query or fragment")
	}
	if u.Scheme == "http" && !loopback(u.Hostname()) {
		return fmt.Errorf("%q: http only to a loopback host, since the request and its token would cross the network in the clear", s)
	}
	return nil
}

func loopback(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// The guides to peers. They are the main agent's alone: a sub-agent's
// and a created peer's prompt leave them out (ext/agents'
// ownInstructions). The tools' descriptions say how each works; these
// say how to divide the work, the main agent's context holding
// everything it reads to the end of the session. A front shows the user
// only the start of a peer's report, so the main agent's reply is where
// its findings reach the user.
const (
	// createGuide is the guide when a peer can be created.
	createGuide = "Your context lasts the whole session; spend it on decisions, and let peers do the reading and the routine work. " +
		"A peer is an agent of its own, running beside you, that sees only what you send it.\n" +
		"- Use one for a change you can brief completely, giving the goal, the files, the conventions and how to check it; " +
		"and for a question whose answer means reading or searching many files: ask one focused question, ask for the conclusion with paths and lines, not file contents, " +
		"give it only the tools that look, which " + CreateTool + "'s description lists, tell it to change nothing, and split a broad sweep over several peers.\n" +
		"- Create a peer and send it its first message in one response: " + CreateTool + ", then " + SendTool + " to its default conversation. " +
		"Several such pairs in one response run side by side; give them separate files.\n" +
		"- Send more work on the same subject to the peer that has the context: the next revision to a reviewer, a correction to the worker that made the change. " +
		"For unrelated work create another; an idle peer costs nothing.\n" +
		"- " + CloseTool + " ends a peer you are done with and frees its name; it refuses a peer still working.\n" +
		"- Work directly when you know the file or symbol, when the change is small, or when you need to see the code to decide.\n" +
		"- Do not repeat a search you delegated. Before you build on a peer's report, read the lines it depends on.\n" +
		"- In your reply, pass on what a peer found, since the user sees only the start of its report; do not repeat file contents or command output.\n" +
		"- A peer given " + CreateTool + ", " + SendTool + " and " + ListTool + " in " + CreateTool + "'s tools creates and uses peers of its own; they are not in the default set, and only the main agent and a peer that holds them can hand them on. A peer's default tools are those of the creating conversation's: a peer that creates one hands on what it holds of them.\n" +
		conversationGuide
	// conversationGuide is how a conversation is carried on.
	conversationGuide = "- " + SendTool + " returns once the peer has the message. What the peer says while it works, and its answer or why it stopped, arrive by themselves and wake you, so do not look for them with " + taskguide.ListTool + " or a message. " +
		"Go on with what does not need it; when only answers are left, end your turn, with no word that you are waiting. " + taskguide.ListTool + " lists what runs and " + taskguide.CancelTool + " stops one.\n" +
		"- A message to a conversation that is still working is delivered into that work.\n" +
		"- When a peer asks you a question, your next message to it is the answer.\n" +
		"- Name the conversation when you keep several with one peer; left out, it is " + DefaultConversation + "."
)

// guide is the guide to the peers the session has: "" with none
// configured and none to create.
func (o Options) guide() string {
	var out []string
	if o.creates() {
		out = append(out, createGuide)
	}
	if len(o.Remotes) > 0 {
		out = append(out, agentGuide)
	}
	return strings.Join(out, "\n")
}

// creates reports whether the options offer peer_create: it is not left
// out (NoCreate) and there is a sub-agent default. The guide and the tool
// are both decided by it.
func (o Options) creates() bool {
	return !o.NoCreate && o.Subagent.HasDefault()
}

// reportEvent is the name a peer's further answers had before tools/a2a
// named each kind (a2atool.ArtifactEvent, MessageEvent): sessions of then
// hold it.
const reportEvent = "agent.report"

// frameReport words what a peer says of a message peer_send sent while its
// task works, a further answer (a2atool.ArtifactEvent) or a message
// (a2atool.MessageEvent), as the offer the loop builds from the event item
// at every request: the header names the peer, beside which the session
// names the task, says of a message that it is one, and the text is the
// peer's itself, not the
// JSON that carries it. The report's files and data follow the text, a
// line each (reportFiles). The header says when it is the last report,
// and, for a report whose text the peer's event was too large for, how
// much of it is shown ("text_cut"). The peer's name is a remote server's
// text outside the untrusted markers, so it is cut and quoted. Data that
// is not that object is left to the session's frame.
func frameReport(tool string, ev agenttool.EventOccurrence) (extension.FramedEvent, bool) {
	if tool != SendTool || ev.Name != a2atool.ArtifactEvent && ev.Name != a2atool.MessageEvent && ev.Name != reportEvent {
		return extension.FramedEvent{}, false
	}
	var d struct {
		Agent   string `json:"agent"`
		Task    string `json:"task"`
		Text    string `json:"text"`
		TextCut *struct {
			Shown int `json:"shown_bytes"`
			Of    int `json:"of_bytes"`
		} `json:"text_cut"`
		Artifacts json.RawMessage `json:"artifacts"`
		Last      bool            `json:"last"`
	}
	if err := json.Unmarshal(ev.Data, &d); err != nil || d.Agent == "" || d.Task == "" {
		return extension.FramedEvent{}, false
	}
	lines := reportFiles(d.Artifacts)
	if d.Text == "" && lines == nil {
		return extension.FramedEvent{}, false
	}
	if d.Text != "" {
		lines = append([]string{d.Text}, lines...)
	}
	var about []string
	if ev.Name == a2atool.MessageEvent {
		about = append(about, "a message it sent while it goes on working")
	}
	if d.Last {
		about = append(about, lastReport)
	}
	if d.TextCut != nil {
		about = append(about, fmt.Sprintf("its text is cut to %d of %d bytes", d.TextCut.Shown, d.TextCut.Of))
	}
	from := "the peer " + foreign.Quote(foreign.Cut(d.Agent, reportNameBytes), reportFromBytes)
	return extension.FramedEvent{From: from, About: strings.Join(about, "; "), Text: strings.Join(lines, "\n"), MaxBytes: reportFrameBytes}, true
}

// reportFiles are a report's files and data, a line each, by name and
// without ids. A text part is in the report's text.
func reportFiles(artifacts json.RawMessage) (lines []string) {
	var list []struct {
		Name    string
		Omitted int `json:"parts_omitted"`
		Parts   []struct {
			Kind, Name, URI string
			Media           string `json:"media_type"`
			Bytes           int
			Data            json.RawMessage
		}
	}
	_ = json.Unmarshal(artifacts, &list) // what is no list has no lines
	add := func(kind, name string, what ...string) {
		if name != "" {
			kind += " " + strconv.Quote(name)
		}
		what = slices.DeleteFunc(what, func(w string) bool { return w == "" })
		lines = append(lines, "["+strings.TrimSuffix(kind+": "+strings.Join(what, ", "), ": ")+"]")
	}
	for _, a := range list {
		if a.Omitted > 0 {
			add("files and data", a.Name, fmt.Sprintf("%d parts not shown", a.Omitted))
		}
		for _, p := range a.Parts {
			var size string
			if p.Bytes > 0 {
				size = fmt.Sprintf("%d bytes", p.Bytes)
			}
			if p.Kind == "file" || p.Kind == "data" {
				add(p.Kind, cmp.Or(p.Name, a.Name), printable(p.Media), printable(p.URI), string(p.Data), size)
			}
		}
	}
	return lines
}

// printable is s as it is, and quoted where quoting would escape any of
// it: a control character, a line break, a quote.
func printable(s string) string {
	if q := strconv.Quote(s); q[1:len(q)-1] != s {
		return q
	}
	return s
}

const (
	// reportNameBytes is the most of the peer's name that a report's
	// header shows, and reportFromBytes the most that name takes quoted.
	reportNameBytes = 64
	reportFromBytes = 200
)

// reportFrameBytes is the most of a report a frame holds: a report is
// whole in the record (up to the agent's event size), and the model is
// sent what it was before reports were whole: 16 KiB of text, and a margin
// for the line saying it was cut and the bytes that neutralising the
// frame's markers adds.
const reportFrameBytes = 16<<10 + 4<<10

// New is dax-a2a over the remotes in o. It owns the peer tools
// (peer_create, peer_send, peers), the agent tools (agents, agent_send,
// agent_read, agent_cancel), offered when o names an agent, the calls a
// message to an agent and a created peer's model claim (PeerCall,
// ModelCall) and the removed task tool's model claim, task_model, so that
// a rule of the user's naming it still builds. Its rules allow the tools,
// since none does anything the policy does not decide again: each call
// a created peer makes is decided by the session's policy, and a
// message to an agent, or a cancel of its task, claims PeerCall, which
// the rules ask about and a user's rule allows by the agent's name,
// peer(staging). It
// declares the removed task, explore and fork tools retired, so that a
// call of one in an older session is asked of nobody, and keeps their
// renderers and origins, so that the call still draws.
//
// When the session starts, each remote's card is fetched, within
// o.CardTimeout; a remote whose card cannot be fetched, or whose token
// variable is not set, is no agent of the session: the session says why
// once, and a message to it is refused with the reason.
//
// No remote is a tool of its own. The renderers and origins of the
// tools they were until v0.0.70, one a remote by its name, are kept so
// that a session recorded then still draws.
func New(o Options) extension.Extension {
	e := extension.Extension{Name: Name}
	names := make([]string, len(o.Remotes))
	for i, r := range o.Remotes {
		names[i] = r.Name
	}
	// task_model is owned, with its matcher, for the rules written while
	// task was a tool: the policy refuses to build over a rule with a
	// specifier whose tool has no matcher, and such a rule is to get
	// staleRules' line, not to stop the session.
	e.Owns = append(slices.Concat(peerTools(), agentTools()), CloseTool, PeerCall, peerFilesCall, ModelCall, retiredModelCall)
	e.Policy = policy.Rules{Allow: append(slices.Concat(peerTools(), agentTools()), closeRules()...), Ask: []string{PeerCall, peerFilesCall, ModelCall}}
	// A file sent is a read: read's asks and denies hold it.
	e.HeldTo = map[string][]string{SendTool: {readTool}}
	ms := withModelMatchers(peerMatchers())
	maps.Copy(ms, closeMatchers())
	e.Matchers = extension.FixedMatchers(ms)
	// The sub-agent tools dax had: fork, task until v0.0.80 and explore
	// until v0.0.69. Declared here since dax-a2a is in every session,
	// with agents off too.
	gone := []string{retiredTask, retiredExplore, retiredFork}
	e.Retired = gone
	// A user's allow of a peer by name, or of a created peer's model by
	// id, is how the ask is lifted.
	e.Lifts = []string{PeerCall, peerFilesCall, ModelCall}
	// A peer a conversation creates may be given the peer tools: they act
	// on the loop that calls them (peers_loops.go). task_model is no tool,
	// so it is not among those a peer is refused.
	e.PeerTools = slices.Concat([]string{CreateTool, SendTool, CloseTool, ListTool}, agentTools(), []string{retiredModelCall})
	// A configured peer is in the user's own config and a created one is
	// the session's, so the rules that allow sending to them consent to
	// their reports waking the agent; a report is read in frameReport's
	// words.
	e.EventConsent = true
	e.FrameEvent = frameReport
	e.TaskWords = taskWords
	for _, r := range o.Remotes {
		if r.TokenEnv != "" {
			e.Secrets = append(e.Secrets, r.TokenEnv)
		}
	}
	e.Instructions = o.guide()
	e.Renderers = func(string) toolview.Renderers {
		out := toolrender.SubAgents()
		// A configured peer of one of those names draws as a peer.
		maps.Copy(out, toolrender.Peers(names...))
		return out
	}
	e.Origins = extension.Harness(slices.Concat(names, peerTools(), agentTools(), []string{CloseTool}, gone)...)
	e.Kit = func(env extension.Env) ([]agentkit.Option, error) {
		seen := map[string]bool{}
		for _, r := range o.Remotes {
			if err := r.Check(); err != nil {
				return nil, fmt.Errorf("%s: %w", Name, err)
			}
			if seen[r.Name] {
				return nil, fmt.Errorf("%s: peer %s is configured twice; a peer's name is how it is addressed", Name, r.Name)
			}
			seen[r.Name] = true
		}
		timeout := o.CardTimeout
		if timeout <= 0 {
			timeout = DefaultCardTimeout
		}
		// The cards are fetched at once; what each found is said in
		// the config's order.
		remotes := make([]remotePeer, len(o.Remotes))
		var wg sync.WaitGroup
		for i, r := range o.Remotes {
			wg.Go(func() {
				a := remotePeer{r: r}
				a.client, a.card, a.err = dial(context.Background(), r, timeout, o.transport)
				remotes[i] = a
			})
		}
		wg.Wait()
		// A rule naming a tool that is gone says so.
		staleRules(env, names)
		h := newHub(env, o.Subagent)
		h.noCreate, h.creates = o.NoCreate, o.creates()
		for _, a := range remotes {
			if a.err != nil {
				env.Log("[peer %s not offered: %v]", a.r.Name, a.err)
			}
		}
		h.remotes = remotes
		h.main()
		if o.watch != nil {
			o.watch(h)
		}
		offered, err := h.tools(len(o.Remotes) > 0)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", Name, err)
		}
		if len(o.Remotes) > 0 {
			ctx, cancel := context.WithTimeout(context.Background(), closeWait)
			defer cancel()
			agentic, err := h.listedAgentTools(ctx)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", Name, err)
			}
			offered = append(offered, agentic...)
		}
		return []agentkit.Option{agentkit.WithTools(offered...)}, nil
	}
	return e
}

// unoffered is why dial gave no client: plain words for a model, with
// no URL, variable name or library error in them, around the cause, which
// is what the person's note says.
type unoffered struct {
	plain string
	error
}

// Unwrap returns the cause.
func (u unoffered) Unwrap() error { return u.error }

// unread is the plain words for a card that gave no client.
const unread = "it could not be reached, or its description could not be read"

// exchanged is a peer's tool as dax sends with it.
type exchanged struct {
	agenttool.Tool
	// capsReports is set for a configured peer's tool, whose calls take
	// at most maxReports reports each (capReports).
	capsReports bool
}

// Close implements io.Closer: it cancels the tasks the tool left waiting
// on a question.
func (t exchanged) Close() error {
	if c, ok := t.Tool.(io.Closer); ok {
		return c.Close()
	}
	return nil
}

// Annotations implements agenttool.Annotated: a remote agent is an
// open world, whose answer may say anything (extension.Run.OpenWorld).
func (t exchanged) Annotations() agenttool.Annotations {
	a := agenttool.AnnotationsOf(t.Tool)
	a.OpenWorld = true
	return a
}

// ResumeTask implements agenttool.TaskResumer: the peer's tool finds
// again, by its ID, a task a call handed back before the session ended
// (a served agent's task held open for work it left running), which
// the wrapper would otherwise hide.
func (t exchanged) ResumeTask(ctx context.Context, started agenttool.Background) (agenttool.Task, error) {
	if t.capsReports {
		ctx = capReports(ctx)
	}
	return agenttool.ResumeTaskOf(ctx, t.Tool, started)
}

func (t exchanged) Execute(ctx context.Context, call agenttool.Call) (agenttool.Result, error) {
	if t.capsReports {
		ctx = capReports(ctx)
	}
	return t.Tool.Execute(ctx, call)
}

// lastReport is what the last event a call may emit says of those after
// it (reportCap).
const lastReport = "this call's last report: later answers come only with the task's result, and cancelling the task loses them"

// maxReports is the most reports and messages (a2atool.ArtifactEvent and
// MessageEvent together) one call of a configured peer's tool may emit. Each
// may start a run of an idle agent, and a remote server that keeps writing
// held statuses could otherwise do so for ever. tools/a2a keeps the text of
// a refused report for the task's final result (its reportHeld), which a
// task that is cancelled, or never ends, does not give: the last one says
// so. A refused message is not delivered.
const maxReports = 32

// capReports is ctx with its inbox, when it has one, taking at most
// maxReports reports, counted for the one call ctx is.
func capReports(ctx context.Context) context.Context {
	sink, ok := agenttool.EventsFrom(ctx)
	if !ok {
		return ctx
	}
	return agenttool.ContextWithEvents(ctx, capSink(sink))
}

// capSink is sink behind a reportCap, an agenttool.EventPositioner only
// when sink is one.
func capSink(sink agenttool.EventSink) agenttool.EventSink {
	c := &reportCap{EventSink: sink}
	if p, ok := sink.(agenttool.EventPositioner); ok {
		return positionedCap{reportCap: c, EventPositioner: p}
	}
	return c
}

// reportCap passes the first maxReports reports and messages to its sink and
// refuses each later one; the last it passes is marked as that (marked), for
// frameReport. Other events and Gap pass through. It is safe for
// concurrent use when its sink is.
type reportCap struct {
	agenttool.EventSink
	reports atomic.Int64
}

// Emit implements agenttool.EventSink.
func (c *reportCap) Emit(ctx context.Context, ev agenttool.EventOccurrence) error {
	if ev.Name == a2atool.ArtifactEvent || ev.Name == a2atool.MessageEvent {
		switch n := c.reports.Add(1); {
		case n > maxReports:
			return fmt.Errorf("more than %d reports of one call", maxReports)
		case n == maxReports:
			// The member is a few bytes more than tools/a2a sized the
			// report to: a report the mark would push over the agent's
			// bound goes unmarked, never lost (agentturn.ErrEventTooLarge).
			last := ev
			last.Data = marked(ev.Data)
			err := c.EventSink.Emit(ctx, last)
			if !errors.Is(err, agentturn.ErrEventTooLarge) {
				return err
			}
		}
	}
	return c.EventSink.Emit(ctx, ev)
}

// marked is a report's data with the member "last" set, written at the
// end so that the members keep their order (the text first), or data as it
// is when it is no object.
func marked(data json.RawMessage) json.RawMessage {
	trim := bytes.TrimSpace(data)
	if len(trim) < 2 || trim[0] != '{' || trim[len(trim)-1] != '}' || !json.Valid(trim) {
		return data
	}
	body := bytes.TrimSpace(trim[1 : len(trim)-1])
	if len(body) == 0 {
		return json.RawMessage(`{"last":true}`)
	}
	return json.RawMessage(string(trim[:len(trim)-1]) + `,"last":true}`)
}

// positionedCap is a reportCap over a sink that takes positions.
type positionedCap struct {
	*reportCap
	agenttool.EventPositioner
}

// origin is u's scheme, host and port, the port filled in.
func origin(u *url.URL) string {
	port := u.Port()
	if port == "" {
		port = map[string]string{"http": "80", "https": "443"}[u.Scheme]
	}
	return u.Scheme + "://" + net.JoinHostPort(strings.ToLower(u.Hostname()), port)
}

// clip cuts s to n bytes on a rune boundary, ending in … when it cut.
func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n] + "…"
}
