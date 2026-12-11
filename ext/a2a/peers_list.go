package a2a

// peers, the tool that lists every peer the session can address, the
// ones the user configured and the ones the main agent created, with
// each one's conversations.

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/ChristopherDavenport/agenttool"
)

// ListTool lists the session's peers and their conversations.
const ListTool = "peers"

type listArgs struct{}

// list is peers.
func (c *peerSet) list(ctx context.Context, _ agenttool.Call) (agenttool.Result, error) {
	kit := c.env.Kit()
	if kit == nil {
		return agenttool.Result{}, errors.New("the session is not built")
	}
	c.mu.Lock()
	if err := c.restore(ctx, kit); err != nil {
		c.mu.Unlock()
		return agenttool.Result{}, err
	}
	ps := make([]*peer, 0, len(c.peers))
	for _, p := range c.peers {
		ps = append(ps, p)
	}
	var lost []string
	for name, why := range c.lost {
		lost = append(lost, name+": not available: "+why)
	}
	c.mu.Unlock()
	sort.Slice(ps, func(i, j int) bool { return ps[i].name < ps[j].name })
	sort.Strings(lost)
	var b strings.Builder
	switch len(ps) {
	case 0:
		b.WriteString("No peers: create one with " + CreateTool + ".\n")
	case 1:
		b.WriteString("1 peer. Send it a message with " + SendTool + ".\n")
	default:
		fmt.Fprintf(&b, "%d peers. Send one a message with %s.\n", len(ps), SendTool)
	}
	for _, p := range ps {
		b.WriteString("\n")
		p.listing(&b)
	}
	for _, l := range lost {
		b.WriteString("\n" + l + "\n")
	}
	return text(strings.TrimRight(b.String(), "\n")), nil
}

// listing writes what peers says of p: its name and where it runs, what
// it is for, what it was established with, and each conversation with
// its state as far as this process knows it.
func (p *peer) listing(b *strings.Builder) {
	fmt.Fprintf(b, "%s: %s\n", p.name, p.where)
	for _, line := range strings.Split(strings.TrimSpace(p.description), "\n") {
		if line != "" {
			b.WriteString("  " + line + "\n")
		}
	}
	if p.detail != "" {
		b.WriteString("  " + p.detail + "\n")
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
			fmt.Fprintf(b, "  conversation %s: working since %s on its task %s, in the background; a message is delivered into it\n", l, since.Format("15:04:05"), f.task.ID())
		case busy:
			fmt.Fprintf(b, "  conversation %s: answering a message since %s\n", l, since.Format("15:04:05"))
		default:
			fmt.Fprintf(b, "  conversation %s: idle\n", l)
		}
	}
}
