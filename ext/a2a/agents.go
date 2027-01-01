package a2a

// The agents a loop reaches, those of the config (Options.Remotes) and those it
// made (peers.go), through a2a-mcp: an ordinary MCP server of them, in this
// process. Each loop has a set, a server and a client of its own, so no loop sees
// another's tasks, events or approvals; the cards and A2A clients of the
// configured ones are the session's, shared. The tools are the extension's, one
// set for the session, with the server's own descriptions and schemas, and each
// passes its call to the client of the loop it is made in. What the extension
// adds is what MCP has no part in: the claim the policy decides on
// (peer(<name>)), the limit on work going on, why an agent that could not be
// connected is not there, the person's answer to a call an agent asks to be
// allowed (approve), and the way of an agent's events to the call whose task they
// are of (hear).

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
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
	tasktools "github.com/ChristopherDavenport/agentturn/tools/tasks"
	a2av2 "github.com/a2aproject/a2a-go/v2/a2a"
	a2av2client "github.com/a2aproject/a2a-go/v2/a2aclient"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/internal/heldtask"
)

// The tools that reach an agent, by a2a-mcp's names.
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

// entry is an agent the user configured.
type entry struct {
	name   string
	client *a2av2client.Client
	card   *a2av2.AgentCard
	// err is why it could not be connected.
	err error
	// at is the origin a message to it goes to, which the message claims
	// (PeerCall), and each file to it (peerFilesCall). One made here, whose own
	// calls the session's policy decides, claims neither.
	at string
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

// tools are the extension's tools, each made the call of the loop it is in
// (hub.in): agent_create and agent_close where the session makes agents, and the
// agent tools, whose descriptions, schemas and annotations are the server's, which
// a set with no agent is enough to list. The listing connection is a plain one,
// so a schema holds only what the server says, but for agent_send's files,
// which are paths here. An agent made here is no open world
// (extension.Run.OpenWorld), a configured one may say anything.
func (h *hub) tools(ctx context.Context) ([]agenttool.Tool, error) {
	var out []agenttool.Tool
	server, err := a2amcp.New(a2amcp.Options{Maker: &peerSet{hub: h}}).Server()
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
	for _, d := range []struct {
		name string
		fn   loopTool
		opts []agenttool.Option
	}{
		// A model the user did not choose is asked about (ModelCall, peers_rules.go), and
		// what closing claims, drop_work too (peers_close.go).
		// These are dax's own tools, so a2a-mcp's claims are made again. A model
		// makes an agent and sends it work in one batch, so the two that change
		// which agents there are run alone in their place.
		{CreateTool, (*peerSet).create, []agenttool.Option{agenttool.WithCallResource(resourceOf(nameField)), agenttool.WithFacts(h.createFacts), agenttool.WithBarrier()}},
		{CloseTool, (*peerSet).closePeer, []agenttool.Option{agenttool.WithCallResource(resourceOf(nameField)), agenttool.WithFacts(h.closeFacts), agenttool.WithBarrier()}},
		{AgentsTool, (*peerSet).list, []agenttool.Option{agenttool.WithReplay(looksOnly)}},
		{AgentSendTool, (*peerSet).send, []agenttool.Option{agenttool.WithFacts(h.agentFacts("send a message to the agent %s (%s)", namedFiles)), agenttool.WithTaskResumer(h.agentResume), agenttool.WithCallResource(resourceOf(agentField))}},
		{AgentReadTool, pass(AgentReadTool), []agenttool.Option{agenttool.WithReplay(looksOnly)}},
		{AgentCancelTool, pass(AgentCancelTool), []agenttool.Option{agenttool.WithFacts(h.agentFacts("cancel a task of the agent %s (%s)", nil))}},
	} {
		making := d.name == CreateTool || d.name == CloseTool
		if making && !h.creates {
			continue
		}
		t := listed[d.name]
		if t == nil {
			return nil, fmt.Errorf("a2a-mcp serves no tool %s", d.name)
		}
		params, does := t.Parameters(), t.Description()
		if d.name == AgentSendTool {
			if params, err = withPaths(params); err != nil {
				return nil, err
			}
			does += " When an agent sent you the message you are working on, the agent " + SenderPeer + " is that one: what you send it, input alone, reaches it while you go on."
		}
		if d.name != AgentsTool && !making {
			does += " Where you no longer have the result that gave a task's id, " + tasktools.ListTool + " lists what runs and the first line of " + tasktools.OutputTool + " gives the ids for here."
		}
		if !making {
			is := agenttool.AnnotationsOf(t)
			is.OpenWorld = is.OpenWorld && len(h.remotes) > 0
			d.opts = append(d.opts, agenttool.WithAnnotations(is))
		}
		out = append(out, agenttool.NewFunc(d.name, does, params, h.in(d.fn), d.opts...))
	}
	return out, nil
}

// looksOnly is the replay claim of a tool that changes nothing.
func looksOnly(context.Context, json.RawMessage) agenttool.Replay { return agenttool.ReplaySafe }

// agentLink is a loop's way to its agents.
type agentLink struct {
	set    *a2amcp.Agents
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
	// open counts the loop's tasks, polling says the poll loop runs, and soon
	// has it hear at once, a task having begun or ended.
	open    int
	polling bool
	soon    chan struct{}
	// unheard are events no call was given yet, in order.
	unheard []unheard
}

// close closes the way of the loop c, which has ended, to its agents.
func (l *agentLink) close(c *peerSet) {
	l.stop()
	// The client first, so it reads no more of the tasks; then the follows
	// are dropped, which cancels nothing at a configured agent.
	_ = l.remote.Close()
	_ = l.server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), closeWait)
	defer cancel()
	if err := l.set.Close(ctx); err != nil {
		c.env.Log("agents made here: %v", err)
	}
	for _, e := range c.reaches {
		l.set.Forget(e.name)
	}
}

// configured is the loop's configured agent called name (peerSet.reaches).
func (c *peerSet) configured(name string) (*entry, bool) {
	i := slices.IndexFunc(c.reaches, func(e *entry) bool { return e.name == name })
	if i < 0 {
		return nil, false
	}
	return c.reaches[i], true
}

// notConnected says why a model cannot reach the configured agent a, in the
// words dial gave for one (unoffered).
func (e *entry) notConnected() string {
	why := e.err
	var u unoffered
	if errors.As(why, &u) {
		why = errors.New(u.plain)
	}
	return fmt.Sprintf("the agent %s is configured, and could not be connected when the session started: %v", e.name, why)
}

// agentTool is the tool on of the loop's own server, which is made at its
// first use and closed with the loop. Nothing of it is under the set's mu or
// the hub's setsMu.
func (c *peerSet) agentTool(ctx context.Context, on string) (agenttool.Tool, error) {
	c.agentsMu.Lock()
	defer c.agentsMu.Unlock()
	if err := c.ended(); err != nil {
		return nil, err
	}
	if c.link == nil {
		l, err := c.connectAgents(ctx)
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

// connectAgents makes the loop's server, of the configured agents it reaches and those
// it made.
func (c *peerSet) connectAgents(call context.Context) (*agentLink, error) {
	made, err := c.restore(call)
	if err != nil {
		return nil, err
	}
	most := maxCreated
	if strings.HasPrefix(c.key, callerPrefix) {
		most = maxCallerCreated
	}
	l := &agentLink{soon: make(chan struct{}, 1), set: a2amcp.New(a2amcp.Options{Approve: c.approve, PollInterval: taskPoll,
		Maker: c, Keep: c.keep, MaxMade: most, Limits: c.limits(), CloseWait: closeStopWait})}
	for _, e := range c.reaches {
		if e.err == nil {
			err = errors.Join(err, l.set.Add(e.name, e.client, e.card))
		}
	}
	if err = errors.Join(err, l.set.Restore(made)); err != nil {
		return nil, err
	}
	l.ctx, l.stop = context.WithCancel(context.Background())
	server, err := l.set.Server()
	if err != nil {
		return nil, err
	}
	c.callsOf(server)
	// Not the call's context: the connection outlives it, and holds nothing
	// of it.
	ctx, cancel := context.WithTimeout(context.Background(), closeWait)
	defer cancel()
	st, ct := mcp.NewInMemoryTransports()
	if l.server, err = server.Connect(ctx, st, nil); err != nil {
		return nil, err
	}
	// Of all servers this one alone is asked which agent a call reached: the
	// recorder takes the answer for the session's own word (agent's linkedTools).
	if l.remote, err = c.env.ConnectMCP(ctx, "agents", ct, mcpclient.WithEvents(), mcpclient.WithRecords(a2amcp.ReachedNS), mcpclient.WithClientSetup(numbered)); err != nil {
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
			l.close(c)
			return nil, err
		}
		l.from = append(l.from, mcpclient.PollParams{Name: typ, Cursor: res.Cursor})
	}
	return l, nil
}

// closeAgents closes the loop's way to the agents, once the loop has ended, and the
// agents it made with it.
func (c *peerSet) closeAgents() {
	c.agentsMu.Lock()
	l := c.link
	c.link = nil
	c.agentsMu.Unlock()
	if l != nil {
		l.close(c)
	}
}

// agentArg is the agent a call names, "" for none (namedArg).
func agentArg(args json.RawMessage) (string, error) {
	return namedArg(args, agentField, contextField, taskField, refersField)
}

// agentFacts is the claim of a call that acts at an agent: the call itself
// and a PeerCall of the agent's name, which is what the policy is asked
// about, in the words says is given the name and origin, and what the files
// that files reads in it claim, nil for a tool that takes none: each as read
// claims it, and a peerFilesCall. One that acts at an agent served here claims
// its files as read alone, and nothing with none; so does one of a name the
// loop reaches no agent by, and reaches nobody.
func (h *hub) agentFacts(says string, files func(json.RawMessage) (toolList, error)) func(context.Context, json.RawMessage) (agenttool.Facts, error) {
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
		e, ok := c.configured(name)
		if name == SenderPeer || c.senderOnly() || ok && e.err != nil {
			return agenttool.Facts{}, nil
		}
		at := ""
		if ok {
			at = e.at
		}
		text := fmt.Sprintf(says, name, at)
		calls := []agenttool.FactCall{{Args: args}}
		claim := func(tool, subject string) error {
			if at == "" {
				return nil
			}
			fargs, err := json.Marshal(map[string]string{nameField: subject})
			calls = append(calls, agenttool.FactCall{Tool: tool, Args: fargs, Text: text})
			return err
		}
		var named toolList
		if files != nil {
			if named, err = files(args); err != nil {
				return agenttool.Facts{}, err
			}
		}
		if len(named) > 0 {
			reads, names, err := c.fileCalls(ctx, named)
			if err != nil {
				return agenttool.Facts{}, err
			}
			calls, text = append(calls, reads...), text+" with the files "+quotedNames(names)
			for _, f := range names {
				if err := claim(peerFilesCall, name+":"+f); err != nil {
					return agenttool.Facts{}, err
				}
			}
		}
		if err := claim(PeerCall, name); err != nil || len(calls) == 1 {
			return agenttool.Facts{}, err
		}
		return agenttool.Facts{Calls: calls}, nil
	}
}

// reach is the loop's tool on, and the configured agent a call of it names, nil for
// any other name: refused for one that is not connected.
func (c *peerSet) reach(ctx context.Context, on string, args json.RawMessage) (*entry, agenttool.Tool, error) {
	name, err := agentArg(args)
	if err != nil {
		return nil, nil, err
	}
	e, _ := c.configured(name)
	if e != nil && e.err != nil {
		return nil, nil, errors.New(e.notConnected())
	}
	t, err := c.agentTool(ctx, on)
	return e, t, err
}

// pass is a tool that only passes its call on.
func pass(on string) loopTool {
	return func(c *peerSet, ctx context.Context, call agenttool.Call) (agenttool.Result, error) {
		_, t, err := c.reach(ctx, on, call.Args)
		if err != nil {
			return agenttool.Result{}, err
		}
		return t.Execute(ctx, call)
	}
}

// send is agent_send. A task handed back is work going on until it ends. A message
// to sender is not the server's:
// it goes back over the task the call's own run works on.
func (c *peerSet) send(ctx context.Context, call agenttool.Call) (agenttool.Result, error) {
	name, err := agentArg(call.Args)
	if err != nil {
		return agenttool.Result{}, err
	}
	if name == SenderPeer {
		return tellSender(ctx, call.Args)
	}
	if c.senderOnly() {
		return agenttool.Result{}, fmt.Errorf("you may send to %s alone: you were not given %s for any other agent", SenderPeer, AgentSendTool)
	}
	e, t, err := c.reach(ctx, AgentSendTool, call.Args)
	if err != nil {
		return agenttool.Result{}, err
	}
	var ids struct{ Context, Task string }
	_ = json.Unmarshal(call.Args, &ids) // the server refuses what it cannot read
	if call.Args, err = c.withFiles(ctx, e != nil || c.def(name).Name != "", call.Args); err != nil {
		return agenttool.Result{}, err
	}
	w := &agentCall{ctx: ctx, id: call.ID, name: name, message: true, context: ids.Context, task: ids.Task}
	on, done := c.at(ctx, w)
	defer done()
	// Looked at while the peer counts as working, which a close of the
	// workspace sees (atWork).
	if p := c.peer(name); p != nil && p.workspaceGone() != "" {
		return agenttool.Result{}, fmt.Errorf("the agent %s takes no message: %s", name, p.workspaceGone())
	}
	going := c.atAgent(name, w.task)
	res, err := t.Execute(on, call)
	c.mu.Lock()
	w.answered = true
	p := c.peers[name] // the message may have had it built
	c.mu.Unlock()
	if p != nil && err == nil {
		if why := p.unwatched(w.context); why != "" {
			appendText(&res, why)
		}
	}
	if res.Task != nil {
		if rec, err := agenttool.RecordOf(res.Details); err == nil && rec != nil && rec.NS == a2amcp.ReachedNS && w.context == "" {
			// A configured agent's context is its own to choose.
			var at a2amcp.Reached
			_ = json.Unmarshal(rec.Data, &at)
			w.context = at.Context
		}
		res.Task = c.agentTask(name, p, w, res.Task)
		return res, err
	}
	w.rests()
	if going != nil && err == nil && !res.IsError {
		going.link.again(going)
	}
	return res, err
}

// rests gives up what the call w holds of the conversation its message went into.
func (w *agentCall) rests() {
	if w.rest != nil {
		w.rest()
	}
}

// peer is the loop's made agent name, nil for one that is not built or not made here.
func (c *peerSet) peer(name string) *peer {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.peers[name]
}

// agentResume is agent_send's agenttool.TaskResumer: a task handed back
// before the process ended is found again at its agent, by the id the MCP
// task has, which begins with the agent's name.
//
// Only a task that is gone is answered with agenttool.ErrTaskLost. One that
// cannot be looked for, its agent out of reach, is a handle that follows
// nothing (unfollowed): an error would have agentturn ask again for five
// minutes, which a session that did not connect the agent cannot use, and then
// call it lost.
func (h *hub) agentResume(ctx context.Context, started agenttool.Background) (agenttool.Task, error) {
	task, err := h.findAgentTask(ctx, started)
	if err == nil || errors.Is(err, agenttool.ErrTaskLost) {
		return task, err
	}
	h.env.Log("the task %s could not be looked for, and is left for a later resume: %v", tasktools.ID(started.ID), err)
	return unfollowed{started.ID, err}, nil
}

func (h *hub) findAgentTask(ctx context.Context, started agenttool.Background) (agenttool.Task, error) {
	c, done, err := h.of(ctx)
	if err != nil {
		return nil, err
	}
	defer done()
	name, _, _ := a2amcp.SplitTaskID(started.ID)
	t, err := c.agentTool(ctx, AgentSendTool)
	if err != nil {
		return nil, err
	}
	switch e, ok := c.configured(name); {
	case ok && e.err != nil:
		return nil, errors.New(e.notConnected())
	case !ok && c.def(name).Name == "":
		return nil, fmt.Errorf("%w: this session has no agent %q now", agenttool.ErrTaskLost, name)
	case !ok:
		return nil, fmt.Errorf("%w: the task of the agent %s ended when the session restarted: the work of an agent you made does not outlive the session, and its answer was not delivered. Its context is kept: go on with it by %s, or ask what was done", agenttool.ErrTaskLost, name, AgentSendTool)
	}
	task, err := agenttool.ResumeTaskOf(ctx, t, started)
	if err != nil {
		return nil, err
	}
	call, _ := agenttool.CallFrom(ctx)
	return c.agentTask(name, nil, &agentCall{ctx: ctx, id: call.ID, found: true}, task), nil
}

// unfollowed is a task this session cannot follow, as agenttool has a handle
// that stopped: done, its state not terminal, with ErrTaskDetached. The agent
// records no end of it, so a later resume looks for it.
type unfollowed struct {
	id  string
	why error
}

var closedChan = func() chan struct{} { c := make(chan struct{}); close(c); return c }()

func (u unfollowed) ID() string { return u.id }
func (u unfollowed) State(context.Context) (agenttool.TaskState, error) {
	return agenttool.TaskState{ID: u.id, Status: agenttool.TaskWorking, Err: fmt.Errorf("%w: %w", agenttool.ErrTaskDetached, u.why)}, nil
}
func (u unfollowed) Done() <-chan struct{}        { return closedChan }
func (u unfollowed) Cancel(context.Context) error { return agenttool.ErrTaskDetached }

// agentTask counts t, the task of the work w at the agent name, as the loop's while it
// runs (hub.mirror), and is t as the loop has it; p is the agent when the loop made
// it. The end of the loop that began
// it cancels it (cancelUnder), and the session's close that of a made one.
// What the agent says and makes meanwhile goes to the inbox of the agent_send
// call w is of, as its events; a call with none (an agent that takes no events)
// is told nothing before the task's result, which then says of an artifact
// another call's poll fetched that agent_read shows it.
func (c *peerSet) agentTask(name string, p *peer, w *agentCall, t agenttool.Task) agenttool.Task {
	inbox, _ := agenttool.EventsFrom(w.ctx)
	c.agentsMu.Lock()
	l := c.link
	c.agentsMu.Unlock()
	if l == nil { // closed since the call
		l = &agentLink{}
	}
	h := &heardTask{Task: t, done: make(chan struct{}), found: w.found, context: w.context}
	m := &mirror{agent: name, context: w.context, loop: c.key, kept: p == nil, call: w.id, task: h, rec: context.WithoutCancel(w.ctx), link: l, inbox: inbox}
	if p != nil {
		h.made, m.owner = c.hub, c.ownerOf(w.context)
	}
	c.track(m)
	l.begin(c)
	go func() {
		<-t.Done()
		left := ""
		if p != nil {
			left = c.leftBy(m.rec, name, t)
		}
		l.end(c)
		c.rested(m)
		if p != nil {
			left = strings.TrimSpace(p.landed(w, t) + "\n" + left)
		}
		h.left = left
		close(h.done)
		c.forget(m)
	}()
	return h
}

// leftBy is what is said of the commands that a made agent whose work t ended
// in an error left running (leftNote), "" for any other end. The session's
// close ends them.
func (c *peerSet) leftBy(ctx context.Context, name string, t agenttool.Task) string {
	if c.hub.ended() != nil {
		return ""
	}
	ctx, cancel := context.WithTimeout(ctx, closeWait)
	defer cancel()
	if st, err := t.State(ctx); err != nil || st.Result == nil || !st.Result.IsError {
		return ""
	}
	return c.leftNote(ctx, name)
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
	// left is what the end says after the agent's words, of the work it had given on
	// (landed) and the commands it left running (leftBy), set before done is closed.
	left string
	// found says the task was found again after a restart: when it began is not
	// known, and what found it says that it was then.
	found bool
	// context is the A2A context's id, "" when it is not known.
	context string
	// made is the hub of an agent dax made, nil for a configured one.
	made *hub
}

// heardWithin is how long the cancel of the session's close, refused by a made agent,
// waits for the end of the task.
const heardWithin = time.Second

// Cancel implements agenttool.Task. An agent dax made refuses the cancel of a task that
// is over, whose end is then on its way: as the session closes, the task has ended by
// the time this says that it was refused, so that its end is recorded.
func (t *heardTask) Cancel(ctx context.Context) error {
	err := t.Task.Cancel(ctx)
	if err != nil && t.made != nil && t.made.ended() != nil {
		select {
		case <-t.done:
		case <-time.After(heardWithin):
		}
	}
	return err
}

// Names implements tasktools.Named. An id that is not of a2a-mcp's form
// names no task: an empty one given to agent_send would begin other work.
func (t *heardTask) Names() string {
	var ids []string
	if _, task, ok := a2amcp.SplitTaskID(t.ID()); ok {
		ids = append(ids, "task "+strconv.Quote(task))
	}
	if t.context != "" {
		ids = append(ids, "context "+strconv.Quote(t.context))
	}
	if len(ids) == 0 {
		return ""
	}
	return "for " + AgentSendTool + ", " + AgentReadTool + " and " + AgentCancelTool + ": " + strings.Join(ids, ", ")
}

// About implements agenttool.TaskAbout, which a wrapped task's does not show by
// itself.
func (t *heardTask) About() string { return agenttool.AboutOf(t.Task) }

// Ref implements agenttool.TaskRef, for the same reason.
func (t *heardTask) Ref() json.RawMessage { return agenttool.TaskRefOf(t.Task) }

// Done implements agenttool.Task.
func (t *heardTask) Done() <-chan struct{} { return t.done }

// State implements agenttool.Task.
func (t *heardTask) State(ctx context.Context) (agenttool.TaskState, error) {
	st, err := t.Task.State(ctx)
	if t.found {
		st.Created = time.Time{}
	}
	select {
	case <-t.done:
		switch {
		case t.left == "":
		case st.Status == agenttool.TaskCancelled:
			// All a cancelled task's late result says is its message.
			st.Message += "\n" + t.left
		case st.Result != nil:
			res := *st.Result
			res.Output.Parts = slices.Clone(res.Output.Parts)
			appendText(&res, t.left)
			st.Result = &res
		}
	default:
	}
	return st, err
}

// unheard is an event of a task the loop does not have yet, its agent_send
// still returning, kept until then.
type unheard struct {
	ev    agenttool.EventOccurrence
	d     agentEvent
	until time.Time
}

// The loop asks what its agents said, while a task of its own is open, hearFirst
// after it heard something or a task began or ended, and at pauses doubling to
// hearLast while it is quiet. taskPoll is how often its client asks for the end
// of a task, the least it takes.
const (
	hearFirst = 50 * time.Millisecond
	hearLast  = time.Second
	taskPoll  = 100 * time.Millisecond
)

// begin has the loop hear of one more task: the first begins the poll loop.
func (l *agentLink) begin(c *peerSet) {
	l.hearing.Lock()
	defer l.hearing.Unlock()
	l.open++
	l.wake()
	if l.polling || len(l.from) == 0 {
		return
	}
	l.polling = true
	go func() {
		pause := hearFirst
		for {
			heard, open := l.poll(c)
			if !open {
				return
			}
			if pause = min(2*pause, hearLast); heard {
				pause = hearFirst
			}
			select {
			case <-l.ctx.Done():
			case <-l.soon:
				pause = hearFirst
			case <-time.After(pause):
			}
		}
	}()
}

// wake has the poll loop hear soon.
func (l *agentLink) wake() {
	select {
	case l.soon <- struct{}{}:
	default:
	}
}

// poll hears once, and says whether there was something, and whether a task is
// open and the link too.
func (l *agentLink) poll(c *peerSet) (heard, open bool) {
	l.hearing.Lock()
	defer l.hearing.Unlock()
	if l.polling = l.open > 0 && l.ctx.Err() == nil; l.polling {
		heard = l.hear(c)
	}
	return heard, l.polling
}

// end hears once more, for a task that has just ended, and counts it out.
func (l *agentLink) end(c *peerSet) {
	l.hearing.Lock()
	defer l.hearing.Unlock()
	l.hear(c)
	l.open--
	l.wake()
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
// no agent. heard says whether there was any.
func (l *agentLink) hear(c *peerSet) (heard bool) {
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
			heard = heard || len(res.Events) > 0
			for _, ev := range res.Events {
				u := unheard{ev: agenttool.EventOccurrence{ID: ev.EventID, Name: ev.Name, Time: ev.Timestamp, Data: ev.Data, Record: ev.Record}, until: time.Now().Add(callWait)}
				if json.Unmarshal(ev.Data, &u.d) == nil {
					l.unheard = append(l.unheard, u)
				}
			}
		}
	}
	l.unheard = slices.DeleteFunc(l.unheard, func(u unheard) bool {
		m := c.atAgent(u.d.Agent, u.d.Task)
		if m != nil {
			c.tell(m, u)
		}
		return m != nil || time.Now().After(u.until)
	})
	return heard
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
// the inbox goes without its text. An inbox that is full, its agent in a long
// request, drops one and is no error (agentturn's EventBound): the task's result
// has what the agent said, and names each artifact and what shows it.
func (c *peerSet) tell(m *mirror, u unheard) {
	if m.told++; m.inbox == nil || m.told > maxReports {
		return
	}
	emit := func() error {
		u.ev.Data, _ = json.Marshal(u.d) // strings, numbers and a bool
		return m.inbox.Emit(m.rec, u.ev)
	}
	u.d.Last = m.told == maxReports
	err := emit()
	if errors.Is(err, agentturn.ErrEventTooLarge) {
		u.d.Text, u.d.Omitted = "", len(u.d.Text)
		err = emit()
	}
	if err != nil {
		// The inbox is closed for good: its agent has ended.
		c.env.Log("agent %s: an event of its task %s was not taken: %v", m.agent, tasktools.ID(u.d.Task), err)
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
// allowed is put to the loop's elicitor, in words that name the agent and say
// which are its own, on the context of the agent_send call whose work it is,
// where it and its answer are recorded.
//
// What comes of the question decides, the same for every agent. A yes and a no
// are the person's, and so is a question they put away. Where nobody can decide,
// now or later (-p, an A2A caller's conversation with no view), the call is
// refused at once and the work goes on without it; where somebody can and is
// away, the question waits. An agent that no longer asks is told nothing, nor
// is one by a session that is closing.
func (c *peerSet) approve(ctx context.Context, a a2amcp.Approval) (a2amcp.Decision, bool) {
	on, made := c.askedOn(ctx, a)
	on, cancel := context.WithCancel(heldtask.With(on))
	defer cancel()
	defer context.AfterFunc(ctx, cancel)()
	// What a call of the loop's asks through, which the context of a task
	// found again has not: the session's for the main conversation and an A2A
	// caller's own, whose runs carry no owner, and else the way up from a made
	// agent's run.
	elicit := agenttool.Elicitor(c.asking)
	if extension.OwnerFrom(on) == "" {
		elicit = c.env.Kit().Config().ToolElicitor
	}
	said := agenttool.Answer{By: agenttool.ByPolicy}
	keep := func(ctx context.Context, q agenttool.Elicitation) (agenttool.Answer, error) {
		ans, err := elicit(ctx, q)
		if err == nil {
			said = ans
		}
		return ans, err
	}
	d, ok := agentturn.Ask(agenttool.ContextWithElicitor(on, keep), asked(a, made))
	if ctx.Err() != nil || c.ended() != nil {
		return a2amcp.Decision{}, false
	}
	out := a2amcp.Decision{Note: said.Note, By: cmp.Or(said.By, agenttool.ByHuman)}
	switch {
	case ok:
		out.Approve = d.Action == agentturn.Allow
	case out.By == agenttool.ByPolicy:
		out.Note = nobodyDecides
	}
	if !made {
		// An agent that is not dax's own does not take who decided.
		out.By = ""
	}
	return out, true
}

// nobodyDecides is what an agent is told of a call that was refused since
// nobody could be asked.
const nobodyDecides = "nobody can be asked to allow this call, so it was not allowed: go on without it, and say so in your answer"

// askedOn is the context of the agent_send call whose work the agent asks for, and
// whether the loop made the agent. A made agent's is noted before the message goes
// (startedBy). A configured one may ask before that call has its task, which is
// waited for; a call that was given none has the loop's context alone.
func (c *peerSet) askedOn(ctx context.Context, a a2amcp.Approval) (on context.Context, made bool) {
	alone := extension.WithOwner(context.Background(), c.key)
	if c.peer(a.Agent) != nil {
		if on := c.originCtx(c.ownerOf(a.Context)); on != nil {
			return on, true
		}
		return alone, true
	}
	for until := time.Now().Add(callWait); ctx.Err() == nil && time.Now().Before(until); time.Sleep(10 * time.Millisecond) {
		if m := c.atAgent(a.Agent, a.Task); m != nil {
			return m.rec, false
		}
	}
	return alone, false
}

// asked is a as the call the person is asked about. A made agent's is a call of
// this session's own policy, as it was put: its id is what a rule is offered by,
// and its reason what says which agent asks (agent.Session.QuestionOffer and
// askedWords). The words of any other are of any form: each is one line of a
// bounded length, and the arguments JSON; and its call's id is none of this
// session's, whatever it says, so that no rule is offered with it.
func asked(a a2amcp.Approval, made bool) agentturn.AskedCall {
	id, name, args, reason := a.CallID, a.Name, a.Arguments, a.Reason
	if !made {
		oneLine := func(s string, n int) string { return clip(view.CleanLine(s), n) }
		if !json.Valid(args) {
			args, _ = json.Marshal(string(args))
		}
		id, name, reason = a.Agent+"/"+oneLine(id, 128), oneLine(name, 128), oneLine(reason, 1000)
	}
	return agentturn.AskedCall{CallID: id, Name: name, Args: args, Callee: a.Agent,
		Decision: &agentturn.ToolDecision{Action: agentturn.Defer, Reason: reason}}
}
