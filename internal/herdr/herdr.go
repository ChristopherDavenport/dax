// Package herdr reports a dax session to herdr, the terminal
// multiplexer for coding agents, over its socket: the agent's state
// (idle, working, blocked) for herdr's pane list and notices, the
// pane's title, and the command that resumes the session once herdr
// restores the pane after a restart.
//
// Herdr's socket takes one newline-delimited JSON request a connection
// ({"id","method","params"}) and answers with one line ({"id","result"}
// or {"id","error"}). Every call here is best-effort and bounded by a
// short timeout: herdr is a display, and a socket that is missing, slow
// or refusing never fails or holds a session. The package is standard
// library only.
package herdr

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"
)

// Source is the integration's name to herdr: a custom integration's
// source is "custom:" and its own name.
const Source = "custom:dax"

// Timeout bounds one request, dial to answer.
const Timeout = 500 * time.Millisecond

// State is an agent's lifecycle state as herdr shows it.
type State string

// The states herdr knows.
const (
	Idle    State = "idle"
	Working State = "working"
	Blocked State = "blocked"
)

// Client reports one pane's agent to herdr. Its methods are safe to call
// from several goroutines; each request dials anew, since herdr closes a
// connection after one answer.
type Client struct {
	pane, socket string
	// agent is the agent's label (dax, or the program's name).
	agent string
	// seq orders the reports: herdr drops one older than the last it
	// took, so a slow report cannot overwrite a newer state.
	seq atomic.Uint64
	// timeout bounds each request.
	timeout time.Duration
	// warn is told of the first failure; nil says nothing.
	warn   func(error)
	warned sync.Once
}

// FromEnv is the client for the pane this process runs in: getenv
// (os.Getenv in a program) names it with HERDR_PANE_ID and the socket
// with HERDR_SOCKET_PATH, else herdr's default path. It is nil outside a
// herdr pane. agent is the label herdr shows; warn is told of the first
// failed request, and of no other.
func FromEnv(getenv func(string) string, agent string, warn func(error)) *Client {
	pane := getenv("HERDR_PANE_ID")
	if pane == "" {
		return nil
	}
	socket := getenv("HERDR_SOCKET_PATH")
	if socket == "" {
		socket = defaultSocket(getenv)
	}
	if socket == "" {
		return nil
	}
	return New(pane, socket, agent, warn)
}

// New is the client for pane over the socket at path.
func New(pane, path, agent string, warn func(error)) *Client {
	c := &Client{pane: pane, socket: path, agent: agent, timeout: Timeout, warn: warn}
	// A report outlives the process that made it: a restarted dax in the
	// same pane starts above the last one's numbers.
	c.seq.Store(uint64(time.Now().UnixMilli()))
	return c
}

// defaultSocket is herdr's socket when HERDR_SOCKET_PATH is unset:
// herdr.sock in its config directory, $XDG_CONFIG_HOME/herdr or
// ~/.config/herdr.
func defaultSocket(getenv func(string) string) string {
	if x := getenv("XDG_CONFIG_HOME"); x != "" {
		return filepath.Join(x, "herdr", "herdr.sock")
	}
	home := getenv("HOME")
	if home == "" {
		h, err := os.UserHomeDir()
		if err != nil {
			return ""
		}
		home = h
	}
	return filepath.Join(home, ".config", "herdr", "herdr.sock")
}

// Pane is the pane the client reports on.
func (c *Client) Pane() string { return c.pane }

// Agent is the report of the agent's lifecycle (pane.report_agent).
type Agent struct {
	State State
	// Message is a short line beside the state; empty for none.
	Message string
	// SessionID is the agent's session; empty for none.
	SessionID string
	// Resume is the command that resumes the session after herdr
	// restarts, its first element a plain command name; nil for none.
	Resume []string
}

// ReportAgent reports the agent's state, its session and how to resume
// it.
func (c *Client) ReportAgent(ctx context.Context, a Agent) error {
	p := map[string]any{"pane_id": c.pane, "source": Source, "agent": c.agent, "state": string(a.State), "seq": c.seq.Add(1)}
	if a.Message != "" {
		p["message"] = a.Message
	}
	if a.SessionID != "" {
		p["agent_session_id"] = a.SessionID
	}
	if len(a.Resume) > 0 {
		p["resume_argv"] = a.Resume
	}
	return c.call(ctx, "pane.report_agent", p)
}

// ReportTitle sets the pane's title, display only
// (pane.report_metadata); an empty title clears it.
func (c *Client) ReportTitle(ctx context.Context, title string) error {
	p := map[string]any{"pane_id": c.pane, "source": Source, "agent": c.agent, "seq": c.seq.Add(1)}
	if title == "" {
		p["clear_title"] = true
	} else {
		p["title"] = title
	}
	return c.call(ctx, "pane.report_metadata", p)
}

// Release gives the pane back (pane.release_agent): the agent has left.
func (c *Client) Release(ctx context.Context) error {
	return c.call(ctx, "pane.release_agent", map[string]any{"pane_id": c.pane, "source": Source, "agent": c.agent, "seq": c.seq.Add(1)})
}

// Sounds a notice may make.
const (
	SoundNone    = "none"
	SoundDone    = "done"
	SoundRequest = "request"
)

// Notify raises a notice in herdr (notification.show): title, a body
// (empty for none) and a sound (SoundNone, SoundDone or SoundRequest;
// empty is herdr's default). Herdr shows it only where it decides to,
// with a client in the foreground and no notice too recent.
func (c *Client) Notify(ctx context.Context, title, body, sound string) error {
	p := map[string]any{"title": title}
	if body != "" {
		p["body"] = body
	}
	if sound != "" {
		p["sound"] = sound
	}
	return c.call(ctx, "notification.show", p)
}

// rpcError is herdr's error answer.
type rpcError struct {
	Code    any    `json:"code"`
	Message string `json:"message"`
}

func (e *rpcError) Error() string { return fmt.Sprintf("herdr: %v: %s", e.Code, e.Message) }

// call makes one request on a connection of its own and reads its
// answer. A failure is returned, and the first one is told to warn.
func (c *Client) call(ctx context.Context, method string, params map[string]any) error {
	err := c.request(ctx, method, params)
	if err != nil && c.warn != nil {
		c.warned.Do(func() { c.warn(err) })
	}
	return err
}

func (c *Client) request(ctx context.Context, method string, params map[string]any) error {
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	var d net.Dialer
	conn, err := d.DialContext(ctx, "unix", c.socket)
	if err != nil {
		return fmt.Errorf("herdr: %w", err)
	}
	defer conn.Close()
	if dl, ok := ctx.Deadline(); ok {
		conn.SetDeadline(dl)
	}
	id := fmt.Sprintf("dax-%d", c.seq.Add(1))
	req, err := json.Marshal(map[string]any{"id": id, "method": method, "params": params})
	if err != nil {
		return err
	}
	if _, err := conn.Write(append(req, '\n')); err != nil {
		return fmt.Errorf("herdr: %s: %w", method, err)
	}
	line, err := bufio.NewReader(conn).ReadBytes('\n')
	if err != nil && len(line) == 0 {
		return fmt.Errorf("herdr: %s: %w", method, err)
	}
	var resp struct {
		ID     string          `json:"id"`
		Result json.RawMessage `json:"result"`
		Error  *rpcError       `json:"error"`
	}
	if err := json.Unmarshal(line, &resp); err != nil {
		return fmt.Errorf("herdr: %s: answer: %w", method, err)
	}
	if resp.Error != nil {
		return fmt.Errorf("%s: %w", method, resp.Error)
	}
	if resp.Result == nil {
		return errors.New("herdr: " + method + ": answer with no result")
	}
	return nil
}
