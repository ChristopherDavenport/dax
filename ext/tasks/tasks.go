// Package tasks is dax-tasks, the extension that gives the model one set
// of tools for every task its calls start (agenttool RFC 0002, The
// harness's part): tasks lists them, task_output reads one's output
// early, task_wait waits for one to end, and task_cancel stops one,
// whichever tool started it: a background process, a background
// sub-agent, an MCP server's tool.
//
// A task's end reaches the model by itself, as the late result the
// session delivers; these tools never deliver it. The session, not this
// extension, owns each task: waiting on it, writing its records and
// delivering its end. The extension only learns each task a call hands
// back, from an after-tool hook that sees the call's result while it
// still holds the task, and keeps the handles of the running ones and of
// the last that ended.
//
// It is built only from what package extension offers any extension.
//
// Experimental: it follows agenttool RFC 0002 and changes with it.
package tasks

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/ChristopherDavenport/agentkit"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"

	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/internal/taskguide"
	"github.com/ChristopherDavenport/dax/policy"
)

// Name is the extension's name, and so its rules' source:
// extension:dax-tasks.
const Name = "dax-tasks"

// CancelReason is the reason task_cancel cancels a task with
// (agenttool.ContextWithCancelReason), which the task's ended record
// says: "cancelled: by the model".
const CancelReason = "by the model"

const (
	// keepEnded is how many ended tasks the tools still answer for.
	keepEnded = 32
	// show is the most of a task's output one call returns: its last
	// bytes.
	show = 16 << 10
	// waitDefault and waitMost bound a wait, in seconds, as the
	// background tool's do: a call held much longer drops some
	// transports.
	waitDefault = 60
	waitMost    = 120
	// cancelWait is how long task_cancel waits to see the task end.
	cancelWait = 5 * time.Second
	// lineMost is the most of a task's message its line shows.
	lineMost = 120
)

// names are the task tools, in the order they are offered.
var names = []string{taskguide.ListTool, taskguide.OutputTool, taskguide.WaitTool, taskguide.CancelTool}

// New is dax-tasks. Its rules allow its tools, since they act only on
// tasks the session's own calls started, which the policy already
// decided on. Its tools are the kit's (control): an executor elsewhere
// would see none of the session's tasks.
func New() extension.Extension {
	return extension.Extension{
		Name:   Name,
		Owns:   names,
		Policy: policy.Rules{Allow: names},
		Kit: func(extension.Env) ([]agentkit.Option, error) {
			r := &registry{}
			return []agentkit.Option{agentkit.WithTools(r.tools()...), agentkit.WithAfterToolCall(r.after)}, nil
		},
		Origins: extension.Harness(names...),
	}
}

// registry is the tasks one session's calls handed back.
type registry struct {
	mu   sync.Mutex
	all  []*entry
	byID map[string]*entry
}

// entry is one task, as the tools know it.
type entry struct {
	id, call, tool string
	started        time.Time
	task           agenttool.Task
	// read is the output offset the model has read to, under the
	// registry's mu.
	read int64
}

// after is the after-tool hook: it keeps each task a call hands back,
// and never changes the result.
func (r *registry) after(_ context.Context, info agentturn.ToolResultInfo) (*agentturn.ToolOverride, error) {
	if info.Err != nil || info.Result.Task == nil {
		return nil, nil
	}
	call, tool := "", "?"
	if info.Call != nil {
		call, tool = info.Call.CallID, info.Call.Name
	}
	if info.Tool != nil {
		tool = info.Tool.Name()
	}
	r.add(call, tool, info.Result.Task)
	return nil, nil
}

// add keeps t, handed back by the call call of tool.
func (r *registry) add(call, tool string, t agenttool.Task) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.byID == nil {
		r.byID = map[string]*entry{}
	}
	if _, ok := r.byID[t.ID()]; ok {
		return
	}
	e := &entry{id: t.ID(), call: call, tool: tool, started: time.Now(), task: t}
	r.all = append(r.all, e)
	r.byID[e.id] = e
	r.trim()
}

// trim drops the oldest ended tasks past keepEnded. The caller holds
// mu.
func (r *registry) trim() {
	ended := 0
	for _, e := range r.all {
		if e.ended() {
			ended++
		}
	}
	for ; ended > keepEnded; ended-- {
		i := slices.IndexFunc(r.all, (*entry).ended)
		delete(r.byID, r.all[i].id)
		r.all = slices.Delete(r.all, i, i+1)
	}
}

func (e *entry) ended() bool {
	select {
	case <-e.task.Done():
		return true
	default:
		return false
	}
}

// find is the task id names: by its whole id, by a unique prefix of at
// least 6 characters, or by the ID of the call that started it.
func (r *registry) find(id string) (*entry, error) {
	id = strings.TrimSpace(id)
	r.mu.Lock()
	defer r.mu.Unlock()
	if e, ok := r.byID[id]; ok {
		return e, nil
	}
	var hit *entry
	for _, e := range r.all {
		if e.call == id || (len(id) >= 6 && strings.HasPrefix(e.id, id)) {
			if hit != nil {
				return nil, fmt.Errorf("task %q is ambiguous; give more of its id", id)
			}
			hit = e
		}
	}
	if hit == nil {
		return nil, fmt.Errorf("no task %q; %s lists them (a task from before the session resumed is not listed)", id, taskguide.ListTool)
	}
	return hit, nil
}

// line is e's state in one line.
func (e *entry) line(ctx context.Context) string {
	st, err := e.task.State(ctx)
	if err != nil {
		return fmt.Sprintf("[%s] %s (call %s): state unreadable: %v", e.id, e.tool, e.call, err)
	}
	state := string(st.Status)
	if !st.Status.Terminal() {
		state += " for " + time.Since(e.started).Round(time.Second).String()
	}
	msg := ""
	if m := oneLine(st.Message); m != "" {
		msg = ": " + m
	}
	return fmt.Sprintf("[%s] %s (call %s) %s%s", e.id, e.tool, e.call, state, msg)
}

// listArgs are the tasks tool's arguments: none.
type listArgs struct{}

// outputArgs are task_output's arguments.
type outputArgs struct {
	ID   string `json:"id" desc:"the task's id, as the call that started it and tasks give it"`
	Wait int    `json:"wait_seconds,omitempty" desc:"wait up to this many seconds (1 to 120) for the task to end before reading; 0 reads now"`
}

// waitArgs are task_wait's arguments.
type waitArgs struct {
	ID      string `json:"id" desc:"the task's id"`
	Seconds int    `json:"seconds,omitempty" desc:"the most seconds to wait, 1 to 120 (default 60)"`
}

// cancelArgs are task_cancel's arguments.
type cancelArgs struct {
	ID string `json:"id" desc:"the task's id"`
}

// tools are the four task tools over r.
func (r *registry) tools() []agenttool.Tool {
	return []agenttool.Tool{
		agenttool.New(taskguide.ListTool, taskguide.ListDesc, func(ctx context.Context, _ listArgs) (string, error) {
			return r.list(ctx), nil
		}),
		agenttool.New(taskguide.OutputTool, taskguide.OutputDesc, r.outputTool),
		agenttool.New(taskguide.WaitTool, taskguide.WaitDesc, r.waitTool),
		agenttool.New(taskguide.CancelTool, taskguide.CancelDesc, r.cancelTool),
	}
}

func (r *registry) outputTool(ctx context.Context, in outputArgs) (string, error) {
	e, err := r.find(in.ID)
	if err != nil {
		return "", err
	}
	if in.Wait != 0 {
		if _, err := wait(ctx, e, in.Wait); err != nil {
			return "", err
		}
	}
	return r.output(ctx, e), nil
}

func (r *registry) waitTool(ctx context.Context, in waitArgs) (string, error) {
	e, err := r.find(in.ID)
	if err != nil {
		return "", err
	}
	secs := in.Seconds
	if secs == 0 {
		secs = waitDefault
	}
	ended, err := wait(ctx, e, secs)
	if err != nil {
		return "", err
	}
	if !ended {
		return fmt.Sprintf("%s\n[still running after %ds; its result comes as a message when it ends]", e.line(ctx), secs), nil
	}
	return e.line(ctx) + "\n[ended; its result comes to you as a message]", nil
}

func (r *registry) cancelTool(ctx context.Context, in cancelArgs) (string, error) {
	e, err := r.find(in.ID)
	if err != nil {
		return "", err
	}
	if e.ended() {
		return e.line(ctx) + "\n[already ended; nothing to cancel]", nil
	}
	// The cancel outlives the call, which an abort may end.
	if err := e.task.Cancel(agenttool.ContextWithCancelReason(context.WithoutCancel(ctx), CancelReason)); err != nil {
		return "", err
	}
	t := time.NewTimer(cancelWait)
	defer t.Stop()
	select {
	case <-e.task.Done():
		return e.line(ctx) + "\n[cancelled; its end comes to you as a message]", nil
	case <-t.C:
		return e.line(ctx) + "\n[cancel asked; it has not ended yet, and its end comes to you as a message]", nil
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

// wait waits for e to end, at most secs seconds, and says whether it
// ended.
func wait(ctx context.Context, e *entry, secs int) (bool, error) {
	if secs < 1 || secs > waitMost {
		return false, fmt.Errorf("seconds %d: want 1 to %d", secs, waitMost)
	}
	t := time.NewTimer(time.Duration(secs) * time.Second)
	defer t.Stop()
	select {
	case <-e.task.Done():
		return true, nil
	case <-t.C:
		return false, nil
	case <-ctx.Done():
		return false, ctx.Err()
	}
}

// list is every task's line, oldest first.
func (r *registry) list(ctx context.Context) string {
	r.mu.Lock()
	all := slices.Clone(r.all)
	r.mu.Unlock()
	if len(all) == 0 {
		return "no tasks"
	}
	lines := make([]string, len(all))
	for i, e := range all {
		lines[i] = e.line(ctx)
	}
	return strings.Join(lines, "\n")
}

// output is e's line and its output since the model's last read of it,
// the last show bytes of that; or, for a task whose owner keeps no
// output (agenttool.TaskOutput), its line alone, which holds its message.
func (r *registry) output(ctx context.Context, e *entry) string {
	head := e.line(ctx)
	to, ok := e.task.(agenttool.TaskOutput)
	if !ok {
		return head + "\n[this task keeps no output; its message is in the line above]"
	}
	r.mu.Lock()
	since := e.read
	r.mu.Unlock()
	text, next, err := to.Output(ctx, since)
	if err != nil {
		return head + "\n[output unreadable: " + err.Error() + "]"
	}
	dropped := next - int64(len(text)) - since
	if len(text) > show {
		dropped += int64(len(text) - show)
		text = text[len(text)-show:]
		for len(text) > 0 && !utf8.RuneStart(text[0]) {
			text = text[1:]
			dropped++
		}
	}
	r.mu.Lock()
	e.read = max(e.read, next)
	r.mu.Unlock()
	var b strings.Builder
	b.WriteString(head)
	switch {
	case dropped > 0:
		fmt.Fprintf(&b, "\n[%d bytes of new output left out; the last %d follow]\n", dropped, len(text))
	case len(text) > 0:
		b.WriteByte('\n')
	default:
		b.WriteString("\n[no new output]")
	}
	b.Write(text)
	return strings.TrimRight(b.String(), "\n")
}

// oneLine is s on one line, cut to lineMost bytes.
func oneLine(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > lineMost {
		n := lineMost
		for n > 0 && !utf8.RuneStart(s[n]) {
			n--
		}
		s = s[:n] + "…"
	}
	return s
}
