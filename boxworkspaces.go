package dax

// dax-workspaces' places: connections of their own to a box server (ext/workspaces).

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/ChristopherDavenport/agentconsole/view"
	"github.com/ChristopherDavenport/agenttool"
	mcpclient "github.com/ChristopherDavenport/agenttool/mcpclient"
	workspace "github.com/ChristopherDavenport/agentworkspace"
	"github.com/ChristopherDavenport/workspace-mcp/connect"
	"github.com/ChristopherDavenport/workspace-mcp/handshake"
	"github.com/ChristopherDavenport/workspace-mcp/maker"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/ChristopherDavenport/dax/agent"
	"github.com/ChristopherDavenport/dax/ext/workspaces"
	"github.com/ChristopherDavenport/dax/internal/boxconfig"
	"github.com/ChristopherDavenport/dax/internal/boxplace"
)

// boxWorkspaces is workspaces.Maker over a box server.
type boxWorkspaces struct {
	// open makes the server on the first use, nil in a --box session, which has one.
	open func(context.Context) (*boxplace.Server, error)
	// ctx is the program's, which the server and its connections live under.
	ctx     context.Context
	maxRead int64
	most    int
	terms   string
	groups  bool
	sweep   sync.Once

	mu  sync.Mutex
	srv *boxplace.Server
	// own is a --box session's lifecycle client, ownID its place and rw its mode.
	own   *boxplace.Lifecycle
	ownID string
	rw    bool
}

// newBoxWorkspaces is the maker for a session that asks req of the box host config.
func newBoxWorkspaces(ctx context.Context, hc boxconfig.HostConfig, req boxconfig.Request, maxRead int64) (*boxWorkspaces, error) {
	r, err := hc.Resolve(req)
	if err != nil {
		return nil, err
	}
	network := "with no network"
	switch rules := r.Workspace.Rules; {
	case rules.Internet == boxconfig.InternetOn:
		network = "with the network on"
	case rules.Internet == boxconfig.InternetAllow && len(rules.Allow) > 0:
		network = "with network to " + strings.Join(rules.Allow, ", ")
	}
	return &boxWorkspaces{ctx: ctx, maxRead: maxRead, most: cmp.Or(r.PeersMax, boxconfig.DefaultPeersMax), groups: hc.Groups,
		terms: network + ", and fetch, where it has it, reaches the package hosts; a copy of the directory takes its ignored files, but for those whose names look like a secret's, and what it takes can be read there unasked"}, nil
}

func (b *boxWorkspaces) Limits() (int, string, bool) { return b.most, b.terms, b.groups }

func (b *boxWorkspaces) Own() (workspaces.Place, string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.own == nil {
		return nil, ""
	}
	return boxPlace{b.own}, b.ownID
}

func (b *boxWorkspaces) Open(ctx context.Context) (workspaces.Link, error) {
	var none workspaces.Link
	if atExit.exiting.Load() {
		return none, errors.New("dax is exiting: nothing is started")
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.rw {
		return none, errors.New("no workspace can be made in a --box session in mode rw: the box writes your tree in place, and nothing is copied from it or beside it")
	}
	if b.srv == nil {
		srv, err := b.open(b.ctx)
		if err != nil {
			return none, fmt.Errorf("no workspace can be made: %w", err)
		}
		b.srv = srv
	}
	srv := b.srv
	// Served only as the client connects: a create refused before that leaves no session.
	transport := dialer(func() (mcp.Transport, error) {
		st, ct := mcp.NewInMemoryTransports()
		_, err := srv.Connect(b.ctx, st)
		return ct, err
	})
	asks := mcpclient.WithClientOptions(mcp.ClientOptions{Capabilities: &mcp.ClientCapabilities{
		Experimental: handshake.WithAsked(nil, handshake.Asked{Sets: boxAskedSets, MaxReadBytes: b.maxRead})}})
	// Why the box refuses is in the record beside its answer (boxplace.Lifecycle).
	return workspaces.Link{Transport: transport, Options: []mcpclient.Option{asks, mcpclient.WithRecords(maker.RecordNS)}, Bind: b.bind}, nil
}

// bind is r's place. A server made here is swept through the first.
func (b *boxWorkspaces) bind(_ context.Context, r *mcpclient.Remote) workspaces.Place {
	lc := boxplace.NewLifecycle(remoteCaller{r})
	if b.open != nil {
		b.sweep.Do(func() {
			sweepPlaces(b.ctx, lc, func(line string) { fmt.Fprintln(agent.LabelledWarnings("box"), view.Clean(line)) })
		})
	}
	return boxPlace{lc}
}

// boxPlace is a made workspace's place: a clone, which ends with its workspace.
type boxPlace struct{ *boxplace.Lifecycle }

func (p boxPlace) Make(ctx context.Context, group *workspace.PlaceGroup) (workspace.Made, error) {
	made, _, err := p.Lifecycle.Make(ctx, workspace.ModeClone, false, group)
	return made, err
}

// dialer is a transport dialed as its client connects.
type dialer func() (mcp.Transport, error)

func (d dialer) Connect(ctx context.Context) (mcp.Connection, error) {
	t, err := d()
	if err != nil {
		return nil, err
	}
	return t.Connect(ctx)
}

// close closes a server made here, which waits for the returns under way.
func (b *boxWorkspaces) close() {
	if b.open == nil || !b.mu.TryLock() {
		return
	}
	defer b.mu.Unlock()
	if b.srv == nil {
		return
	}
	if err := b.srv.Close(); err != nil {
		fmt.Fprintln(agent.LabelledWarnings("box"), view.Clean(err.Error()))
	}
}

// remoteCaller is a boxplace.Caller over a made workspace's connection.
type remoteCaller struct{ r *mcpclient.Remote }

func (c remoteCaller) Call(ctx context.Context, call connect.Call) (agenttool.Result, error) {
	name, tools := c.r.Name(call.Tool), c.r.Tools()
	i := slices.IndexFunc(tools, func(t agenttool.Tool) bool { return t.Name() == name })
	if i < 0 {
		return agenttool.Result{}, fmt.Errorf("the box server has no tool %s", call.Tool)
	}
	return tools[i].Execute(ctx, call.Call)
}
