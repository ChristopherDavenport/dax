package a2a

// peers, the tool that lists every peer the session can address, the
// ones the user configured and the ones the main agent created, with
// each one's conversations.

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/ChristopherDavenport/agenttool"

	"github.com/ChristopherDavenport/dax/internal/foreign"
)

// ListTool lists the session's peers and their conversations.
const ListTool = "peers"

// maxListed is how many created peers that are not working peers lists
// before it counts the rest.
const maxListed = 20

type listArgs struct {
	Name string `json:"name,omitempty" desc:"A peer's name: list that peer alone, in full. Leave out for the list: the created ones that are working, and the most recently used others"`
}

// listed is one peer in the order peers gives: a built peer, or a
// created one the record defines and this process has not built.
type listed struct {
	p    *peer
	d    Definition
	used time.Time
	// recent orders the unbuilt: where the definition stands on the
	// path, later being more recent.
	recent int
}

// write is the entry's text, whichever it is; off says why the session
// runs no created peer (hub.off).
func (l listed) write(b *strings.Builder, off string) {
	if l.p != nil {
		l.p.listing(b)
		return
	}
	l.d.listing(b, off)
}

// list is peers: the configured peers, then the created ones that are
// working, then the other created ones, the most recently used first,
// at most maxListed of them and a line counting the rest. A name lists
// that peer alone.
func (c *peerSet) list(ctx context.Context, call agenttool.Call) (agenttool.Result, error) {
	a, err := agenttool.Decode[listArgs](call.Args)
	if err != nil {
		return agenttool.Result{}, err
	}
	kit := c.env.Kit()
	if kit == nil {
		return agenttool.Result{}, errors.New("the session is not built")
	}
	c.mu.Lock()
	if err := c.restore(ctx, kit); err != nil {
		c.mu.Unlock()
		return agenttool.Result{}, err
	}
	if a.Name != "" {
		p, d, why := c.peers[a.Name], c.defs[a.Name], c.lost[a.Name]
		_, unbuilt := c.defs[a.Name]
		if h, given := c.handed[a.Name]; given {
			d, unbuilt = h, true
		}
		c.mu.Unlock()
		var b strings.Builder
		switch {
		case p != nil:
			p.listing(&b)
		case unbuilt:
			d.listing(&b, c.off())
		case why != "":
			b.WriteString(a.Name + ": not available: " + why)
		case c.reserved[a.Name]:
			b.WriteString(a.Name + ": an agent the user configured, which " + AgentsTool + " lists")
		default:
			return agenttool.Result{}, fmt.Errorf("no peer named %q: %s lists them", a.Name, ListTool)
		}
		return text(strings.TrimRight(b.String(), "\n")), nil
	}
	var configured, created []listed
	for _, p := range c.peers {
		if p.outlives {
			configured = append(configured, listed{p: p})
		} else {
			created = append(created, listed{p: p, used: p.used})
		}
	}
	for name, d := range c.defs {
		created = append(created, listed{d: d, recent: c.defOrder[name]})
	}
	for name, d := range c.handed {
		if c.peers[name] == nil {
			created = append(created, listed{d: d})
		}
	}
	var lost []string
	for name, why := range c.lost {
		lost = append(lost, name+": not available: "+why)
	}
	c.mu.Unlock()
	sort.Slice(configured, func(i, j int) bool { return configured[i].p.name < configured[j].p.name })
	sort.Strings(lost)
	var working, idle []listed
	for _, l := range created {
		if l.p != nil && l.p.atWork() {
			working = append(working, l)
		} else {
			idle = append(idle, l)
		}
	}
	sort.Slice(working, func(i, j int) bool { return working[i].p.name < working[j].p.name })
	// A peer used in this process comes before one that was not, the
	// latest use first; those not used come in the order of their
	// definitions on the record, the latest first.
	sort.Slice(idle, func(i, j int) bool {
		a, b := idle[i], idle[j]
		switch {
		case !a.used.Equal(b.used):
			return a.used.After(b.used)
		case a.recent != b.recent:
			return a.recent > b.recent
		}
		return a.name() < b.name()
	})
	more := 0
	if len(idle) > maxListed {
		more, idle = len(idle)-maxListed, idle[:maxListed]
	}
	total := len(configured) + len(working) + len(idle) + more
	var b strings.Builder
	off := c.off()
	// Whether the loop holds peer_create, which only then is named to it.
	creates := c.creates && (!nestedKey(c.key) || slices.Contains(c.noteOf().held, CreateTool))
	switch total {
	case 0:
		b.WriteString("No peers")
		if creates {
			b.WriteString(": create one with " + CreateTool)
		}
		b.WriteString(".\n")
	case 1:
		b.WriteString("1 peer. Send it a message with " + SendTool + ".\n")
	default:
		fmt.Fprintf(&b, "%d peers. Send one a message with %s.\n", total, SendTool)
	}
	for _, group := range [][]listed{configured, working, idle} {
		for _, l := range group {
			b.WriteString("\n")
			l.write(&b, off)
		}
	}
	if more > 0 {
		fmt.Fprintf(&b, "\n%d more created peers, not working and used less recently, are not listed: %s with a name lists one in full.\n", more, ListTool)
	}
	for _, l := range lost {
		b.WriteString("\n" + l + "\n")
	}
	// For a loop that may create a peer and holds types to give it.
	if types := c.eventTypes(); len(types) > 0 && creates {
		fmt.Fprintf(&b, "\nEvent types you may give a peer: %s\n", strings.Join(types, ", "))
	}
	return text(strings.TrimRight(b.String(), "\n")), nil
}

// name is the peer's.
func (l listed) name() string {
	if l.p != nil {
		return l.p.name
	}
	return l.d.Name
}

// listing writes what peers says of a created peer the record defines
// and this process has not built: it has no conversation in memory, and
// with off, why the session runs none, it will not be built.
func (d Definition) listing(b *strings.Builder, off string) {
	how := "created"
	if d.given {
		how = "yours, given to you"
	}
	fmt.Fprintf(b, "%s: %s, in this session\n", d.Name, how)
	b.WriteString("  " + strings.TrimSpace(d.Description) + "\n")
	// Of one it was given, a peer is not told what it was established with.
	if d.given {
		if why := cmp.Or(off, d.why); why != "" {
			b.WriteString("  not run, and a message to it is refused: " + why + "\n")
		}
		return
	}
	tools := "the default tools"
	if len(d.Tools) > 0 {
		tools = strings.Join(d.Tools, ", ")
	}
	model := d.ResolvedModel
	if model == "" {
		model = d.Model
	}
	state := "not built in this process; a message to it builds it"
	switch why := d.gone(); {
	case off != "":
		state = "not run, and a message to it is refused: " + off
	case why != "":
		state = "not run, and a message to it is refused: " + why + "; " + CloseTool + " frees its name"
	}
	fmt.Fprintf(b, "  model %s; tools %s\n  %s\n", model, tools, state)
}

// lineBreaks are what a reader may take for the end of a line, as
// tools/a2a marks a remote agent's words.
var lineBreaks = strings.NewReplacer("\r\n", "\n", "\r", "\n", "\v", "\n", "\f", "\n", "\u0085", "\n", "\u2028", "\n", "\u2029", "\n")

// listing writes what peers says of p: its name and where it runs, what
// it is for, what it was established with, and each conversation with
// its state as far as this process knows it.
func (p *peer) listing(b *strings.Builder) {
	fmt.Fprintf(b, "%s: %s\n", p.name, p.where)
	// A configured peer's description is its own card's: each line is
	// marked as its words, so none reads as a line of this listing. A
	// created peer's is the one the model gave it.
	mark, description := "  ", strings.TrimSpace(p.description)
	if p.outlives {
		mark, description = "  | ", lineBreaks.Replace(description)
	}
	for _, line := range strings.Split(description, "\n") {
		if line != "" {
			b.WriteString(mark + line + "\n")
		}
	}
	if p.detail != "" {
		detail := p.detail
		if p.def.Workspace != "" {
			detail += "; " + cmp.Or(p.workspaceGone(), "in the workspace "+p.def.Workspace)
		}
		b.WriteString("  " + detail + "\n")
	}
	if len(p.def.Handed) > 0 {
		b.WriteString("  was given the peers " + handedNames(p.def.Handed) + "\n")
	}
	if len(p.events) > 0 {
		b.WriteString("  woken by " + strings.Join(p.events, ", ") + " while a message's task is open\n")
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	labels := map[string]bool{}
	for l := range p.contexts {
		labels[l] = true
	}
	for l := range p.since {
		labels[l] = true
	}
	if len(labels) == 0 {
		b.WriteString("  no conversation yet\n")
		return
	}
	names := make([]string, 0, len(labels))
	for l := range labels {
		names = append(names, l)
	}
	sort.Strings(names)
	for _, l := range names {
		since, busy := p.since[l]
		switch f := p.flights[l]; {
		case f != nil:
			// The task's ID may be a remote agent's text: cut and quoted.
			fmt.Fprintf(b, "  conversation %s: working since %s on its task %q; a message is delivered into it\n", l, since.Format("15:04:05"), foreign.Cut(f.task.ID(), foreign.IDBytes))
		case busy:
			fmt.Fprintf(b, "  conversation %s: answering a message since %s\n", l, since.Format("15:04:05"))
		default:
			fmt.Fprintf(b, "  conversation %s: idle\n", l)
		}
	}
}
