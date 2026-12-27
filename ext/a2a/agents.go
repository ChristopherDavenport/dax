package a2a

// The agents of the config (Options.Remotes), reached through a2a-mcp: an
// ordinary MCP server of them, in this process. Each loop has a set, a
// server and a client of its own, so no loop sees another's tasks, events or
// approvals; the cards and A2A clients are the session's, shared. The tools
// are the extension's, one set for the session, with the server's own
// descriptions and schemas, and each passes its call to the client of the
// loop it is made in. What the extension adds is what MCP has no part in:
// the claim the policy decides on (peer(<name>)), the limit on work going on,
// why an agent that could not be connected is not there, the person's answer
// to a call an agent asks to be allowed (approve), and the way of an agent's
// events to the call whose task they are of (hear).

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	a2amcp "github.com/ChristopherDavenport/a2a-mcp"
	"github.com/ChristopherDavenport/a2a-mcp/connect"
	"github.com/ChristopherDavenport/agentconsole/view"
	"github.com/ChristopherDavenport/agenttool"
	mcpclient "github.com/ChristopherDavenport/agenttool/mcpclient"
	"github.com/ChristopherDavenport/agentturn"
	a2av2 "github.com/a2aproject/a2a-go/v2/a2a"
	a2av2client "github.com/a2aproject/a2a-go/v2/a2aclient"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/internal/foreign"
	"github.com/ChristopherDavenport/dax/internal/heldtask"
)

// The tools of the configured agents, by a2a-mcp's names. A loop that holds
// none of them reaches no configured agent.
const (
	// AgentsTool lists the agents.
	AgentsTool = "agents"
	// AgentSendTool gives an agent work or a message.
	AgentSendTool = "agent_send"
	// AgentReadTool shows a task.
	AgentReadTool = "agent_read"
	// AgentCancelTool asks an agent to cancel a task.
	AgentCancelTool = "agent_cancel"
)

// agentField is the argument that names the agent.
const agentField = "agent"

func agentTools() []string {
	return []string{AgentsTool, AgentSendTool, AgentReadTool, AgentCancelTool}
}

// agentGuide is the guide to the configured agents.
const agentGuide = "Agents the user configured are reached with " + AgentSendTool + ", as " + AgentsTool + " lists them.\n" +
	"- " + AgentSendTool + " returns once the agent has answered or named a task. What the agent says and makes while it works, and what the task ends or asks with, arrive by themselves and wake you, so do not look for them. " +
	"Go on with what does not need it; when only answers are left, end your turn.\n" +
	"- context goes on with a conversation a result named, and task answers that task's question or adds to its work. With neither, the agent starts fresh.\n" +
	"- " + AgentReadTool + " shows a task, and " + AgentCancelTool + " asks the agent to stop one."

// remotePeer is a configured agent as the session started with it:
// connected, or with why it could not be.
type remotePeer struct {
	r      Remote
	client *a2av2client.Client
	card   *a2av2.AgentCard
	err    error
}

// dial fetches r's card and makes its client (a2a-mcp's connect), which
// sends the token to the URL's origin alone and nothing anywhere else. rt
// carries the requests; nil is http.DefaultTransport.
func dial(ctx context.Context, r Remote, timeout time.Duration, rt http.RoundTripper) (*a2av2client.Client, *a2av2.AgentCard, error) {
	token := ""
	if r.TokenEnv != "" {
		if token = os.Getenv(r.TokenEnv); token == "" {
			return nil, nil, unoffered{"its token is not set", fmt.Errorf("$%s, its token_env, is not set", r.TokenEnv)}
		}
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	client, card, err := connect.Dial(ctx, r.URL, connect.Options{Token: token, Transport: rt})
	if err != nil {
		return nil, nil, unoffered{unread, fmt.Errorf("its agent card: %w", err)}
	}
	return client, card, nil
}

// listedAgentTools are the agent tools: the server's description, schema and
// annotations of each, which a set with no agent is enough to list, and the
// call passed to the loop's client. The listing connection is a plain one,
// so a schema holds only what the server says, but for agent_send's files,
// which are paths here.
func (h *hub) listedAgentTools(ctx context.Context) ([]agenttool.Tool, error) {
	server, err := a2amcp.New(a2amcp.Options{}).Server()
	if err != nil {
		return nil, err
	}
	st, ct := mcp.NewInMemoryTransports()
	session, err := server.Connect(ctx, st, nil)
	if err != nil {
		return nil, err
	}
	defer session.Close()
	remote, err := mcpclient.Connect(ctx, ct)
	if err != nil {
		return nil, err
	}
	defer remote.Close()
	listed := map[string]agenttool.Tool{}
	for _, t := range remote.Tools() {
		listed[t.Name()] = t
	}
	var out []agenttool.Tool
	for _, d := range []struct {
		name string
		fn   func(context.Context, agenttool.Call) (agenttool.Result, error)
		opts []agenttool.Option
	}{
		{AgentsTool, h.agentList, nil},
		{AgentSendTool, h.agentSend, []agenttool.Option{agenttool.WithFacts(h.agentFacts("send a message to the peer %s (%s)")), agenttool.WithTaskResumer(h.agentResume)}},
		{AgentReadTool, h.agentPass(AgentReadTool), nil},
		{AgentCancelTool, h.agentPass(AgentCancelTool), []agenttool.Option{agenttool.WithFacts(h.agentFacts("cancel a task of the peer %s (%s)"))}},
	} {
		t := listed[d.name]
		if t == nil {
			return nil, fmt.Errorf("a2a-mcp serves no tool %s", d.name)
		}
		params := t.Parameters()
		if d.name == AgentSendTool {
			if params, err = withPaths(params); err != nil {
				return nil, err
			}
		}
		out = append(out, agenttool.NewFunc(d.name, t.Description(), params, d.fn, append(d.opts, agenttool.WithAnnotations(agenttool.AnnotationsOf(t)))...))
	}
	return out, nil
}

// agentLink is a loop's way to the configured agents.
type agentLink struct {
	set    *a2amcp.Agents
	names  []string
	server *mcp.ServerSession
	remote *mcpclient.Remote
	// ctx ends when the link closes.
	ctx  context.Context
	stop context.CancelFunc

	// hearing guards the rest, and the mirrors' told: how the loop hears what
	// its agents say and make while they work (hear).
	hearing sync.Mutex
	// from is where the next poll of each event type begins; none where the
	// server offers no events.
	from []mcpclient.PollParams
	// open counts the loop's tasks, and polling says the poll loop runs.
	open    int
	polling bool
	// unheard are events no call was given yet, in order.
	unheard []unheard
}

func (l *agentLink) close() {
	l.stop()
	// The client first, so it reads no more of the tasks; then the follows
	// are dropped, which cancels nothing at any agent.
	_ = l.remote.Close()
	_ = l.server.Close()
	for _, name := range l.names {
		l.set.Forget(name)
	}
}

// configuredFor are the configured agents the loop reaches. An A2A caller's
// loop, and every loop under it, reaches none: they are the person's.
func (c *peerSet) configuredFor() []remotePeer {
	if strings.HasPrefix(c.key, callerPrefix) {
		return nil
	}
	return c.remotes
}

// configured is the loop's configured agent called name.
func (c *peerSet) configured(name string) (remotePeer, bool) {
	all := c.configuredFor()
	i := slices.IndexFunc(all, func(a remotePeer) bool { return a.r.Name == name })
	if i < 0 {
		return remotePeer{}, false
	}
	return all[i], true
}

// notConnected says why a model cannot reach the configured agent a, in the
// words dial gave for one (unoffered).
func (a remotePeer) notConnected() string {
	why := a.err
	var u unoffered
	if errors.As(why, &u) {
		why = errors.New(u.plain)
	}
	return fmt.Sprintf("the peer %s is configured, and could not be connected when the session started: %v", a.r.Name, why)
}

// agentTool is the tool on of the loop's own server, which is made at its
// first use and closed with the loop. Nothing of it is under the set's mu or
// the hub's setsMu.
func (c *peerSet) agentTool(on string) (agenttool.Tool, error) {
	c.agentsMu.Lock()
	defer c.agentsMu.Unlock()
	if err := c.ended(); err != nil {
		return nil, err
	}
	if c.link == nil {
		l, err := c.connectAgents()
		if err != nil {
			return nil, fmt.Errorf("the agents cannot be reached: %w", err)
		}
		c.link = l
	}
	for _, t := range c.link.remote.Tools() {
		if t.Name() == on {
			return t, nil
		}
	}
	return nil, fmt.Errorf("a2a-mcp serves no tool %s", on)
}

func (c *peerSet) connectAgents() (*agentLink, error) {
	l := &agentLink{set: a2amcp.New(a2amcp.Options{Approve: c.approve})}
	l.ctx, l.stop = context.WithCancel(context.Background())
	for _, a := range c.configuredFor() {
		if a.err != nil {
			continue
		}
		if err := l.set.Add(a.r.Name, a.client, a.card); err != nil {
			return nil, err
		}
		l.names = append(l.names, a.r.Name)
	}
	server, err := l.set.Server()
	if err != nil {
		return nil, err
	}
	// Not the call's context: the connection outlives it, and holds nothing
	// of it.
	ctx, cancel := context.WithTimeout(context.Background(), closeWait)
	defer cancel()
	st, ct := mcp.NewInMemoryTransports()
	if l.server, err = server.Connect(ctx, st, nil); err != nil {
		return nil, err
	}
	if l.remote, err = c.env.ConnectMCP(ctx, "agents", ct, mcpclient.WithEvents()); err != nil {
		_ = l.server.Close()
		return nil, err
	}
	for _, typ := range []string{a2amcp.MessageEvent, a2amcp.ArtifactEvent} {
		if !l.remote.EventsOffered() {
			break
		}
		// The first poll gives no event, only where they begin.
		res, err := l.remote.PollEvents(ctx, mcpclient.PollParams{Name: typ})
		if err != nil {
			l.close()
			return nil, err
		}
		l.from = append(l.from, mcpclient.PollParams{Name: typ, Cursor: res.Cursor})
	}
	return l, nil
}

// closeAgents closes the loop's way to the agents, once the loop has ended.
func (c *peerSet) closeAgents() {
	c.agentsMu.Lock()
	defer c.agentsMu.Unlock()
	if c.link != nil {
		c.link.close()
		c.link = nil
	}
}

// agentArg is the agent a call names, "" for none (namedArg).
func agentArg(args json.RawMessage) (string, error) { return namedArg(args, agentField) }

// agentFacts is the claim of a call that acts at an agent: the call itself
// and a PeerCall of the agent's name, which is what the policy is asked
// about, in the words says is given the name and origin, and what its files
// claim: each as read claims it, and a peerFilesCall. A name the loop reaches no
// agent by claims no PeerCall, and the call reaches nobody.
func (h *hub) agentFacts(says string) func(context.Context, json.RawMessage) (agenttool.Facts, error) {
	return func(ctx context.Context, args json.RawMessage) (agenttool.Facts, error) {
		c, done, err := h.of(ctx)
		if err != nil {
			return agenttool.Facts{}, err
		}
		defer done()
		name, err := agentArg(args)
		if err != nil {
			return agenttool.Facts{}, err
		}
		a, ok := c.configured(name)
		if !ok || a.err != nil {
			return agenttool.Facts{}, nil
		}
		pargs, err := json.Marshal(map[string]string{nameField: name})
		if err != nil {
			return agenttool.Facts{}, err
		}
		base, _ := url.Parse(a.r.URL) // checked
		text := fmt.Sprintf(says, name, origin(base))
		calls := []agenttool.FactCall{{Args: args}}
		named, err := namedFiles(args)
		if err != nil {
			return agenttool.Facts{}, err
		}
		if len(named) > 0 {
			reads, names, err := c.fileCalls(ctx, named)
			if err != nil {
				return agenttool.Facts{}, err
			}
			calls, text = append(calls, reads...), text+" with the files "+quotedNames(names)
			for _, f := range names {
				fargs, err := json.Marshal(map[string]string{nameField: name + ":" + f})
				if err != nil {
					return agenttool.Facts{}, err
				}
				calls = append(calls, agenttool.FactCall{Tool: peerFilesCall, Args: fargs, Text: text})
			}
		}
		return agenttool.Facts{Calls: append(calls, agenttool.FactCall{Tool: PeerCall, Args: pargs, Text: text})}, nil
	}
}

// agentList is agents: the server's list, and each configured agent that
// could not be connected with why.
func (h *hub) agentList(ctx context.Context, call agenttool.Call) (agenttool.Result, error) {
	c, done, err := h.of(ctx)
	if err != nil {
		return agenttool.Result{}, err
	}
	defer done()
	t, err := c.agentTool(AgentsTool)
	if err != nil {
		return agenttool.Result{}, err
	}
	res, err := t.Execute(ctx, call)
	if err != nil {
		return res, err
	}
	for _, a := range c.configuredFor() {
		if a.err != nil {
			appendText(&res, a.notConnected())
		}
	}
	return res, nil
}

// reach is the loop's tool on for a call naming an agent: refused when the
// name is one the session could not connect.
func (c *peerSet) reach(on string, args json.RawMessage) (string, agenttool.Tool, error) {
	name, err := agentArg(args)
	if err != nil {
		return "", nil, err
	}
	if a, ok := c.configured(name); ok && a.err != nil {
		return "", nil, errors.New(a.notConnected())
	}
	t, err := c.agentTool(on)
	return name, t, err
}

// agentPass is a tool that only passes its call on.
func (h *hub) agentPass(on string) func(context.Context, agenttool.Call) (agenttool.Result, error) {
	return func(ctx context.Context, call agenttool.Call) (agenttool.Result, error) {
		c, done, err := h.of(ctx)
		if err != nil {
			return agenttool.Result{}, err
		}
		defer done()
		_, t, err := c.reach(on, call.Args)
		if err != nil {
			return agenttool.Result{}, err
		}
		return t.Execute(ctx, call)
	}
}

// agentSend is agent_send. A task handed back is work going on, counted
// with the loop's messages to peers (room) until it ends; a message to a
// task already going takes no place.
func (h *hub) agentSend(ctx context.Context, call agenttool.Call) (agenttool.Result, error) {
	c, done, err := h.of(ctx)
	if err != nil {
		return agenttool.Result{}, err
	}
	defer done()
	name, t, err := c.reach(AgentSendTool, call.Args)
	if err != nil {
		return agenttool.Result{}, err
	}
	var a struct {
		Task string `json:"task"`
	}
	_ = json.Unmarshal(call.Args, &a) // the server refuses what is no object
	if call.Args, err = c.withFiles(ctx, name, call.Args); err != nil {
		return agenttool.Result{}, err
	}
	going := c.atAgent(name, a.Task)
	if going == nil {
		if err := c.room(); err != nil {
			return agenttool.Result{}, err
		}
	}
	res, err := t.Execute(ctx, call)
	switch {
	case res.Task != nil:
		res.Task = c.agentTask(ctx, name, res.Task, going == nil)
	case going == nil:
		c.unsent()
	case err == nil && !res.IsError:
		going.link.again(going)
	}
	return res, err
}

// agentResume is agent_send's agenttool.TaskResumer: a task handed back
// before the process ended is found again at its agent, by the id the MCP
// task has, which begins with the agent's name.
func (h *hub) agentResume(ctx context.Context, started agenttool.Background) (agenttool.Task, error) {
	c, done, err := h.of(ctx)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", agenttool.ErrTaskLost, err)
	}
	defer done()
	name, _, _ := a2amcp.SplitTaskID(started.ID)
	if a, ok := c.configured(name); ok && a.err != nil {
		return nil, fmt.Errorf("%w: %s", agenttool.ErrTaskLost, a.notConnected())
	}
	t, err := c.agentTool(AgentSendTool)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", agenttool.ErrTaskLost, err)
	}
	task, err := agenttool.ResumeTaskOf(ctx, t, started)
	if err != nil {
		if !errors.Is(err, agenttool.ErrTaskLost) {
			err = fmt.Errorf("%w: %w", agenttool.ErrTaskLost, err)
		}
		return nil, err
	}
	// Found, it takes its place with no room asked.
	return c.agentTask(ctx, name, task, false), nil
}

// agentTask counts the task t of the agent called name as the loop's work
// while it runs (hub.mirror), and is t as the loop has it. It outlives the
// session, which cancels nothing at its close; the end of the loop that began
// it cancels it (cancelUnder). What the agent says and makes meanwhile goes to
// the inbox of the agent_send call ctx is, as its events; a call with none (an
// agent that takes no events) is told nothing before the task's result, which
// then says of an artifact another call's poll fetched that agent_read shows it.
func (c *peerSet) agentTask(ctx context.Context, name string, t agenttool.Task, placed bool) agenttool.Task {
	call, _ := agenttool.CallFrom(ctx)
	inbox, _ := agenttool.EventsFrom(ctx)
	c.agentsMu.Lock()
	l := c.link
	c.agentsMu.Unlock()
	if l == nil { // closed since the call
		l = &agentLink{}
	}
	h := heardTask{t, make(chan struct{})}
	m := &mirror{peer: name, loop: c.key, kept: true, call: call.ID, task: h, rec: context.WithoutCancel(ctx), link: l, inbox: inbox}
	c.track(m, placed)
	l.begin(c)
	go func() {
		<-t.Done()
		l.end(c, m)
		c.forget(m)
		close(h.done)
	}()
	return h
}

// heardTask is an agent's task that ends, for the loop, once all the agent
// said and made before its end is in the call's inbox: the inbox closes with
// the task, and a2a-mcp's result leaves out the text of an artifact it told of
// as an event. It hides what else the task may be: an agenttool.TaskAnswerer
// (and TaskNotifier, which only who answers it waits on), since a2a-mcp's tasks
// ask nothing, a question being their end; and an agenttool.TaskOutput, which
// they are not.
type heardTask struct {
	agenttool.Task
	done chan struct{}
}

// Done implements agenttool.Task.
func (t heardTask) Done() <-chan struct{} { return t.done }

// unheard is an event no call has: of a task the loop does not have yet, its
// agent_send still returning, or of one whose call's inbox is full (untaken).
type unheard struct {
	ev    agenttool.EventOccurrence
	d     agentEvent
	until time.Time
}

// unheardFor is how long an event waits for that. An inbox empties when its
// agent's next request is made, which a long command holds up; past it the
// task's result still names what was made.
const unheardFor = 10 * time.Minute

// hearEvery is how often the loop asks what its agents said, while a task of
// its own is open.
const hearEvery = time.Second

// begin has the loop hear of one more task: the first begins the poll loop.
func (l *agentLink) begin(c *peerSet) {
	l.hearing.Lock()
	defer l.hearing.Unlock()
	l.open++
	if l.polling || len(l.from) == 0 {
		return
	}
	l.polling = true
	go func() {
		for l.poll(c) {
			select {
			case <-l.ctx.Done():
			case <-time.After(hearEvery):
			}
		}
	}()
}

// poll hears once, and is false when no task is open or the link closed.
func (l *agentLink) poll(c *peerSet) bool {
	l.hearing.Lock()
	defer l.hearing.Unlock()
	if l.polling = l.open > 0 && l.ctx.Err() == nil; l.polling {
		l.hear(c)
	}
	return l.polling
}

// end hears once more, for the task of m, which has just ended, until its call
// has all of it, and counts it out.
func (l *agentLink) end(c *peerSet, m *mirror) {
	for {
		l.hearing.Lock()
		l.hear(c)
		if l.from == nil || l.ctx.Err() != nil || !slices.ContainsFunc(l.unheard, func(u unheard) bool { return c.atAgent(u.d.Agent, u.d.Task) == m }) {
			l.open--
			l.hearing.Unlock()
			return
		}
		l.hearing.Unlock()
		select {
		case <-l.ctx.Done():
		case <-time.After(hearEvery / 10):
		}
	}
}

// again counts the events of m anew: the loop has sent to its task.
func (l *agentLink) again(m *mirror) {
	l.hearing.Lock()
	defer l.hearing.Unlock()
	m.told = 0
}

// hear gives each event made since the last time to the call whose task it is
// of. An error leaves the rest to the next time. The caller holds l.hearing,
// over the polls too: they read what the server in this process keeps, and ask
// no agent.
func (l *agentLink) hear(c *peerSet) {
	for i := range l.from {
		p := &l.from[i]
		for more := true; more; {
			ctx, cancel := context.WithTimeout(l.ctx, closeWait)
			res, err := l.remote.PollEvents(ctx, *p)
			cancel()
			if err != nil {
				break
			}
			p.Cursor, more = res.Cursor, res.HasMore
			for _, ev := range res.Events {
				u := unheard{ev: agenttool.EventOccurrence{ID: ev.EventID, Name: ev.Name, Time: ev.Timestamp, Data: ev.Data}, until: time.Now().Add(unheardFor)}
				if json.Unmarshal(ev.Data, &u.d) == nil {
					l.unheard = append(l.unheard, u)
				}
			}
		}
	}
	// Once one waits, those after it of the same task do.
	waits := map[*mirror]bool{nil: true}
	l.unheard = slices.DeleteFunc(l.unheard, func(u unheard) bool {
		m := c.atAgent(u.d.Agent, u.d.Task)
		if !waits[m] && c.full(m) {
			waits[m] = true
		}
		if waits[m] {
			return time.Now().After(u.until)
		}
		c.tell(m, u)
		return true
	})
}

// untaken are the events given to a call's inbox that no request of its agent
// has held yet, by id. An inbox of agentturn's has room for EventBound of them,
// and past it drops one, and says so only with the next: so no more are given.
type untaken struct {
	untakenMu sync.Mutex
	of        map[string]*mirror
}

// full says whether the inbox of m's call has no room.
func (h *untaken) full(m *mirror) bool {
	h.untakenMu.Lock()
	defer h.untakenMu.Unlock()
	n := 0
	for _, of := range h.of {
		if of == m {
			n++
		}
	}
	return n >= agentturn.EventBound
}

// gave notes that m's call was given the event id, and took that a request holds
// it, which it does when the event is worded (extension.Extension.FrameEvent).
func (h *untaken) gave(m *mirror, id string) {
	h.untakenMu.Lock()
	defer h.untakenMu.Unlock()
	if h.of == nil {
		h.of = map[string]*mirror{}
	}
	h.of[id] = m
}

// gone drops what m's call was given: it takes no more.
func (h *untaken) gone(m *mirror) {
	h.untakenMu.Lock()
	defer h.untakenMu.Unlock()
	maps.DeleteFunc(h.of, func(_ string, of *mirror) bool { return of == m })
}

func (h *untaken) took(id string) {
	h.untakenMu.Lock()
	defer h.untakenMu.Unlock()
	delete(h.of, id)
}

// agentEvent is the data of an event of an agent's (a2a-mcp's), with what dax
// adds.
type agentEvent struct {
	Agent    string `json:"agent"`
	Task     string `json:"task"`
	Context  string `json:"context,omitempty"`
	Artifact string `json:"artifact,omitempty"`
	Text     string `json:"text"`
	// Omitted is how long the text is that was too large for the event.
	Omitted int  `json:"omitted_bytes,omitempty"`
	Last    bool `json:"last,omitempty"`
}

// maxReports is the most events of one task the loop is told until it sends to
// the task again. Each may start a run of an idle agent, and an agent that
// keeps on writing could otherwise do so for ever. The last says so.
const maxReports = 32

// tell puts u in the inbox of m's call, whose task it is of. One too large for
// the inbox goes without its text.
func (c *peerSet) tell(m *mirror, u unheard) {
	if m.told++; m.inbox == nil || m.told > maxReports {
		return
	}
	emit := func() error {
		u.ev.Data, _ = json.Marshal(u.d) // strings, numbers and a bool
		return m.inbox.Emit(m.rec, u.ev)
	}
	u.d.Last = m.told == maxReports
	c.gave(m, u.ev.ID)
	err := emit()
	if errors.Is(err, agentturn.ErrEventTooLarge) {
		u.d.Text, u.d.Omitted = "", len(u.d.Text)
		err = emit()
	}
	if err != nil {
		// The inbox is closed for good: its agent has ended.
		c.took(u.ev.ID)
		c.env.Log("agent %s: an event of its task %s was not taken: %v", m.peer, foreign.ID(u.d.Task), err)
	}
}

// atAgent is the loop's task going on the agent's A2A task, nil for none.
func (c *peerSet) atAgent(name, task string) *mirror {
	for _, m := range c.mirrored() {
		select {
		case <-m.task.Done():
			// The message that answers its question has a task of its own.
			continue
		default:
		}
		if at, of, _ := a2amcp.SplitTaskID(m.task.ID()); m.loop == c.key && at == name && of == task {
			return m
		}
	}
	return nil
}

// callWait is how long approve waits for the call that began the task to
// have it.
const callWait = 5 * time.Second

// approve is the loop's a2amcp.Options.Approve. The call an agent asks to be
// allowed is put to the loop's elicitor, as a call of a created peer's is
// (tools/a2a's WithAskCaller), in words that name the agent and say which are
// its own, on the context of the agent_send call whose task it is, where it
// and its answer are recorded. A call that was given no task has the loop's
// context alone. Nothing but a yes or a no decides: the task then waits on.
func (c *peerSet) approve(ctx context.Context, a a2amcp.Approval) (a2amcp.Decision, bool) {
	m := c.atAgent(a.Agent, a.Task)
	for until := time.Now().Add(callWait); m == nil && ctx.Err() == nil && time.Now().Before(until); m = c.atAgent(a.Agent, a.Task) {
		time.Sleep(10 * time.Millisecond)
	}
	on := extension.WithOwner(context.Background(), c.key)
	if m != nil {
		on = m.rec
	}
	on, cancel := context.WithCancel(heldtask.With(on))
	defer cancel()
	defer context.AfterFunc(ctx, cancel)()
	// What a call of the loop's asks through, which the context of a task
	// found again has not.
	elicit := agenttool.Elicitor(c.asking)
	if c.key == "" {
		elicit = c.env.Kit().Config().ToolElicitor
	}
	var said agenttool.Answer
	keep := func(ctx context.Context, q agenttool.Elicitation) (ans agenttool.Answer, err error) {
		said, err = elicit(ctx, q)
		return said, err
	}
	// The agent's words are of any form: each is one line of a bounded length,
	// and the arguments JSON. The call's id is not one of this session's,
	// whatever the agent calls it: the answer is for this call alone, and no
	// rule is offered with it (agent.Session.QuestionOffer).
	oneLine := func(s string, n int) string { return clip(view.CleanLine(s), n) }
	args := a.Arguments
	if !json.Valid(args) {
		args, _ = json.Marshal(string(args))
	}
	d, ok := agentturn.Ask(agenttool.ContextWithElicitor(on, keep), agentturn.AskedCall{
		CallID: a.Agent + "/" + oneLine(a.CallID, 128), Name: oneLine(a.Name, 128), Args: args, Callee: a.Agent,
		Decision: &agentturn.ToolDecision{Action: agentturn.Defer, Reason: oneLine(a.Reason, 1000)},
	})
	if !ok {
		return a2amcp.Decision{}, false
	}
	return a2amcp.Decision{Approve: d.Action == agentturn.Allow, Note: said.Note}, true
}

// agentWords is what a task of agent_send's is doing: the agent's name.
func agentWords(args json.RawMessage) string {
	name, err := agentArg(args)
	if err != nil || name == "" {
		return ""
	}
	return "the agent " + strconv.Quote(name)
}
