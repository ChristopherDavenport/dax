package executor

// The executor's processes: a process that lives longer than one call,
// with pipes to it, started in the executor's workspace for the session
// at the other end of its pipe, so that an MCP stdio server the user
// configured runs where the tools act and not on the session's machine.
//
// The methods and their semantics are agentworkspace's mcpworkspace
// (the agentworkspace/process.* methods, package wire): custom JSON-RPC
// methods, not tools, since a tool would be offered to the model of any
// harness connected to `dax execute`, and this is arbitrary execution.
// The executor answers them for its workspace on each session's server
// (mcpworkspace.Processes, serve.go); the session (Remote.Start, and
// Remote.Exec for the harness's own git commands) is the only caller, and
// what it starts is what the user's configuration,
// flags and /mcp add name; the executor holds no list of its own and
// reads no config. What is dax's here is the connection: the capability
// that says the executor starts processes, and the redial, under which
// a process lives on the connection it was started over alone.

import (
	"context"
	"errors"
	"fmt"
	"io"

	workspace "github.com/ChristopherDavenport/agentworkspace"
	"github.com/ChristopherDavenport/agentworkspace/mcpworkspace"
)

// Start starts cmd in the executor's workspace and returns at once:
// workspace.Starter's Start, over the connection (mcpworkspace.Start).
// The process's standard input and output are requests to the
// executor, a write at a time and a read at a time; its standard error,
// when cmd.Stream is set, is read in the background and written to
// cmd.Stream as it arrives. It ends with Close, the end of ctx,
// cmd.Timeout, the connection's close or the executor's. It is started
// over the current connection, a new one if that was lost, and lives on
// that one alone: when it is lost, the executor ends the process with
// its session, and the process's reads, writes and wait fail with
// errProcessLost. It is not started again.
//
// An executor that does not answer the process methods (no start in
// its capability: an older dax execute, or a workspace there that
// cannot start a process) is refused with an error that is
// errors.ErrUnsupported; nothing is started anywhere else.
func (r *Remote) Start(ctx context.Context, cmd workspace.Command) (workspace.Process, error) {
	switch {
	case len(cmd.Args) == 0:
		return nil, errors.New("executor: no command")
	case cmd.Stdin != nil:
		return nil, errors.New("executor: Start takes no Command.Stdin; write to Process.Stdin")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	cn, err := r.conn(ctx)
	if err != nil {
		return nil, err
	}
	if cn.start == nil {
		return nil, fmt.Errorf("executor (%s %s) cannot start a process (no start in %s); update dax execute where it runs: %w", cn.server.Name, cn.server.Version, CapabilityKey, errors.ErrUnsupported)
	}
	p, err := mcpworkspace.Start(ctx, mcpworkspace.Conn{
		Session: cn.c.Session(),
		Bounds:  *cn.start,
		Done:    cn.procs,
		Lost:    errProcessLost,
		Err:     cn.lostErr,
	}, cmd)
	if err != nil {
		// The start's own error, as the start request gave it: not the
		// loss mapping (lostErr), since a process that never started
		// did not end with the connection, and a timeout here is no
		// reason to probe it.
		return nil, fmt.Errorf("executor: %w", err)
	}
	return p, nil
}

// Exec runs cmd to completion in the executor's workspace, as the
// workspace's own Exec runs it (mcpworkspace.Exec over the process
// methods), with the bounds the start capability announces, as Start
// has. It is what the harness's own commands run through: git snapshots
// and diffs, the status line's git and checkout following, so that they
// read the repository where the tools act, not this machine's. An
// executor that does not answer the process methods is refused as
// unsupported, as Start refuses, and nothing is run anywhere else.
func (r *Remote) Exec(ctx context.Context, cmd workspace.Command) (*workspace.Output, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	cn, err := r.conn(ctx)
	if err != nil {
		return nil, err
	}
	if cn.start == nil {
		return nil, fmt.Errorf("executor (%s %s) cannot run a command (no start in %s); update dax execute where it runs: %w", cn.server.Name, cn.server.Version, CapabilityKey, errors.ErrUnsupported)
	}
	out, err := mcpworkspace.Exec(ctx, mcpworkspace.Conn{
		Session: cn.c.Session(),
		Bounds:  *cn.start,
		Done:    cn.procs,
		Lost:    errProcessLost,
		Err:     cn.lostErr,
	}, cmd)
	if err != nil {
		return out, fmt.Errorf("executor: %w", err)
	}
	return out, nil
}

// Connect opens a stream to port on the executor's workspace's
// loopback (agentworkspace's Connector; mcpworkspace's
// process.connect), over the current connection, a new one if that was
// lost; the stream lives on that connection alone, as a started
// process does. An executor without the process methods refuses it as
// unsupported.
func (r *Remote) Connect(ctx context.Context, port int) (workspace.PortConn, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	cn, err := r.conn(ctx)
	if err != nil {
		return nil, err
	}
	if cn.start == nil {
		return nil, fmt.Errorf("executor (%s %s) cannot connect to a port (no start in %s); update dax execute where it runs: %w", cn.server.Name, cn.server.Version, CapabilityKey, errors.ErrUnsupported)
	}
	c, err := mcpworkspace.Connect(ctx, mcpworkspace.Conn{
		Session: cn.c.Session(),
		Bounds:  *cn.start,
		Done:    cn.procs,
		Lost:    errProcessLost,
		Err:     cn.lostErr,
	}, port)
	if err != nil {
		return nil, fmt.Errorf("executor: %w", err)
	}
	return c, nil
}

// Servers lists the MCP servers the executor's workspace offers
// (mcpworkspace.ListServers): a box host's units, answered by the box
// host in front of the executor, or the servers its own workspace
// offers. An executor whose capability says it offers none, and that no
// box host is in front of, is not asked: it offers none.
func (r *Remote) Servers(ctx context.Context) ([]workspace.Server, error) {
	cn, err := r.conn(ctx)
	if err != nil {
		return nil, err
	}
	if !cn.servers {
		return nil, nil
	}
	list, err := mcpworkspace.ListServers(ctx, mcpworkspace.Conn{Session: cn.c.Session()})
	if err != nil {
		return nil, fmt.Errorf("executor: %w", err)
	}
	return list, nil
}

// StartServer starts the server called name that the executor's
// workspace offers, as Start starts a command: over the current
// connection, living on it alone, and refused by an executor that
// cannot start a process.
func (r *Remote) StartServer(ctx context.Context, name string, stderr io.Writer) (workspace.Process, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	cn, err := r.conn(ctx)
	if err != nil {
		return nil, err
	}
	if cn.start == nil {
		return nil, fmt.Errorf("executor (%s %s) cannot start a process (no start in %s); update dax execute where it runs: %w", cn.server.Name, cn.server.Version, CapabilityKey, errors.ErrUnsupported)
	}
	p, err := mcpworkspace.StartServer(ctx, mcpworkspace.Conn{
		Session: cn.c.Session(),
		Bounds:  *cn.start,
		Done:    cn.procs,
		Lost:    errProcessLost,
		Err:     cn.lostErr,
	}, name, stderr)
	if err != nil {
		return nil, fmt.Errorf("executor: %w", err)
	}
	return p, nil
}
