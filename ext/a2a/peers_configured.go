package a2a

// A configured peer: an agent the user's config names, served elsewhere
// and reached over HTTP. Establishing it is here (configure, after
// connect in a2a.go fetched its card), and so is what follows from where
// it is served: its conversations' context IDs are its own to assign, so
// the one a first answer names is kept for the label and recorded
// (Conversation); a message to it is claimed to the policy by the peer's
// name (PeerCall), since it leaves this session; and a task it holds
// outlives the session and is found again after a resume. Conversing
// with it is peers.go's send, which is a created peer's too.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strings"

	"github.com/ChristopherDavenport/agentpolicy"
	"github.com/ChristopherDavenport/agenttool"
	a2atool "github.com/ChristopherDavenport/agentturn/tools/a2a"
	"github.com/ChristopherDavenport/openresponses"
	"github.com/a2aproject/a2a-go/a2a"
	"github.com/a2aproject/a2a-go/a2aclient"
)

// PeerCall is the call a message to a configured peer is decided as,
// beside the peer_send call itself: its one argument is name, the
// peer's, which a rule's specifier matches as a glob (peer(staging),
// peer(*)). It is a name dax-a2a owns, not a tool the model is offered.
// dax-a2a's rules ask about it, so every message to a configured peer
// asks unless the user allowed that peer.
const PeerCall = "peer"

// The argument a PeerCall names the peer in, and the one peer_send does.
const (
	nameField = "name"
	peerField = "peer"
)

// peerMatchers are how a rule's specifier matches a PeerCall: a glob
// over the peer's name.
func peerMatchers() map[string]agentpolicy.ToolMatcher {
	return map[string]agentpolicy.ToolMatcher{PeerCall: {Match: agentpolicy.GlobMatcher(nameField)}}
}

// link is what connect found of a configured peer: the client of its
// checked endpoint, the card tools/a2a is given (that one endpoint,
// under the configured name) and what the agent's own card says of it.
type link struct {
	client      *a2aclient.Client
	card        *a2a.AgentCard
	description string
}

// configure establishes the peer the user's config names r, over l. It
// is called while the session is assembled, before any call.
func (c *peerSet) configure(r Remote, l link) {
	p := c.newPeer(r.Name)
	p.remote, p.client, p.card = r, l.client, l.card
	base, _ := url.Parse(r.URL) // checked
	p.where = "configured, at " + origin(base)
	p.description = l.description
	// Served elsewhere: its tasks are not this session's to end at its
	// close, and a message to it is the policy's to decide by its name.
	p.outlives = true
	p.claim = fmt.Sprintf("send a message to the peer %s (%s)", r.Name, origin(base))
	if r.Relation == Peer {
		p.opts = []a2atool.Option{a2atool.WithoutCancelOnAbort()}
		p.detail = "relation peer: its work goes on if a call is abandoned"
	} else {
		p.detail = "relation subsession: its task is stopped if a call is abandoned"
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.peers[r.Name] = p
	c.reserved[r.Name] = true
}

// absent notes a configured peer that could not be connected when the
// session started: its name is taken, and a message to it says why.
func (c *peerSet) absent(r Remote, why error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.reserved[r.Name] = true
	c.lost[r.Name] = fmt.Sprintf("the peer %s is configured, and could not be connected when the session started: %v", r.Name, why)
}

// ConversationNS is the namespace of the custom entry that records the
// context ID a peer assigned to a conversation: a Conversation.
const ConversationNS = PeerNS + ".conversation"

// Conversation is what the record keeps of a conversation whose context
// ID the peer assigned: the label the session knows it by, the context
// the peer's first answer named, and the URL the peer was configured at
// when it did, so a context is never sent to another agent that the
// config later gives the name. The last entry of a peer and label on the
// session's path is the one in force.
type Conversation struct {
	Peer         string `json:"peer"`
	Conversation string `json:"conversation"`
	Context      string `json:"context"`
	URL          string `json:"url"`
}

// learn takes from a message's result the context ID the peer answered
// in. A conversation whose context is known (chosen here, or learned
// before) learns nothing. A new one is kept for the label, the label's
// tool is built again in it, and it is recorded in the session. kept
// reports whether the conversation has a context after the message.
func (p *peer) learn(ctx context.Context, label string, res agenttool.Result, err error) (kept bool) {
	info, _ := res.Details.(a2atool.TaskInfo)
	id := info.ContextID
	var ire *a2atool.InputRequiredError
	if id == "" && errors.As(err, &ire) {
		id = ire.ContextID
	}
	p.mu.Lock()
	known := p.contexts[label]
	if id == "" || id == known {
		p.mu.Unlock()
		return known != ""
	}
	p.contexts[label] = id
	delete(p.tools, label)
	p.mu.Unlock()
	kit := p.c.env.Kit()
	if kit == nil || kit.Recorder() == nil {
		return true
	}
	entry := Conversation{Peer: p.name, Conversation: label, Context: id, URL: p.remote.URL}
	if _, aerr := kit.Recorder().Annotate(context.WithoutCancel(ctx), ConversationNS, entry); aerr != nil {
		p.c.env.Log("peer %s: recording the conversation %s: %v; it is kept until the session ends", p.name, label, aerr)
	}
	return true
}

// remember gives the peers the conversations the session's path
// records, in the path's order: a context a peer assigned (found), for
// the peer still configured at the URL it was at, and the spawn ID of a
// subsession (spawned), for the peer that chooses that ID for the
// label. The caller holds c.mu.
func (c *peerSet) remember(found []Conversation, spawned []string) {
	for _, k := range found {
		p := c.peers[k.Peer]
		if p == nil || p.remote.URL != k.URL || !peerName.MatchString(k.Conversation) || k.Context == "" {
			continue
		}
		p.mu.Lock()
		p.contexts[k.Conversation] = k.Context
		delete(p.tools, k.Conversation)
		p.mu.Unlock()
	}
	for _, id := range spawned {
		parts := strings.SplitN(id, "_", 3)
		if len(parts) != 3 || parts[0] != "peer" {
			continue
		}
		p := c.peers[parts[1]]
		if p == nil || p.choose == nil || p.choose(parts[2]) != id {
			continue
		}
		p.mu.Lock()
		p.contexts[parts[2]] = id
		p.mu.Unlock()
	}
}

// peerArg is the peer a peer_send call names, "" for none. A key that
// is peer in another case is refused: the tool's decoder would take it
// as peer, and the call's claim would have read none.
func peerArg(args json.RawMessage) (string, error) {
	if len(bytes.TrimSpace(args)) == 0 {
		return "", nil
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(args, &m); err != nil {
		return "", nil // not an object: the tool's decoder refuses it
	}
	for k := range m {
		if k != peerField && strings.EqualFold(k, peerField) {
			return "", fmt.Errorf("argument %q is %q in another case; write it once, as %q", k, peerField, peerField)
		}
	}
	raw, ok := m[peerField]
	if !ok {
		return "", nil
	}
	var name string
	if err := json.Unmarshal(raw, &name); err != nil {
		return "", fmt.Errorf("%s: want a string", peerField)
	}
	return name, nil
}

// facts is the claim of a peer_send call: the call itself and, for a
// peer whose messages leave the session (a configured one), a PeerCall
// of its name, which is what the policy is asked about. A created peer
// claims nothing more: it acts under this session's policy, and each
// call it makes is decided there.
//
// A name no peer has, and arguments that cannot be read, claim nothing
// more either, and the tool refuses the call: the claim and the tool
// read the name the same way (peerArg) from the same table, which the
// session's start fills with every configured name and peer_create
// cannot add one of, so a call that claims no peer reaches none.
func (c *peerSet) facts(_ context.Context, args json.RawMessage) (agenttool.Facts, error) {
	name, err := peerArg(args)
	if err != nil {
		return agenttool.Facts{}, err
	}
	c.mu.Lock()
	p := c.peers[name]
	c.mu.Unlock()
	if p == nil || p.claim == "" {
		return agenttool.Facts{}, nil
	}
	pargs, err := json.Marshal(map[string]string{nameField: name})
	if err != nil {
		return agenttool.Facts{}, err
	}
	return agenttool.Facts{Calls: []agenttool.FactCall{
		{Args: args},
		{Tool: PeerCall, Args: pargs, Text: p.claim},
	}}, nil
}

// resume is peer_send's agenttool.TaskResumer: a task a call handed back
// before the session ended (a peer's task held open for work it left
// running) is found again by its ID at the peer that holds it. The
// record does not say which peer that is yet, so each peer whose tasks
// outlive the session is asked, in the order of their names.
func (c *peerSet) resume(ctx context.Context, started agenttool.Background) (agenttool.Task, error) {
	c.mu.Lock()
	var ps []*peer
	for _, p := range c.peers {
		if p.outlives {
			ps = append(ps, p)
		}
	}
	c.mu.Unlock()
	sort.Slice(ps, func(i, j int) bool { return ps[i].name < ps[j].name })
	var first error
	for _, p := range ps {
		t, err := agenttool.ResumeTaskOf(ctx, p.build(SendTool, ""), started)
		if err == nil {
			return t, nil
		}
		if first == nil || errors.Is(first, agenttool.ErrTaskLost) {
			first = err
		}
	}
	if first == nil {
		first = fmt.Errorf("%w: no peer of this session keeps a task after it", agenttool.ErrTaskLost)
	}
	return nil, first
}

// appendText ends res with s, as text of its own.
func appendText(res *agenttool.Result, s string) {
	switch {
	case len(res.Output.Parts) > 0:
		res.Output.Parts = append(res.Output.Parts, &openresponses.Text{Text: "\n\n" + s})
	case res.Output.Text != "":
		res.Output.Text += "\n\n" + s
	default:
		res.Output.Text = s
	}
}
