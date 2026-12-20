// Package a2a is dax-a2a, the extension that offers the session's peers:
// agents it converses with over A2A. A peer is one the user's config
// names, served elsewhere, or one the main agent creates during the
// session (peer_create), served in this process. Establishing the two
// differs; conversing is the same: peer_send sends a message to a peer
// by name, in a conversation the peer keeps between messages, through
// agentturn's tools/a2a, and peers lists them. It is built only from
// what package extension offers any extension.
//
// The peer tools are control, not execution: they are added through
// the kit (Owns), so they run where the session does, with the user's
// environment and the session's questions, and never in an executor,
// which reads no config.
//
// A configured peer's relation decides what an abandoned call does. A
// subsession's task (the default) is the call's own work: when the call
// is given up, an abort say, tools/a2a sends tasks/cancel and returns
// without waiting. A peer's task outlives the call and is never
// cancelled. A peer's question during a call is put to whoever answers
// the session's questions, as a tool's own question is; with nobody to
// answer, the call ends with the question for the model.
//
// The shipped rules allow the three tools and ask about a message to a
// configured peer (PeerCall), which the user's config allows by the
// peer's name: peer(staging). A created peer acts under the session's
// policy, call by call, so a message to it asks nothing more.
package a2a

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/url"
	"os"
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
	fronta2a "github.com/ChristopherDavenport/agentturn/front/a2a"
	a2atool "github.com/ChristopherDavenport/agentturn/tools/a2a"
	"github.com/ChristopherDavenport/openresponses"
	"github.com/a2aproject/a2a-go/a2a"
	"github.com/a2aproject/a2a-go/a2aclient"
	"github.com/a2aproject/a2a-go/a2aclient/agentcard"

	"github.com/ChristopherDavenport/dax/ext/agents"
	"github.com/ChristopherDavenport/dax/ext/boxpeer"
	"github.com/ChristopherDavenport/dax/extension"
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
	// Name is the peer's name, which peer_send's peer argument and a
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
	// Remotes are the configured peers, addressed through peer_send by
	// their names; a name is given once.
	Remotes []Remote
	// CardTimeout bounds each card's fetch; zero is DefaultCardTimeout.
	CardTimeout time.Duration
	// Subagent is dax-agents' options, which a created peer's model is
	// resolved under. peer_create and the guide to it are offered only
	// when they name a sub-agent default (agents.Options.HasDefault).
	Subagent agents.Options
	// NoCreate is dax's agents setting, off: the session creates no
	// agent, so peer_create is left out, and it runs none, so a peer an
	// earlier start of the session created is listed and not sent to.
	// peer_send and peers stay, for the configured peers. A session with
	// no sub-agent default runs no created peer either.
	NoCreate bool

	// Clones is the registry dax-peer reads, which the peers with a place of
	// their own are put in. nil registers none, and bring hands nothing over.
	Clones *boxpeer.Registry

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
// and a created peer's prompt leave them out (dax-agents'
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
		"give it only the tools that look, which " + CreateTool + "'s description lists, so it changes nothing, and split a broad sweep over several peers.\n" +
		"- Create a peer and send it its first message in one response: " + CreateTool + ", then " + SendTool + " to its default conversation. " +
		"Several such pairs in one response run side by side; give them separate files.\n" +
		"- Send more work on the same subject to the peer that has the context: the next revision to a reviewer, a correction to the worker that made the change. " +
		"For unrelated work create another; an idle peer costs nothing.\n" +
		"- background: true on " + SendTool + " returns at once and delivers the answer later, as the call's late result, which wakes you; use it for work that is not on the path of your next step. " +
		"When all that is left is its answer, end your turn: that is how you wait. " + taskguide.ListTool + " lists what runs and " + taskguide.CancelTool + " stops one. " +
		"A background peer asks the user as a foreground one does; if nobody answers, a call the policy asks about stops it.\n" +
		"- " + CloseTool + " ends a peer you are done with and frees its name, and a clone peer's place; it refuses a peer still working or whose place holds work you have not brought.\n" +
		"- Work directly when you know the file or symbol, when the change is small, or when you need to see the code to decide.\n" +
		"- Do not repeat a search you delegated. Before you build on a peer's report, read the lines it depends on.\n" +
		"- In your reply, pass on what a peer found, since the user sees only the start of its report; do not repeat file contents or command output.\n" +
		"- A peer given " + CreateTool + ", " + SendTool + " and " + ListTool + " in " + CreateTool + "'s tools creates and uses peers of its own; they are not in the default set, and only the main agent and a peer that holds them can hand them on. A peer's default tools are those of the creating conversation's: a peer that creates one hands on what it holds of them.\n" +
		conversationGuide
	// configuredGuide is the guide when the peers are the configured ones
	// alone.
	configuredGuide = "Peers are agents you hold a conversation with.\n" + conversationGuide
	// conversationGuide is how a conversation is carried on.
	conversationGuide = "- A message to a conversation that is still working is delivered into that work.\n" +
		"- A peer whose work goes on after it answered reports as it goes: each further answer arrives by itself, so do not ask for it.\n" +
		"- When a peer asks you a question, your next message to it is the answer.\n" +
		"- Name the conversation when you keep several with one peer; left out, it is " + DefaultConversation + "."
)

// guide is the guide to the peers the session has: "" with none
// configured and none to create.
func (o Options) guide() string {
	switch {
	case o.creates():
		return createGuide
	case len(o.Remotes) > 0:
		return configuredGuide
	}
	return ""
}

// creates reports whether the options offer peer_create: it is not left
// out (NoCreate) and there is a sub-agent default. The guide and the tool
// are both decided by it.
func (o Options) creates() bool {
	return !o.NoCreate && o.Subagent.HasDefault()
}

// frameReport words a held peer's further answer (a2atool.ReportEvent)
// to a message peer_send sent, as the offer the loop builds from the
// event item at every request: the header names the peer and its task,
// and the text is the answer itself, not the JSON that carries it. The
// report's artifacts follow the text as their compact JSON (a file part
// is its URI and size, never its bytes); a report whose text the peer's
// event was too large for says how much of it is shown ("text_cut").
// Data that is not that object is left to the session's frame.
func frameReport(tool string, ev agenttool.EventOccurrence) (extension.FramedEvent, bool) {
	if tool != SendTool || ev.Name != a2atool.ReportEvent {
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
	var artifacts []json.RawMessage
	if json.Unmarshal(d.Artifacts, &artifacts) != nil || len(artifacts) == 0 {
		artifacts = nil
	}
	if d.Text == "" && artifacts == nil {
		return extension.FramedEvent{}, false
	}
	// The task's ID is the remote server's text, and About is outside
	// the untrusted markers: it is quoted, as the name is.
	about := fmt.Sprintf("a further answer of the agent %q, on its task %q", d.Agent, d.Task)
	if d.TextCut != nil {
		about += fmt.Sprintf("; its text is cut to %d of %d bytes", d.TextCut.Shown, d.TextCut.Of)
	}
	if d.Last {
		// First, since About is cut at its end.
		about = lastReport + "; " + about
	}
	text := d.Text
	if artifacts != nil {
		var buf bytes.Buffer
		if json.Compact(&buf, d.Artifacts) == nil {
			if text != "" {
				text += "\n"
			}
			text += "[artifacts: " + buf.String() + "]"
		}
	}
	return extension.FramedEvent{About: about, Text: text, MaxBytes: reportFrameBytes}, true
}

// reportFrameBytes is the most of a report a frame holds: a report is
// whole in the record (up to the agent's event size), and the model is
// sent what it was before reports were whole: 16 KiB of text, and a margin
// for the line saying it was cut and the bytes that neutralising the
// frame's markers adds.
const reportFrameBytes = 16<<10 + 4<<10

// New is dax-a2a over the remotes in o. It owns the peer tools
// (peer_create, peer_send, peers), the calls a message to a configured
// peer and a created peer's model claim (PeerCall, ModelCall) and the
// removed task tool's model claim, task_model, so that a rule of the
// user's naming it still builds. Its rules allow the three tools,
// since none does anything the policy does not decide again: each call
// a created peer makes is decided by the session's policy, and a
// message to a configured peer claims PeerCall, which the rules ask
// about and a user's rule allows by the peer's name, peer(staging). It
// declares the removed task and explore tools retired, so that a call of
// one in an older session is asked of nobody.
//
// When the session starts, each remote's card is fetched, within
// o.CardTimeout; a remote whose card cannot be fetched, or whose token
// variable is not set, is no peer of the session: the session says why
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
	e.Owns = append(slices.Clone(peerTools()), CloseTool, PeerCall, ModelCall, retiredModelCall)
	e.Policy = policy.Rules{Allow: append(slices.Clone(peerTools()), closeRules()...), Ask: []string{PeerCall, ModelCall}}
	ms := withModelMatchers(peerMatchers())
	maps.Copy(ms, closeMatchers())
	e.Matchers = extension.FixedMatchers(ms)
	// The sub-agent tools, task until v0.0.80 and explore until v0.0.69.
	// Declared here since dax-a2a is in every session, with agents off
	// too.
	e.Retired = []string{retiredTask, "explore"}
	// A user's allow of a peer by name, or of a created peer's model by
	// id, is how the ask is lifted.
	e.Lifts = []string{PeerCall, ModelCall}
	// A fork may list the peers. It may not send or create: a
	// conversation is one sequence the session keeps, and a fork's
	// message would enter it unseen by the main conversation, under a
	// task (held or background) no fork keeps.
	// task_model is no tool, so it is not named to a fork as refused.
	e.ForkTools = []string{ListTool, retiredModelCall}
	// A peer a conversation creates may be given the peer tools: they act
	// on the loop that calls them (peers_loops.go).
	e.PeerTools = []string{CreateTool, SendTool, CloseTool}
	// A configured peer is in the user's own config and a created one is
	// the session's, so the rules that allow sending to them consent to
	// their reports waking the agent; a report is read in frameReport's
	// words.
	e.EventConsent = true
	e.FrameEvent = frameReport
	for _, r := range o.Remotes {
		if r.TokenEnv != "" {
			e.Secrets = append(e.Secrets, r.TokenEnv)
		}
	}
	e.Instructions = o.guide()
	e.Renderers = func(string) toolview.Renderers { return toolrender.Peers(names...) }
	e.Origins = extension.Harness(append(slices.Clone(names), append(peerTools(), CloseTool)...)...)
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
		links := make([]link, len(o.Remotes))
		errs := make([]error, len(o.Remotes))
		var wg sync.WaitGroup
		for i, r := range o.Remotes {
			wg.Go(func() { links[i], errs[i] = connect(context.Background(), r, timeout, o.transport) })
		}
		wg.Wait()
		// A rule naming a tool that is gone says so.
		staleRules(env, names)
		h := newHub(env, o.Subagent)
		h.clones = o.Clones
		h.noCreate, h.creates = o.NoCreate, o.creates()
		for i, r := range o.Remotes {
			if errs[i] != nil {
				env.Log("[peer %s not offered: %v]", r.Name, errs[i])
			}
			h.remotes = append(h.remotes, remotePeer{r: r, l: links[i], err: errs[i]})
		}
		h.main()
		if o.watch != nil {
			o.watch(h)
		}
		offered, err := h.tools(len(o.Remotes) > 0)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", Name, err)
		}
		return []agentkit.Option{agentkit.WithTools(offered...)}, nil
	}
	return e
}

// connect fetches r's card and builds a client of the
// card's JSON-RPC endpoint, which must be at r's origin: the card, not
// the user, names it, so a card that sends the work elsewhere (another
// host, a port on this machine) is refused here and the peer is not
// offered. The client sends the token, refuses a redirect to another
// origin, and tells each call the endpoint it reached
// (ObserveEndpoint).
func connect(ctx context.Context, r Remote, timeout time.Duration, rt http.RoundTripper) (link, error) {
	if rt == nil {
		rt = http.DefaultTransport
	}
	token := ""
	if r.TokenEnv != "" {
		if token = os.Getenv(r.TokenEnv); token == "" {
			return link{}, fmt.Errorf("$%s, its token_env, is not set", r.TokenEnv)
		}
	}
	base, _ := url.Parse(r.URL) // checked
	g := guard{origin: origin(base), token: token}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var ropts []agentcard.ResolveOption
	if token != "" {
		ropts = append(ropts, agentcard.WithRequestHeader("Authorization", "Bearer "+token))
	}
	cardClient := &http.Client{Timeout: timeout, CheckRedirect: g.redirect, Transport: limitBody{rt: rt, n: maxCardBytes}}
	card, err := agentcard.NewResolver(cardClient).Resolve(ctx, r.URL, ropts...)
	if err != nil {
		return link{}, fmt.Errorf("its agent card: %w", err)
	}
	endpoint, ok := jsonRPCEndpoint(card)
	if !ok {
		return link{}, errors.New("its agent card names no JSON-RPC endpoint")
	}
	u, err := url.Parse(endpoint)
	if err != nil || u.Host == "" || origin(u) != g.origin || checkURL(endpointOf(u)) != nil {
		return link{}, fmt.Errorf("its agent card names the endpoint %q, which is not at %s", endpoint, g.origin)
	}
	// The client is built over the one endpoint checked, whatever else
	// the card lists.
	one := *card
	one.URL, one.PreferredTransport, one.AdditionalInterfaces = endpoint, a2a.TransportProtocolJSONRPC, nil
	// The configured name is the peer's, in a question about one of its
	// calls as everywhere else.
	one.Name = r.Name
	// The JSON-RPC client has no deadline of its own: a task runs as
	// long as its call does, and an abort ends the call.
	client, err := a2aclient.NewFromCard(ctx, &one,
		a2aclient.WithJSONRPCTransport(&http.Client{CheckRedirect: g.redirect, Transport: rt}),
		a2aclient.WithInterceptors(g, a2atool.ObserveEndpoint()))
	if err != nil {
		return link{}, fmt.Errorf("its agent card: %w", err)
	}
	return link{client: client, card: &one, description: selfDescription(card)}, nil
}

// exchanged is a peer's tool whose output, or error, ends with the
// call's own exchange with the person: what the agent asked and what
// was answered in the person's name, so the model knows what the agent
// was told. It is the call's result, not a note: a note the person
// gave is said once, by the loop, in their voice.
type exchanged struct {
	agenttool.Tool
	// capsReports is set for a configured peer's tool, whose calls take
	// at most maxReports reports each (capReports).
	capsReports bool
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
	x := &exchange{}
	res, err := t.Tool.Execute(context.WithValue(ctx, exchangeKey{}, x), call)
	said := x.text()
	switch {
	case said == "":
	case err != nil:
		err = fmt.Errorf("%w\n\n%s", err, said)
	case len(res.Output.Parts) > 0:
		res.Output.Parts = append(res.Output.Parts, &openresponses.Text{Text: "\n\n" + said})
	default:
		res.Output.Text += "\n\n" + said
	}
	return res, err
}

// lastReport is what the last report a call may emit says of those after
// it (reportCap).
const lastReport = "this call's last report: later answers come only with the task's result, and cancelling the task loses them"

// maxReports is the most reports (a2atool.ReportEvent) one call of a
// configured peer's tool may emit. Each report may start a run of an
// idle agent, and a remote server that keeps writing held statuses could
// otherwise do so for ever. tools/a2a keeps the text of a refused report
// for the task's final result (its reportHeld), which a task that is
// cancelled, or never ends, does not give: the last report says so.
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

// reportCap passes the first maxReports reports to its sink and refuses
// each later one; the last it passes is marked as that (marked), for
// frameReport. Other events and Gap pass through. It is safe for
// concurrent use when its sink is.
type reportCap struct {
	agenttool.EventSink
	reports atomic.Int64
}

// Emit implements agenttool.EventSink.
func (c *reportCap) Emit(ctx context.Context, ev agenttool.EventOccurrence) error {
	if ev.Name == a2atool.ReportEvent {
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

type exchangeKey struct{}

// exchange is what one call's answers said, in order.
type exchange struct {
	mu    sync.Mutex
	lines []string
}

func (x *exchange) add(line string) {
	x.mu.Lock()
	defer x.mu.Unlock()
	x.lines = append(x.lines, line)
}

func (x *exchange) text() string {
	x.mu.Lock()
	defer x.mu.Unlock()
	return strings.Join(x.lines, "\n")
}

// jsonRPCEndpoint is the URL of the first JSON-RPC interface the card
// names, in its order of preference: its own URL, whose transport is
// JSON-RPC when the card names none, then its additional interfaces.
func jsonRPCEndpoint(card *a2a.AgentCard) (string, bool) {
	if card.URL != "" && (card.PreferredTransport == "" || card.PreferredTransport == a2a.TransportProtocolJSONRPC) {
		return card.URL, true
	}
	for _, i := range card.AdditionalInterfaces {
		if i.Transport == a2a.TransportProtocolJSONRPC && i.URL != "" {
			return i.URL, true
		}
	}
	return "", false
}

// maxCardBytes bounds an agent card's body: a card is a few kilobytes,
// and the start of a session must not read a stream into memory.
const maxCardBytes = 1 << 20

// limitBody fails a response whose body runs past n bytes.
type limitBody struct {
	rt http.RoundTripper
	n  int64
}

func (l limitBody) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := l.rt.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	resp.Body = &capped{rc: resp.Body, left: l.n}
	return resp, nil
}

type capped struct {
	rc   io.ReadCloser
	left int64
}

func (c *capped) Read(p []byte) (int, error) {
	if c.left <= 0 {
		// One byte more tells a body at the bound from one past it.
		var b [1]byte
		if n, _ := c.rc.Read(b[:]); n > 0 {
			return 0, fmt.Errorf("the card is over %d bytes", maxCardBytes)
		}
		return 0, io.EOF
	}
	if int64(len(p)) > c.left {
		p = p[:c.left]
	}
	n, err := c.rc.Read(p)
	c.left -= int64(n)
	return n, err
}

func (c *capped) Close() error { return c.rc.Close() }

// guard is the client's interceptor: it refuses a request to any origin
// but the configured one, which connect checked the card's endpoint
// against, and adds the token.
type guard struct {
	a2aclient.PassthroughInterceptor
	origin, token string
}

func (g guard) Before(ctx context.Context, req *a2aclient.Request) (context.Context, error) {
	u, err := url.Parse(req.BaseURL)
	if err != nil || origin(u) != g.origin {
		return ctx, fmt.Errorf("the endpoint %q is not at %s", req.BaseURL, g.origin)
	}
	if g.token != "" {
		req.Meta.Append("Authorization", "Bearer "+g.token)
	}
	return ctx, nil
}

// redirect refuses a redirect to another origin, on the card's fetch
// and on a call alike. Go's client keeps the Authorization header on a
// redirect to a subdomain, to another port and from https to http, so
// a redirect to anywhere but the configured origin is not followed at
// all.
func (g guard) redirect(req *http.Request, via []*http.Request) error {
	if len(via) >= 10 {
		return errors.New("stopped after 10 redirects")
	}
	if origin(req.URL) != g.origin {
		return fmt.Errorf("a redirect to %s, another origin than %s, is not followed", origin(req.URL), g.origin)
	}
	return nil
}

// endpointOf is u without its query and fragment, which an endpoint may
// carry where a configured URL may not.
func endpointOf(u *url.URL) string {
	c := *u
	c.RawQuery, c.ForceQuery, c.Fragment, c.RawFragment = "", false, "", ""
	return c.String()
}

// origin is u's scheme, host and port, the port filled in.
func origin(u *url.URL) string {
	port := u.Port()
	if port == "" {
		port = map[string]string{"http": "80", "https": "443"}[u.Scheme]
	}
	return u.Scheme + "://" + net.JoinHostPort(strings.ToLower(u.Hostname()), port)
}

// maxDescription bounds what the card's description and skills add to
// what peers says of a peer, which the model reads.
const maxDescription = 2000

// selfDescription is what the card says of its agent: its description
// and its skills, clipped.
func selfDescription(card *a2a.AgentCard) string {
	var self strings.Builder
	self.WriteString(strings.TrimSpace(card.Description))
	for _, s := range card.Skills {
		self.WriteString("\n- ")
		self.WriteString(s.Name)
		if s.Description != "" {
			self.WriteString(": ")
			self.WriteString(s.Description)
		}
	}
	return clip(strings.TrimSpace(self.String()), maxDescription)
}

// maxQuestion bounds the remote agent's question as the person is asked
// it.
const maxQuestion = 1000

// answerer puts a remote agent's question, asked while a call to r
// runs, to whoever answers the session's questions, through the
// elicitor on the call's context, as a tool's own question goes: a
// question for a line of text (extension.TextQuestion). An answer is
// sent on the same task. A refusal ends the call with the question,
// and the task is given up as an aborted call's is; so is a call
// aborted while the question waits. With nobody to ask, or a question
// not answered, the call ends input-required, the question for the
// model: nothing answers in the person's place.
//
// A status that waits on calls the remote's policy escalated to this
// caller (front/a2a's escalated calls), which WithAskCaller could not
// put to a person (nobody was there, the question was cancelled, or
// the ask failed), is not answered here either: a text answer cannot
// approve a call, and nothing refuses one in the person's place. The
// call ends input-required naming the pending calls, one rule for a
// created peer and a configured remote (before v0.0.71 such a call was
// refused with a note and the remote went on).
func answerer(r Remote) a2atool.InputRequired {
	return func(ctx context.Context, _ a2atool.TaskInfo, q *a2a.Message) ([]a2a.Part, error) {
		if escalatedCalls(q) {
			return nil, agentturn.ErrInputRequired
		}
		elicit, ok := agenttool.ElicitorFrom(ctx)
		if !ok {
			return nil, agentturn.ErrInputRequired
		}
		question := questionOf(q)
		// Who asks comes first, then how to answer, and the remote's
		// text last and quoted, so it cannot pass for either.
		ask := extension.TextQuestion(fmt.Sprintf("the A2A agent %s (%s) needs an answer to go on: reply with it, or refuse. It says: %s", r.Name, r.URL, question))
		ans, err := elicit(ctx, ask)
		if cerr := ctx.Err(); cerr != nil {
			// Given up while the question waited: the task is stopped
			// as an aborted call's.
			return nil, cerr
		}
		if err != nil {
			return nil, fmt.Errorf("%w: %v", agentturn.ErrInputRequired, err)
		}
		if reply, ok := extension.TextAnswer(ask, ans); ok {
			if x, ok := ctx.Value(exchangeKey{}).(*exchange); ok {
				x.add(fmt.Sprintf("%s asked %s and the user answered %s.", r.Name, question, strconv.Quote(reply)))
			}
			return []a2a.Part{a2a.TextPart{Text: reply}}, nil
		}
		if ans.Action == agenttool.ActionDecline {
			return nil, &DeclinedError{Peer: r.Name, Question: question, Note: ans.Note}
		}
		return nil, agentturn.ErrInputRequired
	}
}

// escalatedCalls reports whether the status q waits on calls the remote
// escalated to this caller for approval.
func escalatedCalls(q *a2a.Message) bool {
	if q == nil {
		return false
	}
	escalated, _ := q.Metadata[fronta2a.MetaEscalatedCalls].([]any)
	return len(escalated) > 0
}

// DeclinedError ends a call whose remote agent asked a question that was
// refused. The model reads the question; what the person said with the
// refusal, Note, reaches it once, in the person's own voice, as every
// note on a question does, and is not repeated here.
type DeclinedError struct {
	Peer, Question, Note string
}

func (e *DeclinedError) Error() string {
	return fmt.Sprintf("%s asked %s and the question was declined", e.Peer, e.Question)
}

// questionOf is the text of a remote agent's question, clipped and
// quoted, with a count of the parts that are not text.
func questionOf(q *a2a.Message) string {
	var b strings.Builder
	other := 0
	if q != nil {
		for _, p := range q.Parts {
			if t, ok := p.(a2a.TextPart); ok {
				b.WriteString(t.Text)
			} else {
				other++
			}
		}
	}
	s := strings.TrimSpace(b.String())
	if s == "" {
		return "nothing (an empty question)"
	}
	// Quoted, its newlines and control characters escaped, so the
	// remote's text reads as one quotation and redraws nothing.
	s = strconv.Quote(clip(s, maxQuestion))
	if other > 0 {
		s += " (and " + strconv.Itoa(other) + " parts that are not text)"
	}
	return s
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
