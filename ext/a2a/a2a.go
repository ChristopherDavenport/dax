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
// A message is a task: the call returns once the peer has it, and the task
// is cancelled, the peer's too, by task_cancel or by an abort of the run that
// sent it. A configured peer's relation matters only to a call given up while
// it waits for the peer itself, as where no tasks are kept: a subsession's
// task (the default) is sent tasks/cancel, and a peer's is left alone. A
// peer's question about a
// permission is put to whoever answers the session's questions; its other
// questions are the task's result, and the next message answers them.
//
// The shipped rules allow the three tools and ask about a message to a
// configured peer (PeerCall), which the user's config allows by the
// peer's name: peer(staging). A created peer acts under the session's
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
	a2atool "github.com/ChristopherDavenport/agentturn/tools/a2a"
	"github.com/a2aproject/a2a-go/a2a"
	"github.com/a2aproject/a2a-go/a2aclient"
	"github.com/a2aproject/a2a-go/a2aclient/agentcard"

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
	// Subagent is ext/agents' options, which a created peer's model is
	// resolved under. peer_create and the guide to it are offered only
	// when they name a sub-agent default (agents.Options.HasDefault).
	Subagent agents.Options
	// NoCreate is dax's agents setting, off: the session creates no
	// agent, so peer_create is left out, and it runs none, so a peer an
	// earlier start of the session created is listed and not sent to.
	// peer_send and peers stay, for the configured peers. A session with
	// no sub-agent default runs no created peer either.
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
	// configuredGuide is the guide when the peers are the configured ones
	// alone.
	configuredGuide = "Peers are agents you hold a conversation with.\n" + conversationGuide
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
// (peer_create, peer_send, peers), the calls a message to a configured
// peer and a created peer's model claim (PeerCall, ModelCall) and the
// removed task tool's model claim, task_model, so that a rule of the
// user's naming it still builds. Its rules allow the three tools,
// since none does anything the policy does not decide again: each call
// a created peer makes is decided by the session's policy, and a
// message to a configured peer claims PeerCall, which the rules ask
// about and a user's rule allows by the peer's name, peer(staging). It
// declares the removed task, explore and fork tools retired, so that a
// call of one in an older session is asked of nobody, and keeps their
// renderers and origins, so that the call still draws.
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
	e.Owns = append(slices.Clone(peerTools()), CloseTool, PeerCall, peerFilesCall, ModelCall, retiredModelCall)
	e.Policy = policy.Rules{Allow: append(slices.Clone(peerTools()), closeRules()...), Ask: []string{PeerCall, peerFilesCall, ModelCall}}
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
	e.PeerTools = []string{CreateTool, SendTool, CloseTool, ListTool, retiredModelCall}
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
	e.Origins = extension.Harness(slices.Concat(names, peerTools(), []string{CloseTool}, gone)...)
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
			return link{}, unoffered{"its token is not set", fmt.Errorf("$%s, its token_env, is not set", r.TokenEnv)}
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
		return link{}, unoffered{unread, fmt.Errorf("its agent card: %w", err)}
	}
	endpoint, ok := jsonRPCEndpoint(card)
	if !ok {
		return link{}, unoffered{"it takes no messages this program can send", errors.New("its agent card names no JSON-RPC endpoint")}
	}
	u, err := url.Parse(endpoint)
	if err != nil || u.Host == "" || origin(u) != g.origin || checkURL(endpointOf(u)) != nil {
		return link{}, unoffered{"its description names another address than its own", fmt.Errorf("its agent card names the endpoint %q, which is not at %s", endpoint, g.origin)}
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
		a2aclient.WithInterceptors(g, contextDefault{}, a2atool.ObserveEndpoint()))
	if err != nil {
		return link{}, unoffered{unread, fmt.Errorf("its agent card: %w", err)}
	}
	return link{client: client, card: &one, description: selfDescription(card)}, nil
}

// unoffered is why connect offered no peer: plain words for a model, with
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
	// contextID, when set, is the context a message that names no task
	// and no context is sent in (contextDefault).
	contextID func() string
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
	if t.contextID != nil {
		ctx = context.WithValue(ctx, contextIDKey{}, t.contextID)
	}
	return t.Tool.Execute(ctx, call)
}

type contextIDKey struct{}

// contextDefault gives a message that starts a task the context of its
// conversation, when the call knows one (exchanged.contextID). The
// conversation's tool is made before the peer has named it.
type contextDefault struct {
	a2aclient.PassthroughInterceptor
}

// Before implements a2aclient.CallInterceptor.
func (contextDefault) Before(ctx context.Context, req *a2aclient.Request) (context.Context, error) {
	id, _ := ctx.Value(contextIDKey{}).(func() string)
	if params, ok := req.Payload.(*a2a.MessageSendParams); ok && id != nil && params.Message != nil &&
		params.Message.TaskID == "" && params.Message.ContextID == "" {
		params.Message.ContextID = id()
	}
	return ctx, nil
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
		return ctx, errors.New("its address is not the one it was set up with, so nothing was sent")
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
		return errors.New("it redirects to another address, which is not followed")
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
